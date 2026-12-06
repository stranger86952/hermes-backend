// File: internal/repository/support_repository.go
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

var (
	ErrSupportTicketNotFound  = errors.New("support ticket not found")
	ErrSupportTicketForbidden = errors.New("support ticket forbidden")
	ErrSupportTicketClosed    = errors.New("support ticket closed")
)

type SupportTicketCursor struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"t"` // UnixMilli
}

type CreateSupportTicketParams struct {
	TicketID       string
	UserID         string
	Category       string
	Subject        string
	Body           string
	RelatedItemID  *string
	RelatedOrderID *string
}

type ListSupportTicketsFilter struct {
	UserID string
	Status string // "" | "all" | "open" | "in_progress" | "resolved" | "closed"
	Limit  int
	Cursor *SupportTicketCursor
}

type ListSupportTicketsRow struct {
	Summary   model.SupportTicketSummary
	CreatedAt time.Time
}

type SupportRepository struct {
	db *sql.DB
}

func NewSupportRepository(db *sql.DB) *SupportRepository {
	return &SupportRepository{db: db}
}

func (r *SupportRepository) CreateTicket(ctx context.Context, p CreateSupportTicketParams) (*model.SupportTicketDetail, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// 関連商品の存在検証（指定時のみ）
	if p.RelatedItemID != nil && strings.TrimSpace(*p.RelatedItemID) != "" {
		var visibility string
		err = tx.QueryRowContext(ctx, `SELECT visibility FROM items WHERE id = ?`, *p.RelatedItemID).Scan(&visibility)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrItemNotFound
			}
			return nil, fmt.Errorf("query related item: %w", err)
		}
		if visibility == "deleted" {
			return nil, ErrItemNotFound
		}
	}

	// 関連取引の存在・当事者検証（指定時のみ）
	if p.RelatedOrderID != nil && strings.TrimSpace(*p.RelatedOrderID) != "" {
		var buyerID, sellerID string
		err = tx.QueryRowContext(ctx, `SELECT buyer_id, seller_id FROM orders WHERE id = ?`, *p.RelatedOrderID).Scan(&buyerID, &sellerID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrOrderNotFound
			}
			return nil, fmt.Errorf("query related order: %w", err)
		}
		if buyerID != p.UserID && sellerID != p.UserID {
			return nil, ErrOrderForbidden
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO support_tickets (id, user_id, category, subject, status, related_item_id, related_order_id)
		 VALUES (?, ?, ?, ?, 'open', ?, ?)`,
		p.TicketID, p.UserID, p.Category, p.Subject, p.RelatedItemID, p.RelatedOrderID,
	); err != nil {
		return nil, fmt.Errorf("insert support_tickets: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO support_messages (id, ticket_id, sender_id, sender_role, body)
		 VALUES (?, ?, ?, 'user', ?)`,
		uuid.NewString(), p.TicketID, p.UserID, p.Body,
	); err != nil {
		return nil, fmt.Errorf("insert initial support_messages: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	return r.FindTicketDetailByID(ctx, p.TicketID, p.UserID)
}

func (r *SupportRepository) ListTicketsByUser(ctx context.Context, f ListSupportTicketsFilter) ([]ListSupportTicketsRow, error) {
	where := []string{"st.user_id = ?"}
	args := []any{f.UserID}

	if f.Status != "" && f.Status != "all" {
		where = append(where, "st.status = ?")
		args = append(args, f.Status)
	}

	if f.Cursor != nil {
		ct := time.UnixMilli(f.Cursor.CreatedAt).UTC()
		where = append(where, "(st.created_at < ? OR (st.created_at = ? AND st.id < ?))")
		args = append(args, ct, ct, f.Cursor.ID)
	}

	query := `
		SELECT
			st.id,
			st.user_id,
			st.category,
			st.subject,
			st.status,
			st.related_item_id,
			i.title AS related_item_title,
			st.related_order_id,
			(SELECT COUNT(*) FROM support_messages sm WHERE sm.ticket_id = st.id) AS message_count,
			(
				SELECT LEFT(sm2.body, 120)
				FROM support_messages sm2
				WHERE sm2.ticket_id = st.id
				ORDER BY sm2.created_at DESC, sm2.id DESC
				LIMIT 1
			) AS latest_message_preview,
			st.created_at,
			st.updated_at
		FROM support_tickets st
		LEFT JOIN items i ON i.id = st.related_item_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY st.created_at DESC, st.id DESC
		LIMIT ?
	`
	args = append(args, f.Limit+1)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query support_tickets: %w", err)
	}
	defer rows.Close()

	out := make([]ListSupportTicketsRow, 0, f.Limit+1)
	for rows.Next() {
		var (
			s                    model.SupportTicketSummary
			relatedItemID        sql.NullString
			relatedItemTitle     sql.NullString
			relatedOrderID       sql.NullString
			latestMessagePreview sql.NullString
			createdAt            time.Time
			updatedAt            time.Time
		)
		if err := rows.Scan(
			&s.ID,
			&s.UserID,
			&s.Category,
			&s.Subject,
			&s.Status,
			&relatedItemID,
			&relatedItemTitle,
			&relatedOrderID,
			&s.MessageCount,
			&latestMessagePreview,
			&createdAt,
			&updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan support_ticket summary: %w", err)
		}
		s.RelatedItemID = nullStringToPtr(relatedItemID)
		s.RelatedItemTitle = nullStringToPtr(relatedItemTitle)
		s.RelatedOrderID = nullStringToPtr(relatedOrderID)
		s.LatestMessagePreview = nullStringToPtr(latestMessagePreview)
		s.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		s.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)

		out = append(out, ListSupportTicketsRow{
			Summary:   s,
			CreatedAt: createdAt.UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate support_tickets: %w", err)
	}
	return out, nil
}

func (r *SupportRepository) FindTicketDetailByID(ctx context.Context, ticketID, viewerUserID string) (*model.SupportTicketDetail, error) {
	const query = `
		SELECT
			st.id,
			st.user_id,
			st.category,
			st.subject,
			st.status,
			st.related_item_id,
			i.title AS related_item_title,
			st.related_order_id,
			st.created_at,
			st.updated_at
		FROM support_tickets st
		LEFT JOIN items i ON i.id = st.related_item_id
		WHERE st.id = ?
	`
	var (
		detail           model.SupportTicketDetail
		relatedItemID    sql.NullString
		relatedItemTitle sql.NullString
		relatedOrderID   sql.NullString
		createdAt        time.Time
		updatedAt        time.Time
	)
	err := r.db.QueryRowContext(ctx, query, ticketID).Scan(
		&detail.ID,
		&detail.UserID,
		&detail.Category,
		&detail.Subject,
		&detail.Status,
		&relatedItemID,
		&relatedItemTitle,
		&relatedOrderID,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSupportTicketNotFound
		}
		return nil, fmt.Errorf("query support_ticket detail: %w", err)
	}

	if detail.UserID != viewerUserID {
		return nil, ErrSupportTicketForbidden
	}

	detail.RelatedItemID = nullStringToPtr(relatedItemID)
	detail.RelatedItemTitle = nullStringToPtr(relatedItemTitle)
	detail.RelatedOrderID = nullStringToPtr(relatedOrderID)
	detail.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	detail.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)

	messages, err := r.listMessagesByTicketID(ctx, ticketID)
	if err != nil {
		return nil, err
	}
	detail.Messages = messages

	return &detail, nil
}

func (r *SupportRepository) CreateMessage(ctx context.Context, ticketID, userID, body string) (*model.SupportMessage, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		ownerID string
		status  string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT user_id, status FROM support_tickets WHERE id = ? FOR UPDATE`,
		ticketID,
	).Scan(&ownerID, &status)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSupportTicketNotFound
		}
		return nil, fmt.Errorf("lock support_ticket: %w", err)
	}
	if ownerID != userID {
		return nil, ErrSupportTicketForbidden
	}
	if status == "closed" {
		return nil, ErrSupportTicketClosed
	}

	msgID := uuid.NewString()
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO support_messages (id, ticket_id, sender_id, sender_role, body)
		 VALUES (?, ?, ?, 'user', ?)`,
		msgID, ticketID, userID, body,
	); err != nil {
		return nil, fmt.Errorf("insert support_message: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE support_tickets SET updated_at = CURRENT_TIMESTAMP(3) WHERE id = ?`,
		ticketID,
	); err != nil {
		return nil, fmt.Errorf("touch support_ticket updated_at: %w", err)
	}

	var (
		msg               model.SupportMessage
		senderID          sql.NullString
		senderDisplayName sql.NullString
		createdAt         time.Time
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT sm.id, sm.ticket_id, sm.sender_id, sm.sender_role, u.display_name, sm.body, sm.created_at
		 FROM support_messages sm
		 LEFT JOIN users u ON u.id = sm.sender_id
		 WHERE sm.id = ?`,
		msgID,
	).Scan(&msg.ID, &msg.TicketID, &senderID, &msg.SenderRole, &senderDisplayName, &msg.Body, &createdAt); err != nil {
		return nil, fmt.Errorf("query created support_message: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	msg.SenderID = nullStringToPtr(senderID)
	msg.SenderDisplayName = nullStringToPtr(senderDisplayName)
	msg.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	return &msg, nil
}

func (r *SupportRepository) listMessagesByTicketID(ctx context.Context, ticketID string) ([]model.SupportMessage, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT sm.id, sm.ticket_id, sm.sender_id, sm.sender_role, u.display_name, sm.body, sm.created_at
		 FROM support_messages sm
		 LEFT JOIN users u ON u.id = sm.sender_id
		 WHERE sm.ticket_id = ?
		 ORDER BY sm.created_at ASC, sm.id ASC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("query support_messages: %w", err)
	}
	defer rows.Close()

	messages := make([]model.SupportMessage, 0)
	for rows.Next() {
		var (
			m                 model.SupportMessage
			senderID          sql.NullString
			senderDisplayName sql.NullString
			createdAt         time.Time
		)
		if err := rows.Scan(&m.ID, &m.TicketID, &senderID, &m.SenderRole, &senderDisplayName, &m.Body, &createdAt); err != nil {
			return nil, fmt.Errorf("scan support_message: %w", err)
		}
		m.SenderID = nullStringToPtr(senderID)
		m.SenderDisplayName = nullStringToPtr(senderDisplayName)
		m.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate support_messages: %w", err)
	}
	return messages, nil
}