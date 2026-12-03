// File: internal/service/upload_service.go
package service

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"

	"github.com/google/uuid"
	_ "golang.org/x/image/webp"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const MaxImageSizeBytes = 3 * 1024 * 1024 // 3MB

var allowedImageFormats = map[string]struct {
	mime string
	ext  string
}{
	"jpeg": {mime: "image/jpeg", ext: ".jpg"},
	"png":  {mime: "image/png", ext: ".png"},
	"webp": {mime: "image/webp", ext: ".webp"},
}

type UploadService struct {
	storage repository.ImageStorage
}

func NewUploadService(storage repository.ImageStorage) *UploadService {
	return &UploadService{storage: storage}
}

func (s *UploadService) UploadImage(ctx context.Context, data []byte) (*model.ImageUploadResponse, error) {
	if len(data) == 0 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"画像ファイルが空です。",
			map[string]any{"file": "empty file"},
		)
	}
	if len(data) > MaxImageSizeBytes {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeFileTooLarge,
			"画像サイズは3MB以下にしてください。",
			map[string]any{"maxBytes": MaxImageSizeBytes},
		)
	}

	detectedMIME := http.DetectContentType(data)
	switch detectedMIME {
	case "image/jpeg", "image/png", "image/webp":
	default:
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeInvalidFileType,
			"対応している画像形式は JPEG / PNG / WebP のみです。",
			map[string]any{"detectedMime": detectedMIME},
		)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeInvalidFileType,
			"画像ファイルの解析に失敗しました。破損していない JPEG / PNG / WebP 画像を指定してください。",
			nil,
		)
	}

	spec, ok := allowedImageFormats[format]
	if !ok || spec.mime != detectedMIME {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeInvalidFileType,
			"対応している画像形式は JPEG / PNG / WebP のみです。",
			map[string]any{"format": format, "detectedMime": detectedMIME},
		)
	}

	filename := uuid.NewString() + spec.ext
	imageURL, err := s.storage.Save(ctx, filename, spec.mime, data)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	return &model.ImageUploadResponse{
		ImageURL: imageURL,
		WidthPX:  cfg.Width,
		HeightPX: cfg.Height,
	}, nil
}