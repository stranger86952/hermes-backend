// File: internal/service/engagement_service.go
package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

type EngagementService struct {
	repo      *repository.EngagementRepository
	notifySvc *NotificationService
}

func NewEngagementService(repo *repository.EngagementRepository, notifySvc *NotificationService) *EngagementService {
	return &EngagementService{
		repo:      repo,
		notifySvc: notifySvc,
	}
}

// ==========================================
// 公開コメント
// ==========================================

func (s *EngagementService) ListComments(ctx context.Context, itemID string) (*model.ItemCommentListResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}
	items, err := s.repo.ListCommentsByItemID(ctx, itemID)
	if err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return &model.ItemCommentListResponse{Items: items}, nil
}

func (s *EngagementService) CreateComment(ctx context.Context, itemID, userID string, req model.CreateItemCommentRequest) (*model.ItemComment, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	body := strings.TrimSpace(req.Body)
	if n := utf8.RuneCountInString(body); n == 0 || n > 1000 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"コメントは1文字以上1000文字以内で入力してください。",
			map[string]any{"body": "must be 1..1000 chars"},
		)
	}

	comment, sellerID, itemTitle, err := s.repo.CreateComment(ctx, itemID, userID, body)
	if err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	// 出品者本人以外のコメント投稿時に出品者へ通知
	if sellerID != userID {
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           sellerID,
			NotificationType: "item_comment",
			Title:            "商品に新しいコメントが届きました",
			Body:             fmt.Sprintf("「%s」に %s さんからコメントが届きました。", itemTitle, comment.Author.DisplayName),
			LinkURL:          "/items/" + itemID,
		})
	}

	return comment, nil
}

func (s *EngagementService) DeleteComment(ctx context.Context, itemID, commentID, userID string) error {
	if strings.TrimSpace(itemID) == "" || strings.TrimSpace(commentID) == "" {
		return model.NewAppError(http.StatusNotFound, model.ErrCodeCommentNotFound, "コメントが見つかりません。", nil)
	}
	if err := s.repo.DeleteComment(ctx, itemID, commentID, userID); err != nil {
		switch {
		case errors.Is(err, repository.ErrCommentNotFound):
			return model.NewAppError(http.StatusNotFound, model.ErrCodeCommentNotFound, "コメントが見つかりません。", nil)
		case errors.Is(err, repository.ErrCommentForbidden):
			return model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "自分のコメントのみ削除できます。", nil)
		default:
			return model.WrapInternalError(err)
		}
	}
	return nil
}

// ==========================================
// いいね
// ==========================================

func (s *EngagementService) LikeItem(ctx context.Context, userID, itemID string) (*model.LikeResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}
	res, err := s.repo.LikeItem(ctx, userID, itemID)
	if err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return res, nil
}

func (s *EngagementService) UnlikeItem(ctx context.Context, userID, itemID string) (*model.LikeResponse, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}
	res, err := s.repo.UnlikeItem(ctx, userID, itemID)
	if err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return res, nil
}

// ==========================================
// ウィッシュリスト
// ==========================================

func (s *EngagementService) ListLikes(ctx context.Context, userID string) (*model.LikeListResponse, error) {
	items, err := s.repo.ListLikes(ctx, userID, time.Now().UTC())
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.LikeListResponse{Items: items}, nil
}

func (s *EngagementService) ListWishlists(ctx context.Context, userID string) (*model.WishlistListResponse, error) {
	items, err := s.repo.ListWishlists(ctx, userID, time.Now().UTC())
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.WishlistListResponse{Items: items}, nil
}

func (s *EngagementService) UpsertWishlist(ctx context.Context, userID string, req model.UpsertWishlistRequest) (*model.WishlistEntry, bool, error) {
	return s.UpsertWishlistWithSource(ctx, userID, req.ItemID, "user", nil, req.Note)
}

// UpsertWishlistWithSource はAI・エージェントからも再利用できるウィッシュリスト登録メソッド。
func (s *EngagementService) UpsertWishlistWithSource(
	ctx context.Context,
	userID, itemID, addedBy string,
	agentTaskID *string,
	rawNote *string,
) (*model.WishlistEntry, bool, error) {
	fieldErrors := map[string]any{}

	trimmedItemID := strings.TrimSpace(itemID)
	if trimmedItemID == "" {
		fieldErrors["itemId"] = "itemIdを指定してください。"
	}

	var note *string
	if rawNote != nil {
		v := strings.TrimSpace(*rawNote)
		if utf8.RuneCountInString(v) > 500 {
			fieldErrors["note"] = "メモは500文字以内で入力してください。"
		} else if v != "" {
			note = &v
		}
	}

	if len(fieldErrors) > 0 {
		return nil, false, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	entry, created, err := s.repo.UpsertWishlist(ctx, userID, trimmedItemID, addedBy, agentTaskID, note, time.Now().UTC())
	if err != nil {
		if errors.Is(err, repository.ErrItemNotFound) {
			return nil, false, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		}
		return nil, false, model.WrapInternalError(err)
	}
	return entry, created, nil
}

func (s *EngagementService) DeleteWishlist(ctx context.Context, userID, itemID string) error {
	trimmed := strings.TrimSpace(itemID)
	if trimmed == "" {
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "itemIdを指定してください。", nil)
	}
	if err := s.repo.DeleteWishlist(ctx, userID, trimmed); err != nil {
		return model.WrapInternalError(err)
	}
	return nil
}