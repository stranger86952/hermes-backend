// File: internal/handler/auth_handler.go
package handler

import (
	"net/http"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/service"
)

type AuthHandler struct {
	authService *service.AuthService
	authMW      *middleware.AuthMiddleware
}

func NewAuthHandler(authService *service.AuthService, authMW *middleware.AuthMiddleware) *AuthHandler {
	return &AuthHandler{
		authService: authService,
		authMW:      authMW,
	}
}

func (h *AuthHandler) Signup(w http.ResponseWriter, r *http.Request) {
	var req model.SignupRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	me, err := h.authService.Signup(r.Context(), req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	if err := h.authMW.IssueSessionCookie(w, me.ID, me.Role); err != nil {
		middleware.WriteAppError(w, model.WrapInternalError(err))
		return
	}

	middleware.WriteJSON(w, http.StatusCreated, me)
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req model.LoginRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	me, err := h.authService.Login(r.Context(), req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	if err := h.authMW.IssueSessionCookie(w, me.ID, me.Role); err != nil {
		middleware.WriteAppError(w, model.WrapInternalError(err))
		return
	}

	middleware.WriteJSON(w, http.StatusOK, me)
}

func (h *AuthHandler) Logout(w http.ResponseWriter, _ *http.Request) {
	h.authMW.ClearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}
