// File: internal/repository/negotiation_repository.go
package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
)

const iso8601MillisUTC = "2006-01-02T15:04:05.000Z"

var (
	ErrSelfNegotiationNotAllowed = errors.New("self negotiation not allowed")
	ErrNegotiationNotFound       = errors.New("negotiation not found")
	ErrNegotiationForbidden      = errors.New("negotiation forbidden")
	ErrNegotiationNotAgreed      = errors.New("negotiation not agreed")
	ErrInvalidNegotiationThread  = errors.New("invalid negotiation thread")
	ErrOfferNotFound             = errors.New("offer not found")
	ErrOfferNotPending           = errors.New("offer not pending")
)

type NegotiationRepository struct {
	db *sql.DB
}

func NewNegotiationRepository(db *sql.DB) *NegotiationRepository {
	return &NegotiationRepository{db: db}
}

func (r *NegotiationRepository) ListThreadsByUser(ctx context.Context, userID string) ([]model.NegotiationThreadSummary, error) {
	const query = `
		SELECT
			nt.id,
			nt.item_id,
			nt.buyer_id,
			nt.seller_id,
			nt.agreed_price,
			nt.status,
			nt.created_at,
			nt.updated_at,
			i.title,
			(
				SELECT ii.image_url
				FROM item_images ii
				WHERE ii.item_id = i.id
				ORDER BY ii.display_order ASC, ii.id ASC
				LIMIT 1
			) AS thumbnail_url,
			i.base_price,
			i.sale_status,
			buyer.display_name,
			buyer.avatar_url,
			seller.display_name,
			seller.avatar_url
		FROM negotiation_threads nt
		INNER JOIN items i ON i.id = nt.item_id
		INNER JOIN users buyer ON buyer.id = nt.buyer_id
		INNER JOIN users seller ON seller.id = nt.seller_id
		WHERE nt.buyer_id = ? OR nt.seller_id = ?
		ORDER BY nt.updated_at DESC, nt.id DESC
	`
	rows, err := r.db.QueryContext(ctx, query, userID, userID)
	if err != nil {
		return nil, fmt.Errorf("query negotiation_threads: %w", err)
	}
	defer rows.Close()

	threads := make([]model.NegotiationThreadSummary, 0)
	threadIDs := make([]string, 0)
	for rows.Next() {
		var (
			t               model.NegotiationThreadSummary
			agreedPrice     sql.NullInt64
			createdAt       time.Time
			updatedAt       time.Time
			thumbnailURL    sql.NullString
			buyerName       string
			buyerAvatarURL  sql.NullString
			sellerName      string
			sellerAvatarURL sql.NullString
		)
		if err := rows.Scan(
			&t.ID,
			&t.ItemID,
			&t.BuyerID,
			&t.SellerID,
			&agreedPrice,
			&t.Status,
			&createdAt,
			&updatedAt,
			&t.Item.Title,
			&thumbnailURL,
			&t.Item.BasePrice,
			&t.Item.SaleStatus,
			&buyerName,
			&buyerAvatarURL,
			&sellerName,
			&sellerAvatarURL,
		); err != nil {
			return nil, fmt.Errorf("scan negotiation thread summary: %w", err)
		}

		t.AgreedPrice = nullInt64ToIntPtr(agreedPrice)
		t.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		t.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
		t.Item.ID = t.ItemID
		t.Item.ThumbnailURL = nullStringToPtr(thumbnailURL)

		if userID == t.BuyerID {
			t.Counterparty = model.NegotiationUserSummary{
				ID:          t.SellerID,
				DisplayName: sellerName,
				AvatarURL:   nullStringToPtr(sellerAvatarURL),
			}
		} else {
			t.Counterparty = model.NegotiationUserSummary{
				ID:          t.BuyerID,
				DisplayName: buyerName,
				AvatarURL:   nullStringToPtr(buyerAvatarURL),
			}
		}

		threads = append(threads, t)
		threadIDs = append(threadIDs, t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate negotiation_threads: %w", err)
	}

	if len(threadIDs) == 0 {
		return threads, nil
	}

	latestMap, err := r.findLatestMessagesByThreadIDs(ctx, threadIDs)
	if err != nil {
		return nil, err
	}
	for i := range threads {
		if msg, ok := latestMap[threads[i].ID]; ok {
			m := msg
			threads[i].LatestMessage = &m
		}
	}

	return threads, nil
}

func (r *NegotiationRepository) findLatestMessagesByThreadIDs(ctx context.Context, threadIDs []string) (map[string]model.NegotiationMessage, error) {
	placeholders := make([]string, len(threadIDs))
	args := make([]any, len(threadIDs))
	for i, id := range threadIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	query := `
		SELECT
			m.id,
			m.thread_id,
			m.sender_id,
			m.sender_type,
			m.body,
			m.proposed_price,
			m.offer_status,
			m.created_at,
			u.display_name,
			u.avatar_url
		FROM (
			SELECT
				nm.*,
				ROW_NUMBER() OVER (PARTITION BY nm.thread_id ORDER BY nm.created_at DESC, nm.id DESC) AS rn
			FROM negotiation_messages nm
			WHERE nm.thread_id IN (` + strings.Join(placeholders, ",") + `)
		) AS m
		INNER JOIN users u ON u.id = m.sender_id
		WHERE m.rn = 1
	`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query latest negotiation messages: %w", err)
	}
	defer rows.Close()

	result := make(map[string]model.NegotiationMessage, len(threadIDs))
	for rows.Next() {
		var (
			msg           model.NegotiationMessage
			proposedPrice sql.NullInt64
			offerStatus   sql.NullString
			createdAt     time.Time
			avatarURL     sql.NullString
		)
		if err := rows.Scan(
			&msg.ID,
			&msg.ThreadID,
			&msg.SenderID,
			&msg.SenderType,
			&msg.Body,
			&proposedPrice,
			&offerStatus,
			&createdAt,
			&msg.Sender.DisplayName,
			&avatarURL,
		); err != nil {
			return nil, fmt.Errorf("scan latest negotiation message: %w", err)
		}
		msg.ProposedPrice = nullInt64ToIntPtr(proposedPrice)
		msg.OfferStatus = nullStringToPtr(offerStatus)
		msg.Sender.ID = msg.SenderID
		msg.Sender.AvatarURL = nullStringToPtr(avatarURL)
		msg.CreatedAt = createdAt.UTC().Format(iso8601MillisUTC)
		result[msg.ThreadID] = msg
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate latest negotiation messages: %w", err)
	}
	return result, nil
}

