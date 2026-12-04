// File: internal/service/notification_service.go
package service

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	defaultNotificationLimit = 30
	maxNotificationLimit     = 100
)

type CreateNotificationInput struct {
	UserID           string
	NotificationType string
	Title            string
	Body             string
	LinkURL          string
}

type NotificationService struct {
	repo *repository.NotificationRepository
}

func NewNotificationService(repo *repository.NotificationRepository) *NotificationService {
	return &NotificationService{repo: repo}
}

// Create は任意のイベント（コメント・交渉・取引・Phase 5 エージェント等）から1行で通知を挿入する共通メソッド。
func (s *NotificationService) Create(ctx context.Context, in CreateNotificationInput) error {
	if strings.TrimSpace(in.UserID) == "" || strings.TrimSpace(in.Title) == "" {
		return nil
	}
	var linkURL *string
	if trimmed := strings.TrimSpace(in.LinkURL); trimmed != "" {
		linkURL = &trimmed
	}
	return s.repo.Create(ctx, repository.CreateNotificationParams{
		ID:               uuid.NewString(),
		UserID:           in.UserID,
		NotificationType: strings.TrimSpace(in.NotificationType),
		Title:            strings.TrimSpace(in.Title),
		Body:             strings.TrimSpace(in.Body),
		LinkURL:          linkURL,
	})
}

// NotifyBestEffort は通知生成に失敗してもログ出力のみに留め、主処理の成功を妨げないヘルパー。
func (s *NotificationService) NotifyBestEffort(ctx context.Context, in CreateNotificationInput) {
	if s == nil {
		return
	}
	if err := s.Create(ctx, in); err != nil {
		log.Printf("notification create failed (user=%s, type=%s): %v", in.UserID, in.NotificationType, err)
	}
}

func (s *NotificationService) List(ctx context.Context, userID string, unreadOnly bool, limit int) (*model.NotificationListResponse, error) {
	if limit <= 0 {
		limit = defaultNotificationLimit
	} else if limit > maxNotificationLimit {
		limit = maxNotificationLimit
	}

	items, unreadCount, err := s.repo.List(ctx, userID, unreadOnly, limit)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.NotificationListResponse{
		Items:       items,
		UnreadCount: unreadCount,
	}, nil
}

func (s *NotificationService) MarkRead(ctx context.Context, notificationID, userID string) (*model.NotificationReadResponse, error) {
	id := strings.TrimSpace(notificationID)
	if id == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNotificationNotFound, "通知が見つかりません。", nil)
	}

	if id == "all" {
		if err := s.repo.MarkAllRead(ctx, userID); err != nil {
			return nil, model.WrapInternalError(err)
		}
		return &model.NotificationReadResponse{
			OK:          true,
			UnreadCount: 0,
		}, nil
	}

	n, err := s.repo.MarkOneRead(ctx, id, userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotificationNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNotificationNotFound, "通知が見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrNotificationForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この通知を操作する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	unreadCount, err := s.repo.CountUnread(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	return &model.NotificationReadResponse{
		OK:           true,
		Notification: n,
		UnreadCount:  unreadCount,
	}, nil
}