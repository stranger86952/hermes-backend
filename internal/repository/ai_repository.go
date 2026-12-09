// File: internal/repository/ai_repository.go
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/stranger86952/hermes-backend/internal/model"
)

var (
	ErrAISessionNotFound  = errors.New("ai session not found")
	ErrAIMessageNotFound  = errors.New("ai message not found")
	ErrAISessionForbidden = errors.New("ai session forbidden")
)

type UpdateAISettingsParams struct {
	CustomInstructions   model.Optional[string]
	DefaultCompareObject model.Optional[string]
	AllowAutoWishlist    model.Optional[bool]
	AllowAutoNegotiation model.Optional[bool]
	AllowAutoPurchase    model.Optional[bool]
	MaxAutoPurchasePrice model.Optional[int]
}

type CreateAIMessageParams struct {
	ID                string
	SessionID         string
	Role              string
	Content           string
	AttachedImageURLs []string
	ToolCalls         []model.AIToolCallRecord
	UIActions         []model.UIAction
}

type PromptCategory struct {
	ID   uint32
	Name string
}

type AIRepository struct {
	db *sql.DB
}

func NewAIRepository(db *sql.DB) *AIRepository {
	return &AIRepository{db: db}
}

// ==========================================
// user_ai_settings
// ==========================================

func (r *AIRepository) GetOrCreateSettings(ctx context.Context, userID string) (*model.AISettings, error) {
	settings, err := r.findSettings(ctx, userID)
	if err == nil {
		return settings, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("query user_ai_settings: %w", err)
	}

	if _, err := r.db.ExecContext(ctx, `INSERT IGNORE INTO user_ai_settings (user_id) VALUES (?)`, userID); err != nil {
		return nil, fmt.Errorf("insert default user_ai_settings: %w", err)
	}

	settings, err = r.findSettings(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("re-query user_ai_settings: %w", err)
	}
	return settings, nil
}

func (r *AIRepository) findSettings(ctx context.Context, userID string) (*model.AISettings, error) {
	var (
		s                  model.AISettings
		customInstructions sql.NullString
		updatedAt          time.Time
	)
	err := r.db.QueryRowContext(
		ctx,
		`SELECT
			user_id,
			custom_instructions,
			default_compare_object,
			allow_auto_wishlist,
			allow_auto_negotiation,
			allow_auto_purchase,
			max_auto_purchase_price,
			updated_at
		 FROM user_ai_settings
		 WHERE user_id = ?`,
		userID,
	).Scan(
		&s.UserID,
		&customInstructions,
		&s.DefaultCompareObject,
		&s.AllowAutoWishlist,
		&s.AllowAutoNegotiation,
		&s.AllowAutoPurchase,
		&s.MaxAutoPurchasePrice,
		&updatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.CustomInstructions = nullStringToPtr(customInstructions)
	s.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	return &s, nil
}

func (r *AIRepository) UpdateSettings(ctx context.Context, userID string, p UpdateAISettingsParams) (*model.AISettings, error) {
	if _, err := r.db.ExecContext(ctx, `INSERT IGNORE INTO user_ai_settings (user_id) VALUES (?)`, userID); err != nil {
		return nil, fmt.Errorf("ensure user_ai_settings row: %w", err)
	}

	sets := make([]string, 0, 6)
	args := make([]any, 0, 7)

	if p.CustomInstructions.Set {
		if p.CustomInstructions.Null {
			sets = append(sets, "custom_instructions = NULL")
		} else {
			sets = append(sets, "custom_instructions = ?")
			args = append(args, p.CustomInstructions.Value)
		}
	}
	if p.DefaultCompareObject.Set && !p.DefaultCompareObject.Null {
		sets = append(sets, "default_compare_object = ?")
		args = append(args, p.DefaultCompareObject.Value)
	}
	if p.AllowAutoWishlist.Set && !p.AllowAutoWishlist.Null {
		sets = append(sets, "allow_auto_wishlist = ?")
		args = append(args, p.AllowAutoWishlist.Value)
	}
	if p.AllowAutoNegotiation.Set && !p.AllowAutoNegotiation.Null {
		sets = append(sets, "allow_auto_negotiation = ?")
		args = append(args, p.AllowAutoNegotiation.Value)
	}
	if p.AllowAutoPurchase.Set && !p.AllowAutoPurchase.Null {
		sets = append(sets, "allow_auto_purchase = ?")
		args = append(args, p.AllowAutoPurchase.Value)
	}
	if p.MaxAutoPurchasePrice.Set && !p.MaxAutoPurchasePrice.Null {
		sets = append(sets, "max_auto_purchase_price = ?")
		args = append(args, p.MaxAutoPurchasePrice.Value)
	}

	if len(sets) > 0 {
		args = append(args, userID)
		query := "UPDATE user_ai_settings SET " + strings.Join(sets, ", ") + " WHERE user_id = ?"
		if _, err := r.db.ExecContext(ctx, query, args...); err != nil {
			return nil, fmt.Errorf("update user_ai_settings: %w", err)
		}
	}

	return r.GetOrCreateSettings(ctx, userID)
}

// ==========================================
// ai_sessions
// ==========================================

func (r *AIRepository) CreateSession(ctx context.Context, sessionID, userID string, title *string) (*model.AISession, error) {
	if _, err := r.db.ExecContext(
		ctx,
		`INSERT INTO ai_sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sessionID, userID, title,
	); err != nil {
		return nil, fmt.Errorf("insert ai_sessions: %w", err)
	}
	return r.FindSessionByID(ctx, sessionID, userID)
}

func (r *AIRepository) FindSessionByID(ctx context.Context, sessionID, userID string) (*model.AISession, error) {
	var (
		s         model.AISession
		ownerID   string
		title     sql.NullString
		createdAt time.Time
		updatedAt time.Time
	)
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, user_id, title, created_at, updated_at FROM ai_sessions WHERE id = ?`,
		sessionID,
	).Scan(&s.ID, &ownerID, &title, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAISessionNotFound
		}
		return nil, fmt.Errorf("query ai_sessions: %w", err)
	}
	if ownerID != userID {
		return nil, ErrAISessionForbidden
	}

	s.Title = nullStringToPtr(title)
	s.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	s.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	return &s, nil
}

