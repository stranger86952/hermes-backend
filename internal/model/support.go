// File: internal/model/support.go
package model

import (
	"encoding/json"
	"fmt"
)

// ==========================================
// 運営への連絡（support_tickets / support_messages）
// ==========================================

type SupportTicketSummary struct {
	ID                   string  `json:"id"`
	UserID               string  `json:"userId"`
	Category             string  `json:"category"` // bug | transaction | report_item | other
	Subject              string  `json:"subject"`
	Status               string  `json:"status"` // open | in_progress | resolved | closed
	RelatedItemID        *string `json:"relatedItemId"`
	RelatedItemTitle     *string `json:"relatedItemTitle"`
	RelatedOrderID       *string `json:"relatedOrderId"`
	MessageCount         int     `json:"messageCount"`
	LatestMessagePreview *string `json:"latestMessagePreview"`
	CreatedAt            string  `json:"createdAt"`
	UpdatedAt            string  `json:"updatedAt"`
}

type SupportMessage struct {
	ID                string  `json:"id"`
	TicketID          string  `json:"ticketId"`
	SenderID          *string `json:"senderId"`
	SenderRole        string  `json:"senderRole"` // user | admin
	SenderDisplayName *string `json:"senderDisplayName"`
	Body              string  `json:"body"`
	CreatedAt         string  `json:"createdAt"`
}

type SupportTicketDetail struct {
	ID               string           `json:"id"`
	UserID           string           `json:"userId"`
	Category         string           `json:"category"`
	Subject          string           `json:"subject"`
	Status           string           `json:"status"`
	RelatedItemID    *string          `json:"relatedItemId"`
	RelatedItemTitle *string          `json:"relatedItemTitle"`
	RelatedOrderID   *string          `json:"relatedOrderId"`
	Messages         []SupportMessage `json:"messages"`
	CreatedAt        string           `json:"createdAt"`
	UpdatedAt        string           `json:"updatedAt"`
}

type SupportTicketListResponse struct {
	Items      []SupportTicketSummary `json:"items"`
	NextCursor *string                `json:"nextCursor"`
}

type SupportMessagesResponse struct {
	Ticket SupportTicketSummary `json:"ticket"`
	Items  []SupportMessage     `json:"items"`
}

type CreateSupportTicketRequest struct {
	Category       string  `json:"category"`
	Subject        string  `json:"subject"`
	Body           string  `json:"body"`
	RelatedItemID  *string `json:"relatedItemId"`
	RelatedOrderID *string `json:"relatedOrderId"`
}

// UnmarshalJSON は itemId / orderId の省略表記も relatedItemId / relatedOrderId として受け入れる。
func (r *CreateSupportTicketRequest) UnmarshalJSON(data []byte) error {
	type alias struct {
		Category       string  `json:"category"`
		Subject        string  `json:"subject"`
		Body           string  `json:"body"`
		RelatedItemID  *string `json:"relatedItemId"`
		ItemID         *string `json:"itemId"`
		RelatedOrderID *string `json:"relatedOrderId"`
		OrderID        *string `json:"orderId"`
	}
	var aux alias
	if err := json.Unmarshal(data, &aux); err != nil {
		return fmt.Errorf("unmarshal CreateSupportTicketRequest: %w", err)
	}
	r.Category = aux.Category
	r.Subject = aux.Subject
	r.Body = aux.Body
	if aux.RelatedItemID != nil {
		r.RelatedItemID = aux.RelatedItemID
	} else if aux.ItemID != nil {
		r.RelatedItemID = aux.ItemID
	}
	if aux.RelatedOrderID != nil {
		r.RelatedOrderID = aux.RelatedOrderID
	} else if aux.OrderID != nil {
		r.RelatedOrderID = aux.OrderID
	}
	return nil
}

type CreateSupportMessageRequest struct {
	Body string `json:"body"`
}