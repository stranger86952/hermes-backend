// File: internal/handler/user_handler.go
package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/service"
)

type UserHandler struct {
	userService *service.UserService
}

func NewUserHandler(userService *service.UserService) *UserHandler {
	return &UserHandler{userService: userService}
}

func (h *UserHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	me, err := h.userService.GetMe(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, me)
}

func (h *UserHandler) UpdateMyProfile(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.UpdateProfileRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	me, err := h.userService.UpdateMyProfile(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, me)
}

func (h *UserHandler) GetPublicUser(w http.ResponseWriter, r *http.Request) {
	userID := chi.URLParam(r, "userId")
	user, err := h.userService.GetPublicUser(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, user)
}