func (r *AIRepository) ListSessionsByUser(ctx context.Context, userID string, limit int) ([]model.AISession, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, title, created_at, updated_at
		 FROM ai_sessions
		 WHERE user_id = ?
		 ORDER BY updated_at DESC, id DESC
		 LIMIT ?`,
		userID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query ai_sessions list: %w", err)
	}
	defer rows.Close()

	items := make([]model.AISession, 0)
	for rows.Next() {
		var (
			s         model.AISession
			title     sql.NullString
			createdAt time.Time
			updatedAt time.Time
		)
		if err := rows.Scan(&s.ID, &title, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan ai_session: %w", err)
		}
		s.Title = nullStringToPtr(title)
		s.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		s.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ai_sessions: %w", err)
	}
	return items, nil
}

// ==========================================
// ai_messages
// ==========================================

func (r *AIRepository) DeleteSession(ctx context.Context, sessionID, userID string) error {
	res, err := r.db.ExecContext(
		ctx,
		`DELETE FROM ai_sessions WHERE id = ? AND user_id = ?`,
		sessionID, userID,
	)
	if err != nil {
		return fmt.Errorf("delete ai_session: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete ai_session rows affected: %w", err)
	}
	if affected == 0 {
		return ErrAISessionNotFound
	}
	return nil
}

func (r *AIRepository) DeleteMessage(ctx context.Context, sessionID, messageID string) error {
	res, err := r.db.ExecContext(
		ctx,
		`DELETE FROM ai_messages WHERE id = ? AND session_id = ?`,
		messageID, sessionID,
	)
	if err != nil {
		return fmt.Errorf("delete ai_message: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete ai_message rows affected: %w", err)
	}
	if affected == 0 {
		return ErrAIMessageNotFound
	}
	return nil
}

func (r *AIRepository) CreateMessage(ctx context.Context, p CreateAIMessageParams) error {
	var (
		imagesJSON    any = nil
		toolCallsJSON any = nil
		uiActionJSON  any = nil
	)

	if len(p.AttachedImageURLs) > 0 {
		b, err := json.Marshal(p.AttachedImageURLs)
		if err != nil {
			return fmt.Errorf("marshal attached_image_urls: %w", err)
		}
		imagesJSON = string(b)
	}
	if len(p.ToolCalls) > 0 {
		b, err := json.Marshal(p.ToolCalls)
		if err != nil {
			return fmt.Errorf("marshal tool_calls: %w", err)
		}
		toolCallsJSON = string(b)
	}
	if len(p.UIActions) > 0 {
		b, err := json.Marshal(p.UIActions)
		if err != nil {
			return fmt.Errorf("marshal ui_action: %w", err)
		}
		uiActionJSON = string(b)
	}

	if _, err := r.db.ExecContext(
		ctx,
		`INSERT INTO ai_messages (id, session_id, role, content, attached_image_urls, tool_calls, ui_action)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.SessionID, p.Role, p.Content, imagesJSON, toolCallsJSON, uiActionJSON,
	); err != nil {
		return fmt.Errorf("insert ai_messages: %w", err)
	}

	if _, err := r.db.ExecContext(
		ctx,
		`UPDATE ai_sessions SET updated_at = CURRENT_TIMESTAMP(3) WHERE id = ?`,
		p.SessionID,
	); err != nil {
		return fmt.Errorf("touch ai_sessions updated_at: %w", err)
	}

	return nil
}

