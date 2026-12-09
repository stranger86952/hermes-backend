// File: internal/repository/engagement_repository.go
package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
)

type EngagementRepository struct {
	db *sql.DB
}

func NewEngagementRepository(db *sql.DB) *EngagementRepository {
	return &EngagementRepository{db: db}
}

// GetItemFlags はログイン中ユーザーが対象商品に「いいね」「ウィッシュリスト」登録済みかを返す。
func (r *EngagementRepository) GetItemFlags(ctx context.Context, userID, itemID string) (bool, bool, error) {
	var (
		isLiked      bool
		isWishlisted bool
	)
	const query = `
		SELECT
			EXISTS(SELECT 1 FROM likes WHERE user_id = ? AND item_id = ?),
			EXISTS(SELECT 1 FROM wishlists WHERE user_id = ? AND item_id = ?)
	`
	if err := r.db.QueryRowContext(ctx, query, userID, itemID, userID, itemID).Scan(&isLiked, &isWishlisted); err != nil {
		return false, false, fmt.Errorf("query item flags: %w", err)
	}
	return isLiked, isWishlisted, nil
}

// ==========================================
// 公開コメント
// ==========================================

func (r *EngagementRepository) ListCommentsByItemID(ctx context.Context, itemID string) ([]model.ItemComment, error) {
	var visibility string
	if err := r.db.QueryRowContext(ctx, `SELECT visibility FROM items WHERE id = ?`, itemID).Scan(&visibility); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("check item visibility for comments: %w", err)
	}
	if visibility == "deleted" {
		return nil, ErrItemNotFound
	}

	const query = `
		SELECT
			c.id,
			c.item_id,
			c.user_id,
			c.body,
			c.created_at,
			u.display_name,
			u.avatar_url
		FROM item_comments c
		INNER JOIN users u ON u.id = c.user_id
		WHERE c.item_id = ? AND c.is_deleted = 0
		ORDER BY c.created_at ASC, c.id ASC
	`
	rows, err := r.db.QueryContext(ctx, query, itemID)
	if err != nil {
		return nil, fmt.Errorf("query item_comments: %w", err)
	}
	defer rows.Close()

	items := make([]model.ItemComment, 0)
	for rows.Next() {
		var (
			c         model.ItemComment
			createdAt time.Time
			avatarURL sql.NullString
		)
		if err := rows.Scan(
			&c.ID,
			&c.ItemID,
			&c.UserID,
			&c.Body,
			&createdAt,
			&c.Author.DisplayName,
			&avatarURL,
		); err != nil {
			return nil, fmt.Errorf("scan item_comment: %w", err)
		}
		c.Author.ID = c.UserID
		c.Author.AvatarURL = nullStringToPtr(avatarURL)
		c.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		items = append(items, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate item_comments: %w", err)
	}
	return items, nil
}

var (
	ErrCommentNotFound  = errors.New("item comment not found")
	ErrCommentForbidden = errors.New("item comment forbidden")
)

func (r *EngagementRepository) DeleteComment(ctx context.Context, itemID, commentID, userID string) error {
	var (
		authorID  string
		isDeleted bool
	)
	err := r.db.QueryRowContext(
		ctx,
		`SELECT user_id, is_deleted FROM item_comments WHERE id = ? AND item_id = ?`,
		commentID, itemID,
	).Scan(&authorID, &isDeleted)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCommentNotFound
		}
		return fmt.Errorf("query item_comment for delete: %w", err)
	}
	if authorID != userID {
		return ErrCommentForbidden
	}
	if isDeleted {
		return ErrCommentNotFound
	}
	if _, err := r.db.ExecContext(
		ctx,
		`UPDATE item_comments SET is_deleted = 1 WHERE id = ?`,
		commentID,
	); err != nil {
		return fmt.Errorf("soft delete item_comment: %w", err)
	}
	return nil
}

