// File: internal/service/events_service.go
package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	defaultWalletTxLimit = 20
	maxWalletTxLimit     = 50
)

type EventsService struct {
	repo *repository.EventsRepository
}

func NewEventsService(repo *repository.EventsRepository) *EventsService {
	return &EventsService{repo: repo}
}

func (s *EventsService) GetPointsSummary(ctx context.Context, userID string, limit int, cursorStr string) (*model.PointsSummaryResponse, error) {
	balance, points, err := s.repo.GetWalletBalanceAndPoints(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	txList, err := s.ListWalletTransactions(ctx, userID, "points", limit, cursorStr)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	activeEvents, err := s.repo.ListEvents(ctx, true, now)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	activeMult := 1.0
	for _, ev := range activeEvents {
		if ev.EventType == "point_multiplier" && ev.PointMultiplier != nil && *ev.PointMultiplier > activeMult {
			activeMult = *ev.PointMultiplier
		}
	}

	return &model.PointsSummaryResponse{
		Points:                points,
		Balance:               balance,
		RewardRatePercent:     repository.BasePointRewardPercent,
		ActivePointMultiplier: activeMult,
		Items:                 txList.Items,
		NextCursor:            txList.NextCursor,
	}, nil
}

func (s *EventsService) ListWalletTransactions(ctx context.Context, userID, currencyType string, limit int, cursorStr string) (*model.WalletTransactionListResponse, error) {
	ct := strings.ToLower(strings.TrimSpace(currencyType))
	if ct != "" && ct != "all" && ct != "points" && ct != "balance" {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"currencyType は all / points / balance のいずれかを指定してください。",
			map[string]any{"field": "currencyType"},
		)
	}

	if limit <= 0 {
		limit = defaultWalletTxLimit
	}
	if limit > maxWalletTxLimit {
		limit = maxWalletTxLimit
	}

	var cursor *repository.WalletTxCursor
	if strings.TrimSpace(cursorStr) != "" {
		decoded, err := decodeWalletTxCursor(cursorStr)
		if err != nil {
			return nil, model.NewAppError(
				http.StatusBadRequest,
				model.ErrCodeValidationError,
				"cursor の形式が不正です。",
				map[string]any{"field": "cursor"},
			)
		}
		cursor = decoded
	}

	rows, err := s.repo.ListWalletTransactions(ctx, repository.ListWalletTransactionsFilter{
		UserID:       userID,
		CurrencyType: ct,
		Limit:        limit,
		Cursor:       cursor,
	})
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	var nextCursor *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		encoded := encodeWalletTxCursor(repository.WalletTxCursor{
			ID:        last.Tx.ID,
			CreatedAt: last.CreatedAt.UnixMilli(),
		})
		nextCursor = &encoded
	}

	items := make([]model.WalletTransaction, len(rows))
	for i, row := range rows {
		items[i] = row.Tx
	}

	return &model.WalletTransactionListResponse{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (s *EventsService) GetReferralSummary(ctx context.Context, userID string) (*model.ReferralSummaryResponse, error) {
	res, err := s.repo.GetOrGenerateReferralSummary(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return res, nil
}

func (s *EventsService) ListEvents(ctx context.Context, activeOnly bool) (*model.EventListResponse, error) {
	items, err := s.repo.ListEvents(ctx, activeOnly, time.Now().UTC())
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.EventListResponse{
		Items: items,
	}, nil
}

func (s *EventsService) GetEventDetail(ctx context.Context, eventID string) (*model.Event, error) {
	id := strings.TrimSpace(eventID)
	if id == "" {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "eventId が指定されていません。", nil)
	}

	ev, err := s.repo.FindEventByID(ctx, id, time.Now().UTC())
	if err != nil {
		if errors.Is(err, repository.ErrEventNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeEventNotFound, "指定されたイベントが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return ev, nil
}

func encodeWalletTxCursor(c repository.WalletTxCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeWalletTxCursor(raw string) (*repository.WalletTxCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	var c repository.WalletTxCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.ID == "" || c.CreatedAt <= 0 {
		return nil, errors.New("invalid wallet tx cursor payload")
	}
	return &c, nil
}