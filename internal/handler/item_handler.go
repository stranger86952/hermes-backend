// File: internal/handler/item_handler.go
package handler

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/service"
)

type ItemHandler struct {
	itemService *service.ItemService
}

func NewItemHandler(itemService *service.ItemService) *ItemHandler {
	return &ItemHandler{itemService: itemService}
}

func (h *ItemHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fieldErrors := map[string]any{}

	var categoryID *uint32
	if raw := strings.TrimSpace(q.Get("categoryId")); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || parsed == 0 {
			fieldErrors["categoryId"] = "categoryIdは正の整数で指定してください。"
		} else {
			v := uint32(parsed)
			categoryID = &v
		}
	}

	var minPrice *int
	if raw := strings.TrimSpace(q.Get("minPrice")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			fieldErrors["minPrice"] = "minPriceは整数で指定してください。"
		} else {
			minPrice = &parsed
		}
	}

	var maxPrice *int
	if raw := strings.TrimSpace(q.Get("maxPrice")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			fieldErrors["maxPrice"] = "maxPriceは整数で指定してください。"
		} else {
			maxPrice = &parsed
		}
	}

	maxWidthMM := parseQueryFloatPtr(q.Get("maxWidthMm"), "maxWidthMm", fieldErrors)
	maxDepthMM := parseQueryFloatPtr(q.Get("maxDepthMm"), "maxDepthMm", fieldErrors)
	maxHeightMM := parseQueryFloatPtr(q.Get("maxHeightMm"), "maxHeightMm", fieldErrors)

	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			fieldErrors["limit"] = "limitは1以上の整数で指定してください。"
		} else {
			limit = parsed
		}
	}

	if len(fieldErrors) > 0 {
		middleware.WriteError(w, http.StatusBadRequest, model.ErrCodeValidationError, "クエリパラメータを確認してください。", fieldErrors)
		return
	}

	currentUserID, _ := middleware.UserIDFromContext(r.Context())
	res, err := h.itemService.List(r.Context(), service.ListItemsInput{
		Query:         q.Get("q"),
		SearchMode:    q.Get("searchMode"),
		CategoryID:    categoryID,
		MinPrice:      minPrice,
		MaxPrice:      maxPrice,
		MaxWidthMM:    maxWidthMM,
		MaxDepthMM:    maxDepthMM,
		MaxHeightMM:   maxHeightMM,
		SaleStatus:    q.Get("saleStatus"),
		SellerID:      q.Get("sellerId"),
		Sort:          q.Get("sort"),
		Limit:         limit,
		Cursor:        q.Get("cursor"),
		CurrentUserID: currentUserID,
	})
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *ItemHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateItemRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	detail, err := h.itemService.Create(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, detail)
}

func (h *ItemHandler) GetDetail(w http.ResponseWriter, r *http.Request) {
	itemID := chi.URLParam(r, "itemId")
	viewerUserID, _ := middleware.UserIDFromContext(r.Context())

	detail, err := h.itemService.GetDetail(r.Context(), itemID, viewerUserID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

func (h *ItemHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.UpdateItemRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	detail, err := h.itemService.Update(r.Context(), itemID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

func (h *ItemHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	if err := h.itemService.Delete(r.Context(), itemID, userID); err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SetSale は PUT /api/v1/items/{itemId}/sale を処理する。
func (h *ItemHandler) SetSale(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.SetItemSaleRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	detail, err := h.itemService.SetSale(r.Context(), itemID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

// ClearSale は DELETE /api/v1/items/{itemId}/sale を処理する。
func (h *ItemHandler) ClearSale(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	detail, err := h.itemService.ClearSale(r.Context(), itemID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

// Reindex は POST /api/v1/internal/search/reindex を処理する。
// SCHEDULER_SECRET 設定時は X-Scheduler-Secret 一致を要求し、未設定のローカル環境では認証済みユーザーによる実行を許可する。
func (h *ItemHandler) Reindex(w http.ResponseWriter, r *http.Request) {
	expectedSecret := strings.TrimSpace(os.Getenv("SCHEDULER_SECRET"))
	if expectedSecret != "" {
		provided := strings.TrimSpace(r.Header.Get("X-Scheduler-Secret"))
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expectedSecret)) != 1 {
			middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "X-Scheduler-Secret が不正です。", nil)
			return
		}
	} else {
		if _, ok := middleware.UserIDFromContext(r.Context()); !ok {
			middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
			return
		}
	}

	force := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("force")), "true")
	res, err := h.itemService.ReindexSearchDocuments(r.Context(), force)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func parseQueryFloatPtr(raw, field string, fieldErrors map[string]any) *float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		fieldErrors[field] = field + "は数値で指定してください。"
		return nil
	}
	return &parsed
}