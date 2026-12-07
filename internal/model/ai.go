// File: internal/model/ai.go
package model

// ==========================================
// AI設定（user_ai_settings）
// ==========================================

type AISettings struct {
	UserID               string  `db:"user_id" json:"userId"`
	CustomInstructions   *string `db:"custom_instructions" json:"customInstructions"`
	DefaultCompareObject string  `db:"default_compare_object" json:"defaultCompareObject"`
	AllowAutoWishlist    bool    `db:"allow_auto_wishlist" json:"allowAutoWishlist"`
	AllowAutoNegotiation bool    `db:"allow_auto_negotiation" json:"allowAutoNegotiation"`
	AllowAutoPurchase    bool    `db:"allow_auto_purchase" json:"allowAutoPurchase"`
	MaxAutoPurchasePrice int     `db:"max_auto_purchase_price" json:"maxAutoPurchasePrice"`
	UpdatedAt            string  `db:"updated_at" json:"updatedAt"`
}

type UpdateAISettingsRequest struct {
	CustomInstructions   Optional[string] `json:"customInstructions"`
	DefaultCompareObject Optional[string] `json:"defaultCompareObject"`
	AllowAutoWishlist    Optional[bool]   `json:"allowAutoWishlist"`
	AllowAutoNegotiation Optional[bool]   `json:"allowAutoNegotiation"`
	AllowAutoPurchase    Optional[bool]   `json:"allowAutoPurchase"`
	MaxAutoPurchasePrice Optional[int]    `json:"maxAutoPurchasePrice"`
}

// ==========================================
// AIチャットセッション・履歴（ai_sessions / ai_messages）
// ==========================================

type AISession struct {
	ID        string  `db:"id" json:"id"`
	Title     *string `db:"title" json:"title"`
	CreatedAt string  `db:"created_at" json:"createdAt"`
	UpdatedAt string  `db:"updated_at" json:"updatedAt"`
}

type AISessionListResponse struct {
	Items []AISession `json:"items"`
}

type AIToolCallRecord struct {
	Name   string         `json:"name"`
	Args   map[string]any `json:"args"`
	Result map[string]any `json:"result,omitempty"`
}

type UIAction struct {
	Type          string         `json:"type"`
	ExecutionMode string         `json:"executionMode"`
	Announcement  string         `json:"announcement,omitempty"`
	Payload       map[string]any `json:"payload"`
}

type AIMessage struct {
	ID                string             `db:"id" json:"id"`
	SessionID         string             `db:"session_id" json:"sessionId"`
	Role              string             `db:"role" json:"role"`
	Content           string             `db:"content" json:"content"`
	AttachedImageURLs []string           `json:"attachedImageUrls"`
	ToolCalls         []AIToolCallRecord `json:"toolCalls"`
	UIActions         []UIAction         `json:"uiActions"`
	CreatedAt         string             `db:"created_at" json:"createdAt"`
}

type AIMessageListResponse struct {
	Session AISession   `json:"session"`
	Items   []AIMessage `json:"items"`
}

// ==========================================
// AI単一窓口チャット（POST /api/v1/ai/chat）
// ==========================================

type AIChatRequest struct {
	SessionID   *string  `json:"sessionId"`
	Message     string   `json:"message"`
	ImageUrls   []string `json:"imageUrls"`
	CurrentPath string   `json:"currentPath"`
}

type AIChatResponse struct {
	SessionID string     `json:"sessionId"`
	Message   string     `json:"message"`
	UIActions []UIAction `json:"uiActions"`
}

// ==========================================
// 出品時AIサイズ推定（POST /api/v1/ai/estimate-size）
// ==========================================

type EstimateSizeRequest struct {
	ImageUrls   []string `json:"imageUrls"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	CategoryID  *uint32  `json:"categoryId"`
}

type EstimateSizeResponse struct {
	WidthMM              float64 `json:"widthMm"`
	DepthMM              float64 `json:"depthMm"`
	HeightMM             float64 `json:"heightMm"`
	WeightG              *int    `json:"weightG"`
	SizeLabel            *string `json:"sizeLabel"`
	Confidence           string  `json:"confidence"`
	Reasoning            string  `json:"reasoning"`
	SuggestedTitle       string  `json:"suggestedTitle"`
	SuggestedDescription string  `json:"suggestedDescription"`
	ObjectBBoxes         []EstimateObjectBBox `json:"objectBboxes"`
}

// EstimateObjectBBox は画像内の商品本体の範囲 (0-1000 正規化座標、
// 左上が原点)。サイズ推定が「画像のどの部分」を測ったかを表し、
// item_images.object_bbox へ保存されて推定UIの範囲表示に使われる。
type EstimateObjectBBox struct {
	ImageIndex int `json:"imageIndex"`
	XMin       int `json:"xMin"`
	YMin       int `json:"yMin"`
	XMax       int `json:"xMax"`
	YMax       int `json:"yMax"`
}