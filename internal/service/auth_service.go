// File: internal/service/auth_service.go
package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	initialWalletBalance  = 50000
	initialWalletPoints   = 0
	defaultUserRole       = "user"
	inviteCodeLength      = 10
	inviteCodeAlphabet    = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	maxInviteCodeAttempts = 5
)

type AuthService struct {
	userRepo *repository.UserRepository
}

func NewAuthService(userRepo *repository.UserRepository) *AuthService {
	return &AuthService{userRepo: userRepo}
}

func (s *AuthService) Signup(ctx context.Context, req model.SignupRequest) (*model.MeResponse, error) {
	displayName := strings.TrimSpace(req.DisplayName)
	email := normalizeEmail(req.Email)
	password := req.Password
	appliedInviteCode := strings.ToUpper(strings.TrimSpace(req.InviteCode))

	fieldErrors := map[string]any{}
	if n := utf8.RuneCountInString(displayName); n == 0 || n > 100 {
		fieldErrors["displayName"] = "表示名は1文字以上100文字以内で入力してください。"
	}
	if !isValidEmail(email) {
		fieldErrors["email"] = "有効なメールアドレスを入力してください。"
	}
	if utf8.RuneCountInString(password) < 8 || len([]byte(password)) > 72 {
		fieldErrors["password"] = "パスワードは8文字以上（72バイト以内）で入力してください。"
	}
	if utf8.RuneCountInString(appliedInviteCode) > 32 {
		fieldErrors["inviteCode"] = "招待コードは32文字以内で入力してください。"
	}
	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"入力内容を確認してください。",
			fieldErrors,
		)
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, model.WrapInternalError(fmt.Errorf("bcrypt hash: %w", err))
	}

	userID := uuid.NewString()
	now := time.Now().UTC()

	var createErr error
	for range maxInviteCodeAttempts {
		generatedInviteCode, genErr := generateInviteCode(inviteCodeLength)
		if genErr != nil {
			return nil, model.WrapInternalError(genErr)
		}

		createErr = s.userRepo.CreateUserWithDefaults(ctx, repository.CreateUserParams{
			UserID:            userID,
			DisplayName:       displayName,
			InviteCode:        generatedInviteCode,
			AppliedInviteCode: appliedInviteCode,
			Email:             email,
			PasswordHash:      string(hashBytes),
			Role:              defaultUserRole,
			InitialBalance:    initialWalletBalance,
			InitialPoints:     initialWalletPoints,
			Now:               now,
		})
		if createErr == nil {
			break
		}
		if errors.Is(createErr, repository.ErrInviteCodeConflict) {
			continue
		}
		if errors.Is(createErr, repository.ErrEmailAlreadyExists) {
			return nil, model.NewAppError(
				http.StatusConflict,
				model.ErrCodeEmailAlreadyExists,
				"このメールアドレスは既に登録されています。",
				map[string]any{"email": "already exists"},
			)
		}
		if errors.Is(createErr, repository.ErrInvalidInviteCode) {
			return nil, model.NewAppError(
				http.StatusBadRequest,
				model.ErrCodeInvalidInviteCode,
				"入力された招待コードが見つかりません。",
				map[string]any{"inviteCode": "invalid invite code"},
			)
		}
		if errors.Is(createErr, repository.ErrSelfInviteNotAllowed) {
			return nil, model.NewAppError(
				http.StatusBadRequest,
				model.ErrCodeSelfInviteNotAllowed,
				"自分自身の招待コードは使用できません。",
				map[string]any{"inviteCode": "self invite not allowed"},
			)
		}
		if errors.Is(createErr, repository.ErrInviteAlreadyApplied) {
			return nil, model.NewAppError(
				http.StatusConflict,
				model.ErrCodeInviteAlreadyApplied,
				"招待コードは既に適用されています。",
				map[string]any{"inviteCode": "already applied"},
			)
		}
		return nil, model.WrapInternalError(createErr)
	}
	if createErr != nil {
		return nil, model.WrapInternalError(createErr)
	}

	me, err := s.userRepo.FindMeByID(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return me, nil
}

func (s *AuthService) Login(ctx context.Context, req model.LoginRequest) (*model.MeResponse, error) {
	email := normalizeEmail(req.Email)
	password := req.Password

	fieldErrors := map[string]any{}
	if email == "" {
		fieldErrors["email"] = "メールアドレスを入力してください。"
	}
	if password == "" {
		fieldErrors["password"] = "パスワードを入力してください。"
	}
	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"入力内容を確認してください。",
			fieldErrors,
		)
	}

	authRec, err := s.userRepo.FindAuthByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, model.NewAppError(
				http.StatusUnauthorized,
				model.ErrCodeInvalidCredentials,
				"メールアドレスまたはパスワードが正しくありません。",
				nil,
			)
		}
		return nil, model.WrapInternalError(err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(authRec.PasswordHash), []byte(password)); err != nil {
		return nil, model.NewAppError(
			http.StatusUnauthorized,
			model.ErrCodeInvalidCredentials,
			"メールアドレスまたはパスワードが正しくありません。",
			nil,
		)
	}

	if err := s.userRepo.UpdateLastLoginAt(ctx, authRec.UserID, time.Now().UTC()); err != nil {
		return nil, model.WrapInternalError(err)
	}

	me, err := s.userRepo.FindMeByID(ctx, authRec.UserID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return me, nil
}

func normalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func isValidEmail(email string) bool {
	if email == "" || len(email) > 255 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return false
	}
	parts := strings.Split(email, "@")
	return len(parts) == 2 && parts[0] != "" && strings.Contains(parts[1], ".")
}

func generateInviteCode(length int) (string, error) {
	max := big.NewInt(int64(len(inviteCodeAlphabet)))
	b := make([]byte, length)
	for i := range length {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate random invite code: %w", err)
		}
		b[i] = inviteCodeAlphabet[n.Int64()]
	}
	return string(b), nil
}
