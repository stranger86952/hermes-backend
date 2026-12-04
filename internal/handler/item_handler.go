// File: internal/handler/item_handler.go
package handler

import (
	"net/http"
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