func (r *NegotiationRepository) StartOrGetThread(ctx context.Context, itemID, buyerID string) (*model.NegotiationThreadDetail, bool, error) {
	var (
		sellerID   string
		visibility string
		saleStatus string
	)
	if err := r.db.QueryRowContext(
		ctx,
		`SELECT seller_id, visibility, sale_status FROM items WHERE id = ?`,
		itemID,
	).Scan(&sellerID, &visibility, &saleStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrItemNotFound
		}
		return nil, false, fmt.Errorf("query item for negotiation: %w", err)
	}

	if visibility == "deleted" || visibility != "public" {
		return nil, false, ErrItemNotFound
	}
	if sellerID == buyerID {
		return nil, false, ErrSelfNegotiationNotAllowed
	}

	var existingID string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id FROM negotiation_threads WHERE item_id = ? AND buyer_id = ?`,
		itemID, buyerID,
	).Scan(&existingID)
	if err == nil {
		detail, findErr := r.FindThreadDetail(ctx, existingID, buyerID)
		if findErr != nil {
			return nil, false, findErr
		}
		return detail, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, fmt.Errorf("query existing negotiation thread: %w", err)
	}

	if saleStatus == "sold" {
		return nil, false, ErrItemNotAvailable
	}

	newID := uuid.NewString()
	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO negotiation_threads (id, item_id, buyer_id, seller_id, status)
		 VALUES (?, ?, ?, ?, 'open')`,
		newID, itemID, buyerID, sellerID,
	)
	if err != nil {
		if isMySQLDuplicateErr(err) {
			if qErr := r.db.QueryRowContext(
				ctx,
				`SELECT id FROM negotiation_threads WHERE item_id = ? AND buyer_id = ?`,
				itemID, buyerID,
			).Scan(&existingID); qErr == nil {
				detail, findErr := r.FindThreadDetail(ctx, existingID, buyerID)
				if findErr != nil {
					return nil, false, findErr
				}
				return detail, false, nil
			}
		}
		return nil, false, fmt.Errorf("insert negotiation_threads: %w", err)
	}

	detail, err := r.FindThreadDetail(ctx, newID, buyerID)
	if err != nil {
		return nil, false, err
	}
	return detail, true, nil
}

