// File: internal/handler/ai_handler.go
package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/service"
)

type AIHandler struct {
	aiService *service.AIService
}

func NewAIHandler(aiService *service.AIService) *AIHandler {
	return &AIHandler{aiService: aiService}
}

func (h *AIHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	settings, err := h.aiService.GetSettings(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, settings)
}

func (h *AIHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.UpdateAISettingsRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	updated, err := h.aiService.UpdateSettings(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, updated)
}

func (h *AIHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	res, err := h.aiService.ListSessions(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *AIHandler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	sessionID := chi.URLParam(r, "sessionId")
	if err := h.aiService.DeleteSession(r.Context(), sessionID, userID); err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AIHandler) DeleteMessage(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	sessionID := chi.URLParam(r, "sessionId")
	messageID := chi.URLParam(r, "messageId")
	if err := h.aiService.DeleteMessage(r.Context(), sessionID, messageID, userID); err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AIHandler) ListSessionMessages(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	sessionID := chi.URLParam(r, "sessionId")
	res, err := h.aiService.ListSessionMessages(r.Context(), sessionID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *AIHandler) EstimateSize(w http.ResponseWriter, r *http.Request) {
	if _, ok := middleware.UserIDFromContext(r.Context()); !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.EstimateSizeRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	res, err := h.aiService.EstimateSize(r.Context(), req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *AIHandler) Chat(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.AIChatRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	res, err := h.aiService.Chat(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}