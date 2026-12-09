// File: internal/handler/social_handler.go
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

type SocialHandler struct {
	engagementService   *service.EngagementService
	notificationService *service.NotificationService
}

func NewSocialHandler(
	engagementService *service.EngagementService,
	notificationService *service.NotificationService,
) *SocialHandler {
	return &SocialHandler{
		engagementService:   engagementService,
		notificationService: notificationService,
	}
}

// ==========================================
// 公開コメント
// ==========================================

func (h *SocialHandler) ListComments(w http.ResponseWriter, r *http.Request) {
	itemID := chi.URLParam(r, "itemId")
	res, err := h.engagementService.ListComments(r.Context(), itemID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SocialHandler) CreateComment(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateItemCommentRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	comment, err := h.engagementService.CreateComment(r.Context(), itemID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, comment)
}

func (h *SocialHandler) DeleteComment(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	commentID := chi.URLParam(r, "commentId")
	if err := h.engagementService.DeleteComment(r.Context(), itemID, commentID, userID); err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ==========================================
// いいね
// ==========================================

func (h *SocialHandler) LikeItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	res, err := h.engagementService.LikeItem(r.Context(), userID, itemID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SocialHandler) UnlikeItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	res, err := h.engagementService.UnlikeItem(r.Context(), userID, itemID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

// ==========================================
// ウィッシュリスト
// ==========================================

func (h *SocialHandler) ListLikes(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	res, err := h.engagementService.ListLikes(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SocialHandler) ListWishlists(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	res, err := h.engagementService.ListWishlists(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SocialHandler) UpsertWishlist(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.UpsertWishlistRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	entry, created, err := h.engagementService.UpsertWishlist(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	middleware.WriteJSON(w, status, entry)
}

func (h *SocialHandler) DeleteWishlist(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	itemID := chi.URLParam(r, "itemId")
	if err := h.engagementService.DeleteWishlist(r.Context(), userID, itemID); err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ==========================================
// 通知
// ==========================================

func (h *SocialHandler) ListNotifications(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	q := r.URL.Query()
	fieldErrors := map[string]any{}

	unreadOnly := false
	if raw := strings.TrimSpace(q.Get("unreadOnly")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			fieldErrors["unreadOnly"] = "unreadOnlyは true または false で指定してください。"
		} else {
			unreadOnly = v
		}
	}

	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			fieldErrors["limit"] = "limitは1以上の整数で指定してください。"
		} else {
			limit = v
		}
	}

	if len(fieldErrors) > 0 {
		middleware.WriteError(w, http.StatusBadRequest, model.ErrCodeValidationError, "クエリパラメータを確認してください。", fieldErrors)
		return
	}

	res, err := h.notificationService.List(r.Context(), userID, unreadOnly, limit)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *SocialHandler) MarkNotificationRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	notificationID := chi.URLParam(r, "notificationId")
	res, err := h.notificationService.MarkRead(r.Context(), notificationID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}