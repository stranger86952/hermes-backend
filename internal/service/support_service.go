// File: internal/service/support_service.go
package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	defaultSupportListLimit = 20
	maxSupportListLimit     = 50
)

type SupportService struct {
	repo      *repository.SupportRepository
	notifySvc *NotificationService
}

func NewSupportService(repo *repository.SupportRepository, notifySvc *NotificationService) *SupportService {
	return &SupportService{
		repo:      repo,
		notifySvc: notifySvc,
	}
}

func (s *SupportService) CreateTicket(ctx context.Context, userID string, req model.CreateSupportTicketRequest) (*model.SupportTicketDetail, error) {
	fieldErrors := map[string]any{}

	category := strings.ToLower(strings.TrimSpace(req.Category))
	if category == "" {
		category = "other"
	}
	switch category {
	case "bug", "transaction", "report_item", "other":
	default:
		fieldErrors["category"] = "categoryは bug, transaction, report_item, other のいずれかを指定してください。"
	}

	subject := strings.TrimSpace(req.Subject)
	if n := utf8.RuneCountInString(subject); n == 0 || n > 200 {
		fieldErrors["subject"] = "件名は1文字以上200文字以内で入力してください。"
	}

	body := strings.TrimSpace(req.Body)
	if n := utf8.RuneCountInString(body); n == 0 || n > 4000 {
		fieldErrors["body"] = "本文は1文字以上4000文字以内で入力してください。"
	}

	var relatedItemID *string
	if req.RelatedItemID != nil {
		if v := strings.TrimSpace(*req.RelatedItemID); v != "" {
			if _, err := uuid.Parse(v); err != nil {
				fieldErrors["relatedItemId"] = "relatedItemIdは有効なUUID形式で指定してください。"
			} else {
				relatedItemID = &v
			}
		}
	}

	var relatedOrderID *string
	if req.RelatedOrderID != nil {
		if v := strings.TrimSpace(*req.RelatedOrderID); v != "" {
			if _, err := uuid.Parse(v); err != nil {
				fieldErrors["relatedOrderId"] = "relatedOrderIdは有効なUUID形式で指定してください。"
			} else {
				relatedOrderID = &v
			}
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	ticketID := uuid.NewString()
	detail, err := s.repo.CreateTicket(ctx, repository.CreateSupportTicketParams{
		TicketID:       ticketID,
		UserID:         userID,
		Category:       category,
		Subject:        subject,
		Body:           body,
		RelatedItemID:  relatedItemID,
		RelatedOrderID: relatedOrderID,
	})
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrItemNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "指定された関連商品が見つかりません。", map[string]any{"relatedItemId": "not found"})
		case errors.Is(err, repository.ErrOrderNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "指定された関連取引が見つかりません。", map[string]any{"relatedOrderId": "not found"})
		case errors.Is(err, repository.ErrOrderForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "指定された取引に関連付ける権限がありません。", map[string]any{"relatedOrderId": "forbidden"})
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
		UserID:           userID,
		NotificationType: "support_ticket_created",
		Title:            "お問い合わせを受け付けました",
		Body:             fmt.Sprintf("「%s」を受け付けました。運営からの確認・返信をお待ちください。", detail.Subject),
		LinkURL:          "/support/" + detail.ID,
	})

	return detail, nil
}