func (r *EngagementRepository) CreateComment(ctx context.Context, itemID, userID, body string) (*model.ItemComment, string, string, error) {
	var (
		sellerID   string
		title      string
		visibility string
	)
	if err := r.db.QueryRowContext(
		ctx,
		`SELECT seller_id, title, visibility FROM items WHERE id = ?`,
		itemID,
	).Scan(&sellerID, &title, &visibility); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", ErrItemNotFound
		}
		return nil, "", "", fmt.Errorf("query item for comment: %w", err)
	}
	if visibility == "deleted" || (visibility != "public" && sellerID != userID) {
		return nil, "", "", ErrItemNotFound
	}

	commentID := uuid.NewString()
	if _, err := r.db.ExecContext(
		ctx,
		`INSERT INTO item_comments (id, item_id, user_id, body, is_deleted) VALUES (?, ?, ?, ?, 0)`,
		commentID, itemID, userID, body,
	); err != nil {
		return nil, "", "", fmt.Errorf("insert item_comments: %w", err)
	}

	var (
		res       model.ItemComment
		createdAt time.Time
		avatarURL sql.NullString
	)
	if err := r.db.QueryRowContext(
		ctx,
		`SELECT c.id, c.item_id, c.user_id, c.body, c.created_at, u.display_name, u.avatar_url
		 FROM item_comments c
		 INNER JOIN users u ON u.id = c.user_id
		 WHERE c.id = ?`,
		commentID,
	).Scan(
		&res.ID,
		&res.ItemID,
		&res.UserID,
		&res.Body,
		&createdAt,
		&res.Author.DisplayName,
		&avatarURL,
	); err != nil {
		return nil, "", "", fmt.Errorf("query created comment: %w", err)
	}
	res.Author.ID = res.UserID
	res.Author.AvatarURL = nullStringToPtr(avatarURL)
	res.CreatedAt = createdAt.UTC().Format(time.RFC3339)

	return &res, sellerID, title, nil
}

// ==========================================
// いいね
// ==========================================

func (r *EngagementRepository) LikeItem(ctx context.Context, userID, itemID string) (*model.LikeResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		visibility string
		likeCount  uint32
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT visibility, like_count FROM items WHERE id = ? FOR UPDATE`,
		itemID,
	).Scan(&visibility, &likeCount); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("lock item for like: %w", err)
	}
	if visibility == "deleted" {
		return nil, ErrItemNotFound
	}

	res, err := tx.ExecContext(ctx, `INSERT IGNORE INTO likes (user_id, item_id) VALUES (?, ?)`, userID, itemID)
	if err != nil {
		return nil, fmt.Errorf("insert like: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("like rows affected: %w", err)
	}

	if affected > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE items SET like_count = like_count + 1 WHERE id = ?`, itemID); err != nil {
			return nil, fmt.Errorf("increment like_count: %w", err)
		}
		likeCount++
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	return &model.LikeResponse{
		ItemID:    itemID,
		LikeCount: likeCount,
		IsLiked:   true,
	}, nil
}

