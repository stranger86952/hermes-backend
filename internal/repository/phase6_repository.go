// File: internal/repository/phase6_repository.go
package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/stranger86952/hermes-backend/internal/model"
)

const (
	BasePointRewardPercent = 1
	InviteRewardPoints     = 500
	referralCodeLength     = 10
	referralCodeAlphabet   = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var (
	ErrEventNotFound      = errors.New("event not found")
	ErrEventNotApplicable = errors.New("event not applicable")
)

type WalletTxCursor struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"t"` // UnixMilli
}

type ListWalletTransactionsFilter struct {
	UserID       string
	CurrencyType string // "points" | "balance" | "" (all)
	Limit        int
	Cursor       *WalletTxCursor
}

type ListWalletTransactionsRow struct {
	Tx        model.WalletTransaction
	CreatedAt time.Time
}

type Phase6Repository struct {
	db *sql.DB
}

func NewPhase6Repository(db *sql.DB) *Phase6Repository {
	return &Phase6Repository{db: db}
}

// ==========================================
// ポイント・ウォレット取引履歴
// ==========================================

func (r *Phase6Repository) GetWalletBalanceAndPoints(ctx context.Context, userID string) (int, int, error) {
	var balance, points int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT balance, points FROM user_wallets WHERE user_id = ?`,
		userID,
	).Scan(&balance, &points)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, 0, ErrUserNotFound
		}
		return 0, 0, fmt.Errorf("query user_wallets: %w", err)
	}
	return balance, points, nil
}

func (r *Phase6Repository) ListWalletTransactions(ctx context.Context, f ListWalletTransactionsFilter) ([]ListWalletTransactionsRow, error) {
	where := []string{"wt.user_id = ?"}
	args := []any{f.UserID}

	if f.CurrencyType != "" && f.CurrencyType != "all" {
		where = append(where, "wt.currency_type = ?")
		args = append(args, f.CurrencyType)
	}

	if f.Cursor != nil {
		ct := time.UnixMilli(f.Cursor.CreatedAt).UTC()
		where = append(where, "(wt.created_at < ? OR (wt.created_at = ? AND wt.id < ?))")
		args = append(args, ct, ct, f.Cursor.ID)
	}

	query := `
		SELECT
			wt.id,
			wt.user_id,
			wt.currency_type,
			wt.amount_delta,
			wt.reason,
			wt.order_id,
			wt.event_id,
			e.title AS event_title,
			wt.created_at
		FROM wallet_transactions wt
		LEFT JOIN events e ON e.id = wt.event_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY wt.created_at DESC, wt.id DESC
		LIMIT ?
	`
	args = append(args, f.Limit+1)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query wallet_transactions: %w", err)
	}
	defer rows.Close()

	out := make([]ListWalletTransactionsRow, 0, f.Limit+1)
	for rows.Next() {
		var (
			item       model.WalletTransaction
			orderID    sql.NullString
			eventID    sql.NullString
			eventTitle sql.NullString
			createdAt  time.Time
		)
		if err := rows.Scan(
			&item.ID,
			&item.UserID,
			&item.CurrencyType,
			&item.AmountDelta,
			&item.Reason,
			&orderID,
			&eventID,
			&eventTitle,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan wallet_transaction: %w", err)
		}
		item.OrderID = nullStringToPtr(orderID)
		item.EventID = nullStringToPtr(eventID)
		item.EventTitle = nullStringToPtr(eventTitle)
		item.ReasonLabel = walletReasonLabel(item.Reason, item.CurrencyType)
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339)

		out = append(out, ListWalletTransactionsRow{
			Tx:        item,
			CreatedAt: createdAt.UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate wallet_transactions: %w", err)
	}
	return out, nil
}

func walletReasonLabel(reason, currencyType string) string {
	switch reason {
	case "purchase":
		if currencyType == "points" {
			return "商品購入でのポイント利用"
		}
		return "商品購入での残高支払い"
	case "purchase_reward":
		return "取引完了による購入ポイント還元"
	case "sale_payout":
		return "出品商品の売上入金"
	case "order_cancel_refund":
		if currencyType == "points" {
			return "取引キャンセルによるポイント返還"
		}
		return "取引キャンセルによる残高返金"
	case "invite_reward":
		return "新規ユーザー招待特典"
	case "invite_bonus":
		return "招待コード登録特典"
	case "event_bonus":
		return "キャンペーン特典"
	default:
		return reason
	}
}

// ==========================================
// 新規ユーザー招待（Referrals）
// ==========================================

