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

	"github.com/stranger86952/hermes-backend/internal/model"
)

const mysqlErrDuplicateEntry uint16 = 1062

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrEmailAlreadyExists = errors.New("email already exists")
	ErrInviteCodeConflict = errors.New("invite code conflict")
)

type CreateUserParams struct {
	UserID         string
	DisplayName    string
	InviteCode     string
	Email          string
	PasswordHash   string
	Role           string
	InitialBalance int
	InitialPoints  int
	Now            time.Time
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

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO user_wallets (user_id, balance, points) VALUES (?, ?, ?)`,
		p.UserID, p.InitialBalance, p.InitialPoints,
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