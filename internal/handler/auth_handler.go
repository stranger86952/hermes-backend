// File: internal/handler/auth_handler.go
package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/service"
)

const maxJSONBodyBytes = 1 << 20 // 1MB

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

func decodeJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeInvalidRequest, "リクエストボディが空です。", nil)
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return model.NewAppError(http.StatusBadRequest, model.ErrCodeInvalidRequest, "リクエストボディが空です。", nil)
		}
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeInvalidRequest, "JSONの形式が不正です。", nil)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeInvalidRequest, "JSONは単一のオブジェクトで指定してください。", nil)
	}
	return nil
}