func (r *Phase6Repository) GetOrGenerateReferralSummary(ctx context.Context, userID string) (*model.ReferralSummaryResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var inviteCode string
	if err := tx.QueryRowContext(
		ctx,
		`SELECT invite_code FROM users WHERE id = ? FOR UPDATE`,
		userID,
	).Scan(&inviteCode); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("lock user for invite_code: %w", err)
	}

	if strings.TrimSpace(inviteCode) == "" {
		for range 5 {
			candidate, genErr := GenerateInviteCode(referralCodeLength)
			if genErr != nil {
				return nil, genErr
			}
			if _, updErr := tx.ExecContext(
				ctx,
				`UPDATE users SET invite_code = ? WHERE id = ?`,
				candidate, userID,
			); updErr != nil {
				if isMySQLDuplicateErr(updErr) {
					continue
				}
				return nil, fmt.Errorf("persist generated invite_code: %w", updErr)
			}
			inviteCode = candidate
			break
		}
		if strings.TrimSpace(inviteCode) == "" {
			return nil, fmt.Errorf("failed to generate unique invite code")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT
			inv.id,
			inv.invitee_id,
			u.display_name,
			u.avatar_url,
			inv.reward_granted,
			inv.created_at
		 FROM invitations inv
		 INNER JOIN users u ON u.id = inv.invitee_id
		 WHERE inv.inviter_id = ?
		 ORDER BY inv.created_at DESC, inv.id DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("query invitations: %w", err)
	}
	defer rows.Close()

	referrals := make([]model.ReferralHistoryItem, 0)
	invitedCount := 0
	for rows.Next() {
		var (
			item          model.ReferralHistoryItem
			avatarURL     sql.NullString
			rewardGranted bool
			createdAt     time.Time
		)
		if err := rows.Scan(
			&item.ID,
			&item.InviteeID,
			&item.InviteeDisplayName,
			&avatarURL,
			&rewardGranted,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan invitation: %w", err)
		}
		item.InviteeAvatarURL = nullStringToPtr(avatarURL)
		item.RewardGranted = rewardGranted
		if rewardGranted {
			item.RewardPoints = InviteRewardPoints
			invitedCount++
		}
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		referrals = append(referrals, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate invitations: %w", err)
	}

	var totalEarnedPoints int
	if err := r.db.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(amount_delta), 0)
		 FROM wallet_transactions
		 WHERE user_id = ? AND currency_type = 'points' AND reason = 'invite_reward' AND amount_delta > 0`,
		userID,
	).Scan(&totalEarnedPoints); err != nil {
		return nil, fmt.Errorf("sum invite_reward points: %w", err)
	}
	if totalEarnedPoints == 0 && invitedCount > 0 {
		totalEarnedPoints = invitedCount * InviteRewardPoints
	}

	return &model.ReferralSummaryResponse{
		InviteCode:          inviteCode,
		InviterRewardPoints: InviteRewardPoints,
		InviteeRewardPoints: InviteRewardPoints,
		InvitedCount:        invitedCount,
		TotalEarnedPoints:   totalEarnedPoints,
		Referrals:           referrals,
	}, nil
}

// GenerateInviteCode は招待コードを生成する（登録時と紹介取得時の共通実装）。
func GenerateInviteCode(length int) (string, error) {
	max := big.NewInt(int64(len(referralCodeAlphabet)))
	b := make([]byte, length)
	for i := range length {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate random referral code: %w", err)
		}
		b[i] = referralCodeAlphabet[n.Int64()]
	}
	return string(b), nil
}

// ==========================================
// イベント（Events）
// ==========================================

func (r *Phase6Repository) ListEvents(ctx context.Context, activeOnly bool, now time.Time) ([]model.Event, error) {
	nowUTC := now.UTC()
	where := []string{"is_active = 1"}
	args := make([]any, 0, 2)
	if activeOnly {
		where = append(where, "starts_at <= ? AND ends_at >= ?")
		args = append(args, nowUTC, nowUTC)
	}

	query := `
		SELECT
			id,
			title,
			event_type,
			description,
			discount_rate,
			bonus_points,
			conditions,
			starts_at,
			ends_at,
			is_active,
			created_at
		FROM events
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY
			CASE WHEN starts_at <= ? AND ends_at >= ? THEN 0 ELSE 1 END ASC,
			starts_at DESC,
			id ASC
	`
	args = append(args, nowUTC, nowUTC)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()

	events := make([]model.Event, 0)
	for rows.Next() {
		ev, scanErr := scanEventRow(rows, nowUTC)
		if scanErr != nil {
			return nil, scanErr
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}
	return events, nil
}

func (r *Phase6Repository) FindEventByID(ctx context.Context, eventID string, now time.Time) (*model.Event, error) {
	const query = `
		SELECT
			id,
			title,
			event_type,
			description,
			discount_rate,
			bonus_points,
			conditions,
			starts_at,
			ends_at,
			is_active,
			created_at
		FROM events
		WHERE id = ?
	`
	row := r.db.QueryRowContext(ctx, query, eventID)
	ev, err := scanEventSingle(row, now.UTC())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, err
	}
	return &ev, nil
}

// FindActivePointMultiplierEventTx は現在開催中の最大倍率ポイントイベントをトランザクション内で取得する。
func FindActivePointMultiplierEventTx(ctx context.Context, tx *sql.Tx, now time.Time) (*model.Event, float64, error) {
	nowUTC := now.UTC()
	rows, err := tx.QueryContext(
		ctx,
		`SELECT
			id, title, event_type, description, discount_rate, bonus_points, conditions, starts_at, ends_at, is_active, created_at
		 FROM events
		 WHERE is_active = 1
		   AND event_type = 'point_multiplier'
		   AND starts_at <= ?
		   AND ends_at >= ?
		 ORDER BY starts_at DESC, id ASC`,
		nowUTC, nowUTC,
	)
	if err != nil {
		return nil, 1.0, fmt.Errorf("query active point_multiplier events: %w", err)
	}
	defer rows.Close()

	var (
		bestEvent *model.Event
		bestMult  = 1.0
	)
	for rows.Next() {
		ev, scanErr := scanEventRow(rows, nowUTC)
		if scanErr != nil {
			return nil, 1.0, scanErr
		}
		mult := extractPointMultiplier(&ev)
		if mult > bestMult {
			evCopy := ev
			bestEvent = &evCopy
			bestMult = mult
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 1.0, fmt.Errorf("iterate point_multiplier events: %w", err)
	}
	return bestEvent, bestMult, nil
}

// ResolveApplicableDiscountEventTx は注文時に適用する割引イベントと割引額を決定する。
func ResolveApplicableDiscountEventTx(
	ctx context.Context,
	tx *sql.Tx,
	requestedEventID *string,
	itemPrice int,
	categoryID uint32,
	now time.Time,
) (*model.Event, int, error) {
	nowUTC := now.UTC()

	if requestedEventID != nil && strings.TrimSpace(*requestedEventID) != "" {
		eid := strings.TrimSpace(*requestedEventID)
		row := tx.QueryRowContext(
			ctx,
			`SELECT
				id, title, event_type, description, discount_rate, bonus_points, conditions, starts_at, ends_at, is_active, created_at
			 FROM events
			 WHERE id = ?`,
			eid,
		)
		ev, err := scanEventSingle(row, nowUTC)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, 0, ErrEventNotFound
			}
			return nil, 0, err
		}
		if !ev.IsCurrentlyActive || ev.EventType != "discount" || ev.DiscountRate == nil || *ev.DiscountRate <= 0 {
			return nil, 0, ErrEventNotApplicable
		}
		if !matchesEventConditions(ev.ParsedConditions, itemPrice, categoryID) {
			return nil, 0, ErrEventNotApplicable
		}
		discount := computeEventDiscountAmount(itemPrice, *ev.DiscountRate)
		return &ev, discount, nil
	}

	// 未指定時は現在開催中で条件を満たす最大割引イベントを自動適用
	rows, err := tx.QueryContext(
		ctx,
		`SELECT
			id, title, event_type, description, discount_rate, bonus_points, conditions, starts_at, ends_at, is_active, created_at
		 FROM events
		 WHERE is_active = 1
		   AND event_type = 'discount'
		   AND discount_rate IS NOT NULL
		   AND discount_rate > 0
		   AND starts_at <= ?
		   AND ends_at >= ?
		 ORDER BY discount_rate DESC, starts_at DESC, id ASC`,
		nowUTC, nowUTC,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query active discount events: %w", err)
	}
	defer rows.Close()

	var (
		bestEvent    *model.Event
		bestDiscount int
	)
	for rows.Next() {
		ev, scanErr := scanEventRow(rows, nowUTC)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		if ev.DiscountRate == nil || *ev.DiscountRate <= 0 {
			continue
		}
		if !matchesEventConditions(ev.ParsedConditions, itemPrice, categoryID) {
			continue
		}
		discount := computeEventDiscountAmount(itemPrice, *ev.DiscountRate)
		if discount > bestDiscount {
			evCopy := ev
			bestEvent = &evCopy
			bestDiscount = discount
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate discount events: %w", err)
	}
	return bestEvent, bestDiscount, nil
}

func matchesEventConditions(cond *model.EventConditions, itemPrice int, categoryID uint32) bool {
	if cond == nil {
		return true
	}
	if cond.MinItemPrice != nil && itemPrice < *cond.MinItemPrice {
		return false
	}
	if len(cond.CategoryIDs) > 0 && categoryID > 0 {
		matched := false
		for _, cid := range cond.CategoryIDs {
			if cid == categoryID {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func computeEventDiscountAmount(itemPrice int, discountRate float64) int {
	if itemPrice <= 0 || discountRate <= 0 {
		return 0
	}
	d := int(math.Floor(float64(itemPrice) * discountRate))
	if d < 0 {
		return 0
	}
	if d > itemPrice {
		return itemPrice
	}
	return d
}

func computeEarnedRewardPoints(afterDiscountPrice int, multiplier float64) (basePoints int, totalPoints int) {
	if afterDiscountPrice <= 0 {
		return 0, 0
	}
	basePoints = afterDiscountPrice * BasePointRewardPercent / 100
	if multiplier <= 0 {
		multiplier = 1.0
	}
	totalPoints = int(math.Floor(float64(basePoints) * multiplier))
	if totalPoints < 0 {
		totalPoints = 0
	}
	return basePoints, totalPoints
}

// extractPointMultiplier はイベントからポイント倍率を導出する。
// 優先順位: 導出済み PointMultiplier → conditions の pointMultiplier
// → bonus_points。bonus_points のフォールバックは、倍率を conditions
// で持たなかった旧形式イベント用の互換であり、新規イベントでは使わない。
func extractPointMultiplier(ev *model.Event) float64 {
	if ev == nil || ev.EventType != "point_multiplier" {
		return 1.0
	}
	if ev.PointMultiplier != nil && *ev.PointMultiplier > 1.0 {
		return *ev.PointMultiplier
	}
	if ev.ParsedConditions != nil && ev.ParsedConditions.PointMultiplier != nil && *ev.ParsedConditions.PointMultiplier > 1.0 {
		return *ev.ParsedConditions.PointMultiplier
	}
	if ev.BonusPoints != nil && *ev.BonusPoints > 1 {
		return float64(*ev.BonusPoints)
	}
	return 1.0
}

type eventScanner interface {
	Scan(dest ...any) error
}

func scanEventRow(rows *sql.Rows, nowUTC time.Time) (model.Event, error) {
	return scanEventFromScanner(rows, nowUTC)
}

func scanEventSingle(row *sql.Row, nowUTC time.Time) (model.Event, error) {
	return scanEventFromScanner(row, nowUTC)
}

func scanEventFromScanner(sc eventScanner, nowUTC time.Time) (model.Event, error) {
	var (
		ev           model.Event
		description  sql.NullString
		discountRaw  sql.NullString
		bonusPoints  sql.NullInt64
		conditions   sql.NullString
		startsAt     time.Time
		endsAt       time.Time
		isActive     bool
		createdAt    time.Time
	)
	if err := sc.Scan(
		&ev.ID,
		&ev.Title,
		&ev.EventType,
		&description,
		&discountRaw,
		&bonusPoints,
		&conditions,
		&startsAt,
		&endsAt,
		&isActive,
		&createdAt,
	); err != nil {
		return model.Event{}, err
	}

	dPtr, err := nullDecimalStringToFloatPtr(discountRaw)
	if err != nil {
		return model.Event{}, fmt.Errorf("parse event discount_rate: %w", err)
	}

	ev.Description = nullStringToPtr(description)
	ev.DiscountRate = dPtr
	ev.BonusPoints = nullInt64ToIntPtr(bonusPoints)
	ev.Conditions = nullJSONToPtr(conditions)
	if ev.Conditions != nil {
		var parsed model.EventConditions
		if json.Unmarshal(*ev.Conditions, &parsed) == nil {
			ev.ParsedConditions = &parsed
		}
	}
	ev.StartsAt = startsAt.UTC().Format(time.RFC3339)
	ev.EndsAt = endsAt.UTC().Format(time.RFC3339)
	ev.IsActive = isActive
	ev.IsCurrentlyActive = isActive && !nowUTC.Before(startsAt.UTC()) && !nowUTC.After(endsAt.UTC())
	ev.CreatedAt = createdAt.UTC().Format(time.RFC3339)

	if ev.EventType == "point_multiplier" {
		m := extractPointMultiplier(&ev)
		ev.PointMultiplier = &m
	}

	return ev, nil
}