// File: internal/model/errors.go
package model

import (
	"bytes"
	"encoding/json"
	"net/http"
)

const (
	ErrCodeInvalidRequest            = "INVALID_REQUEST"
	ErrCodeValidationError           = "VALIDATION_ERROR"
	ErrCodeInvalidFileType           = "INVALID_FILE_TYPE"
	ErrCodeFileTooLarge              = "FILE_TOO_LARGE"
	ErrCodeUnauthorized              = "UNAUTHORIZED"
	ErrCodeInvalidCredentials        = "INVALID_CREDENTIALS"
	ErrCodeForbidden                 = "FORBIDDEN"
	ErrCodeNotFound                  = "NOT_FOUND"
	ErrCodeUserNotFound              = "USER_NOT_FOUND"
	ErrCodeMethodNotAllowed          = "METHOD_NOT_ALLOWED"
	ErrCodeConflict                  = "CONFLICT"
	ErrCodeEmailAlreadyExists        = "EMAIL_ALREADY_EXISTS"
	ErrCodeInvalidInviteCode         = "INVALID_INVITE_CODE"
	ErrCodeSelfInviteNotAllowed      = "SELF_INVITE_NOT_ALLOWED"
	ErrCodeInviteAlreadyApplied      = "INVITE_ALREADY_APPLIED"
	ErrCodeInternalServerError       = "INTERNAL_SERVER_ERROR"
	ErrCodeCategoryNotFound          = "CATEGORY_NOT_FOUND"
	ErrCodeItemNotFound              = "ITEM_NOT_FOUND"
	ErrCodeItemNotAvailable          = "ITEM_NOT_AVAILABLE"
	ErrCodeItemAlreadySold           = "ITEM_ALREADY_SOLD"
	ErrCodeSelfPurchaseNotAllowed    = "SELF_PURCHASE_NOT_ALLOWED"
	ErrCodeInsufficientBalance       = "INSUFFICIENT_BALANCE"
	ErrCodeInsufficientPoints        = "INSUFFICIENT_POINTS"
	ErrCodeOrderNotFound             = "ORDER_NOT_FOUND"
	ErrCodeInvalidOrderStatus        = "INVALID_ORDER_STATUS"
	ErrCodeOrderNotCompleted         = "ORDER_NOT_COMPLETED"
	ErrCodeReviewAlreadyExists       = "REVIEW_ALREADY_EXISTS"
	ErrCodeSelfNegotiationNotAllowed = "SELF_NEGOTIATION_NOT_ALLOWED"
	ErrCodeNegotiationNotFound       = "NEGOTIATION_NOT_FOUND"
	ErrCodeNegotiationNotAgreed      = "NEGOTIATION_NOT_AGREED"
	ErrCodeInvalidNegotiationThread  = "INVALID_NEGOTIATION_THREAD"
	ErrCodeOfferNotFound             = "OFFER_NOT_FOUND"
	ErrCodeOfferNotPending           = "OFFER_NOT_PENDING"
	ErrCodeNotificationNotFound      = "NOTIFICATION_NOT_FOUND"
	ErrCodeEventNotFound             = "EVENT_NOT_FOUND"
	ErrCodeEventNotApplicable        = "EVENT_NOT_APPLICABLE"
	ErrCodeAISessionNotFound         = "AI_SESSION_NOT_FOUND"
	ErrCodeAIUnavailable             = "AI_UNAVAILABLE"
	ErrCodeAIUpstreamError           = "AI_UPSTREAM_ERROR"
	ErrCodeAgentTaskNotFound         = "AGENT_TASK_NOT_FOUND"
	ErrCodeSupportTicketNotFound     = "SUPPORT_TICKET_NOT_FOUND"
	ErrCodeSupportTicketClosed       = "SUPPORT_TICKET_CLOSED"
)

// ErrorResponse は AGENTS.md 準拠の統一エラーレスポンス形式。
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

type ErrorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

// AppError は HTTP ステータスコードとエラーコードを持つアプリケーションエラー。
type AppError struct {
	StatusCode int
	Code       string
	Message    string
	Details    map[string]any
	Err        error
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Message + " (" + e.Err.Error() + ")"
	}
	return e.Code + ": " + e.Message
}

func (e *AppError) Unwrap() error {
	return e.Err
}

func NewAppError(statusCode int, code, message string, details map[string]any) *AppError {
	if details == nil {
		details = map[string]any{}
	}
	return &AppError{
		StatusCode: statusCode,
		Code:       code,
		Message:    message,
		Details:    details,
	}
}

func WrapInternalError(err error) *AppError {
	return &AppError{
		StatusCode: http.StatusInternalServerError,
		Code:       ErrCodeInternalServerError,
		Message:    "サーバー内部でエラーが発生しました。",
		Details:    map[string]any{},
		Err:        err,
	}
}

// Optional は PATCH などの部分更新において「未指定」「null」「値あり」を厳密に区別する型。
type Optional[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Null = true
		return nil
	}
	o.Null = false
	return json.Unmarshal(data, &o.Value)
}