func (r *NegotiationRepository) FindThreadDetail(ctx context.Context, threadID, viewerUserID string) (*model.NegotiationThreadDetail, error) {
	const query = `
		SELECT
			nt.id,
			nt.item_id,
			nt.buyer_id,
			nt.seller_id,
			nt.agreed_price,
			nt.status,
			nt.created_at,
			nt.updated_at,
			i.title,
			(
				SELECT ii.image_url
				FROM item_images ii
				WHERE ii.item_id = i.id
				ORDER BY ii.display_order ASC, ii.id ASC
				LIMIT 1
			) AS thumbnail_url,
			i.base_price,
			i.sale_status,
			buyer.display_name,
			buyer.avatar_url,
			seller.display_name,
			seller.avatar_url
		FROM negotiation_threads nt
		INNER JOIN items i ON i.id = nt.item_id
		INNER JOIN users buyer ON buyer.id = nt.buyer_id
		INNER JOIN users seller ON seller.id = nt.seller_id
		WHERE nt.id = ?
	`
	var (
		t               model.NegotiationThreadDetail
		agreedPrice     sql.NullInt64
		createdAt       time.Time
		updatedAt       time.Time
		thumbnailURL    sql.NullString
		buyerAvatarURL  sql.NullString
		sellerAvatarURL sql.NullString
	)
	err := r.db.QueryRowContext(ctx, query, threadID).Scan(
		&t.ID,
		&t.ItemID,
		&t.BuyerID,
		&t.SellerID,
		&agreedPrice,
		&t.Status,
		&createdAt,
		&updatedAt,
		&t.Item.Title,
		&thumbnailURL,
		&t.Item.BasePrice,
		&t.Item.SaleStatus,
		&t.Buyer.DisplayName,
		&buyerAvatarURL,
		&t.Seller.DisplayName,
		&sellerAvatarURL,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNegotiationNotFound
		}
		return nil, fmt.Errorf("query negotiation thread detail: %w", err)
	}

	if viewerUserID != t.BuyerID && viewerUserID != t.SellerID {
		return nil, ErrNegotiationForbidden
	}

	t.AgreedPrice = nullInt64ToIntPtr(agreedPrice)
	t.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	t.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	t.Item.ID = t.ItemID
	t.Item.ThumbnailURL = nullStringToPtr(thumbnailURL)
	t.Buyer.ID = t.BuyerID
	t.Buyer.AvatarURL = nullStringToPtr(buyerAvatarURL)
	t.Seller.ID = t.SellerID
	t.Seller.AvatarURL = nullStringToPtr(sellerAvatarURL)

	return &t, nil
}

