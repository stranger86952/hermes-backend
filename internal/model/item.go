// File: internal/model/item.go
package model

import (
	"encoding/json"
	"time"
)

type ItemImage struct {
	ID           string           `db:"id" json:"id"`
	ItemID       string           `db:"item_id" json:"itemId"`
	ImageURL     string           `db:"image_url" json:"imageUrl"`
	DisplayOrder int              `db:"display_order" json:"displayOrder"`
	WidthPX      *int             `db:"width_px" json:"widthPx"`
	HeightPX     *int             `db:"height_px" json:"heightPx"`
	ObjectBBox   *json.RawMessage `db:"object_bbox" json:"objectBbox"`
	CreatedAt    string           `db:"created_at" json:"createdAt"`
}

type ItemImageInput struct {
	ImageURL     string `json:"imageUrl"`
	DisplayOrder int    `json:"displayOrder"`
	WidthPX      *int   `json:"widthPx"`
	HeightPX     *int   `json:"heightPx"`
}

type ItemSellerSummary struct {
	ID          string  `db:"id" json:"id"`
	DisplayName string  `db:"display_name" json:"displayName"`
	AvatarURL   *string `db:"avatar_url" json:"avatarUrl"`
	RatingAvg   float64 `db:"rating_avg" json:"ratingAvg"`
}

type ItemSizeSummary struct {
	WidthMM    *float64 `json:"widthMm"`
	DepthMM    *float64 `json:"depthMm"`
	HeightMM   *float64 `json:"heightMm"`
	WeightG    *int     `json:"weightG"`
	SizeLabel  *string  `json:"sizeLabel"`
	SizeSource string   `json:"sizeSource"`
}

type ItemSummary struct {
	ID             string            `json:"id"`
	SellerID       string            `json:"sellerId"`
	CategoryID     uint32            `json:"categoryId"`
	CategoryName   string            `json:"categoryName"`
	Title          string            `json:"title"`
	ItemCondition  string            `json:"itemCondition"`
	ThumbnailURL   *string           `json:"thumbnailUrl"`
	BasePrice      int               `json:"basePrice"`
	SalePrice      *int              `json:"salePrice"`
	EffectivePrice int               `json:"effectivePrice"`
	IsOnSale       bool              `json:"isOnSale"`
	Visibility     string            `json:"visibility"`
	SaleStatus     string            `json:"saleStatus"`
	WidthMM        *float64          `json:"widthMm"`
	DepthMM        *float64          `json:"depthMm"`
	HeightMM       *float64          `json:"heightMm"`
	WeightG        *int              `json:"weightG"`
	SizeLabel      *string           `json:"sizeLabel"`
	SizeSource     string            `json:"sizeSource"`
	Size           ItemSizeSummary   `json:"size"`
	LikeCount      uint32            `json:"likeCount"`
	Seller         ItemSellerSummary `json:"seller"`
	CreatedAt      string            `json:"createdAt"`
	UpdatedAt      string            `json:"updatedAt"`
}

type ItemListResponse struct {
	Items      []ItemSummary `json:"items"`
	NextCursor *string       `json:"nextCursor"`
}

type ItemDetailResponse struct {
	ID             string             `json:"id"`
	SellerID       string             `json:"sellerId"`
	CategoryID     uint32             `json:"categoryId"`
	Category       Category           `json:"category"`
	Title          string             `json:"title"`
	Description    string             `json:"description"`
	ItemCondition  string             `json:"itemCondition"`
	BasePrice      int                `json:"basePrice"`
	CostPrice      *int               `json:"costPrice"`
	SalePrice      *int               `json:"salePrice"`
	SaleStartsAt   *string            `json:"saleStartsAt"`
	SaleEndsAt     *string            `json:"saleEndsAt"`
	EffectivePrice int                `json:"effectivePrice"`
	IsOnSale       bool               `json:"isOnSale"`
	Visibility     string             `json:"visibility"`
	SaleStatus     string             `json:"saleStatus"`
	WidthMM        *float64           `json:"widthMm"`
	DepthMM        *float64           `json:"depthMm"`
	HeightMM       *float64           `json:"heightMm"`
	WeightG        *int               `json:"weightG"`
	SizeLabel      *string            `json:"sizeLabel"`
	SizeSource     string             `json:"sizeSource"`
	LikeCount      uint32             `json:"likeCount"`
	IsLiked        bool               `json:"isLiked"`
	IsWishlisted   bool               `json:"isWishlisted"`
	Images         []ItemImage        `json:"images"`
	Seller         PublicUserResponse `json:"seller"`
	CreatedAt      string             `json:"createdAt"`
	UpdatedAt      string             `json:"updatedAt"`
}

type CreateItemRequest struct {
	Title         string           `json:"title"`
	Description   string           `json:"description"`
	CategoryID    uint32           `json:"categoryId"`
	ItemCondition string           `json:"itemCondition"`
	BasePrice     int              `json:"basePrice"`
	CostPrice     *int             `json:"costPrice"`
	SalePrice     *int             `json:"salePrice"`
	SaleStartsAt  *string          `json:"saleStartsAt"`
	SaleEndsAt    *string          `json:"saleEndsAt"`
	Visibility    string           `json:"visibility"`
	WidthMM       *float64         `json:"widthMm"`
	DepthMM       *float64         `json:"depthMm"`
	HeightMM      *float64         `json:"heightMm"`
	WeightG       *int             `json:"weightG"`
	SizeLabel     *string          `json:"sizeLabel"`
	SizeSource    string           `json:"sizeSource"`
	Images        []ItemImageInput `json:"images"`
}

type UpdateItemRequest struct {
	Title         Optional[string]           `json:"title"`
	Description   Optional[string]           `json:"description"`
	CategoryID    Optional[uint32]           `json:"categoryId"`
	ItemCondition Optional[string]           `json:"itemCondition"`
	BasePrice     Optional[int]              `json:"basePrice"`
	CostPrice     Optional[int]              `json:"costPrice"`
	SalePrice     Optional[int]              `json:"salePrice"`
	SaleStartsAt  Optional[string]           `json:"saleStartsAt"`
	SaleEndsAt    Optional[string]           `json:"saleEndsAt"`
	Visibility    Optional[string]           `json:"visibility"`
	WidthMM       Optional[float64]          `json:"widthMm"`
	DepthMM       Optional[float64]          `json:"depthMm"`
	HeightMM      Optional[float64]          `json:"heightMm"`
	WeightG       Optional[int]              `json:"weightG"`
	SizeLabel     Optional[string]           `json:"sizeLabel"`
	SizeSource    Optional[string]           `json:"sizeSource"`
	Images        Optional[[]ItemImageInput] `json:"images"`
}

// ComputeEffectivePrice は現在時刻における有効商品価格とセール適用中フラグを算出する。
func ComputeEffectivePrice(basePrice int, salePrice *int, saleStartsAt, saleEndsAt *time.Time, now time.Time) (int, bool) {
	if salePrice == nil {
		return basePrice, false
	}
	if saleStartsAt != nil && now.Before(*saleStartsAt) {
		return basePrice, false
	}
	if saleEndsAt != nil && now.After(*saleEndsAt) {
		return basePrice, false
	}
	return *salePrice, true
}