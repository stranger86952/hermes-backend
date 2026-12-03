// File: internal/handler/upload_handler.go
package handler

import (
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
	"github.com/stranger86952/hermes-backend/internal/service"
)

const multipartOverheadBytes = 1 << 20 // 1MB（multipart ヘッダ・境界用余裕）

type UploadHandler struct {
	uploadService *service.UploadService
	localStorage  *repository.LocalImageStorage
}

func NewUploadHandler(uploadService *service.UploadService, localStorage *repository.LocalImageStorage) *UploadHandler {
	return &UploadHandler{
		uploadService: uploadService,
		localStorage:  localStorage,
	}
}

func (h *UploadHandler) UploadImage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, service.MaxImageSizeBytes+multipartOverheadBytes)

	if err := r.ParseMultipartForm(service.MaxImageSizeBytes); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			middleware.WriteError(
				w,
				http.StatusBadRequest,
				model.ErrCodeFileTooLarge,
				"画像サイズは3MB以下にしてください。",
				map[string]any{"maxBytes": service.MaxImageSizeBytes},
			)
			return
		}
		middleware.WriteError(
			w,
			http.StatusBadRequest,
			model.ErrCodeInvalidRequest,
			"multipart/form-data の解析に失敗しました。",
			nil,
		)
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, _, err := r.FormFile("file")
	if err != nil {
		middleware.WriteError(
			w,
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"file フィールドに画像ファイルを指定してください。",
			map[string]any{"file": "required"},
		)
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, service.MaxImageSizeBytes+1))
	if err != nil {
		middleware.WriteAppError(w, model.WrapInternalError(err))
		return
	}

	res, err := h.uploadService.UploadImage(r.Context(), data)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	middleware.WriteJSON(w, http.StatusCreated, res)
}

func (h *UploadHandler) ServeLocalFile(w http.ResponseWriter, r *http.Request) {
	if h.localStorage == nil {
		middleware.WriteError(w, http.StatusNotFound, model.ErrCodeNotFound, "ファイルが見つかりません。", nil)
		return
	}

	filename := chi.URLParam(r, "filename")
	fullPath, err := h.localStorage.FilePath(filename)
	if err != nil {
		middleware.WriteError(w, http.StatusNotFound, model.ErrCodeNotFound, "ファイルが見つかりません。", nil)
		return
	}

	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		middleware.WriteError(w, http.StatusNotFound, model.ErrCodeNotFound, "ファイルが見つかりません。", nil)
		return
	}

	w.Header().Set("Cache-Control", "public, max-age=31536000")
	http.ServeFile(w, r, fullPath)
}