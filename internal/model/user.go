// File: internal/model/user.go
package model

import (
	"encoding/json"
	"fmt"
)

// AuthRecord はログイン検証専用の内部モデル（外部レスポンスには使用しない）。
type AuthRecord struct {
	UserID       string `db:"user_id" json:"-"`
	Email        string `db:"email" json:"-"`
	PasswordHash string `db:"password_hash" json:"-"`
	Role         string `db:"role" json:"-"`
}

type PrivateProfile struct {
	PostalCode           *string          `db:"postal_code" json:"postalCode"`
	Address              *string          `db:"address" json:"address"`
	NotificationSettings *json.RawMessage `db:"notification_settings" json:"notificationSettings"`
	PaymentMethodInfo    *json.RawMessage `db:"payment_method_info" json:"paymentMethodInfo"`
}

type Wallet struct {
	Balance int `db:"balance" json:"balance"`
	Points  int `db:"points" json:"points"`
}

// MeResponse は GET /api/v1/me（および signup / login / profile 更新）のレスポンス。
type MeResponse struct {
	ID             string         `db:"id" json:"id"`
	DisplayName    string         `db:"display_name" json:"displayName"`
	AvatarURL      *string        `db:"avatar_url" json:"avatarUrl"`
	Bio            *string        `db:"bio" json:"bio"`
	InviteCode     string         `db:"invite_code" json:"inviteCode"`
	RatingAvg      float64        `db:"rating_avg" json:"ratingAvg"`
	RatingCount    uint32         `db:"rating_count" json:"ratingCount"`
	Email          string         `db:"email" json:"email"`
	Role           string         `db:"role" json:"role"`
	LastLoginAt    *string        `db:"last_login_at" json:"lastLoginAt"`
	PrivateProfile PrivateProfile `json:"privateProfile"`
	Wallet         Wallet         `json:"wallet"`
	CreatedAt      string         `db:"created_at" json:"createdAt"`
	UpdatedAt      string         `db:"updated_at" json:"updatedAt"`
}

// PublicUserResponse は GET /api/v1/users/:userId の公開プロフィールレスポンス。
type PublicUserResponse struct {
	ID          string  `db:"id" json:"id"`
	DisplayName string  `db:"display_name" json:"displayName"`
	AvatarURL   *string `db:"avatar_url" json:"avatarUrl"`
	Bio         *string `db:"bio" json:"bio"`
	RatingAvg   float64 `db:"rating_avg" json:"ratingAvg"`
	RatingCount uint32  `db:"rating_count" json:"ratingCount"`
	CreatedAt   string  `db:"created_at" json:"createdAt"`
}

type SignupRequest struct {
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	InviteCode  string `json:"inviteCode"`
}

// UnmarshalJSON は inviteCode（camelCase）と invite_code（snake_case）の両方を受け取れるよう後方互換を担保する。
func (r *SignupRequest) UnmarshalJSON(data []byte) error {
	type alias struct {
		DisplayName     string `json:"displayName"`
		Email           string `json:"email"`
		Password        string `json:"password"`
		InviteCode      string `json:"inviteCode"`
		InviteCodeSnake string `json:"invite_code"`
	}
	var aux alias
	if err := json.Unmarshal(data, &aux); err != nil {
		return fmt.Errorf("unmarshal SignupRequest: %w", err)
	}
	r.DisplayName = aux.DisplayName
	r.Email = aux.Email
	r.Password = aux.Password
	if aux.InviteCode != "" {
		r.InviteCode = aux.InviteCode
	} else {
		r.InviteCode = aux.InviteCodeSnake
	}
	return nil
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type UpdateProfileRequest struct {
	DisplayName          Optional[string]          `json:"displayName"`
	AvatarURL            Optional[string]          `json:"avatarUrl"`
	Bio                  Optional[string]          `json:"bio"`
	PostalCode           Optional[string]          `json:"postalCode"`
	Address              Optional[string]          `json:"address"`
	NotificationSettings Optional[json.RawMessage] `json:"notificationSettings"`
	PaymentMethodInfo    Optional[json.RawMessage] `json:"paymentMethodInfo"`
}