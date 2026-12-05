// File: internal/handler/order_handler.go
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

type OrderHandler struct {
	orderService *service.OrderService
}

func NewOrderHandler(orderService *service.OrderService) *OrderHandler {
	return &OrderHandler{orderService: orderService}
}

func (h *OrderHandler) Preview(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.OrderPreviewRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	res, err := h.orderService.Preview(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *OrderHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateOrderRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	detail, err := h.orderService.Create(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, detail)
}

func (h *OrderHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	q := r.URL.Query()
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			middleware.WriteError(w, http.StatusBadRequest, model.ErrCodeValidationError, "limitは1以上の整数で指定してください。", map[string]any{"limit": "invalid"})
			return
		}
		limit = parsed
	}

	res, err := h.orderService.List(r.Context(), service.ListOrdersInput{
		UserID: userID,
		Role:   q.Get("role"),
		Limit:  limit,
		Cursor: q.Get("cursor"),
	})
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *OrderHandler) GetDetail(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	orderID := chi.URLParam(r, "orderId")
	detail, err := h.orderService.GetDetail(r.Context(), orderID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

func (h *OrderHandler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.UpdateOrderStatusRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	orderID := chi.URLParam(r, "orderId")
	detail, err := h.orderService.UpdateStatus(r.Context(), orderID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

func (h *OrderHandler) CreateReview(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateReviewRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	orderID := chi.URLParam(r, "orderId")
	review, err := h.orderService.CreateReview(r.Context(), orderID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, review)
}
