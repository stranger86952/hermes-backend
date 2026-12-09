// File: internal/service/negotiation_service.go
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

type NegotiationService struct {
	repo      *repository.NegotiationRepository
	notifySvc *NotificationService
}

func NewNegotiationService(repo *repository.NegotiationRepository, notifySvc *NotificationService) *NegotiationService {
	return &NegotiationService{
		repo:      repo,
		notifySvc: notifySvc,
	}
}

func (s *NegotiationService) ListThreads(ctx context.Context, userID string) (*model.NegotiationThreadListResponse, error) {
	items, err := s.repo.ListThreadsByUser(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.NegotiationThreadListResponse{Items: items}, nil
}

func (s *NegotiationService) StartOrGetThread(ctx context.Context, itemID, buyerID string) (*model.NegotiationThreadDetail, bool, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, false, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	}

	detail, created, err := s.repo.StartOrGetThread(ctx, itemID, buyerID)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrItemNotFound):
			return nil, false, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
		case errors.Is(err, repository.ErrSelfNegotiationNotAllowed):
			return nil, false, model.NewAppError(http.StatusBadRequest, model.ErrCodeSelfNegotiationNotAllowed, "自分の商品に対して交渉を開始することはできません。", nil)
		case errors.Is(err, repository.ErrItemNotAvailable):
			return nil, false, model.NewAppError(http.StatusConflict, model.ErrCodeItemNotAvailable, "売却済みの商品には交渉を開始できません。", nil)
		default:
			return nil, false, model.WrapInternalError(err)
		}
	}

	return detail, created, nil
}

func (s *NegotiationService) ListMessages(ctx context.Context, threadID, viewerUserID, afterRaw string) (*model.NegotiationMessagesResponse, error) {
	if strings.TrimSpace(threadID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "交渉スレッドが見つかりません。", nil)
	}

	var after *time.Time
	if strings.TrimSpace(afterRaw) != "" {
		parsed, err := parseISO8601(afterRaw)
		if err != nil {
			return nil, model.NewAppError(
				http.StatusBadRequest,
				model.ErrCodeValidationError,
				"afterはISO 8601形式のUTC日時で指定してください。",
				map[string]any{"after": "invalid timestamp"},
			)
		}
		after = &parsed
	}

	res, err := s.repo.ListMessages(ctx, threadID, viewerUserID, after)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNegotiationNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "交渉スレッドが見つかりません。", nil)
		case errors.Is(err, repository.ErrNegotiationForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この交渉スレッドを閲覧する権限がありません。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	return res, nil
}

// SendMessage は交渉メッセージ／価格オファーを送信する。senderType は "user" または "agent"（エージェントが送る場合は "agent"）。
func (s *NegotiationService) SendMessage(
	ctx context.Context,
	threadID, senderID, senderType string,
	req model.CreateNegotiationMessageRequest,
) (*model.NegotiationMessage, error) {
	if strings.TrimSpace(threadID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "交渉スレッドが見つかりません。", nil)
	}

	if strings.TrimSpace(senderType) == "" {
		senderType = "user"
	}
	if senderType != "user" && senderType != "agent" {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "senderTypeが不正です。", nil)
	}

	fieldErrors := map[string]any{}
	if req.ProposedPrice != nil && *req.ProposedPrice <= 0 {
		fieldErrors["proposedPrice"] = "proposedPriceは1円以上の整数で指定してください。"
	}

	body := strings.TrimSpace(req.Body)
	if body == "" && req.ProposedPrice != nil && *req.ProposedPrice > 0 {
		body = fmt.Sprintf("¥%d での購入を希望します。", *req.ProposedPrice)
	}
	if n := utf8.RuneCountInString(body); n == 0 || n > 2000 {
		fieldErrors["body"] = "メッセージ本文は1文字以上2000文字以内で入力してください。"
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	msg, recipientID, itemTitle, err := s.repo.CreateMessage(ctx, threadID, senderID, senderType, body, req.ProposedPrice)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNegotiationNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "交渉スレッドが見つかりません。", nil)
		case errors.Is(err, repository.ErrNegotiationForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この交渉スレッドへ送信する権限がありません。", nil)
		case errors.Is(err, repository.ErrItemNotAvailable):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeItemNotAvailable, "売却済みの商品には価格オファーを送信できません。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	if req.ProposedPrice != nil {
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           recipientID,
			NotificationType: "negotiation_offer",
			Title:            "新しい価格オファーが届きました",
			Body:             fmt.Sprintf("「%s」に ¥%d の価格オファーが届きました。", itemTitle, *req.ProposedPrice),
			LinkURL:          "/negotiations/" + threadID,
		})
	} else {
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           recipientID,
			NotificationType: "negotiation_message",
			Title:            "交渉メッセージが届きました",
			Body:             fmt.Sprintf("「%s」の交渉スレッドに新しいメッセージが届きました。", itemTitle),
			LinkURL:          "/negotiations/" + threadID,
		})
	}

	return msg, nil
}

func (s *NegotiationService) RespondOffer(
	ctx context.Context,
	threadID, messageID, actorUserID string,
	req model.RespondOfferRequest,
) (*model.RespondOfferResponse, error) {
	if strings.TrimSpace(threadID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "交渉スレッドが見つかりません。", nil)
	}
	if strings.TrimSpace(messageID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOfferNotFound, "対象のオファーが見つかりません。", nil)
	}

	decision := strings.TrimSpace(req.Decision)
	if decision != "accepted" && decision != "rejected" {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"decisionは accepted または rejected を指定してください。",
			map[string]any{"decision": "invalid value"},
		)
	}

	resp, offerSenderID, itemTitle, price, err := s.repo.RespondOffer(ctx, threadID, messageID, actorUserID, decision)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNegotiationNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "交渉スレッドが見つかりません。", nil)
		case errors.Is(err, repository.ErrOfferNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOfferNotFound, "対象のオファーが見つかりません。", nil)
		case errors.Is(err, repository.ErrNegotiationForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このオファーに応答する権限がありません。", nil)
		case errors.Is(err, repository.ErrOfferNotPending):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeOfferNotPending, "このオファーはすでに処理済みです。", nil)
		case errors.Is(err, repository.ErrItemNotAvailable):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeItemNotAvailable, "商品はすでに売却済みのためオファーを承認できません。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	if decision == "accepted" {
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           offerSenderID,
			NotificationType: "negotiation_offer_accepted",
			Title:            "価格オファーが承認されました",
			Body:             fmt.Sprintf("「%s」の ¥%d オファーが承認されました。合意価格で購入手続きへ進めます。", itemTitle, price),
			LinkURL:          "/negotiations/" + threadID,
		})
	} else {
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           offerSenderID,
			NotificationType: "negotiation_offer_rejected",
			Title:            "価格オファーが辞退されました",
			Body:             fmt.Sprintf("「%s」の ¥%d オファーは辞退されました。", itemTitle, price),
			LinkURL:          "/negotiations/" + threadID,
		})
	}

	return resp, nil
}