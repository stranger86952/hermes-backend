// File: internal/handler/shared.go
package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/stranger86952/hermes-backend/internal/model"
)

const maxJSONBodyBytes = 1 << 20 // 1MB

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
