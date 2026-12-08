// File: internal/repository/item_repository.go
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/ai"
	"github.com/stranger86952/hermes-backend/internal/model"
)

var (
	ErrItemNotFound     = errors.New("item not found")
	ErrCategoryNotFound = errors.New("category not found")
	ErrItemForbidden    = errors.New("item forbidden")
	ErrItemAlreadySold  = errors.New("item already sold")
)

type ItemCursor struct {
	Sort      string `json:"s"`
	ID        string `json:"id,omitempty"`
	CreatedAt int64  `json:"t,omitempty"` // UnixMilli（DATETIME(3) の精度を保持）
	Price     int    `json:"p,omitempty"`
	LikeCount uint32 `json:"l,omitempty"`
	Offset    int    `json:"o,omitempty"` // hybrid 検索用オフセット
}

type ListItemsFilter struct {
	Query           string
	SearchMode      string
	CategoryID      *uint32
	MinPrice        *int
	MaxPrice        *int
	MaxWidthMM      *float64
	MaxDepthMM      *float64
	MaxHeightMM     *float64
	SaleStatus      string
	SellerID        string
	ExcludeSellerID string
	CurrentUserID   string
	IncludePrivate  bool
	Sort            string
	Limit           int
	Cursor          *ItemCursor
	Now             time.Time
}

type ListItemsRow struct {
	Summary   model.ItemSummary
	CreatedAt time.Time
}

type HybridItemCandidateRow struct {
	Summary    model.ItemSummary
	CreatedAt  time.Time
	SearchText string
	Embedding  []float32
}

type ReindexDocumentRow struct {
	ItemID     string
	Title      string
	SearchText string
}

type CreateItemParams struct {
	ItemID        string
	SellerID      string
	CategoryID    uint32
	Title         string
	Description   string
	ItemCondition string
	BasePrice     int
	CostPrice     *int
	SalePrice     *int
	SaleStartsAt  *time.Time
	SaleEndsAt    *time.Time
	Visibility    string
	WidthMM       *float64
	DepthMM       *float64
	HeightMM      *float64
	WeightG       *int
	SizeLabel     *string
	SizeSource    string
	Images        []model.ItemImageInput
}

type UpdateItemParams struct {
	Title         model.Optional[string]
	Description   model.Optional[string]
	CategoryID    model.Optional[uint32]
	ItemCondition model.Optional[string]
	BasePrice     model.Optional[int]
	CostPrice     model.Optional[int]
	SalePrice     model.Optional[int]
	SaleStartsAt  model.Optional[time.Time]
	SaleEndsAt    model.Optional[time.Time]
	Visibility    model.Optional[string]
	WidthMM       model.Optional[float64]
	DepthMM       model.Optional[float64]
	HeightMM      model.Optional[float64]
	WeightG       model.Optional[int]
	SizeLabel     model.Optional[string]
	SizeSource    model.Optional[string]
	Images        model.Optional[[]model.ItemImageInput]
}

type ItemRepository struct {
	db *sql.DB
}

func NewItemRepository(db *sql.DB) *ItemRepository {
	return &ItemRepository{db: db}
}

func (r *ItemRepository) List(ctx context.Context, f ListItemsFilter) ([]ListItemsRow, error) {
	now := f.Now.UTC()
	var (
		cteSQL string
		args   []any
	)

	if f.CategoryID != nil {
		cteSQL = `
			WITH RECURSIVE cat_tree AS (
				SELECT id FROM categories WHERE id = ?
				UNION ALL
				SELECT c2.id FROM categories c2 INNER JOIN cat_tree ct ON c2.parent_id = ct.id
			)
		`
		args = append(args, *f.CategoryID)
	}

	// effective_price 算出用パラメータ
	// (外側 SELECT の is_liked / is_wishlisted 用に viewer を先に積む)
	args = append(args, f.CurrentUserID, f.CurrentUserID, now, now)

	innerWhere := buildItemInnerWhere(f, &args, true)

	outerWhere := make([]string, 0, 4)
	if f.MinPrice != nil {
		outerWhere = append(outerWhere, "t.effective_price >= ?")
		args = append(args, *f.MinPrice)
	}
	if f.MaxPrice != nil {
		outerWhere = append(outerWhere, "t.effective_price <= ?")
		args = append(args, *f.MaxPrice)
	}

	if f.Cursor != nil {
		c := f.Cursor
		switch f.Sort {
		case "price_asc":
			outerWhere = append(outerWhere, "(t.effective_price > ? OR (t.effective_price = ? AND t.id > ?))")
			args = append(args, c.Price, c.Price, c.ID)
		case "price_desc":
			outerWhere = append(outerWhere, "(t.effective_price < ? OR (t.effective_price = ? AND t.id < ?))")
			args = append(args, c.Price, c.Price, c.ID)
		case "popular":
			ct := time.UnixMilli(c.CreatedAt).UTC()
			outerWhere = append(outerWhere, "(t.like_count < ? OR (t.like_count = ? AND (t.created_at < ? OR (t.created_at = ? AND t.id < ?))))")
			args = append(args, c.LikeCount, c.LikeCount, ct, ct, c.ID)
		default: // newest
			ct := time.UnixMilli(c.CreatedAt).UTC()
			outerWhere = append(outerWhere, "(t.created_at < ? OR (t.created_at = ? AND t.id < ?))")
			args = append(args, ct, ct, c.ID)
		}
	}

	var orderBy string
	switch f.Sort {
	case "price_asc":
		orderBy = "ORDER BY t.effective_price ASC, t.id ASC"
	case "price_desc":
		orderBy = "ORDER BY t.effective_price DESC, t.id DESC"
	case "popular":
		orderBy = "ORDER BY t.like_count DESC, t.created_at DESC, t.id DESC"
	default:
		orderBy = "ORDER BY t.created_at DESC, t.id DESC"
	}

	outerWhereSQL := ""
	if len(outerWhere) > 0 {
		outerWhereSQL = "WHERE " + strings.Join(outerWhere, " AND ")
	}

	query := cteSQL + `
		SELECT
			t.id,
			t.seller_id,
			t.category_id,
			t.category_name,
			t.title,
			t.item_condition,
			t.thumbnail_url,
			t.base_price,
			t.sale_price,
			t.sale_starts_at,
			t.sale_ends_at,
			t.effective_price,
			t.visibility,
			t.sale_status,
			t.width_mm,
			t.depth_mm,
			t.height_mm,
			t.weight_g,
			t.size_label,
			t.size_source,
			t.like_count,
			EXISTS(SELECT 1 FROM likes fl WHERE fl.user_id = ? AND fl.item_id = t.id) AS is_liked,
			EXISTS(SELECT 1 FROM wishlists fw WHERE fw.user_id = ? AND fw.item_id = t.id) AS is_wishlisted,
			t.seller_display_name,
			t.seller_avatar_url,
			t.seller_rating_avg,
			t.created_at,
			t.updated_at
		FROM (
			SELECT
				i.id,
				i.seller_id,
				i.category_id,
				c.name AS category_name,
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
				u.display_name AS seller_display_name,
				u.avatar_url AS seller_avatar_url,
				u.rating_avg AS seller_rating_avg,
				i.created_at,
				i.updated_at
			FROM items i
			INNER JOIN categories c ON c.id = i.category_id
			INNER JOIN users u ON u.id = i.seller_id
			WHERE ` + strings.Join(innerWhere, " AND ") + `
		) AS t
		` + outerWhereSQL + `
		` + orderBy + `
		LIMIT ?
	`
	args = append(args, f.Limit+1)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query items: %w", err)
	}
	defer rows.Close()

	result := make([]ListItemsRow, 0, f.Limit+1)
	for rows.Next() {
		row, err := scanListItemSummary(rows, now)
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate items: %w", err)
	}

	return result, nil
}