func (r *AIRepository) ListMessagesBySession(ctx context.Context, sessionID string) ([]model.AIMessage, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, session_id, role, content, attached_image_urls, tool_calls, ui_action, created_at
		 FROM ai_messages
		 WHERE session_id = ?
		 ORDER BY created_at ASC, id ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("query ai_messages: %w", err)
	}
	defer rows.Close()

	return scanAIMessages(rows)
}

func (r *AIRepository) ListRecentMessagesBySession(ctx context.Context, sessionID string, limit int) ([]model.AIMessage, error) {
	if limit <= 0 {
		limit = 12
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, session_id, role, content, attached_image_urls, tool_calls, ui_action, created_at
		 FROM (
			SELECT id, session_id, role, content, attached_image_urls, tool_calls, ui_action, created_at
			FROM ai_messages
			WHERE session_id = ?
			ORDER BY created_at DESC, id DESC
			LIMIT ?
		 ) AS recent
		 ORDER BY recent.created_at ASC, recent.id ASC`,
		sessionID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query recent ai_messages: %w", err)
	}
	defer rows.Close()

	return scanAIMessages(rows)
}

func scanAIMessages(rows *sql.Rows) ([]model.AIMessage, error) {
	items := make([]model.AIMessage, 0)
	for rows.Next() {
		var (
			m         model.AIMessage
			imagesRaw sql.NullString
			toolsRaw  sql.NullString
			uiRaw     sql.NullString
			createdAt time.Time
		)
		if err := rows.Scan(
			&m.ID,
			&m.SessionID,
			&m.Role,
			&m.Content,
			&imagesRaw,
			&toolsRaw,
			&uiRaw,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan ai_message: %w", err)
		}

		m.AttachedImageURLs = decodeJSONStringSlice(imagesRaw)
		m.ToolCalls = decodeJSONToolCalls(toolsRaw)
		m.UIActions = decodeJSONUIActions(uiRaw)
		m.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ai_messages: %w", err)
	}
	return items, nil
}

func decodeJSONStringSlice(raw sql.NullString) []string {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw.String), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func decodeJSONToolCalls(raw sql.NullString) []model.AIToolCallRecord {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return []model.AIToolCallRecord{}
	}
	var out []model.AIToolCallRecord
	if err := json.Unmarshal([]byte(raw.String), &out); err != nil || out == nil {
		return []model.AIToolCallRecord{}
	}
	return out
}

func decodeJSONUIActions(raw sql.NullString) []model.UIAction {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return []model.UIAction{}
	}
	trimmed := strings.TrimSpace(raw.String)
	var list []model.UIAction
	if err := json.Unmarshal([]byte(trimmed), &list); err == nil && list != nil {
		return list
	}
	// 単一オブジェクト形式で保存されていた場合も配列に正規化して読めるようフォールバック
	var single model.UIAction
	if err := json.Unmarshal([]byte(trimmed), &single); err == nil && single.Type != "" {
		return []model.UIAction{single}
	}
	return []model.UIAction{}
}

// ==========================================
// プロンプト補助: カテゴリ一覧取得
// ==========================================

func (r *AIRepository) ListCategoriesForPrompt(ctx context.Context) ([]PromptCategory, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name FROM categories ORDER BY display_order ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("query categories for ai prompt: %w", err)
	}
	defer rows.Close()

	cats := make([]PromptCategory, 0)
	for rows.Next() {
		var c PromptCategory
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, fmt.Errorf("scan prompt category: %w", err)
		}
		cats = append(cats, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate prompt categories: %w", err)
	}
	return cats, nil
}