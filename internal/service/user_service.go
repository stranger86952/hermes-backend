// File: internal/service/user_service.go
package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

type UserService struct {
	userRepo *repository.UserRepository
}

func NewUserService(userRepo *repository.UserRepository) *UserService {
	return &UserService{userRepo: userRepo}
}

func (s *UserService) GetMe(ctx context.Context, userID string) (*model.MeResponse, error) {
	me, err := s.userRepo.FindMeByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return me, nil
}

func (s *UserService) UpdateMyProfile(ctx context.Context, userID string, req model.UpdateProfileRequest) (*model.MeResponse, error) {
	fieldErrors := map[string]any{}
	params := repository.UpdateProfileParams{}

	if req.DisplayName.Set {
		if req.DisplayName.Null {
			fieldErrors["displayName"] = "表示名はnullにできません。"
		} else {
			v := strings.TrimSpace(req.DisplayName.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 100 {
				fieldErrors["displayName"] = "表示名は1文字以上100文字以内で入力してください。"
			} else {
				params.DisplayName = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.AvatarURL.Set {
		if req.AvatarURL.Null || strings.TrimSpace(req.AvatarURL.Value) == "" {
			params.AvatarURL = model.Optional[string]{Set: true, Null: true}
		} else {
			v := strings.TrimSpace(req.AvatarURL.Value)
			if len(v) > 2048 || !isSafeImageURL(v) {
				fieldErrors["avatarUrl"] = "avatarUrlは http://, https://, または / で始まる有効なURLを指定してください。"
			} else {
				params.AvatarURL = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.Bio.Set {
		if req.Bio.Null {
			params.Bio = model.Optional[string]{Set: true, Null: true}
		} else {
			v := strings.TrimSpace(req.Bio.Value)
			if utf8.RuneCountInString(v) > 1000 {
				fieldErrors["bio"] = "自己紹介は1000文字以内で入力してください。"
			} else {
				params.Bio = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.PostalCode.Set {
		if req.PostalCode.Null || strings.TrimSpace(req.PostalCode.Value) == "" {
			params.PostalCode = model.Optional[string]{Set: true, Null: true}
		} else {
			v := strings.TrimSpace(req.PostalCode.Value)
			if utf8.RuneCountInString(v) > 16 {
				fieldErrors["postalCode"] = "郵便番号は16文字以内で入力してください。"
			} else {
				params.PostalCode = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.Address.Set {
		if req.Address.Null || strings.TrimSpace(req.Address.Value) == "" {
			params.Address = model.Optional[string]{Set: true, Null: true}
		} else {
			v := strings.TrimSpace(req.Address.Value)
			if utf8.RuneCountInString(v) > 500 {
				fieldErrors["address"] = "住所は500文字以内で入力してください。"
			} else {
				params.Address = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.NotificationSettings.Set {
		if req.NotificationSettings.Null {
			params.NotificationSettings = model.Optional[json.RawMessage]{Set: true, Null: true}
		} else if !isJSONObject(req.NotificationSettings.Value) {
			fieldErrors["notificationSettings"] = "notificationSettingsはJSONオブジェクトまたはnullで指定してください。"
		} else {
			params.NotificationSettings = model.Optional[json.RawMessage]{Set: true, Value: req.NotificationSettings.Value}
		}
	}

	if req.PaymentMethodInfo.Set {
		if req.PaymentMethodInfo.Null {
			params.PaymentMethodInfo = model.Optional[json.RawMessage]{Set: true, Null: true}
		} else if !isJSONObject(req.PaymentMethodInfo.Value) {
			fieldErrors["paymentMethodInfo"] = "paymentMethodInfoはJSONオブジェクトまたはnullで指定してください。"
		} else {
			params.PaymentMethodInfo = model.Optional[json.RawMessage]{Set: true, Value: req.PaymentMethodInfo.Value}
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"入力内容を確認してください。",
			fieldErrors,
		)
	}

	if err := s.userRepo.UpdateProfile(ctx, userID, params); err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	return s.GetMe(ctx, userID)
}

func (s *UserService) GetPublicUser(ctx context.Context, userID string) (*model.PublicUserResponse, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
	}
	user, err := s.userRepo.FindPublicByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return user, nil
}

func isSafeImageURL(u string) bool {
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "/")
}

func isJSONObject(raw json.RawMessage) bool {
	if !json.Valid(raw) {
		return false
	}
	var obj map[string]any
	return json.Unmarshal(raw, &obj) == nil && obj != nil
}