func (r *EngagementRepository) UnlikeItem(ctx context.Context, userID, itemID string) (*model.LikeResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		visibility string
		likeCount  uint32
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT visibility, like_count FROM items WHERE id = ? FOR UPDATE`,
		itemID,
	).Scan(&visibility, &likeCount); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("lock item for unlike: %w", err)
	}
	if visibility == "deleted" {
		return nil, ErrItemNotFound
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM likes WHERE user_id = ? AND item_id = ?`, userID, itemID)
	if err != nil {
		return nil, fmt.Errorf("delete like: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("unlike rows affected: %w", err)
	}

	if affected > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE items SET like_count = GREATEST(like_count - 1, 0) WHERE id = ?`, itemID); err != nil {
			return nil, fmt.Errorf("decrement like_count: %w", err)
		}
		if likeCount > 0 {
			likeCount--
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	return &model.LikeResponse{
		ItemID:    itemID,
		LikeCount: likeCount,
		IsLiked:   false,
	}, nil
}

// ==========================================
// ウィッシュリスト
// ==========================================


func (r *EngagementRepository) ListLikes(ctx context.Context, userID string, now time.Time) ([]model.ItemSummary, error) {
	now = now.UTC()
	args := []any{now, now, userID, userID, userID}

	query := `
		SELECT
			i.id,
			i.seller_id,
			i.category_id,
			c.name,
			i.title,
			i.item_condition,
			(
				SELECT ii.image_url
				FROM item_images ii
				WHERE ii.item_id = i.id
				ORDER BY ii.display_order ASC, ii.id ASC
				LIMIT 1
			) AS thumbnail_url,
			i.base_price,
			i.sale_price,
			i.sale_starts_at,
			i.sale_ends_at,
			CASE
				WHEN i.sale_price IS NOT NULL
				 AND i.sale_price > 0
				 AND i.sale_price < i.base_price
				 AND (i.sale_starts_at IS NULL OR i.sale_starts_at <= ?)
				 AND (i.sale_ends_at IS NULL OR i.sale_ends_at >= ?)
				THEN i.sale_price
				ELSE i.base_price
			END AS effective_price,
			i.visibility,
			i.sale_status,
			i.width_mm,
			i.depth_mm,
			i.height_mm,
			i.weight_g,
			i.size_label,
			i.size_source,
			i.like_count,
			EXISTS(SELECT 1 FROM likes l2 WHERE l2.user_id = ? AND l2.item_id = i.id) AS is_liked,
			EXISTS(SELECT 1 FROM wishlists w2 WHERE w2.user_id = ? AND w2.item_id = i.id) AS is_wishlisted,
			u.display_name,
			u.avatar_url,
			u.rating_avg,
			i.created_at,
			i.updated_at
		FROM likes l
		INNER JOIN items i ON i.id = l.item_id
		INNER JOIN categories c ON c.id = i.category_id
		INNER JOIN users u ON u.id = i.seller_id
		WHERE l.user_id = ? AND i.visibility != 'deleted'
		ORDER BY l.created_at DESC, l.item_id DESC
	`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query likes: %w", err)
	}
	defer rows.Close()

	items := make([]model.ItemSummary, 0)
	for rows.Next() {
		var (
			item            model.ItemSummary
			thumbnailURL    sql.NullString
			salePrice       sql.NullInt64
			saleStartsAt    sql.NullTime
			saleEndsAt      sql.NullTime
			widthMM         sql.NullString
			depthMM         sql.NullString
			heightMM        sql.NullString
			weightG         sql.NullInt64
			sizeLabel       sql.NullString
			sellerAvatarURL sql.NullString
			sellerRatingRaw []byte
			createdAt       time.Time
			updatedAt       time.Time
		)
		if err := rows.Scan(
			&item.ID,
			&item.SellerID,
			&item.CategoryID,
			&item.CategoryName,
			&item.Title,
			&item.ItemCondition,
			&thumbnailURL,
			&item.BasePrice,
			&salePrice,
			&saleStartsAt,
			&saleEndsAt,
			&item.EffectivePrice,
			&item.Visibility,
			&item.SaleStatus,
			&widthMM,
			&depthMM,
			&heightMM,
			&weightG,
			&sizeLabel,
			&item.SizeSource,
			&item.LikeCount,
			&item.IsLiked,
			&item.IsWishlisted,
			&item.Seller.DisplayName,
			&sellerAvatarURL,
			&sellerRatingRaw,
			&createdAt,
			&updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan liked item: %w", err)
		}

		sellerRating, err := parseDecimalBytes(sellerRatingRaw)
		if err != nil {
			return nil, fmt.Errorf("parse seller rating_avg: %w", err)
		}
		wPtr, err := nullDecimalStringToFloatPtr(widthMM)
		if err != nil {
			return nil, fmt.Errorf("parse width_mm: %w", err)
		}
		dPtr, err := nullDecimalStringToFloatPtr(depthMM)
		if err != nil {
			return nil, fmt.Errorf("parse depth_mm: %w", err)
		}
		hPtr, err := nullDecimalStringToFloatPtr(heightMM)
		if err != nil {
			return nil, fmt.Errorf("parse height_mm: %w", err)
		}

		item.ThumbnailURL = nullStringToPtr(thumbnailURL)
		item.SalePrice = nullInt64ToIntPtr(salePrice)
		item.SaleStartsAt = nullTimeToRFC3339Ptr(saleStartsAt)
		item.SaleEndsAt = nullTimeToRFC3339Ptr(saleEndsAt)
		effPrice, isOnSale := model.ComputeEffectivePrice(
			item.BasePrice,
			item.SalePrice,
			nullTimeToPtr(saleStartsAt),
			nullTimeToPtr(saleEndsAt),
			now,
		)
		item.EffectivePrice = effPrice
		item.IsOnSale = isOnSale
		item.WidthMM = wPtr
		item.DepthMM = dPtr
		item.HeightMM = hPtr
		item.WeightG = nullInt64ToIntPtr(weightG)
		item.SizeLabel = nullStringToPtr(sizeLabel)
		item.Size = model.ItemSizeSummary{
			WidthMM:    item.WidthMM,
			DepthMM:    item.DepthMM,
			HeightMM:   item.HeightMM,
			WeightG:    item.WeightG,
			SizeLabel:  item.SizeLabel,
			SizeSource: item.SizeSource,
		}
		item.Seller.ID = item.SellerID
		item.Seller.AvatarURL = nullStringToPtr(sellerAvatarURL)
		item.Seller.RatingAvg = sellerRating
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		item.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)

		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate likes: %w", err)
	}
	return items, nil
}

func (r *EngagementRepository) ListWishlists(ctx context.Context, userID string, now time.Time) ([]model.WishlistEntry, error) {
	return r.queryWishlists(ctx, userID, "", now.UTC())
}

func (r *EngagementRepository) UpsertWishlist(ctx context.Context, userID, itemID, addedBy string, agentTaskID *string, note *string, now time.Time) (*model.WishlistEntry, bool, error) {
	var visibility string
	if err := r.db.QueryRowContext(ctx, `SELECT visibility FROM items WHERE id = ?`, itemID).Scan(&visibility); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrItemNotFound
		}
		return nil, false, fmt.Errorf("check item for wishlist: %w", err)
	}
	if visibility == "deleted" {
		return nil, false, ErrItemNotFound
	}

	res, err := r.db.ExecContext(
		ctx,
		`INSERT INTO wishlists (id, user_id, item_id, added_by, agent_task_id, note)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE note = VALUES(note)`,
		uuid.NewString(), userID, itemID, addedBy, agentTaskID, note,
	)
	if err != nil {
		return nil, false, fmt.Errorf("upsert wishlist: %w", err)
	}
	affected, _ := res.RowsAffected()
	created := affected == 1

	entries, err := r.queryWishlists(ctx, userID, itemID, now.UTC())
	if err != nil {
		return nil, false, err
	}
	if len(entries) == 0 {
		return nil, false, ErrItemNotFound
	}
	return &entries[0], created, nil
}

func (r *EngagementRepository) DeleteWishlist(ctx context.Context, userID, itemID string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM wishlists WHERE user_id = ? AND item_id = ?`, userID, itemID); err != nil {
		return fmt.Errorf("delete wishlist: %w", err)
	}
	return nil
}

