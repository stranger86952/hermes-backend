// File: internal/model/social.go
package model

// ==========================================
// 公開コメント
// ==========================================

type CommentAuthor struct {
	ID          string  `json:"id"`
	DisplayName string  `json:"displayName"`
	AvatarURL   *string `json:"avatarUrl"`
}

type ItemComment struct {
	ID        string        `json:"id"`
	ItemID    string        `json:"itemId"`
	UserID    string        `json:"userId"`
	Body      string        `json:"body"`
	Author    CommentAuthor `json:"author"`
	CreatedAt string        `json:"createdAt"`
}

type ItemCommentListResponse struct {
	Items []ItemComment `json:"items"`
}

type CreateItemCommentRequest struct {
	Body string `json:"body"`
}

// ==========================================
// 二者間交渉・価格オファー
// ==========================================

type NegotiationItemSummary struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	ThumbnailURL *string `json:"thumbnailUrl"`
	BasePrice    int     `json:"basePrice"`
	SaleStatus   string  `json:"saleStatus"`
}

type NegotiationUserSummary struct {
	ID          string  `json:"id"`
	DisplayName string  `json:"displayName"`
	AvatarURL   *string `json:"avatarUrl"`
}

type NegotiationMessage struct {
	ID            string                 `json:"id"`
	ThreadID      string                 `json:"threadId"`
	SenderID      string                 `json:"senderId"`
	SenderType    string                 `json:"senderType"`
	Body          string                 `json:"body"`
	ProposedPrice *int                   `json:"proposedPrice"`
	OfferStatus   *string                `json:"offerStatus"`
	Sender        NegotiationUserSummary `json:"sender"`
	CreatedAt     string                 `json:"createdAt"`
}

type NegotiationThreadSummary struct {
	ID            string                 `json:"id"`
	ItemID        string                 `json:"itemId"`
	BuyerID       string                 `json:"buyerId"`
	SellerID      string                 `json:"sellerId"`
	AgreedPrice   *int                   `json:"agreedPrice"`
	Status        string                 `json:"status"`
	Item          NegotiationItemSummary `json:"item"`
	Counterparty  NegotiationUserSummary `json:"counterparty"`
	LatestMessage *NegotiationMessage    `json:"latestMessage"`
	CreatedAt     string                 `json:"createdAt"`
	UpdatedAt     string                 `json:"updatedAt"`
}

type NegotiationThreadListResponse struct {
	Items []NegotiationThreadSummary `json:"items"`
}

type NegotiationThreadDetail struct {
	ID          string                 `json:"id"`
	ItemID      string                 `json:"itemId"`
	BuyerID     string                 `json:"buyerId"`
	SellerID    string                 `json:"sellerId"`
	AgreedPrice *int                   `json:"agreedPrice"`
	Status      string                 `json:"status"`
	Item        NegotiationItemSummary `json:"item"`
	Buyer       NegotiationUserSummary `json:"buyer"`
	Seller      NegotiationUserSummary `json:"seller"`
	CreatedAt   string                 `json:"createdAt"`
	UpdatedAt   string                 `json:"updatedAt"`
}

type NegotiationMessagesResponse struct {
	Thread NegotiationThreadDetail `json:"thread"`
	Items  []NegotiationMessage    `json:"items"`
}

type CreateNegotiationMessageRequest struct {
	Body          string `json:"body"`
	ProposedPrice *int   `json:"proposedPrice"`
}

type RespondOfferRequest struct {
	Decision string `json:"decision"`
}

type RespondOfferResponse struct {
	Thread  NegotiationThreadDetail `json:"thread"`
	Message NegotiationMessage      `json:"message"`
}

// ==========================================
// いいね・ウィッシュリスト
// ==========================================

type LikeResponse struct {
	ItemID    string `json:"itemId"`
	LikeCount uint32 `json:"likeCount"`
	IsLiked   bool   `json:"isLiked"`
}

type LikeListResponse struct {
	Items []ItemSummary `json:"items"`
}

type WishlistEntry struct {
	ID          string      `json:"id"`
	ItemID      string      `json:"itemId"`
	AddedBy     string      `json:"addedBy"`
	AgentTaskID *string     `json:"agentTaskId"`
	Note        *string     `json:"note"`
	Item        ItemSummary `json:"item"`
	CreatedAt   string      `json:"createdAt"`
}

type WishlistListResponse struct {
	Items []WishlistEntry `json:"items"`
}

type UpsertWishlistRequest struct {
	ItemID string  `json:"itemId"`
	Note   *string `json:"note"`
}

// ==========================================
// 通知
// ==========================================

type Notification struct {
	ID               string  `db:"id" json:"id"`
	UserID           string  `db:"user_id" json:"userId"`
	NotificationType string  `db:"notification_type" json:"notificationType"`
	Title            string  `db:"title" json:"title"`
	Body             string  `db:"body" json:"body"`
	LinkURL          *string `db:"link_url" json:"linkUrl"`
	IsRead           bool    `db:"is_read" json:"isRead"`
	CreatedAt        string  `db:"created_at" json:"createdAt"`
}

type NotificationListResponse struct {
	Items       []Notification `json:"items"`
	UnreadCount int            `json:"unreadCount"`
}

type NotificationReadResponse struct {
	OK           bool          `json:"ok"`
	Notification *Notification `json:"notification,omitempty"`
	UnreadCount  int           `json:"unreadCount"`
}