// File: internal/handler/events_handler.go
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

type EventsHandler struct {
	svc *service.EventsService
}

func NewEventsHandler(svc *service.EventsService) *EventsHandler {
	return &EventsHandler{svc: svc}
}

// GetPointsSummary は GET /api/v1/me/points を処理する。
func (h *EventsHandler) GetPointsSummary(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok || userID == "" {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	limit := parsePositiveIntQuery(r, "limit", 20)
	cursor := r.URL.Query().Get("cursor")

	res, err := h.svc.GetPointsSummary(r.Context(), userID, limit, cursor)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

// ListMyWalletTransactions は GET /api/v1/me/wallet-transactions を処理する。
func (h *EventsHandler) ListMyWalletTransactions(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok || userID == "" {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	currencyType := r.URL.Query().Get("currencyType")
	if currencyType == "" {
		currencyType = r.URL.Query().Get("type")
	}
	limit := parsePositiveIntQuery(r, "limit", 20)
	cursor := r.URL.Query().Get("cursor")

	res, err := h.svc.ListWalletTransactions(r.Context(), userID, currencyType, limit, cursor)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

// GetMyReferrals は GET /api/v1/me/referrals（およびエイリアス GET /api/v1/me/invites）を処理する。
func (h *EventsHandler) GetMyReferrals(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok || userID == "" {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	res, err := h.svc.GetReferralSummary(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

// ListEvents は GET /api/v1/events を処理する（公開エンドポイント）。
func (h *EventsHandler) ListEvents(w http.ResponseWriter, r *http.Request) {
	activeOnly := false
	rawActiveOnly := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("activeOnly")))
	if rawActiveOnly == "true" || rawActiveOnly == "1" {
		activeOnly = true
	}

	res, err := h.svc.ListEvents(r.Context(), activeOnly)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

// GetEventDetail は GET /api/v1/events/{eventId} を処理する（公開エンドポイント）。
func (h *EventsHandler) GetEventDetail(w http.ResponseWriter, r *http.Request) {
	eventID := chi.URLParam(r, "eventId")
	res, err := h.svc.GetEventDetail(r.Context(), eventID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func parsePositiveIntQuery(r *http.Request, key string, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}