func (r *NegotiationRepository) ListMessages(ctx context.Context, threadID, viewerUserID string, after *time.Time) (*model.NegotiationMessagesResponse, error) {
	thread, err := r.FindThreadDetail(ctx, threadID, viewerUserID)
	if err != nil {
		return nil, err
	}

	args := []any{threadID}
	afterClause := ""
	if after != nil {
		afterClause = " AND m.created_at > ?"
		args = append(args, after.UTC())
	}

	query := `
		SELECT
			m.id,
			m.thread_id,
			m.sender_id,
			m.sender_type,
			m.body,
			m.proposed_price,
			m.offer_status,
			m.created_at,
			u.display_name,
			u.avatar_url
		FROM negotiation_messages m
		INNER JOIN users u ON u.id = m.sender_id
		WHERE m.thread_id = ?` + afterClause + `
		ORDER BY m.created_at ASC, m.id ASC
	`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query negotiation_messages: %w", err)
	}
	defer rows.Close()

	items := make([]model.NegotiationMessage, 0)
	for rows.Next() {
		var (
			msg           model.NegotiationMessage
			proposedPrice sql.NullInt64
			offerStatus   sql.NullString
			createdAt     time.Time
			avatarURL     sql.NullString
		)
		if err := rows.Scan(
			&msg.ID,
			&msg.ThreadID,
			&msg.SenderID,
			&msg.SenderType,
			&msg.Body,
			&proposedPrice,
			&offerStatus,
			&createdAt,
			&msg.Sender.DisplayName,
			&avatarURL,
		); err != nil {
			return nil, fmt.Errorf("scan negotiation message: %w", err)
		}
		msg.ProposedPrice = nullInt64ToIntPtr(proposedPrice)
		msg.OfferStatus = nullStringToPtr(offerStatus)
		msg.Sender.ID = msg.SenderID
		msg.Sender.AvatarURL = nullStringToPtr(avatarURL)
		msg.CreatedAt = createdAt.UTC().Format(iso8601MillisUTC)
		items = append(items, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate negotiation_messages: %w", err)
	}

	return &model.NegotiationMessagesResponse{
		Thread: *thread,
		Items:  items,
	}, nil
}

func (r *NegotiationRepository) CreateMessage(
	ctx context.Context,
	threadID, senderID, senderType, body string,
	proposedPrice *int,
) (*model.NegotiationMessage, string, string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		buyerID    string
		sellerID   string
		itemTitle  string
		saleStatus string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT nt.buyer_id, nt.seller_id, i.title, i.sale_status
		 FROM negotiation_threads nt
		 INNER JOIN items i ON i.id = nt.item_id
		 WHERE nt.id = ?
		 FOR UPDATE`,
		threadID,
	).Scan(&buyerID, &sellerID, &itemTitle, &saleStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", ErrNegotiationNotFound
		}
		return nil, "", "", fmt.Errorf("lock negotiation thread: %w", err)
	}

	if senderID != buyerID && senderID != sellerID {
		return nil, "", "", ErrNegotiationForbidden
	}

	var offerStatus any = nil
	if proposedPrice != nil {
		if saleStatus == "sold" {
			return nil, "", "", ErrItemNotAvailable
		}
		// 競合防止のため、同一スレッド内の未処理オファーを rejected に更新して最新1件のみ有効にする
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE negotiation_messages SET offer_status = 'rejected'
			 WHERE thread_id = ? AND offer_status = 'pending'`,
			threadID,
		); err != nil {
			return nil, "", "", fmt.Errorf("reject previous pending offers: %w", err)
		}
		offerStatus = "pending"
	}

	msgID := uuid.NewString()
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO negotiation_messages (id, thread_id, sender_id, sender_type, body, proposed_price, offer_status)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		msgID, threadID, senderID, senderType, body, proposedPrice, offerStatus,
	); err != nil {
		return nil, "", "", fmt.Errorf("insert negotiation_messages: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE negotiation_threads SET updated_at = CURRENT_TIMESTAMP(3) WHERE id = ?`,
		threadID,
	); err != nil {
		return nil, "", "", fmt.Errorf("touch negotiation_threads updated_at: %w", err)
	}

	msg, err := scanSingleMessageTx(ctx, tx, msgID)
	if err != nil {
		return nil, "", "", err
	}

	if err := tx.Commit(); err != nil {
		return nil, "", "", fmt.Errorf("commit tx: %w", err)
	}

	recipientID := buyerID
	if senderID == buyerID {
		recipientID = sellerID
	}
	return msg, recipientID, itemTitle, nil
}

