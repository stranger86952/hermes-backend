// File: internal/repository/user_repository.go
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
)

const mysqlErrDuplicateEntry uint16 = 1062

var (
	ErrUserNotFound          = errors.New("user not found")
	ErrEmailAlreadyExists    = errors.New("email already exists")
	ErrInviteCodeConflict    = errors.New("invite code conflict")
	ErrInvalidInviteCode     = errors.New("invalid invite code")
	ErrSelfInviteNotAllowed  = errors.New("self invite not allowed")
	ErrInviteAlreadyApplied  = errors.New("invite already applied")
)

type CreateUserParams struct {
	UserID            string
	DisplayName       string
	InviteCode        string
	AppliedInviteCode string
	Email             string
	PasswordHash      string
	Role              string
	InitialBalance    int
	InitialPoints     int
	Now               time.Time
}

type UpdateProfileParams struct {
	DisplayName          model.Optional[string]
	AvatarURL            model.Optional[string]
	Bio                  model.Optional[string]
	PostalCode           model.Optional[string]
	Address              model.Optional[string]
	NotificationSettings model.Optional[json.RawMessage]
	PaymentMethodInfo    model.Optional[json.RawMessage]
}

type UserRepository struct {
	db *sql.DB
}

func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) CreateUserWithDefaults(ctx context.Context, p CreateUserParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	appliedCode := strings.ToUpper(strings.TrimSpace(p.AppliedInviteCode))
	var inviterID string
	if appliedCode != "" {
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id FROM users WHERE invite_code = ? FOR UPDATE`,
			appliedCode,
		).Scan(&inviterID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalidInviteCode
			}
			return fmt.Errorf("lookup inviter by invite_code: %w", err)
		}
		if inviterID == p.UserID {
			return ErrSelfInviteNotAllowed
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO users (id, display_name, invite_code) VALUES (?, ?, ?)`,
		p.UserID, p.DisplayName, p.InviteCode,
	); err != nil {
		if isMySQLDuplicateErr(err) {
			return ErrInviteCodeConflict
		}
		return fmt.Errorf("insert users: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO user_auths (user_id, email, password_hash, role, last_login_at) VALUES (?, ?, ?, ?, ?)`,
		p.UserID, p.Email, p.PasswordHash, p.Role, p.Now.UTC(),
	); err != nil {
		if isMySQLDuplicateErr(err) {
			return ErrEmailAlreadyExists
		}
		return fmt.Errorf("insert user_auths: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO user_private_profiles (user_id) VALUES (?)`,
		p.UserID,
	); err != nil {
		return fmt.Errorf("insert user_private_profiles: %w", err)
	}

	inviteePoints := p.InitialPoints
	if inviterID != "" {
		inviteePoints += InviteRewardPoints
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO user_wallets (user_id, balance, points) VALUES (?, ?, ?)`,
		p.UserID, p.InitialBalance, inviteePoints,
	); err != nil {
		return fmt.Errorf("insert user_wallets: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO user_ai_settings (user_id) VALUES (?)`,
		p.UserID,
	); err != nil {
		return fmt.Errorf("insert user_ai_settings: %w", err)
	}

	// 招待コード適用時のトランザクション処理（招待成立保存＋双方ポイント付与＋履歴記録＋通知作成）
	if inviterID != "" {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO invitations (id, inviter_id, invitee_id, event_id, reward_granted)
			 VALUES (?, ?, ?, NULL, 1)`,
			uuid.NewString(), inviterID, p.UserID,
		); err != nil {
			if isMySQLDuplicateErr(err) {
				return ErrInviteAlreadyApplied
			}
			return fmt.Errorf("insert invitations: %w", err)
		}

		var inviterPoints int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT points FROM user_wallets WHERE user_id = ? FOR UPDATE`,
			inviterID,
		).Scan(&inviterPoints); err != nil {
			return fmt.Errorf("lock inviter wallet: %w", err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE user_wallets SET points = points + ? WHERE user_id = ?`,
			InviteRewardPoints, inviterID,
		); err != nil {
			return fmt.Errorf("credit inviter points: %w", err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason)
			 VALUES (?, ?, 'points', ?, 'invite_reward')`,
			uuid.NewString(), inviterID, InviteRewardPoints,
		); err != nil {
			return fmt.Errorf("insert inviter wallet_transaction: %w", err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason)
			 VALUES (?, ?, 'points', ?, 'invite_bonus')`,
			uuid.NewString(), p.UserID, InviteRewardPoints,
		); err != nil {
			return fmt.Errorf("insert invitee wallet_transaction: %w", err)
		}

		// 招待した側への通知
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO notifications (id, user_id, notification_type, title, body, link_url, is_read)
			 VALUES (?, ?, 'invite_reward', ?, ?, '/mypage', 0)`,
			uuid.NewString(),
			inviterID,
			"友達招待特典ポイントを獲得しました",
			fmt.Sprintf("「%s」さんがあなたの招待コードで登録し、%dptを獲得しました。", p.DisplayName, InviteRewardPoints),
		); err != nil {
			return fmt.Errorf("insert inviter notification: %w", err)
		}

		// 招待された側へのポイント付与通知
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO notifications (id, user_id, notification_type, title, body, link_url, is_read)
			 VALUES (?, ?, 'points_earned', ?, ?, '/mypage', 0)`,
			uuid.NewString(),
			p.UserID,
			"招待コード登録特典ポイントを獲得しました",
			fmt.Sprintf("招待コードの適用により、特典ポイント %dpt が付与されました。", InviteRewardPoints),
		); err != nil {
			return fmt.Errorf("insert invitee notification: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (r *UserRepository) FindAuthByEmail(ctx context.Context, email string) (*model.AuthRecord, error) {
	const query = `
		SELECT user_id, email, password_hash, role
		FROM user_auths
		WHERE email = ?
	`
	var rec model.AuthRecord
	err := r.db.QueryRowContext(ctx, query, email).Scan(
		&rec.UserID,
		&rec.Email,
		&rec.PasswordHash,
		&rec.Role,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("query user_auths by email: %w", err)
	}
	return &rec, nil
}

func (r *UserRepository) UpdateLastLoginAt(ctx context.Context, userID string, at time.Time) error {
	if _, err := r.db.ExecContext(
		ctx,
		`UPDATE user_auths SET last_login_at = ? WHERE user_id = ?`,
		at.UTC(), userID,
	); err != nil {
		return fmt.Errorf("update last_login_at: %w", err)
	}
	return nil
}

func (r *UserRepository) FindMeByID(ctx context.Context, userID string) (*model.MeResponse, error) {
	const query = `
		SELECT
			u.id,
			u.display_name,
			u.avatar_url,
			u.bio,
			u.invite_code,
			u.rating_avg,
			u.rating_count,
			u.created_at,
			u.updated_at,
			ua.email,
			ua.role,
			ua.last_login_at,
			upp.postal_code,
			upp.address,
			upp.notification_settings,
			upp.payment_method_info,
			COALESCE(uw.balance, 0),
			COALESCE(uw.points, 0)
		FROM users u
		INNER JOIN user_auths ua ON ua.user_id = u.id
		LEFT JOIN user_private_profiles upp ON upp.user_id = u.id
		LEFT JOIN user_wallets uw ON uw.user_id = u.id
		WHERE u.id = ?
	`
	var (
		res          model.MeResponse
		avatarURL    sql.NullString
		bio          sql.NullString
		ratingAvgRaw []byte
		createdAt    time.Time
		updatedAt    time.Time
		lastLoginAt  sql.NullTime
		postalCode   sql.NullString
		address      sql.NullString
		notifJSON    sql.NullString
		paymentJSON  sql.NullString
	)

	err := r.db.QueryRowContext(ctx, query, userID).Scan(
		&res.ID,
		&res.DisplayName,
		&avatarURL,
		&bio,
		&res.InviteCode,
		&ratingAvgRaw,
		&res.RatingCount,
		&createdAt,
		&updatedAt,
		&res.Email,
		&res.Role,
		&lastLoginAt,
		&postalCode,
		&address,
		&notifJSON,
		&paymentJSON,
		&res.Wallet.Balance,
		&res.Wallet.Points,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("query me by id: %w", err)
	}

	ratingAvg, err := parseDecimalBytes(ratingAvgRaw)
	if err != nil {
		return nil, fmt.Errorf("parse rating_avg: %w", err)
	}

	res.AvatarURL = nullStringToPtr(avatarURL)
	res.Bio = nullStringToPtr(bio)
	res.RatingAvg = ratingAvg
	res.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	res.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	if lastLoginAt.Valid {
		s := lastLoginAt.Time.UTC().Format(time.RFC3339)
		res.LastLoginAt = &s
	}

	res.PrivateProfile = model.PrivateProfile{
		PostalCode:           nullStringToPtr(postalCode),
		Address:              nullStringToPtr(address),
		NotificationSettings: nullJSONToPtr(notifJSON),
		PaymentMethodInfo:    nullJSONToPtr(paymentJSON),
	}

	return &res, nil
}

func (r *UserRepository) UpdateProfile(ctx context.Context, userID string, p UpdateProfileParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var existingID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id = ? FOR UPDATE`, userID).Scan(&existingID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lock user row: %w", err)
	}

	userSet := make([]string, 0, 3)
	userArgs := make([]any, 0, 4)

	if p.DisplayName.Set {
		userSet = append(userSet, "display_name = ?")
		userArgs = append(userArgs, p.DisplayName.Value)
	}
	if p.AvatarURL.Set {
		userSet = append(userSet, "avatar_url = ?")
		if p.AvatarURL.Null {
			userArgs = append(userArgs, nil)
		} else {
			userArgs = append(userArgs, p.AvatarURL.Value)
		}
	}
	if p.Bio.Set {
		userSet = append(userSet, "bio = ?")
		if p.Bio.Null {
			userArgs = append(userArgs, nil)
		} else {
			userArgs = append(userArgs, p.Bio.Value)
		}
	}

	if len(userSet) > 0 {
		userArgs = append(userArgs, userID)
		query := "UPDATE users SET " + strings.Join(userSet, ", ") + " WHERE id = ?"
		if _, err := tx.ExecContext(ctx, query, userArgs...); err != nil {
			return fmt.Errorf("update users: %w", err)
		}
	}

	privSet := make([]string, 0, 4)
	privArgs := make([]any, 0, 5)

	if p.PostalCode.Set {
		privSet = append(privSet, "postal_code = ?")
		if p.PostalCode.Null {
			privArgs = append(privArgs, nil)
		} else {
			privArgs = append(privArgs, p.PostalCode.Value)
		}
	}
	if p.Address.Set {
		privSet = append(privSet, "address = ?")
		if p.Address.Null {
			privArgs = append(privArgs, nil)
		} else {
			privArgs = append(privArgs, p.Address.Value)
		}
	}
	if p.NotificationSettings.Set {
		privSet = append(privSet, "notification_settings = ?")
		if p.NotificationSettings.Null {
			privArgs = append(privArgs, nil)
		} else {
			privArgs = append(privArgs, string(p.NotificationSettings.Value))
		}
	}
	if p.PaymentMethodInfo.Set {
		privSet = append(privSet, "payment_method_info = ?")
		if p.PaymentMethodInfo.Null {
			privArgs = append(privArgs, nil)
		} else {
			privArgs = append(privArgs, string(p.PaymentMethodInfo.Value))
		}
	}

	if len(privSet) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO user_private_profiles (user_id) VALUES (?)`, userID); err != nil {
			return fmt.Errorf("ensure user_private_profiles: %w", err)
		}
		privArgs = append(privArgs, userID)
		query := "UPDATE user_private_profiles SET " + strings.Join(privSet, ", ") + " WHERE user_id = ?"
		if _, err := tx.ExecContext(ctx, query, privArgs...); err != nil {
			return fmt.Errorf("update user_private_profiles: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (r *UserRepository) FindPublicByID(ctx context.Context, userID string) (*model.PublicUserResponse, error) {
	const query = `
		SELECT id, display_name, avatar_url, bio, rating_avg, rating_count, created_at
		FROM users
		WHERE id = ?
	`
	var (
		res          model.PublicUserResponse
		avatarURL    sql.NullString
		bio          sql.NullString
		ratingAvgRaw []byte
		createdAt    time.Time
	)

	err := r.db.QueryRowContext(ctx, query, userID).Scan(
		&res.ID,
		&res.DisplayName,
		&avatarURL,
		&bio,
		&ratingAvgRaw,
		&res.RatingCount,
		&createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("query public user by id: %w", err)
	}

	ratingAvg, err := parseDecimalBytes(ratingAvgRaw)
	if err != nil {
		return nil, fmt.Errorf("parse rating_avg: %w", err)
	}

	res.AvatarURL = nullStringToPtr(avatarURL)
	res.Bio = nullStringToPtr(bio)
	res.RatingAvg = ratingAvg
	res.CreatedAt = createdAt.UTC().Format(time.RFC3339)

	return &res, nil
}

func isMySQLDuplicateErr(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == mysqlErrDuplicateEntry
}

func parseDecimalBytes(b []byte) (float64, error) {
	if len(b) == 0 {
		return 0, nil
	}
	return strconv.ParseFloat(string(b), 64)
}

func nullStringToPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}

func nullJSONToPtr(ns sql.NullString) *json.RawMessage {
	if !ns.Valid {
		return nil
	}
	trimmed := strings.TrimSpace(ns.String)
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	raw := json.RawMessage(trimmed)
	if !json.Valid(raw) {
		return nil
	}
	return &raw
}