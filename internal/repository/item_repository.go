// File: internal/repository/item_repository.go
package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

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
	ID        string `json:"id"`
	CreatedAt int64  `json:"t,omitempty"` // UnixMilli（DATETIME(3) の精度を保持）
	Price     int    `json:"p,omitempty"`
	LikeCount uint32 `json:"l,omitempty"`
}

type ListItemsFilter struct {
	Query          string
	SearchMode     string
	CategoryID     *uint32
	MinPrice       *int
	MaxPrice       *int
	SaleStatus     string
	SellerID       string
	IncludePrivate bool
	Sort           string
	Limit          int
	Cursor         *ItemCursor
	Now            time.Time
}

type ListItemsRow struct {
	Summary   model.ItemSummary
	CreatedAt time.Time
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
	args = append(args, now, now)

	innerWhere := make([]string, 0, 8)
	if f.IncludePrivate {
		innerWhere = append(innerWhere, "i.visibility IN ('public', 'draft', 'private')")
	} else {
		innerWhere = append(innerWhere, "i.visibility = 'public'")
	}

	if f.SellerID != "" {
		innerWhere = append(innerWhere, "i.seller_id = ?")
		args = append(args, f.SellerID)
	}

	if f.SaleStatus != "" && f.SaleStatus != "all" {
		innerWhere = append(innerWhere, "i.sale_status = ?")
		args = append(args, f.SaleStatus)
	}

	if f.CategoryID != nil {
		innerWhere = append(innerWhere, "i.category_id IN (SELECT id FROM cat_tree)")
	}

	if q := strings.TrimSpace(f.Query); q != "" {
		for _, token := range strings.Fields(q) {
			pattern := "%" + escapeLike(token) + "%"
			innerWhere = append(innerWhere, "(i.title LIKE ? ESCAPE '!' OR i.description LIKE ? ESCAPE '!')")
			args = append(args, pattern, pattern)
		}
	}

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
			&item.Seller.DisplayName,
			&sellerAvatarURL,
			&sellerRatingRaw,
			&createdAt,
			&updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan item summary: %w", err)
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
		_, isOnSale := model.ComputeEffectivePrice(
			item.BasePrice,
			item.SalePrice,
			nullTimeToPtr(saleStartsAt),
			nullTimeToPtr(saleEndsAt),
			now,
		)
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

		result = append(result, ListItemsRow{
			Summary:   item,
			CreatedAt: createdAt.UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate items: %w", err)
	}

	return result, nil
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
			`INSERT INTO item_images (id, item_id, image_url, display_order, width_px, height_px)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), p.ItemID, img.ImageURL, img.DisplayOrder, img.WidthPX, img.HeightPX,
		); err != nil {
			return fmt.Errorf("insert item_images: %w", err)
		}
	}

	searchText := buildItemSearchText(p.Title, p.Description, categoryName, p.SizeLabel)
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
		sellerID      string
		curVisibility string
		curCategoryID uint32
		curTitle      string
		curDesc       string
		curBasePrice  int
		curSalePrice  sql.NullInt64
		curStartsAt   sql.NullTime
		curEndsAt     sql.NullTime
		curSizeLabel  sql.NullString
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, visibility, category_id, title, description, base_price, sale_price, sale_starts_at, sale_ends_at, size_label
		 FROM items
		 WHERE id = ?
		 FOR UPDATE`,
		itemID,
	).Scan(
		&sellerID, &curVisibility, &curCategoryID, &curTitle, &curDesc,
		&curBasePrice, &curSalePrice, &curStartsAt, &curEndsAt, &curSizeLabel,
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

	newTitle := curTitle
	newDesc := curDesc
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
		} else {
			args = append(args, p.WidthMM.Value)
		}
	}
	if p.DepthMM.Set {
		setClauses = append(setClauses, "depth_mm = ?")
		if p.DepthMM.Null {
			args = append(args, nil)
		} else {
			args = append(args, p.DepthMM.Value)
		}
	}
	if p.HeightMM.Set {
		setClauses = append(setClauses, "height_mm = ?")
		if p.HeightMM.Null {
			args = append(args, nil)
		} else {
			args = append(args, p.HeightMM.Value)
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
					`INSERT INTO item_images (id, item_id, image_url, display_order, width_px, height_px)
					 VALUES (?, ?, ?, ?, ?, ?)`,
					uuid.NewString(), itemID, img.ImageURL, img.DisplayOrder, img.WidthPX, img.HeightPX,
				); err != nil {
					return fmt.Errorf("reinsert item_images: %w", err)
				}
			}
		}
	}

	searchText := buildItemSearchText(newTitle, newDesc, categoryName, newSizeLabel)
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO item_search_documents (item_id, search_text, embedding, embedding_model)
		 VALUES (?, ?, NULL, NULL)
		 ON DUPLICATE KEY UPDATE search_text = VALUES(search_text)`,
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

func buildItemSearchText(title, description, categoryName string, sizeLabel *string) string {
	parts := make([]string, 0, 4)
	if v := strings.TrimSpace(title); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(categoryName); v != "" {
		parts = append(parts, v)
	}
	if sizeLabel != nil {
		if v := strings.TrimSpace(*sizeLabel); v != "" {
			parts = append(parts, v)
		}
	}
	if v := strings.TrimSpace(description); v != "" {
		parts = append(parts, v)
	}
	return strings.Join(parts, "\n")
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