func (r *NegotiationRepository) RespondOffer(
	ctx context.Context,
	threadID, messageID, actorUserID, decision string,
) (*model.RespondOfferResponse, string, string, int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", "", 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		buyerID    string
		sellerID   string
		itemTitle  string
		saleStatus string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT nt.buyer_id, nt.seller_id, i.title, i.sale_status
		 FROM negotiation_threads nt
		 INNER JOIN items i ON i.id = nt.item_id
		 WHERE nt.id = ?
		 FOR UPDATE`,
		threadID,
	).Scan(&buyerID, &sellerID, &itemTitle, &saleStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", 0, ErrNegotiationNotFound
		}
		return nil, "", "", 0, fmt.Errorf("lock negotiation thread for offer respond: %w", err)
	}

	if actorUserID != buyerID && actorUserID != sellerID {
		return nil, "", "", 0, ErrNegotiationForbidden
	}

	var (
		msgSenderID   string
		proposedPrice sql.NullInt64
		offerStatus   sql.NullString
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT sender_id, proposed_price, offer_status
		 FROM negotiation_messages
		 WHERE id = ? AND thread_id = ?
		 FOR UPDATE`,
		messageID, threadID,
	).Scan(&msgSenderID, &proposedPrice, &offerStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", 0, ErrOfferNotFound
		}
		return nil, "", "", 0, fmt.Errorf("lock negotiation message: %w", err)
	}

	// オファー受信者（送信者ではない当事者）のみ応答可能
	if msgSenderID == actorUserID {
		return nil, "", "", 0, ErrNegotiationForbidden
	}
	if !proposedPrice.Valid || !offerStatus.Valid || offerStatus.String != "pending" {
		return nil, "", "", 0, ErrOfferNotPending
	}

	price := int(proposedPrice.Int64)
	if decision == "accepted" {
		if saleStatus == "sold" {
			return nil, "", "", 0, ErrItemNotAvailable
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE negotiation_messages SET offer_status = 'accepted' WHERE id = ?`,
			messageID,
		); err != nil {
			return nil, "", "", 0, fmt.Errorf("accept offer message: %w", err)
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE negotiation_threads
			 SET agreed_price = ?, status = 'agreed', updated_at = CURRENT_TIMESTAMP(3)
			 WHERE id = ?`,
			price, threadID,
		); err != nil {
			return nil, "", "", 0, fmt.Errorf("update negotiation_threads agreed_price: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE negotiation_messages SET offer_status = 'rejected' WHERE id = ?`,
			messageID,
		); err != nil {
			return nil, "", "", 0, fmt.Errorf("reject offer message: %w", err)
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE negotiation_threads SET updated_at = CURRENT_TIMESTAMP(3) WHERE id = ?`,
			threadID,
		); err != nil {
			return nil, "", "", 0, fmt.Errorf("touch negotiation_threads on reject: %w", err)
		}
	}

	msg, err := scanSingleMessageTx(ctx, tx, messageID)
	if err != nil {
		return nil, "", "", 0, err
	}

	if err := tx.Commit(); err != nil {
		return nil, "", "", 0, fmt.Errorf("commit tx: %w", err)
	}

	thread, err := r.FindThreadDetail(ctx, threadID, actorUserID)
	if err != nil {
		return nil, "", "", 0, err
	}

	return &model.RespondOfferResponse{
		Thread:  *thread,
		Message: *msg,
	}, msgSenderID, itemTitle, price, nil
}

func scanSingleMessageTx(ctx context.Context, tx *sql.Tx, messageID string) (*model.NegotiationMessage, error) {
	var (
		msg           model.NegotiationMessage
		proposedPrice sql.NullInt64
		offerStatus   sql.NullString
		createdAt     time.Time
		avatarURL     sql.NullString
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT m.id, m.thread_id, m.sender_id, m.sender_type, m.body, m.proposed_price, m.offer_status, m.created_at, u.display_name, u.avatar_url
		 FROM negotiation_messages m
		 INNER JOIN users u ON u.id = m.sender_id
		 WHERE m.id = ?`,
		messageID,
	).Scan(
		&msg.ID,
		&msg.ThreadID,
		&msg.SenderID,
		&msg.SenderType,
		&msg.Body,
		&proposedPrice,
		&offerStatus,
		&createdAt,
		&msg.Sender.DisplayName,
		&avatarURL,
	); err != nil {
		return nil, fmt.Errorf("query negotiation message: %w", err)
	}
	msg.ProposedPrice = nullInt64ToIntPtr(proposedPrice)
	msg.OfferStatus = nullStringToPtr(offerStatus)
	msg.Sender.ID = msg.SenderID
	msg.Sender.AvatarURL = nullStringToPtr(avatarURL)
	msg.CreatedAt = createdAt.UTC().Format(iso8601MillisUTC)
	return &msg, nil
}