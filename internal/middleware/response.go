// File: internal/middleware/response.go
package middleware

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"runtime/debug"

	"github.com/stranger86952/hermes-backend/internal/model"
)

func WriteJSON(w http.ResponseWriter, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	if payload == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("failed to encode JSON response: %v", err)
	}
}

func WriteError(w http.ResponseWriter, statusCode int, code, message string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	WriteJSON(w, statusCode, model.ErrorResponse{
		Error: model.ErrorBody{
			Code:    code,
			Message: message,
			Details: details,
		},
	})
}

func WriteAppError(w http.ResponseWriter, err error) {
	var appErr *model.AppError
	if errors.As(err, &appErr) {
		if appErr.StatusCode >= http.StatusInternalServerError && appErr.Err != nil {
			log.Printf("internal error [%s]: %v", appErr.Code, appErr.Err)
		}
		WriteError(w, appErr.StatusCode, appErr.Code, appErr.Message, appErr.Details)
		return
	}

	log.Printf("unexpected error: %v", err)
	WriteError(
		w,
		http.StatusInternalServerError,
		model.ErrCodeInternalServerError,
		"サーバー内部でエラーが発生しました。",
		nil,
	)
}

func NotFoundHandler(w http.ResponseWriter, r *http.Request) {
	WriteError(
		w,
		http.StatusNotFound,
		model.ErrCodeNotFound,
		"指定されたエンドポイントが見つかりません。",
		map[string]any{"path": r.URL.Path},
	)
}

func MethodNotAllowedHandler(w http.ResponseWriter, r *http.Request) {
	WriteError(
		w,
		http.StatusMethodNotAllowed,
		model.ErrCodeMethodNotAllowed,
		"許可されていないHTTPメソッドです。",
		map[string]any{"method": r.Method, "path": r.URL.Path},
	)
}

func Recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recovered: %v\n%s", rec, debug.Stack())
				WriteError(
					w,
					http.StatusInternalServerError,
					model.ErrCodeInternalServerError,
					"サーバー内部で予期しないエラーが発生しました。",
					nil,
				)
			}
		}()
		next.ServeHTTP(w, r)
	})
}