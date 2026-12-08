// File: internal/service/item_service.go
package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/ai"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
	"github.com/stranger86952/hermes-backend/internal/search"
)

const (
	defaultItemListLimit   = 20
	maxItemListLimit       = 50
	maxItemImages          = 10
	maxDimensionMM         = 999999.9
	maxHybridSQLCandidates = 1000
	reindexBatchChunkSize  = 50
)

type ListItemsInput struct {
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
	Sort            string
	Limit           int
	Cursor          string
	CurrentUserID   string
}

type ItemService struct {
	itemRepo       *repository.ItemRepository
	engagementRepo *repository.EngagementRepository
	embedder       ai.Embedder
	notifySvc      *NotificationService
}

func NewItemService(
	itemRepo *repository.ItemRepository,
	engagementRepo *repository.EngagementRepository,
	embedder ai.Embedder,
	notifySvc *NotificationService,
) *ItemService {
	return &ItemService{
		itemRepo:       itemRepo,
		engagementRepo: engagementRepo,
		embedder:       embedder,
		notifySvc:      notifySvc,
	}
}

func (s *ItemService) List(ctx context.Context, in ListItemsInput) (*model.ItemListResponse, error) {
	fieldErrors := map[string]any{}

	searchMode := strings.TrimSpace(in.SearchMode)
	if searchMode == "" {
		searchMode = "sql"
	}
	if searchMode != "sql" && searchMode != "hybrid" {
		fieldErrors["searchMode"] = "searchModeは sql または hybrid を指定してください。"
	}

	saleStatus := strings.TrimSpace(in.SaleStatus)
	if saleStatus == "" {
		saleStatus = "on_sale"
	}
	switch saleStatus {
	case "on_sale", "sold", "reserved", "all":
	default:
		fieldErrors["saleStatus"] = "saleStatusは on_sale, sold, reserved, all のいずれかを指定してください。"
	}

	sortBy := strings.TrimSpace(in.Sort)
	if sortBy == "" {
		sortBy = "newest"
	}
	switch sortBy {
	case "newest", "price_asc", "price_desc", "popular":
	default:
		fieldErrors["sort"] = "sortは newest, price_asc, price_desc, popular のいずれかを指定してください。"
	}

	limit := in.Limit
	if limit == 0 {
		limit = defaultItemListLimit
	} else if limit < 0 {
		fieldErrors["limit"] = "limitは1以上の整数を指定してください。"
	} else if limit > maxItemListLimit {
		limit = maxItemListLimit
	}

	if in.MinPrice != nil && *in.MinPrice < 0 {
		fieldErrors["minPrice"] = "minPriceは0以上の整数を指定してください。"
	}
	if in.MaxPrice != nil && *in.MaxPrice < 0 {
		fieldErrors["maxPrice"] = "maxPriceは0以上の整数を指定してください。"
	}
	if in.MinPrice != nil && in.MaxPrice != nil && *in.MinPrice > *in.MaxPrice {
		fieldErrors["minPrice"] = "minPriceはmaxPrice以下にしてください。"
	}
	if in.MaxWidthMM != nil && (*in.MaxWidthMM <= 0 || *in.MaxWidthMM > maxDimensionMM) {
		fieldErrors["maxWidthMm"] = "maxWidthMmは正の数値で指定してください。"
	}
	if in.MaxDepthMM != nil && (*in.MaxDepthMM <= 0 || *in.MaxDepthMM > maxDimensionMM) {
		fieldErrors["maxDepthMm"] = "maxDepthMmは正の数値で指定してください。"
	}
	if in.MaxHeightMM != nil && (*in.MaxHeightMM <= 0 || *in.MaxHeightMM > maxDimensionMM) {
		fieldErrors["maxHeightMm"] = "maxHeightMmは正の数値で指定してください。"
	}

	targetSellerID := strings.TrimSpace(in.SellerID)
	includePrivate := false
	if targetSellerID == "me" {
		if in.CurrentUserID == "" {
			return nil, model.NewAppError(http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		}
		targetSellerID = in.CurrentUserID
		includePrivate = true
	} else if targetSellerID != "" && in.CurrentUserID != "" && targetSellerID == in.CurrentUserID {
		includePrivate = true
	}

	trimmedQuery := strings.TrimSpace(in.Query)
	useHybrid := searchMode == "hybrid" && trimmedQuery != ""

	var decodedCursor *repository.ItemCursor
	if strings.TrimSpace(in.Cursor) != "" {
		c, err := decodeItemCursor(in.Cursor)
		if useHybrid {
			if err != nil || c.Sort != "hybrid" || c.Offset < 0 {
				fieldErrors["cursor"] = "cursorが不正です。"
			} else {
				decodedCursor = c
			}
		} else {
			if err != nil || c.Sort != sortBy || c.ID == "" {
				fieldErrors["cursor"] = "cursorが不正です。"
			} else {
				decodedCursor = c
			}
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "クエリパラメータを確認してください。", fieldErrors)
	}

	filter := repository.ListItemsFilter{
		Query:           trimmedQuery,
		SearchMode:      searchMode,
		CategoryID:      in.CategoryID,
		MinPrice:        in.MinPrice,
		MaxPrice:        in.MaxPrice,
		MaxWidthMM:      in.MaxWidthMM,
		MaxDepthMM:      in.MaxDepthMM,
		MaxHeightMM:     in.MaxHeightMM,
		SaleStatus:      saleStatus,
		SellerID:        targetSellerID,
		ExcludeSellerID: strings.TrimSpace(in.ExcludeSellerID),
		CurrentUserID:   in.CurrentUserID,
		IncludePrivate:  includePrivate,
		Sort:            sortBy,
		Limit:           limit,
		Cursor:          decodedCursor,
		Now:             time.Now().UTC(),
	}

	if useHybrid {
		return s.listHybrid(ctx, filter)
	}

	rows, err := s.itemRepo.List(ctx, filter)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	var nextCursor *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		encoded, err := encodeItemCursor(repository.ItemCursor{
			Sort:      sortBy,
			ID:        last.Summary.ID,
			CreatedAt: last.CreatedAt.UTC().UnixMilli(),
			Price:     last.Summary.EffectivePrice,
			LikeCount: last.Summary.LikeCount,
		})
		if err != nil {
			return nil, model.WrapInternalError(err)
		}
		nextCursor = &encoded
	}

	items := make([]model.ItemSummary, 0, len(rows))
	for _, row := range rows {
		summary := row.Summary
		summary.DisplayStatus = model.ComputeDisplayStatus(summary.Visibility, summary.SaleStatus)
		items = append(items, summary)
	}

	return &model.ItemListResponse{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (s *ItemService) listHybrid(ctx context.Context, filter repository.ListItemsFilter) (*model.ItemListResponse, error) {
	candidateRows, err := s.itemRepo.ListHybridCandidates(ctx, filter, maxHybridSQLCandidates)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	if len(candidateRows) == 0 {
		return &model.ItemListResponse{
			Items:      []model.ItemSummary{},
			NextCursor: nil,
		}, nil
	}

	var queryVec []float32
	if s.embedder != nil && s.embedder.Enabled() {
		vec, _, embErr := s.embedder.EmbedQuery(ctx, filter.Query)
		if embErr != nil {
			log.Printf("hybrid search query embedding failed (falling back to BM25 only): %v", embErr)
		} else {
			queryVec = vec
		}
	}

	candidates := make([]search.HybridCandidate, len(candidateRows))
	for i, row := range candidateRows {
		candidates[i] = search.HybridCandidate{
			ID:         row.Summary.ID,
			SearchText: row.SearchText,
			Embedding:  row.Embedding,
			CreatedAt:  row.CreatedAt,
		}
	}

	ranked := search.RankHybrid(filter.Query, queryVec, candidates)

	offset := 0
	if filter.Cursor != nil && filter.Cursor.Offset > 0 {
		offset = filter.Cursor.Offset
	}
	if offset >= len(ranked) {
		return &model.ItemListResponse{
			Items:      []model.ItemSummary{},
			NextCursor: nil,
		}, nil
	}

	end := offset + filter.Limit
	var nextCursor *string
	if end < len(ranked) {
		encoded, encErr := encodeItemCursor(repository.ItemCursor{
			Sort:   "hybrid",
			Offset: end,
		})
		if encErr != nil {
			return nil, model.WrapInternalError(encErr)
		}
		nextCursor = &encoded
	} else {
		end = len(ranked)
	}

	items := make([]model.ItemSummary, 0, end-offset)
	for _, r := range ranked[offset:end] {
		summary := candidateRows[r.Index].Summary
		summary.DisplayStatus = model.ComputeDisplayStatus(summary.Visibility, summary.SaleStatus)
		items = append(items, summary)
	}

	return &model.ItemListResponse{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (s *ItemService) Create(ctx context.Context, sellerID string, req model.CreateItemRequest) (*model.ItemDetailResponse, error) {
	fieldErrors := map[string]any{}

	title := strings.TrimSpace(req.Title)
	if n := utf8.RuneCountInString(title); n == 0 || n > 200 {
		fieldErrors["title"] = "商品名は1文字以上200文字以内で入力してください。"
	}

	description := strings.TrimSpace(req.Description)
	if n := utf8.RuneCountInString(description); n == 0 || n > 10000 {
		fieldErrors["description"] = "商品説明は1文字以上10000文字以内で入力してください。"
	}

	if req.CategoryID == 0 {
		fieldErrors["categoryId"] = "categoryIdを指定してください。"
	}

	condition := strings.TrimSpace(req.ItemCondition)
	if n := utf8.RuneCountInString(condition); n == 0 || n > 30 {
		fieldErrors["itemCondition"] = "商品状態は1文字以上30文字以内で入力してください。"
	}

	if req.BasePrice <= 0 {
		fieldErrors["basePrice"] = "価格は1円以上の整数で入力してください。"
	}

	if req.CostPrice != nil && *req.CostPrice < 0 {
		fieldErrors["costPrice"] = "原価は0円以上の整数で入力してください。"
	}

	if req.SalePrice != nil {
		if *req.SalePrice <= 0 || (req.BasePrice > 0 && *req.SalePrice > req.BasePrice) {
			fieldErrors["salePrice"] = "セール価格は1円以上かつ通常価格以下で入力してください。"
		}
	}

	saleStartsAt, err := parseOptionalISO8601Ptr(req.SaleStartsAt)
	if err != nil {
		fieldErrors["saleStartsAt"] = "saleStartsAtはISO 8601形式で指定してください。"
	}
	saleEndsAt, err := parseOptionalISO8601Ptr(req.SaleEndsAt)
	if err != nil {
		fieldErrors["saleEndsAt"] = "saleEndsAtはISO 8601形式で指定してください。"
	}
	if saleStartsAt != nil && saleEndsAt != nil && saleStartsAt.After(*saleEndsAt) {
		fieldErrors["saleStartsAt"] = "セール開始日時は終了日時以前にしてください。"
	}

	visibility := strings.TrimSpace(req.Visibility)
	if visibility == "" {
		visibility = "public"
	}
	if !isAllowedItemVisibility(visibility) {
		fieldErrors["visibility"] = "visibilityは public, draft, private のいずれかを指定してください。"
	}

	validateDimensions(req.WidthMM, req.DepthMM, req.HeightMM, req.WeightG, fieldErrors)

	var sizeLabel *string
	if req.SizeLabel != nil {
		v := strings.TrimSpace(*req.SizeLabel)
		if utf8.RuneCountInString(v) > 50 {
			fieldErrors["sizeLabel"] = "sizeLabelは50文字以内で入力してください。"
		} else if v != "" {
			sizeLabel = &v
		}
	}

	sizeSource := strings.TrimSpace(req.SizeSource)
	if sizeSource == "" {
		sizeSource = "user"
	}
	if utf8.RuneCountInString(sizeSource) > 20 {
		fieldErrors["sizeSource"] = "sizeSourceは20文字以内で入力してください。"
	}

	images := validateImageInputs(req.Images, fieldErrors)
	validatePublishable(visibility, len(images), fieldErrors)

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	itemID := uuid.NewString()
	err = s.itemRepo.Create(ctx, repository.CreateItemParams{
		ItemID:        itemID,
		SellerID:      sellerID,
		CategoryID:    req.CategoryID,
		Title:         title,
		Description:   description,
		ItemCondition: condition,
		BasePrice:     req.BasePrice,
		CostPrice:     req.CostPrice,
		SalePrice:     req.SalePrice,
		SaleStartsAt:  saleStartsAt,
		SaleEndsAt:    saleEndsAt,
		Visibility:    visibility,
		WidthMM:       req.WidthMM,
		DepthMM:       req.DepthMM,
		HeightMM:      req.HeightMM,
		WeightG:       req.WeightG,
		SizeLabel:     sizeLabel,
		SizeSource:    sizeSource,
		Images:        images,
	})
	if err != nil {
		if errors.Is(err, repository.ErrCategoryNotFound) {
			return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeCategoryNotFound, "指定されたカテゴリが存在しません。", map[string]any{"categoryId": req.CategoryID})
		}
		return nil, model.WrapInternalError(err)
	}

	// 出品時の自動ベクトル化（失敗しても出品自体は成功させる）
	s.refreshItemEmbeddingBestEffort(ctx, itemID)

	return s.GetDetail(ctx, itemID, sellerID)
}

func (s *ItemService) GetDetail(ctx context.Context, itemID, viewerUserID string) (*model.ItemDetailResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	detail, err := s.itemRepo.FindDetailByID(ctx, itemID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	if detail.Visibility == "deleted" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	isOwner := viewerUserID != "" && viewerUserID == detail.SellerID
	if (detail.Visibility == "draft" || detail.Visibility == "private") && !isOwner {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	if !isOwner {
		detail.CostPrice = nil
	}

	if viewerUserID != "" && s.engagementRepo != nil {
		isLiked, isWishlisted, flagErr := s.engagementRepo.GetItemFlags(ctx, viewerUserID, itemID)
		if flagErr != nil {
			return nil, model.WrapInternalError(flagErr)
		}
		detail.IsLiked = isLiked
		detail.IsWishlisted = isWishlisted
	}

	detail.DisplayStatus = model.ComputeDisplayStatus(detail.Visibility, detail.SaleStatus)

	return detail, nil
}

func (s *ItemService) Update(ctx context.Context, itemID, actorUserID string, req model.UpdateItemRequest) (*model.ItemDetailResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	fieldErrors := map[string]any{}
	params := repository.UpdateItemParams{}

	if req.Title.Set {
		if req.Title.Null {
			fieldErrors["title"] = "商品名はnullにできません。"
		} else {
			v := strings.TrimSpace(req.Title.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 200 {
				fieldErrors["title"] = "商品名は1文字以上200文字以内で入力してください。"
			} else {
				params.Title = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.Description.Set {
		if req.Description.Null {
			fieldErrors["description"] = "商品説明はnullにできません。"
		} else {
			v := strings.TrimSpace(req.Description.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 10000 {
				fieldErrors["description"] = "商品説明は1文字以上10000文字以内で入力してください。"
			} else {
				params.Description = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.CategoryID.Set {
		if req.CategoryID.Null || req.CategoryID.Value == 0 {
			fieldErrors["categoryId"] = "有効なcategoryIdを指定してください。"
		} else {
			params.CategoryID = model.Optional[uint32]{Set: true, Value: req.CategoryID.Value}
		}
	}

	if req.ItemCondition.Set {
		if req.ItemCondition.Null {
			fieldErrors["itemCondition"] = "商品状態はnullにできません。"
		} else {
			v := strings.TrimSpace(req.ItemCondition.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 30 {
				fieldErrors["itemCondition"] = "商品状態は1文字以上30文字以内で入力してください。"
			} else {
				params.ItemCondition = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.BasePrice.Set {
		if req.BasePrice.Null || req.BasePrice.Value <= 0 {
			fieldErrors["basePrice"] = "価格は1円以上の整数で入力してください。"
		} else {
			params.BasePrice = model.Optional[int]{Set: true, Value: req.BasePrice.Value}
		}
	}

	if req.CostPrice.Set {
		if req.CostPrice.Null {
			params.CostPrice = model.Optional[int]{Set: true, Null: true}
		} else if req.CostPrice.Value < 0 {
			fieldErrors["costPrice"] = "原価は0円以上の整数で入力してください。"
		} else {
			params.CostPrice = model.Optional[int]{Set: true, Value: req.CostPrice.Value}
		}
	}

	if req.SalePrice.Set {
		if req.SalePrice.Null {
			params.SalePrice = model.Optional[int]{Set: true, Null: true}
		} else if req.SalePrice.Value <= 0 {
			fieldErrors["salePrice"] = "セール価格は1円以上の整数で入力してください。"
		} else {
			params.SalePrice = model.Optional[int]{Set: true, Value: req.SalePrice.Value}
		}
	}

	if req.SaleStartsAt.Set {
		if req.SaleStartsAt.Null || strings.TrimSpace(req.SaleStartsAt.Value) == "" {
			params.SaleStartsAt = model.Optional[time.Time]{Set: true, Null: true}
		} else if parsed, err := parseISO8601(req.SaleStartsAt.Value); err != nil {
			fieldErrors["saleStartsAt"] = "saleStartsAtはISO 8601形式で指定してください。"
		} else {
			params.SaleStartsAt = model.Optional[time.Time]{Set: true, Value: parsed}
		}
	}

	if req.SaleEndsAt.Set {
		if req.SaleEndsAt.Null || strings.TrimSpace(req.SaleEndsAt.Value) == "" {
			params.SaleEndsAt = model.Optional[time.Time]{Set: true, Null: true}
		} else if parsed, err := parseISO8601(req.SaleEndsAt.Value); err != nil {
			fieldErrors["saleEndsAt"] = "saleEndsAtはISO 8601形式で指定してください。"
		} else {
			params.SaleEndsAt = model.Optional[time.Time]{Set: true, Value: parsed}
		}
	}

	if req.Visibility.Set {
		if req.Visibility.Null {
			fieldErrors["visibility"] = "visibilityはnullにできません。"
		} else {
			v := strings.TrimSpace(req.Visibility.Value)
			if !isAllowedItemVisibility(v) {
				fieldErrors["visibility"] = "visibilityは public, draft, private のいずれかを指定してください。"
			} else {
				params.Visibility = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.WidthMM.Set {
		if req.WidthMM.Null {
			params.WidthMM = model.Optional[float64]{Set: true, Null: true}
		} else if req.WidthMM.Value <= 0 || req.WidthMM.Value > maxDimensionMM {
			fieldErrors["widthMm"] = "widthMmは正の数値で入力してください。"
		} else {
			params.WidthMM = model.Optional[float64]{Set: true, Value: req.WidthMM.Value}
		}
	}
	if req.DepthMM.Set {
		if req.DepthMM.Null {
			params.DepthMM = model.Optional[float64]{Set: true, Null: true}
		} else if req.DepthMM.Value <= 0 || req.DepthMM.Value > maxDimensionMM {
			fieldErrors["depthMm"] = "depthMmは正の数値で入力してください。"
		} else {
			params.DepthMM = model.Optional[float64]{Set: true, Value: req.DepthMM.Value}
		}
	}
	if req.HeightMM.Set {
		if req.HeightMM.Null {
			params.HeightMM = model.Optional[float64]{Set: true, Null: true}
		} else if req.HeightMM.Value <= 0 || req.HeightMM.Value > maxDimensionMM {
			fieldErrors["heightMm"] = "heightMmは正の数値で入力してください。"
		} else {
			params.HeightMM = model.Optional[float64]{Set: true, Value: req.HeightMM.Value}
		}
	}
	if req.WeightG.Set {
		if req.WeightG.Null {
			params.WeightG = model.Optional[int]{Set: true, Null: true}
		} else if req.WeightG.Value <= 0 {
			fieldErrors["weightG"] = "weightGは1以上の整数で入力してください。"
		} else {
			params.WeightG = model.Optional[int]{Set: true, Value: req.WeightG.Value}
		}
	}

	if req.SizeLabel.Set {
		if req.SizeLabel.Null || strings.TrimSpace(req.SizeLabel.Value) == "" {
			params.SizeLabel = model.Optional[string]{Set: true, Null: true}
		} else {
			v := strings.TrimSpace(req.SizeLabel.Value)
			if utf8.RuneCountInString(v) > 50 {
				fieldErrors["sizeLabel"] = "sizeLabelは50文字以内で入力してください。"
			} else {
				params.SizeLabel = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.SizeSource.Set {
		if req.SizeSource.Null {
			fieldErrors["sizeSource"] = "sizeSourceはnullにできません。"
		} else {
			v := strings.TrimSpace(req.SizeSource.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 20 {
				fieldErrors["sizeSource"] = "sizeSourceは1文字以上20文字以内で入力してください。"
			} else {
				params.SizeSource = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.Images.Set {
		if req.Images.Null {
			params.Images = model.Optional[[]model.ItemImageInput]{Set: true, Null: true}
		} else {
			validated := validateImageInputs(req.Images.Value, fieldErrors)
			params.Images = model.Optional[[]model.ItemImageInput]{Set: true, Value: validated}
		}
	}

	// B1: 公開への切替や公開中商品の画像全削除を、更新後の状態で検証する。
	// 既存商品が取得できない / 他人の商品の場合はここでは判定せず、
	// 後段の repo.Update が返す 404 / 403 を優先する。
	if _, hasImageErr := fieldErrors["images"]; !hasImageErr {
		if existing, fetchErr := s.itemRepo.FindDetailByID(ctx, itemID, time.Now().UTC()); fetchErr == nil && existing.SellerID == actorUserID {
			effectiveVisibility := existing.Visibility
			if params.Visibility.Set {
				effectiveVisibility = params.Visibility.Value
			}
			effectiveImageCount := len(existing.Images)
			if req.Images.Set {
				if req.Images.Null {
					effectiveImageCount = 0
				} else if params.Images.Set {
					effectiveImageCount = len(params.Images.Value)
				}
			}
			validatePublishable(effectiveVisibility, effectiveImageCount, fieldErrors)
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	if err := s.itemRepo.Update(ctx, itemID, actorUserID, params); err != nil {
		var appErr *model.AppError
		if errors.As(err, &appErr) {
			return nil, appErr
		}
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrItemForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この商品を編集する権限がありません。", nil)
		}
		if errors.Is(err, repository.ErrCategoryNotFound) {
			return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeCategoryNotFound, "指定されたカテゴリが存在しません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	// 更新時の再ベクトル化（失敗しても更新自体は成功させる）
	s.refreshItemEmbeddingBestEffort(ctx, itemID)

	return s.GetDetail(ctx, itemID, actorUserID)
}

func (s *ItemService) Delete(ctx context.Context, itemID, actorUserID string) error {
	if strings.TrimSpace(itemID) == "" {
		return model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}
	if err := s.itemRepo.SoftDelete(ctx, itemID, actorUserID); err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrItemForbidden) {
			return model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この商品を削除する権限がありません。", nil)
		}
		if errors.Is(err, repository.ErrItemAlreadySold) {
			return model.NewAppError(http.StatusConflict, model.ErrCodeItemAlreadySold, "売却済みの商品は削除できません。", nil)
		}
		return model.WrapInternalError(err)
	}
	return nil
}

// SetSale は出品者本人によるセール価格・期間の設定と、いいね／ウィッシュリスト登録者への値下げ通知を行う。
func (s *ItemService) SetSale(ctx context.Context, itemID, actorUserID string, req model.SetItemSaleRequest) (*model.ItemDetailResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	fieldErrors := map[string]any{}

	if req.SalePrice == nil && req.DiscountPercent == nil {
		fieldErrors["salePrice"] = "salePrice または discountPercent のいずれかを指定してください。"
	}
	if req.SalePrice != nil && req.DiscountPercent != nil {
		fieldErrors["discountPercent"] = "salePrice と discountPercent は同時に指定できません。どちらか一方を指定してください。"
	}
	if req.SalePrice != nil && *req.SalePrice < 1 {
		fieldErrors["salePrice"] = "salePriceは1円以上の整数で指定してください。"
	}
	if req.DiscountPercent != nil && (*req.DiscountPercent < 1 || *req.DiscountPercent > 99) {
		fieldErrors["discountPercent"] = "discountPercentは1〜99の整数で指定してください。"
	}

	nowUTC := time.Now().UTC()

	startsAt := nowUTC
	if req.StartsAt != nil && strings.TrimSpace(*req.StartsAt) != "" {
		parsed, err := parseISO8601(*req.StartsAt)
		if err != nil {
			fieldErrors["startsAt"] = "startsAtはISO 8601形式で指定してください。"
		} else {
			startsAt = parsed
		}
	}

	var endsAt time.Time
	if strings.TrimSpace(req.EndsAt) == "" {
		fieldErrors["endsAt"] = "endsAt（セール終了日時）は必須です。"
	} else {
		parsed, err := parseISO8601(req.EndsAt)
		if err != nil {
			fieldErrors["endsAt"] = "endsAtはISO 8601形式で指定してください。"
		} else {
			endsAt = parsed
		}
	}

	if !endsAt.IsZero() {
		if !endsAt.After(nowUTC) {
			fieldErrors["endsAt"] = "endsAtは現在より未来の日時を指定してください。"
		}
		if !startsAt.Before(endsAt) {
			fieldErrors["startsAt"] = "startsAtはendsAtより前の日時を指定してください。"
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	saleResult, err := s.itemRepo.SetSale(ctx, itemID, actorUserID, req.SalePrice, req.DiscountPercent, startsAt, endsAt)
	if err != nil {
		var appErr *model.AppError
		if errors.As(err, &appErr) {
			return nil, appErr
		}
		switch {
		case errors.Is(err, repository.ErrItemNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		case errors.Is(err, repository.ErrItemForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この商品のセールを設定する権限がありません。", nil)
		case errors.Is(err, repository.ErrItemNotAvailable):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeItemNotAvailable, "販売中（on_sale）の商品のみセールを設定できます。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	// いいね／ウィッシュリスト登録者へ値下げ通知を送信（ベストエフォート）
	for _, recipientID := range saleResult.RecipientUserIDs {
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           recipientID,
			NotificationType: "item_price_drop",
			Title:            "チェック中の商品がセール中です",
			Body:             fmt.Sprintf("「%s」が ¥%d から ¥%d に値下げされました。", saleResult.ItemTitle, saleResult.BasePrice, saleResult.SalePrice),
			LinkURL:          "/items/" + itemID,
		})
	}

	return s.GetDetail(ctx, itemID, actorUserID)
}

// ClearSale は出品者本人によるセール解除を行う。
func (s *ItemService) ClearSale(ctx context.Context, itemID, actorUserID string) (*model.ItemDetailResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	if err := s.itemRepo.ClearSale(ctx, itemID, actorUserID); err != nil {
		switch {
		case errors.Is(err, repository.ErrItemNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		case errors.Is(err, repository.ErrItemForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この商品のセールを解除する権限がありません。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	return s.GetDetail(ctx, itemID, actorUserID)
}

// ReindexSearchDocuments は未ベクトル化・旧モデル・次元不一致（force=true 時は全件）の商品を gemini-embedding-001 (768次元) で一括ベクトル化する。
func (s *ItemService) ReindexSearchDocuments(ctx context.Context, force bool) (*model.ReindexResponse, error) {
	if s.embedder == nil || !s.embedder.Enabled() {
		return nil, model.NewAppError(http.StatusServiceUnavailable, model.ErrCodeAIUnavailable, "Embedding プロバイダが設定されていません（GEMINI_API_KEY を設定してください）。", nil)
	}

	docs, err := s.itemRepo.ListSearchDocumentsForReindex(ctx, force)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	resp := &model.ReindexResponse{
		Processed:      len(docs),
		EmbeddingModel: s.embedder.ModelName(),
	}
	if len(docs) == 0 {
		return resp, nil
	}

	for start := 0; start < len(docs); start += reindexBatchChunkSize {
		end := start + reindexBatchChunkSize
		if end > len(docs) {
			end = len(docs)
		}
		chunk := docs[start:end]

		inputs := make([]ai.BatchEmbedDocumentInput, len(chunk))
		for i, doc := range chunk {
			inputs[i] = ai.BatchEmbedDocumentInput{
				Title: doc.Title,
				Text:  doc.SearchText,
			}
		}

		vecs, modelName, batchErr := s.embedder.BatchEmbedDocuments(ctx, inputs)
		if batchErr != nil {
			log.Printf("reindex batch embedding failed (offset=%d..%d), falling back to single embed: %v", start, end, batchErr)
			for _, doc := range chunk {
				vec, singleModel, singleErr := s.embedder.EmbedDocument(ctx, doc.Title, doc.SearchText)
				if singleErr != nil {
					log.Printf("reindex embedding failed (item=%s): %v", doc.ItemID, singleErr)
					resp.Failed++
					continue
				}
				if saveErr := s.itemRepo.UpsertItemEmbedding(ctx, doc.ItemID, doc.SearchText, vec, singleModel); saveErr != nil {
					log.Printf("reindex save embedding failed (item=%s): %v", doc.ItemID, saveErr)
					resp.Failed++
					continue
				}
				resp.Succeeded++
				if singleModel != "" {
					resp.EmbeddingModel = singleModel
				}
			}
			continue
		}

		if modelName != "" {
			resp.EmbeddingModel = modelName
		}
		for i, doc := range chunk {
			if i >= len(vecs) {
				resp.Failed++
				continue
			}
			if saveErr := s.itemRepo.UpsertItemEmbedding(ctx, doc.ItemID, doc.SearchText, vecs[i], resp.EmbeddingModel); saveErr != nil {
				log.Printf("reindex save embedding failed (item=%s): %v", doc.ItemID, saveErr)
				resp.Failed++
				continue
			}
			resp.Succeeded++
		}
	}

	return resp, nil
}

func (s *ItemService) refreshItemEmbeddingBestEffort(ctx context.Context, itemID string) {
	if s.embedder == nil || !s.embedder.Enabled() {
		return
	}
	title, searchText, err := s.itemRepo.GetSearchDocumentInputByItemID(ctx, itemID)
	if err != nil {
		log.Printf("refresh embedding fetch search_text failed (item=%s): %v", itemID, err)
		return
	}
	vec, modelName, err := s.embedder.EmbedDocument(ctx, title, searchText)
	if err != nil {
		log.Printf("refresh embedding failed (item=%s): %v", itemID, err)
		return
	}
	if err := s.itemRepo.UpsertItemEmbedding(ctx, itemID, searchText, vec, modelName); err != nil {
		log.Printf("refresh embedding save failed (item=%s): %v", itemID, err)
	}
}

// validatePublishable は、公開 (public) にする商品に画像が1枚以上あることを保証する。
// 画像自体の形式エラーが既にある場合はそちらを優先し、上書きしない。
func validatePublishable(visibility string, imageCount int, fieldErrors map[string]any) {
	if visibility != "public" || imageCount > 0 {
		return
	}
	if _, exists := fieldErrors["images"]; exists {
		return
	}
	fieldErrors["images"] = "公開する場合は商品画像を1枚以上登録してください。"
}

func isAllowedItemVisibility(v string) bool {
	return v == "public" || v == "draft" || v == "private"
}

func validateDimensions(w, d, h *float64, weightG *int, fieldErrors map[string]any) {
	if w != nil && (*w <= 0 || *w > maxDimensionMM) {
		fieldErrors["widthMm"] = "widthMmは正の数値で入力してください。"
	}
	if d != nil && (*d <= 0 || *d > maxDimensionMM) {
		fieldErrors["depthMm"] = "depthMmは正の数値で入力してください。"
	}
	if h != nil && (*h <= 0 || *h > maxDimensionMM) {
		fieldErrors["heightMm"] = "heightMmは正の数値で入力してください。"
	}
	if weightG != nil && *weightG <= 0 {
		fieldErrors["weightG"] = "weightGは1以上の整数で入力してください。"
	}
}

func validateImageInputs(inputs []model.ItemImageInput, fieldErrors map[string]any) []model.ItemImageInput {
	if len(inputs) > maxItemImages {
		fieldErrors["images"] = "画像は最大10枚まで登録できます。"
		return nil
	}
	cleaned := make([]model.ItemImageInput, 0, len(inputs))
	for _, img := range inputs {
		u := strings.TrimSpace(img.ImageURL)
		if u == "" || len(u) > 2048 || !isSafeImageURL(u) {
			fieldErrors["images"] = "imageUrlは http://, https://, または / で始まる有効なURLを指定してください。"
			return nil
		}
		if img.WidthPX != nil && *img.WidthPX <= 0 {
			fieldErrors["images"] = "widthPxは正の整数で指定してください。"
			return nil
		}
		if img.HeightPX != nil && *img.HeightPX <= 0 {
			fieldErrors["images"] = "heightPxは正の整数で指定してください。"
			return nil
		}
		cleaned = append(cleaned, model.ItemImageInput{
			ImageURL:     u,
			DisplayOrder: img.DisplayOrder,
			WidthPX:      img.WidthPX,
			HeightPX:     img.HeightPX,
		})
	}
	return cleaned
}

func parseISO8601(s string) (time.Time, error) {
	trimmed := strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func parseOptionalISO8601Ptr(s *string) (*time.Time, error) {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil, nil
	}
	t, err := parseISO8601(*s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func encodeItemCursor(c repository.ItemCursor) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decodeItemCursor(raw string) (*repository.ItemCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	var c repository.ItemCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