func (r *EngagementRepository) queryWishlists(ctx context.Context, userID, filterItemID string, now time.Time) ([]model.WishlistEntry, error) {
	args := []any{now, now, userID, userID}
	extraWhere := ""
	if filterItemID != "" {
		extraWhere = " AND w.item_id = ?"
		args = append(args, filterItemID)
	}

	query := `
		SELECT
			w.id,
			w.item_id,
			w.added_by,
			w.agent_task_id,
			w.note,
			w.created_at,
			i.seller_id,
			i.category_id,
			c.name,
			i.title,
			i.item_condition,
			(
				SELECT ii.image_url
				FROM item_images ii
				WHERE ii.item_id = i.id
				ORDER BY ii.display_order ASC, ii.id ASC
				LIMIT 1
			) AS thumbnail_url,
			i.base_price,
			i.sale_price,
			i.sale_starts_at,
			i.sale_ends_at,
			CASE
				WHEN i.sale_price IS NOT NULL
				 AND i.sale_price > 0
				 AND i.sale_price < i.base_price
				 AND (i.sale_starts_at IS NULL OR i.sale_starts_at <= ?)
				 AND (i.sale_ends_at IS NULL OR i.sale_ends_at >= ?)
				THEN i.sale_price
				ELSE i.base_price
			END AS effective_price,
			i.visibility,
			i.sale_status,
			i.width_mm,
			i.depth_mm,
			i.height_mm,
			i.weight_g,
			i.size_label,
			i.size_source,
			i.like_count,
			EXISTS(SELECT 1 FROM likes fl WHERE fl.user_id = ? AND fl.item_id = i.id) AS is_liked,
			1 AS is_wishlisted,
			u.display_name,
			u.avatar_url,
			u.rating_avg,
			i.created_at,
			i.updated_at
		FROM wishlists w
		INNER JOIN items i ON i.id = w.item_id
		INNER JOIN categories c ON c.id = i.category_id
		INNER JOIN users u ON u.id = i.seller_id
		WHERE w.user_id = ? AND i.visibility != 'deleted'` + extraWhere + `
		ORDER BY w.created_at DESC, w.id DESC
	`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query wishlists: %w", err)
	}
	defer rows.Close()

	entries := make([]model.WishlistEntry, 0)
	for rows.Next() {
		var (
			e               model.WishlistEntry
			agentTaskID     sql.NullString
			note            sql.NullString
			wCreatedAt      time.Time
			thumbnailURL    sql.NullString
			salePrice       sql.NullInt64
			saleStartsAt    sql.NullTime
			saleEndsAt      sql.NullTime
			widthMM         sql.NullString
			depthMM         sql.NullString
			heightMM        sql.NullString
			weightG         sql.NullInt64
			sizeLabel       sql.NullString
			sellerAvatarURL sql.NullString
			sellerRatingRaw []byte
			itemCreatedAt   time.Time
			itemUpdatedAt   time.Time
		)
		if err := rows.Scan(
			&e.ID,
			&e.ItemID,
			&e.AddedBy,
			&agentTaskID,
			&note,
			&wCreatedAt,
			&e.Item.SellerID,
			&e.Item.CategoryID,
			&e.Item.CategoryName,
			&e.Item.Title,
			&e.Item.ItemCondition,
			&thumbnailURL,
			&e.Item.BasePrice,
			&salePrice,
			&saleStartsAt,
			&saleEndsAt,
			&e.Item.EffectivePrice,
			&e.Item.Visibility,
			&e.Item.SaleStatus,
			&widthMM,
			&depthMM,
			&heightMM,
			&weightG,
			&sizeLabel,
			&e.Item.SizeSource,
			&e.Item.LikeCount,
			&e.Item.IsLiked,
			&e.Item.IsWishlisted,
			&e.Item.Seller.DisplayName,
			&sellerAvatarURL,
			&sellerRatingRaw,
			&itemCreatedAt,
			&itemUpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan wishlist entry: %w", err)
		}

		sellerRating, err := parseDecimalBytes(sellerRatingRaw)
		if err != nil {
			return nil, fmt.Errorf("parse seller rating_avg: %w", err)
		}
		wPtr, err := nullDecimalStringToFloatPtr(widthMM)
		if err != nil {
			return nil, fmt.Errorf("parse width_mm: %w", err)
		}
		dPtr, err := nullDecimalStringToFloatPtr(depthMM)
		if err != nil {
			return nil, fmt.Errorf("parse depth_mm: %w", err)
		}
		hPtr, err := nullDecimalStringToFloatPtr(heightMM)
		if err != nil {
			return nil, fmt.Errorf("parse height_mm: %w", err)
		}

		e.AgentTaskID = nullStringToPtr(agentTaskID)
		e.Note = nullStringToPtr(note)
		e.CreatedAt = wCreatedAt.UTC().Format(time.RFC3339)

		e.Item.ID = e.ItemID
		e.Item.ThumbnailURL = nullStringToPtr(thumbnailURL)
		e.Item.SalePrice = nullInt64ToIntPtr(salePrice)
		e.Item.SaleStartsAt = nullTimeToRFC3339Ptr(saleStartsAt)
		e.Item.SaleEndsAt = nullTimeToRFC3339Ptr(saleEndsAt)
		effPrice, isOnSale := model.ComputeEffectivePrice(
			e.Item.BasePrice,
			e.Item.SalePrice,
			nullTimeToPtr(saleStartsAt),
			nullTimeToPtr(saleEndsAt),
			now,
		)
		e.Item.EffectivePrice = effPrice
		e.Item.IsOnSale = isOnSale
		e.Item.WidthMM = wPtr
		e.Item.DepthMM = dPtr
		e.Item.HeightMM = hPtr
		e.Item.WeightG = nullInt64ToIntPtr(weightG)
		e.Item.SizeLabel = nullStringToPtr(sizeLabel)
		e.Item.Size = model.ItemSizeSummary{
			WidthMM:    e.Item.WidthMM,
			DepthMM:    e.Item.DepthMM,
			HeightMM:   e.Item.HeightMM,
			WeightG:    e.Item.WeightG,
			SizeLabel:  e.Item.SizeLabel,
			SizeSource: e.Item.SizeSource,
		}
		e.Item.Seller.ID = e.Item.SellerID
		e.Item.Seller.AvatarURL = nullStringToPtr(sellerAvatarURL)
		e.Item.Seller.RatingAvg = sellerRating
		e.Item.CreatedAt = itemCreatedAt.UTC().Format(time.RFC3339)
		e.Item.UpdatedAt = itemUpdatedAt.UTC().Format(time.RFC3339)

		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate wishlists: %w", err)
	}
	return entries, nil
}