// ListHybridCandidates は構造化フィルタのみ SQL で適用し、item_search_documents を結合した候補群（上限 maxCandidates）を取得する。
func (r *ItemRepository) ListHybridCandidates(ctx context.Context, f ListItemsFilter, maxCandidates int) ([]HybridItemCandidateRow, error) {
	if maxCandidates <= 0 {
		maxCandidates = 1000
	}
	now := f.Now.UTC()
	var (
		cteSQL string
		args   []any
	)

	if f.CategoryID != nil {
		cteSQL = `
			WITH RECURSIVE cat_tree AS (
				SELECT id FROM categories WHERE id = ?
				UNION ALL
				SELECT c2.id FROM categories c2 INNER JOIN cat_tree ct ON c2.parent_id = ct.id
			)
		`
		args = append(args, *f.CategoryID)
	}

	args = append(args, f.CurrentUserID, f.CurrentUserID, now, now)
	innerWhere := buildItemInnerWhere(f, &args, false)

	outerWhere := make([]string, 0, 2)
	if f.MinPrice != nil {
		outerWhere = append(outerWhere, "t.effective_price >= ?")
		args = append(args, *f.MinPrice)
	}
	if f.MaxPrice != nil {
		outerWhere = append(outerWhere, "t.effective_price <= ?")
		args = append(args, *f.MaxPrice)
	}
	outerWhereSQL := ""
	if len(outerWhere) > 0 {
		outerWhereSQL = "WHERE " + strings.Join(outerWhere, " AND ")
	}

	query := cteSQL + `
		SELECT
			t.id,
			t.seller_id,
			t.category_id,
			t.category_name,
			t.title,
			t.description,
			t.item_condition,
			t.thumbnail_url,
			t.base_price,
			t.sale_price,
			t.sale_starts_at,
			t.sale_ends_at,
			t.effective_price,
			t.visibility,
			t.sale_status,
			t.width_mm,
			t.depth_mm,
			t.height_mm,
			t.weight_g,
			t.size_label,
			t.size_source,
			t.like_count,
			EXISTS(SELECT 1 FROM likes fl WHERE fl.user_id = ? AND fl.item_id = t.id) AS is_liked,
			EXISTS(SELECT 1 FROM wishlists fw WHERE fw.user_id = ? AND fw.item_id = t.id) AS is_wishlisted,
			t.seller_display_name,
			t.seller_avatar_url,
			t.seller_rating_avg,
			t.created_at,
			t.updated_at,
			t.search_text,
			t.embedding
		FROM (
			SELECT
				i.id,
				i.seller_id,
				i.category_id,
				c.name AS category_name,
				i.title,
				i.description,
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
				u.display_name AS seller_display_name,
				u.avatar_url AS seller_avatar_url,
				u.rating_avg AS seller_rating_avg,
				i.created_at,
				i.updated_at,
				sd.search_text,
				sd.embedding
			FROM items i
			INNER JOIN categories c ON c.id = i.category_id
			INNER JOIN users u ON u.id = i.seller_id
			LEFT JOIN item_search_documents sd ON sd.item_id = i.id
			WHERE ` + strings.Join(innerWhere, " AND ") + `
		) AS t
		` + outerWhereSQL + `
		ORDER BY t.created_at DESC, t.id DESC
		LIMIT ?
	`
	args = append(args, maxCandidates)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query hybrid item candidates: %w", err)
	}
	defer rows.Close()

	result := make([]HybridItemCandidateRow, 0, 64)
	for rows.Next() {
		var (
			item            model.ItemSummary
			description     string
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
			searchText      sql.NullString
			embeddingRaw    sql.NullString
		)

		if err := rows.Scan(
			&item.ID,
			&item.SellerID,
			&item.CategoryID,
			&item.CategoryName,
			&item.Title,
			&description,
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
			&searchText,
			&embeddingRaw,
		); err != nil {
			return nil, fmt.Errorf("scan hybrid item candidate: %w", err)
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

		st := strings.TrimSpace(searchText.String)
		if !searchText.Valid || st == "" {
			st = buildItemSearchText(
				item.Title,
				description,
				item.CategoryName,
				item.ItemCondition,
				item.WidthMM,
				item.DepthMM,
				item.HeightMM,
				item.SizeLabel,
			)
		}

		var vec []float32
		if embeddingRaw.Valid && strings.TrimSpace(embeddingRaw.String) != "" {
			_ = json.Unmarshal([]byte(embeddingRaw.String), &vec)
		}

		result = append(result, HybridItemCandidateRow{
			Summary:    item,
			CreatedAt:  createdAt.UTC(),
			SearchText: st,
			Embedding:  vec,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate hybrid candidates: %w", err)
	}
	return result, nil
}

func buildItemInnerWhere(f ListItemsFilter, args *[]any, applyLikeQuery bool) []string {
	innerWhere := make([]string, 0, 12)
	if f.IncludePrivate {
		innerWhere = append(innerWhere, "i.visibility IN ('public', 'draft', 'private')")
	} else {
		innerWhere = append(innerWhere, "i.visibility = 'public'")
	}

	if f.SellerID != "" {
		innerWhere = append(innerWhere, "i.seller_id = ?")
		*args = append(*args, f.SellerID)
	}
	if f.ExcludeSellerID != "" {
		innerWhere = append(innerWhere, "i.seller_id != ?")
		*args = append(*args, f.ExcludeSellerID)
	}

	if f.SaleStatus != "" && f.SaleStatus != "all" {
		innerWhere = append(innerWhere, "i.sale_status = ?")
		*args = append(*args, f.SaleStatus)
	}

	if f.CategoryID != nil {
		innerWhere = append(innerWhere, "i.category_id IN (SELECT id FROM cat_tree)")
	}

	if f.MaxWidthMM != nil {
		innerWhere = append(innerWhere, "i.width_mm IS NOT NULL AND i.width_mm <= ?")
		*args = append(*args, *f.MaxWidthMM)
	}
	if f.MaxDepthMM != nil {
		innerWhere = append(innerWhere, "i.depth_mm IS NOT NULL AND i.depth_mm <= ?")
		*args = append(*args, *f.MaxDepthMM)
	}
	if f.MaxHeightMM != nil {
		innerWhere = append(innerWhere, "i.height_mm IS NOT NULL AND i.height_mm <= ?")
		*args = append(*args, *f.MaxHeightMM)
	}

	if applyLikeQuery {
		if q := strings.TrimSpace(f.Query); q != "" {
			for _, token := range strings.Fields(q) {
				pattern := "%" + escapeLike(token) + "%"
				innerWhere = append(innerWhere, "(i.title LIKE ? ESCAPE '!' OR i.description LIKE ? ESCAPE '!')")
				*args = append(*args, pattern, pattern)
			}
		}
	}

	return innerWhere
}

func scanListItemSummary(rows *sql.Rows, now time.Time) (ListItemsRow, error) {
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
		return ListItemsRow{}, fmt.Errorf("scan item summary: %w", err)
	}

	sellerRating, err := parseDecimalBytes(sellerRatingRaw)
	if err != nil {
		return ListItemsRow{}, fmt.Errorf("parse seller rating_avg: %w", err)
	}
	wPtr, err := nullDecimalStringToFloatPtr(widthMM)
	if err != nil {
		return ListItemsRow{}, fmt.Errorf("parse width_mm: %w", err)
	}
	dPtr, err := nullDecimalStringToFloatPtr(depthMM)
	if err != nil {
		return ListItemsRow{}, fmt.Errorf("parse depth_mm: %w", err)
	}
	hPtr, err := nullDecimalStringToFloatPtr(heightMM)
	if err != nil {
		return ListItemsRow{}, fmt.Errorf("parse height_mm: %w", err)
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

	return ListItemsRow{
		Summary:   item,
		CreatedAt: createdAt.UTC(),
	}, nil
}

func (r *ItemRepository) Create(ctx context.Context, p CreateItemParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var categoryName string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM categories WHERE id = ?`, p.CategoryID).Scan(&categoryName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCategoryNotFound
		}
		return fmt.Errorf("query category: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO items (
			id, seller_id, category_id, title, description, item_condition,
			base_price, cost_price, sale_price, sale_starts_at, sale_ends_at,
			visibility, sale_status, width_mm, depth_mm, height_mm, weight_g, size_label, size_source
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'on_sale', ?, ?, ?, ?, ?, ?)`,
		p.ItemID, p.SellerID, p.CategoryID, p.Title, p.Description, p.ItemCondition,
		p.BasePrice, p.CostPrice, p.SalePrice, p.SaleStartsAt, p.SaleEndsAt,
		p.Visibility, p.WidthMM, p.DepthMM, p.HeightMM, p.WeightG, p.SizeLabel, p.SizeSource,
	); err != nil {
		return fmt.Errorf("insert items: %w", err)
	}

	for _, img := range p.Images {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO item_images (id, item_id, image_url, display_order, width_px, height_px, object_bbox)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), p.ItemID, img.ImageURL, img.DisplayOrder, img.WidthPX, img.HeightPX, normalizeObjectBBox(img.ObjectBBox),
		); err != nil {
			return fmt.Errorf("insert item_images: %w", err)
		}
	}

	searchText := buildItemSearchText(p.Title, p.Description, categoryName, p.ItemCondition, p.WidthMM, p.DepthMM, p.HeightMM, p.SizeLabel)
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO item_search_documents (item_id, search_text, embedding, embedding_model)
		 VALUES (?, ?, NULL, NULL)`,
		p.ItemID, searchText,
	); err != nil {
		return fmt.Errorf("insert item_search_documents: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (r *ItemRepository) FindDetailByID(ctx context.Context, itemID string, now time.Time) (*model.ItemDetailResponse, error) {
	const query = `
		SELECT
			i.id,
			i.seller_id,
			i.category_id,
			i.title,
			i.description,
			i.item_condition,
			i.base_price,
			i.cost_price,
			i.sale_price,
			i.sale_starts_at,
			i.sale_ends_at,
			i.visibility,
			i.sale_status,
			i.width_mm,
			i.depth_mm,
			i.height_mm,
			i.weight_g,
			i.size_label,
			i.size_source,
			i.like_count,
			i.created_at,
			i.updated_at,
			c.id,
			c.parent_id,
			c.name,
			c.slug,
			c.display_order,
			u.id,
			u.display_name,
			u.avatar_url,
			u.bio,
			u.rating_avg,
			u.rating_count,
			u.created_at
		FROM items i
		INNER JOIN categories c ON c.id = i.category_id
		INNER JOIN users u ON u.id = i.seller_id
		WHERE i.id = ?
	`
	var (
		res             model.ItemDetailResponse
		costPrice       sql.NullInt64
		salePrice       sql.NullInt64
		saleStartsAt    sql.NullTime
		saleEndsAt      sql.NullTime
		widthMM         sql.NullString
		depthMM         sql.NullString
		heightMM        sql.NullString
		weightG         sql.NullInt64
		sizeLabel       sql.NullString
		createdAt       time.Time
		updatedAt       time.Time
		catParentID     sql.NullInt64
		sellerAvatarURL sql.NullString
		sellerBio       sql.NullString
		sellerRatingRaw []byte
		sellerCreatedAt time.Time
	)

	err := r.db.QueryRowContext(ctx, query, itemID).Scan(
		&res.ID,
		&res.SellerID,
		&res.CategoryID,
		&res.Title,
		&res.Description,
		&res.ItemCondition,
		&res.BasePrice,
		&costPrice,
		&salePrice,
		&saleStartsAt,
		&saleEndsAt,
		&res.Visibility,
		&res.SaleStatus,
		&widthMM,
		&depthMM,
		&heightMM,
		&weightG,
		&sizeLabel,
		&res.SizeSource,
		&res.LikeCount,
		&createdAt,
		&updatedAt,
		&res.Category.ID,
		&catParentID,
		&res.Category.Name,
		&res.Category.Slug,
		&res.Category.DisplayOrder,
		&res.Seller.ID,
		&res.Seller.DisplayName,
		&sellerAvatarURL,
		&sellerBio,
		&sellerRatingRaw,
		&res.Seller.RatingCount,
		&sellerCreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("query item detail: %w", err)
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
	sellerRating, err := parseDecimalBytes(sellerRatingRaw)
	if err != nil {
		return nil, fmt.Errorf("parse seller rating_avg: %w", err)
	}

	res.CostPrice = nullInt64ToIntPtr(costPrice)
	res.SalePrice = nullInt64ToIntPtr(salePrice)
	startsPtr := nullTimeToPtr(saleStartsAt)
	endsPtr := nullTimeToPtr(saleEndsAt)
	res.SaleStartsAt = nullTimeToRFC3339Ptr(saleStartsAt)
	res.SaleEndsAt = nullTimeToRFC3339Ptr(saleEndsAt)
	res.EffectivePrice, res.IsOnSale = model.ComputeEffectivePrice(res.BasePrice, res.SalePrice, startsPtr, endsPtr, now.UTC())
	res.WidthMM = wPtr
	res.DepthMM = dPtr
	res.HeightMM = hPtr
	res.WeightG = nullInt64ToIntPtr(weightG)
	res.SizeLabel = nullStringToPtr(sizeLabel)
	res.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	res.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)

	if catParentID.Valid {
		v := uint32(catParentID.Int64)
		res.Category.ParentID = &v
	}

	res.Seller.AvatarURL = nullStringToPtr(sellerAvatarURL)
	res.Seller.Bio = nullStringToPtr(sellerBio)
	res.Seller.RatingAvg = sellerRating
	res.Seller.CreatedAt = sellerCreatedAt.UTC().Format(time.RFC3339)

	images, err := r.listImagesByItemID(ctx, itemID)
	if err != nil {
		return nil, err
	}
	res.Images = images

	return &res, nil
}

func (r *ItemRepository) listImagesByItemID(ctx context.Context, itemID string) ([]model.ItemImage, error) {
	const query = `
		SELECT id, item_id, image_url, display_order, width_px, height_px, object_bbox, created_at
		FROM item_images
		WHERE item_id = ?
		ORDER BY display_order ASC, id ASC
	`
	rows, err := r.db.QueryContext(ctx, query, itemID)
	if err != nil {
		return nil, fmt.Errorf("query item_images: %w", err)
	}
	defer rows.Close()

	images := make([]model.ItemImage, 0)
	for rows.Next() {
		var (
			img       model.ItemImage
			widthPX   sql.NullInt64
			heightPX  sql.NullInt64
			bbox      sql.NullString
			createdAt time.Time
		)
		if err := rows.Scan(
			&img.ID,
			&img.ItemID,
			&img.ImageURL,
			&img.DisplayOrder,
			&widthPX,
			&heightPX,
			&bbox,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan item_image: %w", err)
		}
		img.WidthPX = nullInt64ToIntPtr(widthPX)
		img.HeightPX = nullInt64ToIntPtr(heightPX)
		img.ObjectBBox = nullJSONToPtr(bbox)
		img.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		images = append(images, img)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate item_images: %w", err)
	}
	return images, nil
}

func (r *ItemRepository) Update(ctx context.Context, itemID, actorUserID string, p UpdateItemParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		sellerID         string
		curVisibility    string
		curCategoryID    uint32
		curTitle         string
		curDesc          string
		curItemCondition string
		curBasePrice     int
		curSalePrice     sql.NullInt64
		curStartsAt      sql.NullTime
		curEndsAt        sql.NullTime
		curWidthMM       sql.NullString
		curDepthMM       sql.NullString
		curHeightMM      sql.NullString
		curSizeLabel     sql.NullString
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, visibility, category_id, title, description, item_condition,
		        base_price, sale_price, sale_starts_at, sale_ends_at,
		        width_mm, depth_mm, height_mm, size_label
		 FROM items
		 WHERE id = ?
		 FOR UPDATE`,
		itemID,
	).Scan(
		&sellerID, &curVisibility, &curCategoryID, &curTitle, &curDesc, &curItemCondition,
		&curBasePrice, &curSalePrice, &curStartsAt, &curEndsAt,
		&curWidthMM, &curDepthMM, &curHeightMM, &curSizeLabel,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrItemNotFound
		}
		return fmt.Errorf("lock item for update: %w", err)
	}
	if curVisibility == "deleted" {
		return ErrItemNotFound
	}
	if sellerID != actorUserID {
		return ErrItemForbidden
	}

	newCategoryID := curCategoryID
	if p.CategoryID.Set {
		newCategoryID = p.CategoryID.Value
	}
	var categoryName string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM categories WHERE id = ?`, newCategoryID).Scan(&categoryName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCategoryNotFound
		}
		return fmt.Errorf("query category: %w", err)
	}

	curWPtr, err := nullDecimalStringToFloatPtr(curWidthMM)
	if err != nil {
		return fmt.Errorf("parse cur width_mm: %w", err)
	}
	curDPtr, err := nullDecimalStringToFloatPtr(curDepthMM)
	if err != nil {
		return fmt.Errorf("parse cur depth_mm: %w", err)
	}
	curHPtr, err := nullDecimalStringToFloatPtr(curHeightMM)
	if err != nil {
		return fmt.Errorf("parse cur height_mm: %w", err)
	}

	newTitle := curTitle
	newDesc := curDesc
	newCondition := curItemCondition
	newWidthMM := curWPtr
	newDepthMM := curDPtr
	newHeightMM := curHPtr
	newSizeLabel := nullStringToPtr(curSizeLabel)
	newBasePrice := curBasePrice
	newSalePrice := nullInt64ToIntPtr(curSalePrice)
	newStartsAt := nullTimeToPtr(curStartsAt)
	newEndsAt := nullTimeToPtr(curEndsAt)

	setClauses := make([]string, 0, 16)
	args := make([]any, 0, 17)

	if p.Title.Set {
		setClauses = append(setClauses, "title = ?")
		args = append(args, p.Title.Value)
		newTitle = p.Title.Value
	}
	if p.Description.Set {
		setClauses = append(setClauses, "description = ?")
		args = append(args, p.Description.Value)
		newDesc = p.Description.Value
	}
	if p.CategoryID.Set {
		setClauses = append(setClauses, "category_id = ?")
		args = append(args, p.CategoryID.Value)
	}
	if p.ItemCondition.Set {
		setClauses = append(setClauses, "item_condition = ?")
		args = append(args, p.ItemCondition.Value)
		newCondition = p.ItemCondition.Value
	}
	if p.BasePrice.Set {
		setClauses = append(setClauses, "base_price = ?")
		args = append(args, p.BasePrice.Value)
		newBasePrice = p.BasePrice.Value
	}
	if p.CostPrice.Set {
		setClauses = append(setClauses, "cost_price = ?")
		if p.CostPrice.Null {
			args = append(args, nil)
		} else {
			args = append(args, p.CostPrice.Value)
		}
	}
	if p.SalePrice.Set {
		setClauses = append(setClauses, "sale_price = ?")
		if p.SalePrice.Null {
			args = append(args, nil)
			newSalePrice = nil
		} else {
			v := p.SalePrice.Value
			args = append(args, v)
			newSalePrice = &v
		}
	}
	if p.SaleStartsAt.Set {
		setClauses = append(setClauses, "sale_starts_at = ?")
		if p.SaleStartsAt.Null {
			args = append(args, nil)
			newStartsAt = nil
		} else {
			t := p.SaleStartsAt.Value.UTC()
			args = append(args, t)
			newStartsAt = &t
		}
	}
	if p.SaleEndsAt.Set {
		setClauses = append(setClauses, "sale_ends_at = ?")
		if p.SaleEndsAt.Null {
			args = append(args, nil)
			newEndsAt = nil
		} else {
			t := p.SaleEndsAt.Value.UTC()
			args = append(args, t)
			newEndsAt = &t
		}
	}
	if p.Visibility.Set {
		setClauses = append(setClauses, "visibility = ?")
		args = append(args, p.Visibility.Value)
	}
	if p.WidthMM.Set {
		setClauses = append(setClauses, "width_mm = ?")
		if p.WidthMM.Null {
			args = append(args, nil)
			newWidthMM = nil
		} else {
			v := p.WidthMM.Value
			args = append(args, v)
			newWidthMM = &v
		}
	}
	if p.DepthMM.Set {
		setClauses = append(setClauses, "depth_mm = ?")
		if p.DepthMM.Null {
			args = append(args, nil)
			newDepthMM = nil
		} else {
			v := p.DepthMM.Value
			args = append(args, v)
			newDepthMM = &v
		}
	}
	if p.HeightMM.Set {
		setClauses = append(setClauses, "height_mm = ?")
		if p.HeightMM.Null {
			args = append(args, nil)
			newHeightMM = nil
		} else {
			v := p.HeightMM.Value
			args = append(args, v)
			newHeightMM = &v
		}
	}
	if p.WeightG.Set {
		setClauses = append(setClauses, "weight_g = ?")
		if p.WeightG.Null {
			args = append(args, nil)
		} else {
			args = append(args, p.WeightG.Value)
		}
	}
	if p.SizeLabel.Set {
		setClauses = append(setClauses, "size_label = ?")
		if p.SizeLabel.Null {
			args = append(args, nil)
			newSizeLabel = nil
		} else {
			v := p.SizeLabel.Value
			args = append(args, v)
			newSizeLabel = &v
		}
	}
	if p.SizeSource.Set {
		setClauses = append(setClauses, "size_source = ?")
		args = append(args, p.SizeSource.Value)
	}

	if newSalePrice != nil && *newSalePrice > newBasePrice {
		return model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"セール価格は通常価格以下にしてください。",
			map[string]any{"salePrice": "must be <= basePrice"},
		)
	}
	if newStartsAt != nil && newEndsAt != nil && newStartsAt.After(*newEndsAt) {
		return model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"セール開始日時は終了日時以前にしてください。",
			map[string]any{"saleStartsAt": "must be <= saleEndsAt"},
		)
	}

	if len(setClauses) > 0 {
		args = append(args, itemID)
		query := "UPDATE items SET " + strings.Join(setClauses, ", ") + " WHERE id = ?"
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("update items: %w", err)
		}
	}

	if p.Images.Set {
		if _, err := tx.ExecContext(ctx, `DELETE FROM item_images WHERE item_id = ?`, itemID); err != nil {
			return fmt.Errorf("delete item_images: %w", err)
		}
		if !p.Images.Null {
			for _, img := range p.Images.Value {
				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO item_images (id, item_id, image_url, display_order, width_px, height_px, object_bbox)
					 VALUES (?, ?, ?, ?, ?, ?, ?)`,
					uuid.NewString(), itemID, img.ImageURL, img.DisplayOrder, img.WidthPX, img.HeightPX, normalizeObjectBBox(img.ObjectBBox),
				); err != nil {
					return fmt.Errorf("reinsert item_images: %w", err)
				}
			}
		}
	}

	searchText := buildItemSearchText(newTitle, newDesc, categoryName, newCondition, newWidthMM, newDepthMM, newHeightMM, newSizeLabel)
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO item_search_documents (item_id, search_text, embedding, embedding_model)
		 VALUES (?, ?, NULL, NULL)
		 ON DUPLICATE KEY UPDATE search_text = VALUES(search_text), embedding = NULL, embedding_model = NULL`,
		itemID, searchText,
	); err != nil {
		return fmt.Errorf("upsert item_search_documents: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (r *ItemRepository) SoftDelete(ctx context.Context, itemID, actorUserID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		sellerID   string
		visibility string
		saleStatus string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, visibility, sale_status FROM items WHERE id = ? FOR UPDATE`,
		itemID,
	).Scan(&sellerID, &visibility, &saleStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrItemNotFound
		}
		return fmt.Errorf("lock item for delete: %w", err)
	}
	if visibility == "deleted" {
		return ErrItemNotFound
	}
	if sellerID != actorUserID {
		return ErrItemForbidden
	}
	if saleStatus == "sold" {
		return ErrItemAlreadySold
	}

	if _, err := tx.ExecContext(ctx, `UPDATE items SET visibility = 'deleted' WHERE id = ?`, itemID); err != nil {
		return fmt.Errorf("soft delete item: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

type SetSaleResult struct {
	ItemTitle        string
	BasePrice        int
	SalePrice        int
	RecipientUserIDs []string
}

// SetSale は出品者本人・販売中商品をロック検証した上でセール価格と期間を設定し、値下げ通知対象ユーザーID一覧を返す。
func (r *ItemRepository) SetSale(
	ctx context.Context,
	itemID, actorUserID string,
	salePrice *int,
	discountPercent *int,
	startsAt, endsAt time.Time,
) (*SetSaleResult, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		sellerID   string
		title      string
		visibility string
		saleStatus string
		basePrice  int
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, title, visibility, sale_status, base_price
		 FROM items
		 WHERE id = ?
		 FOR UPDATE`,
		itemID,
	).Scan(&sellerID, &title, &visibility, &saleStatus, &basePrice)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("lock item for set sale: %w", err)
	}
	if visibility == "deleted" {
		return nil, ErrItemNotFound
	}
	if sellerID != actorUserID {
		return nil, ErrItemForbidden
	}
	if saleStatus != "on_sale" {
		return nil, ErrItemNotAvailable
	}

	var resolvedSalePrice int
	switch {
	case salePrice != nil:
		resolvedSalePrice = *salePrice
	case discountPercent != nil:
		resolvedSalePrice = basePrice * (100 - *discountPercent) / 100
	default:
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"salePrice または discountPercent のいずれかを指定してください。",
			map[string]any{"salePrice": "required if discountPercent is not set"},
		)
	}

	if resolvedSalePrice < 1 || resolvedSalePrice >= basePrice {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"セール価格は1円以上かつ通常価格（basePrice）未満にしてください。",
			map[string]any{
				"salePrice": fmt.Sprintf("must satisfy 1 <= salePrice < %d", basePrice),
			},
		)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE items
		 SET sale_price = ?, sale_starts_at = ?, sale_ends_at = ?
		 WHERE id = ?`,
		resolvedSalePrice, startsAt.UTC(), endsAt.UTC(), itemID,
	); err != nil {
		return nil, fmt.Errorf("update item sale: %w", err)
	}

	// いいねまたはウィッシュリスト登録ユーザー（重複排除・出品者除外）を取得
	rows, err := tx.QueryContext(
		ctx,
		`SELECT user_id FROM likes WHERE item_id = ? AND user_id != ?
		 UNION
		 SELECT user_id FROM wishlists WHERE item_id = ? AND user_id != ?`,
		itemID, actorUserID, itemID, actorUserID,
	)
	if err != nil {
		return nil, fmt.Errorf("query sale notification recipients: %w", err)
	}
	recipients := make([]string, 0)
	for rows.Next() {
		var uid string
		if scanErr := rows.Scan(&uid); scanErr != nil {
			rows.Close()
			return nil, fmt.Errorf("scan sale recipient user_id: %w", scanErr)
		}
		recipients = append(recipients, uid)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate sale recipients: %w", err)
	}
	rows.Close()

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	return &SetSaleResult{
		ItemTitle:        title,
		BasePrice:        basePrice,
		SalePrice:        resolvedSalePrice,
		RecipientUserIDs: recipients,
	}, nil
}

// ClearSale は出品者本人の設定中セールを解除する。
func (r *ItemRepository) ClearSale(ctx context.Context, itemID, actorUserID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		sellerID   string
		visibility string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, visibility FROM items WHERE id = ? FOR UPDATE`,
		itemID,
	).Scan(&sellerID, &visibility)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrItemNotFound
		}
		return fmt.Errorf("lock item for clear sale: %w", err)
	}
	if visibility == "deleted" {
		return ErrItemNotFound
	}
	if sellerID != actorUserID {
		return ErrItemForbidden
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE items SET sale_price = NULL, sale_starts_at = NULL, sale_ends_at = NULL WHERE id = ?`,
		itemID,
	); err != nil {
		return fmt.Errorf("clear item sale: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// ==========================================
// RAG / Embedding ドキュメント操作
// ==========================================

func (r *ItemRepository) GetSearchDocumentInputByItemID(ctx context.Context, itemID string) (string, string, error) {
	var (
		title         string
		description   string
		categoryName  string
		itemCondition string
		widthMM       sql.NullString
		depthMM       sql.NullString
		heightMM      sql.NullString
		sizeLabel     sql.NullString
		searchText    sql.NullString
	)
	err := r.db.QueryRowContext(
		ctx,
		`SELECT
			i.title,
			i.description,
			c.name,
			i.item_condition,
			i.width_mm,
			i.depth_mm,
			i.height_mm,
			i.size_label,
			sd.search_text
		 FROM items i
		 INNER JOIN categories c ON c.id = i.category_id
		 LEFT JOIN item_search_documents sd ON sd.item_id = i.id
		 WHERE i.id = ?`,
		itemID,
	).Scan(
		&title,
		&description,
		&categoryName,
		&itemCondition,
		&widthMM,
		&depthMM,
		&heightMM,
		&sizeLabel,
		&searchText,
	)
	if err != nil {
		return "", "", fmt.Errorf("query search document input: %w", err)
	}

	st := strings.TrimSpace(searchText.String)
	if !searchText.Valid || st == "" {
		wPtr, _ := nullDecimalStringToFloatPtr(widthMM)
		dPtr, _ := nullDecimalStringToFloatPtr(depthMM)
		hPtr, _ := nullDecimalStringToFloatPtr(heightMM)
		st = buildItemSearchText(title, description, categoryName, itemCondition, wPtr, dPtr, hPtr, nullStringToPtr(sizeLabel))
	}
	return title, st, nil
}

func (r *ItemRepository) UpsertItemEmbedding(ctx context.Context, itemID, searchText string, embedding []float32, embeddingModel string) error {
	embJSON, err := json.Marshal(embedding)
	if err != nil {
		return fmt.Errorf("marshal embedding: %w", err)
	}
	if _, err := r.db.ExecContext(
		ctx,
		`INSERT INTO item_search_documents (item_id, search_text, embedding, embedding_model)
		 VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE
			search_text = VALUES(search_text),
			embedding = VALUES(embedding),
			embedding_model = VALUES(embedding_model)`,
		itemID, searchText, string(embJSON), embeddingModel,
	); err != nil {
		return fmt.Errorf("upsert item embedding: %w", err)
	}
	return nil
}

func (r *ItemRepository) ListSearchDocumentsForReindex(ctx context.Context, force bool) ([]ReindexDocumentRow, error) {
	whereExtra := ""
	args := make([]any, 0, 2)
	if !force {
		whereExtra = " AND (sd.item_id IS NULL OR sd.embedding IS NULL OR sd.embedding_model IS NULL OR sd.embedding_model != ? OR JSON_LENGTH(sd.embedding) != ?)"
		args = append(args, ai.EmbeddingModelName, ai.EmbeddingDimensions)
	}

	query := `
		SELECT
			i.id,
			i.title,
			i.description,
			c.name,
			i.item_condition,
			i.width_mm,
			i.depth_mm,
			i.height_mm,
			i.size_label,
			sd.search_text
		FROM items i
		INNER JOIN categories c ON c.id = i.category_id
		LEFT JOIN item_search_documents sd ON sd.item_id = i.id
		WHERE i.visibility != 'deleted'` + whereExtra + `
		ORDER BY i.created_at DESC, i.id DESC
	`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query search documents for reindex: %w", err)
	}
	defer rows.Close()

	out := make([]ReindexDocumentRow, 0)
	for rows.Next() {
		var (
			itemID        string
			title         string
			description   string
			categoryName  string
			itemCondition string
			widthMM       sql.NullString
			depthMM       sql.NullString
			heightMM      sql.NullString
			sizeLabel     sql.NullString
			searchText    sql.NullString
		)
		if err := rows.Scan(
			&itemID,
			&title,
			&description,
			&categoryName,
			&itemCondition,
			&widthMM,
			&depthMM,
			&heightMM,
			&sizeLabel,
			&searchText,
		); err != nil {
			return nil, fmt.Errorf("scan reindex document: %w", err)
		}
		wPtr, _ := nullDecimalStringToFloatPtr(widthMM)
		dPtr, _ := nullDecimalStringToFloatPtr(depthMM)
		hPtr, _ := nullDecimalStringToFloatPtr(heightMM)

		st := strings.TrimSpace(searchText.String)
		if force || !searchText.Valid || st == "" {
			st = buildItemSearchText(title, description, categoryName, itemCondition, wPtr, dPtr, hPtr, nullStringToPtr(sizeLabel))
		}
		out = append(out, ReindexDocumentRow{
			ItemID:     itemID,
			Title:      title,
			SearchText: st,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reindex documents: %w", err)
	}
	return out, nil
}

// normalizeObjectBBox はクライアントから渡された object_bbox を検証し、
// 正規化した JSON ({"xMin":..,"yMin":..,"xMax":..,"yMax":..}、0-1000) を返す。
// 形式が不正な場合は nil (NULL) を返し、不正値で INSERT を失敗させない。
func normalizeObjectBBox(raw *json.RawMessage) any {
	if raw == nil {
		return nil
	}
	var bb struct {
		XMin *int `json:"xMin"`
		YMin *int `json:"yMin"`
		XMax *int `json:"xMax"`
		YMax *int `json:"yMax"`
	}
	if err := json.Unmarshal(*raw, &bb); err != nil || bb.XMin == nil || bb.YMin == nil || bb.XMax == nil || bb.YMax == nil {
		return nil
	}
	clamp := func(v int) int {
		if v < 0 {
			return 0
		}
		if v > 1000 {
			return 1000
		}
		return v
	}
	xMin, yMin := clamp(*bb.XMin), clamp(*bb.YMin)
	xMax, yMax := clamp(*bb.XMax), clamp(*bb.YMax)
	if xMax <= xMin || yMax <= yMin {
		return nil
	}
	out, err := json.Marshal(map[string]int{
		"xMin": xMin, "yMin": yMin, "xMax": xMax, "yMax": yMax,
	})
	if err != nil {
		return nil
	}
	return out
}

func buildItemSearchText(
	title, description, categoryName, itemCondition string,
	widthMM, depthMM, heightMM *float64,
	sizeLabel *string,
) string {
	parts := make([]string, 0, 6)
	if v := strings.TrimSpace(title); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(categoryName); v != "" {
		parts = append(parts, "カテゴリ: "+v)
	}
	if v := strings.TrimSpace(itemCondition); v != "" {
		parts = append(parts, "状態: "+v)
	}
	if sizeLabel != nil {
		if v := strings.TrimSpace(*sizeLabel); v != "" {
			parts = append(parts, "サイズ表記: "+v)
		}
	}
	if dim := formatDimensionsForSearch(widthMM, depthMM, heightMM); dim != "" {
		parts = append(parts, dim)
	}
	if v := strings.TrimSpace(description); v != "" {
		parts = append(parts, v)
	}
	return strings.Join(parts, "\n")
}

func formatDimensionsForSearch(widthMM, depthMM, heightMM *float64) string {
	dims := make([]string, 0, 3)
	if widthMM != nil && *widthMM > 0 {
		dims = append(dims, "幅"+strconv.FormatFloat(*widthMM, 'f', -1, 64)+"mm")
	}
	if depthMM != nil && *depthMM > 0 {
		dims = append(dims, "奥行"+strconv.FormatFloat(*depthMM, 'f', -1, 64)+"mm")
	}
	if heightMM != nil && *heightMM > 0 {
		dims = append(dims, "高さ"+strconv.FormatFloat(*heightMM, 'f', -1, 64)+"mm")
	}
	if len(dims) == 0 {
		return ""
	}
	return "寸法: " + strings.Join(dims, " ")
}

func escapeLike(s string) string {
	replacer := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return replacer.Replace(s)
}

func nullInt64ToIntPtr(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

func nullDecimalStringToFloatPtr(ns sql.NullString) (*float64, error) {
	if !ns.Valid {
		return nil, nil
	}
	s := strings.TrimSpace(ns.String)
	if s == "" {
		return nil, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, err
	}
	return &f, nil
}

func nullTimeToPtr(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time.UTC()
	return &t
}

func nullTimeToRFC3339Ptr(nt sql.NullTime) *string {
	if !nt.Valid {
		return nil
	}
	s := nt.Time.UTC().Format(time.RFC3339)
	return &s
}
