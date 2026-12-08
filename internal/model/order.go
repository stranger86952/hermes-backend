// File: internal/model/order.go
package model


type ShippingAddress struct {
	PostalCode string `json:"postalCode"`
	Address    string `json:"address"`
}

type CreateOrderRequest struct {
	ItemID              string           `json:"itemId"`
	PaymentMethod       string           `json:"paymentMethod"`
	PointsToUse         *int             `json:"pointsToUse"`
	NegotiationThreadID *string          `json:"negotiationThreadId"`
	EventID             *string          `json:"eventId"`
	ShippingAddress     *ShippingAddress `json:"shippingAddress"`
}

// ResolvedPointsToUse は指定された利用ポイント数を返す（未指定時は nil）。
func (r CreateOrderRequest) ResolvedPointsToUse() *int {
	return r.PointsToUse
}

type UpdateOrderStatusRequest struct {
	Status string `json:"status"`
}

type CreateReviewRequest struct {
	Rating  int     `json:"rating"`
	Comment *string `json:"comment"`
}

type OrderItemSummary struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	ThumbnailURL *string `json:"thumbnailUrl"`
}

type OrderUserSummary struct {
	ID          string  `json:"id"`
	DisplayName string  `json:"displayName"`
	AvatarURL   *string `json:"avatarUrl"`
}

type ReviewResponse struct {
	ID         string  `db:"id" json:"id"`
	OrderID    string  `db:"order_id" json:"orderId"`
	ReviewerID string  `db:"reviewer_id" json:"reviewerId"`
	RevieweeID string  `db:"reviewee_id" json:"revieweeId"`
	Rating     uint8   `db:"rating" json:"rating"`
	Comment    *string `db:"comment" json:"comment"`
	CreatedAt  string  `db:"created_at" json:"createdAt"`
}

type OrderSummary struct {
	ID                 string           `json:"id"`
	ItemID             string           `json:"itemId"`
	Role               string           `json:"role"`
	AppliedEventID     *string          `json:"appliedEventId"`
	Item               OrderItemSummary `json:"item"`
	Counterparty       OrderUserSummary `json:"counterparty"`
	PaymentMethod      string           `json:"paymentMethod"`
	ItemPrice          int              `json:"itemPrice"`
	DiscountAmount     int              `json:"discountAmount"`
	PointsUsed         int              `json:"pointsUsed"`
	TotalPaidAmount    int              `json:"totalPaidAmount"`
	PlatformFeeRate    float64          `json:"platformFeeRate"`
	PlatformFeeAmount  int              `json:"platformFeeAmount"`
	SellerPayoutAmount int              `json:"sellerPayoutAmount"`
	ShippingStatus     string           `json:"shippingStatus"`
	PurchasedBy        string           `json:"purchasedBy"`
	ShippedAt          *string          `json:"shippedAt"`
	CompletedAt        *string          `json:"completedAt"`
	CreatedAt          string           `json:"createdAt"`
	UpdatedAt          string           `json:"updatedAt"`
}

type OrderListResponse struct {
	Items      []OrderSummary `json:"items"`
	NextCursor *string        `json:"nextCursor"`
}

type OrderDetailResponse struct {
	ID                      string           `json:"id"`
	ItemID                  string           `json:"itemId"`
	BuyerID                 string           `json:"buyerId"`
	SellerID                string           `json:"sellerId"`
	NegotiationThreadID     *string          `json:"negotiationThreadId"`
	AppliedEventID          *string          `json:"appliedEventId"`
	Item                    OrderItemSummary `json:"item"`
	Buyer                   OrderUserSummary `json:"buyer"`
	Seller                  OrderUserSummary `json:"seller"`
	PaymentMethod           string           `json:"paymentMethod"`
	ItemPrice               int              `json:"itemPrice"`
	DiscountAmount          int              `json:"discountAmount"`
	PointsUsed              int              `json:"pointsUsed"`
	TotalPaidAmount         int              `json:"totalPaidAmount"`
	PlatformFeeRate         float64          `json:"platformFeeRate"`
	PlatformFeeAmount       int              `json:"platformFeeAmount"`
	SellerPayoutAmount      int              `json:"sellerPayoutAmount"`
	ExpectedEarnedPoints    int              `json:"expectedEarnedPoints"`
	EarnedPoints            int              `json:"earnedPoints"`
	ShippingStatus          string           `json:"shippingStatus"`
	ShippingAddressSnapshot ShippingAddress  `json:"shippingAddressSnapshot"`
	PurchasedBy             string           `json:"purchasedBy"`
	ShippedAt               *string          `json:"shippedAt"`
	CompletedAt             *string          `json:"completedAt"`
	Reviews                 []ReviewResponse `json:"reviews"`
	HasReviewedByMe         bool             `json:"hasReviewedByMe"`
	CreatedAt               string           `json:"createdAt"`
	UpdatedAt               string           `json:"updatedAt"`
}