// File: internal/model/agent.go
package model

// ==========================================
// 検索リインデックス
// ==========================================

type ReindexResponse struct {
	Processed      int    `json:"processed"`
	Succeeded      int    `json:"succeeded"`
	Failed         int    `json:"failed"`
	EmbeddingModel string `json:"embeddingModel"`
}

// ==========================================
// 自律エージェント（agent_tasks / agent_execution_logs）
// ==========================================

type AgentFilterConditions struct {
	CategoryID  *uint32  `json:"categoryId,omitempty"`
	MinPrice    *int     `json:"minPrice,omitempty"`
	MaxPrice    *int     `json:"maxPrice,omitempty"`
	MaxWidthMM  *float64 `json:"maxWidthMm,omitempty"`
	MaxDepthMM  *float64 `json:"maxDepthMm,omitempty"`
	MaxHeightMM *float64 `json:"maxHeightMm,omitempty"`
}

type AgentActionTaken struct {
	ActionType string  `json:"actionType"` // notify | add_wishlist | negotiate | auto_buy | skip_buy | skip_negotiate | skip_wishlist
	ItemID     string  `json:"itemId"`
	ItemTitle  string  `json:"itemTitle,omitempty"`
	Price      *int    `json:"price,omitempty"`
	OrderID    *string `json:"orderId,omitempty"`
	ThreadID   *string `json:"threadId,omitempty"`
	Detail     string  `json:"detail"`
}

type AgentExecutionLog struct {
	ID             string             `json:"id"`
	AgentTaskID    string             `json:"agentTaskId"`
	Status         string             `json:"status"` // success | no_match | partial | skipped | error
	MatchedItemIDs []string           `json:"matchedItemIds"`
	ActionsTaken   []AgentActionTaken `json:"actionsTaken"`
	Summary        string             `json:"summary"`
	ExecutedAt     string             `json:"executedAt"`
}

type AgentTaskLatestLogSummary struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	MatchedCount int    `json:"matchedCount"`
	Summary      string `json:"summary"`
	ExecutedAt   string `json:"executedAt"`
}

type AgentTask struct {
	ID                     string                     `json:"id"`
	UserID                 string                     `json:"userId"`
	Name                   string                     `json:"name"`
	SearchQuery            string                     `json:"searchQuery"`
	FilterConditions       AgentFilterConditions      `json:"filterConditions"`
	ActionMode             string                     `json:"actionMode"` // notify_only | add_wishlist | negotiate | auto_buy
	TargetNegotiationPrice *int                       `json:"targetNegotiationPrice"`
	IntervalMinutes        int                        `json:"intervalMinutes"`
	IsActive               bool                       `json:"isActive"`
	LastRunAt              *string                    `json:"lastRunAt"`
	NextRunAt              *string                    `json:"nextRunAt"`
	LatestLog              *AgentTaskLatestLogSummary `json:"latestLog"`
	CreatedAt              string                     `json:"createdAt"`
	UpdatedAt              string                     `json:"updatedAt"`
}

type AgentTaskListResponse struct {
	Items []AgentTask `json:"items"`
}

type AgentExecutionLogListResponse struct {
	Items []AgentExecutionLog `json:"items"`
}

type CreateAgentTaskRequest struct {
	Name                   string                 `json:"name"`
	SearchQuery            string                 `json:"searchQuery"`
	FilterConditions       *AgentFilterConditions `json:"filterConditions"`
	ActionMode             string                 `json:"actionMode"`
	TargetNegotiationPrice *int                   `json:"targetNegotiationPrice"`
	IntervalMinutes        *int                   `json:"intervalMinutes"`
	IsActive               *bool                  `json:"isActive"`
}

type UpdateAgentTaskRequest struct {
	Name                   Optional[string]                `json:"name"`
	SearchQuery            Optional[string]                `json:"searchQuery"`
	FilterConditions       Optional[AgentFilterConditions] `json:"filterConditions"`
	ActionMode             Optional[string]                `json:"actionMode"`
	TargetNegotiationPrice Optional[int]                   `json:"targetNegotiationPrice"`
	IntervalMinutes        Optional[int]                   `json:"intervalMinutes"`
	IsActive               Optional[bool]                  `json:"isActive"`
}

type AgentTickResponse struct {
	DueTasks  int `json:"dueTasks"`
	Executed  int `json:"executed"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}