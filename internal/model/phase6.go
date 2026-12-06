// File: internal/model/phase6.go
package model

import "encoding/json"

// ==========================================
// ポイント・ウォレット取引履歴
// ==========================================

type WalletTransaction struct {
	ID           string  `json:"id"`
	UserID       string  `json:"userId"`
	CurrencyType string  `json:"currencyType"`
	AmountDelta  int     `json:"amountDelta"`
	Reason       string  `json:"reason"`
	ReasonLabel  string  `json:"reasonLabel"`
	OrderID      *string `json:"orderId"`
	EventID      *string `json:"eventId"`
	EventTitle   *string `json:"eventTitle"`
	CreatedAt    string  `json:"createdAt"`
}

type PointsSummaryResponse struct {
	Points                int                 `json:"points"`
	Balance               int                 `json:"balance"`
	RewardRatePercent     int                 `json:"rewardRatePercent"`
	ActivePointMultiplier float64             `json:"activePointMultiplier"`
	Items                 []WalletTransaction `json:"items"`
	NextCursor            *string             `json:"nextCursor"`
}

type WalletTransactionListResponse struct {
	Items      []WalletTransaction `json:"items"`
	NextCursor *string             `json:"nextCursor"`
}

// ==========================================
// 新規ユーザー招待（Referrals / Invites）
// ==========================================

type ReferralHistoryItem struct {
	ID                 string  `json:"id"`
	InviteeID          string  `json:"inviteeId"`
	InviteeDisplayName string  `json:"inviteeDisplayName"`
	InviteeAvatarURL   *string `json:"inviteeAvatarUrl"`
	RewardPoints       int     `json:"rewardPoints"`
	RewardGranted      bool    `json:"rewardGranted"`
	CreatedAt          string  `json:"createdAt"`
}

type ReferralSummaryResponse struct {
	InviteCode          string                `json:"inviteCode"`
	InviterRewardPoints int                   `json:"inviterRewardPoints"`
	InviteeRewardPoints int                   `json:"inviteeRewardPoints"`
	InvitedCount        int                   `json:"invitedCount"`
	TotalEarnedPoints   int                   `json:"totalEarnedPoints"`
	Referrals           []ReferralHistoryItem `json:"referrals"`
}

// ==========================================
// イベント（ブラックフライデー等）
// ==========================================

type EventConditions struct {
	PointMultiplier *float64 `json:"pointMultiplier,omitempty"`
	MinItemPrice    *int     `json:"minItemPrice,omitempty"`
	CategoryIDs     []uint32 `json:"categoryIds,omitempty"`
}

type Event struct {
	ID                string           `json:"id"`
	Title             string           `json:"title"`
	EventType         string           `json:"eventType"`
	Description       *string          `json:"description"`
	DiscountRate      *float64         `json:"discountRate"`
	BonusPoints       *int             `json:"bonusPoints"`
	PointMultiplier   *float64         `json:"pointMultiplier"`
	Conditions        *json.RawMessage `json:"conditions"`
	ParsedConditions  *EventConditions `json:"parsedConditions,omitempty"`
	StartsAt          string           `json:"startsAt"`
	EndsAt            string           `json:"endsAt"`
	IsActive          bool             `json:"isActive"`
	IsCurrentlyActive bool             `json:"isCurrentlyActive"`
	CreatedAt         string           `json:"createdAt"`
}

type EventListResponse struct {
	Items []Event `json:"items"`
}

// ==========================================
// 購入プレビュー（見積もり）
// ==========================================

type OrderPreviewRequest struct {
	ItemID              string  `json:"itemId"`
	PaymentMethod       string  `json:"paymentMethod"`
	PointsToUse         *int    `json:"pointsToUse"`
	UsePoints           *int    `json:"usePoints"`
	NegotiationThreadID *string `json:"negotiationThreadId"`
	EventID             *string `json:"eventId"`
}

type OrderPreviewResponse struct {
	ItemID                 string   `json:"itemId"`
	ItemTitle              string   `json:"itemTitle"`
	OriginalPrice          int      `json:"originalPrice"`
	BasePrice              int      `json:"basePrice"`
	PriceSource            string   `json:"priceSource"` // "negotiation" | "seller_sale" | "base"
	IsNegotiatedPrice      bool     `json:"isNegotiatedPrice"`
	IsSellerSaleApplied    bool     `json:"isSellerSaleApplied"`
	SalePrice              *int     `json:"salePrice"`
	SaleEndsAt             *string  `json:"saleEndsAt"`
	AppliedEvent           *Event   `json:"appliedEvent"`
	AppliedMultiplierEvent *Event   `json:"appliedMultiplierEvent"`
	DiscountAmount         int      `json:"discountAmount"`
	AfterDiscountPrice     int      `json:"afterDiscountPrice"`
	AvailablePoints        int      `json:"availablePoints"`
	AvailableBalance       int      `json:"availableBalance"`
	MaxUsablePoints        int      `json:"maxUsablePoints"`
	PointsUsed             int      `json:"pointsUsed"`
	TotalPaidAmount        int      `json:"totalPaidAmount"`
	PlatformFeeRate        float64  `json:"platformFeeRate"`
	PlatformFeeAmount      int      `json:"platformFeeAmount"`
	SellerPayoutAmount     int      `json:"sellerPayoutAmount"`
	BaseRewardPoints       int      `json:"baseRewardPoints"`
	PointMultiplier        float64  `json:"pointMultiplier"`
	ExpectedEarnedPoints   int      `json:"expectedEarnedPoints"`
	CanPurchase            bool     `json:"canPurchase"`
	ValidationWarnings     []string `json:"validationWarnings"`
}