func (s *SupportService) ListTickets(ctx context.Context, userID, status string, limit int, cursorStr string) (*model.SupportTicketListResponse, error) {
	fieldErrors := map[string]any{}

	normalizedStatus := strings.ToLower(strings.TrimSpace(status))
	switch normalizedStatus {
	case "", "all", "open", "in_progress", "resolved", "closed":
	default:
		fieldErrors["status"] = "statusは all, open, in_progress, resolved, closed のいずれかを指定してください。"
	}

	if limit == 0 {
		limit = defaultSupportListLimit
	} else if limit < 0 {
		fieldErrors["limit"] = "limitは1以上の整数を指定してください。"
	} else if limit > maxSupportListLimit {
		limit = maxSupportListLimit
	}

	var decodedCursor *repository.SupportTicketCursor
	if strings.TrimSpace(cursorStr) != "" {
		c, err := decodeSupportTicketCursor(cursorStr)
		if err != nil {
			fieldErrors["cursor"] = "cursorが不正です。"
		} else {
			decodedCursor = c
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "クエリパラメータを確認してください。", fieldErrors)
	}

	rows, err := s.repo.ListTicketsByUser(ctx, repository.ListSupportTicketsFilter{
		UserID: userID,
		Status: normalizedStatus,
		Limit:  limit,
		Cursor: decodedCursor,
	})
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	var nextCursor *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		encoded := encodeSupportTicketCursor(repository.SupportTicketCursor{
			ID:        last.Summary.ID,
			CreatedAt: last.CreatedAt.UTC().UnixMilli(),
		})
		nextCursor = &encoded
	}

	items := make([]model.SupportTicketSummary, len(rows))
	for i, row := range rows {
		items[i] = row.Summary
	}

	return &model.SupportTicketListResponse{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (s *SupportService) GetTicketDetail(ctx context.Context, ticketID, userID string) (*model.SupportTicketDetail, error) {
	id := strings.TrimSpace(ticketID)
	if id == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeSupportTicketNotFound, "お問い合わせが見つかりません。", nil)
	}

	detail, err := s.repo.FindTicketDetailByID(ctx, id, userID)
	if err != nil {
		if errors.Is(err, repository.ErrSupportTicketNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeSupportTicketNotFound, "お問い合わせが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrSupportTicketForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このお問い合わせを閲覧する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return detail, nil
}

func (s *SupportService) ListMessages(ctx context.Context, ticketID, userID string) (*model.SupportMessagesResponse, error) {
	detail, err := s.GetTicketDetail(ctx, ticketID, userID)
	if err != nil {
		return nil, err
	}

	var latestPreview *string
	if len(detail.Messages) > 0 {
		lastBody := detail.Messages[len(detail.Messages)-1].Body
		runes := []rune(lastBody)
		if len(runes) > 120 {
			lastBody = string(runes[:120])
		}
		latestPreview = &lastBody
	}

	return &model.SupportMessagesResponse{
		Ticket: model.SupportTicketSummary{
			ID:                   detail.ID,
			UserID:               detail.UserID,
			Category:             detail.Category,
			Subject:              detail.Subject,
			Status:               detail.Status,
			RelatedItemID:        detail.RelatedItemID,
			RelatedItemTitle:     detail.RelatedItemTitle,
			RelatedOrderID:       detail.RelatedOrderID,
			MessageCount:         len(detail.Messages),
			LatestMessagePreview: latestPreview,
			CreatedAt:            detail.CreatedAt,
			UpdatedAt:            detail.UpdatedAt,
		},
		Items: detail.Messages,
	}, nil
}

func (s *SupportService) CreateMessage(ctx context.Context, ticketID, userID string, req model.CreateSupportMessageRequest) (*model.SupportMessage, error) {
	id := strings.TrimSpace(ticketID)
	if id == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeSupportTicketNotFound, "お問い合わせが見つかりません。", nil)
	}

	body := strings.TrimSpace(req.Body)
	if n := utf8.RuneCountInString(body); n == 0 || n > 4000 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"メッセージ本文は1文字以上4000文字以内で入力してください。",
			map[string]any{"body": "must be 1..4000 chars"},
		)
	}

	msg, err := s.repo.CreateMessage(ctx, id, userID, body)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrSupportTicketNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeSupportTicketNotFound, "お問い合わせが見つかりません。", nil)
		case errors.Is(err, repository.ErrSupportTicketForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このお問い合わせに返信する権限がありません。", nil)
		case errors.Is(err, repository.ErrSupportTicketClosed):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeSupportTicketClosed, "クローズ済みのお問い合わせには追記できません。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}
	return msg, nil
}

func encodeSupportTicketCursor(c repository.SupportTicketCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeSupportTicketCursor(raw string) (*repository.SupportTicketCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	var c repository.SupportTicketCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.ID == "" || c.CreatedAt <= 0 {
		return nil, errors.New("invalid support ticket cursor payload")
	}
	return &c, nil
}