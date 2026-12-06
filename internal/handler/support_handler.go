// File: internal/handler/support_handler.go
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

type SupportHandler struct {
	supportService *service.SupportService
}

func NewSupportHandler(supportService *service.SupportService) *SupportHandler {
	return &SupportHandler{supportService: supportService}
}

func (h *SupportHandler) CreateTicket(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateSupportTicketRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	detail, err := h.supportService.CreateTicket(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, detail)
}

func (h *SupportHandler) ListTickets(w http.ResponseWriter, r *http.Request) {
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

	res, err := h.supportService.ListTickets(r.Context(), userID, q.Get("status"), limit, q.Get("cursor"))
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SupportHandler) GetTicketDetail(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	ticketID := chi.URLParam(r, "ticketId")
	detail, err := h.supportService.GetTicketDetail(r.Context(), ticketID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, detail)
}

func (h *SupportHandler) ListMessages(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	ticketID := chi.URLParam(r, "ticketId")
	res, err := h.supportService.ListMessages(r.Context(), ticketID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SupportHandler) CreateMessage(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateSupportMessageRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	ticketID := chi.URLParam(r, "ticketId")
	msg, err := h.supportService.CreateMessage(r.Context(), ticketID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, msg)
}