// File: internal/repository/agent_repository.go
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
	ErrAgentTaskNotFound  = errors.New("agent task not found")
	ErrAgentTaskForbidden = errors.New("agent task forbidden")
)

type CreateAgentTaskParams struct {
	ID                     string
	UserID                 string
	Name                   string
	SearchQuery            string
	FilterConditions       model.AgentFilterConditions
	ActionMode             string
	TargetNegotiationPrice *int
	IntervalMinutes        int
	IsActive               bool
	NextRunAt              *time.Time
}

type UpdateAgentTaskParams struct {
	Name                   model.Optional[string]
	SearchQuery            model.Optional[string]
	FilterConditions       model.Optional[model.AgentFilterConditions]
	ActionMode             model.Optional[string]
	TargetNegotiationPrice model.Optional[int]
	IntervalMinutes        model.Optional[int]
	IsActive               model.Optional[bool]
	NextRunAt              model.Optional[time.Time]
}

type CreateAgentExecutionLogParams struct {
	ID             string
	AgentTaskID    string
	Status         string
	MatchedItemIDs []string
	ActionsTaken   []model.AgentActionTaken
	Summary        string
	ExecutedAt     time.Time
}

type UserItemEngagementSets struct {
	Wishlisted map[string]bool
	Negotiated map[string]bool
	Ordered    map[string]bool
}

type AgentRepository struct {
	db *sql.DB
}

func NewAgentRepository(db *sql.DB) *AgentRepository {
	return &AgentRepository{db: db}
}

func (r *AgentRepository) ListTasksByUser(ctx context.Context, userID string) ([]model.AgentTask, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT
			id, user_id, name, search_query, filter_conditions, action_mode,
			target_negotiation_price, interval_minutes, is_active,
			last_run_at, next_run_at, created_at, updated_at
		 FROM agent_tasks
		 WHERE user_id = ?
		 ORDER BY created_at DESC, id DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("query agent_tasks: %w", err)
	}
	defer rows.Close()

	tasks := make([]model.AgentTask, 0)
	taskIDs := make([]string, 0)
	for rows.Next() {
		task, scanErr := scanAgentTask(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		tasks = append(tasks, task)
		taskIDs = append(taskIDs, task.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate agent_tasks: %w", err)
	}

	if len(taskIDs) == 0 {
		return tasks, nil
	}

	latestLogs, err := r.findLatestLogSummariesByTaskIDs(ctx, taskIDs)
	if err != nil {
		return nil, err
	}
	for i := range tasks {
		if summary, ok := latestLogs[tasks[i].ID]; ok {
			s := summary
			tasks[i].LatestLog = &s
		}
	}
	return tasks, nil
}

func (r *AgentRepository) FindTaskByID(ctx context.Context, taskID, ownerUserID string) (*model.AgentTask, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT
			id, user_id, name, search_query, filter_conditions, action_mode,
			target_negotiation_price, interval_minutes, is_active,
			last_run_at, next_run_at, created_at, updated_at
		 FROM agent_tasks
		 WHERE id = ?`,
		taskID,
	)
	task, err := scanAgentTaskRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentTaskNotFound
		}
		return nil, fmt.Errorf("query agent_task by id: %w", err)
	}
	if ownerUserID != "" && task.UserID != ownerUserID {
		return nil, ErrAgentTaskForbidden
	}

	latestLogs, err := r.findLatestLogSummariesByTaskIDs(ctx, []string{task.ID})
	if err != nil {
		return nil, err
	}
	if summary, ok := latestLogs[task.ID]; ok {
		s := summary
		task.LatestLog = &s
	}
	return &task, nil
}

func (r *AgentRepository) CreateTask(ctx context.Context, p CreateAgentTaskParams) (*model.AgentTask, error) {
	filterBytes, err := json.Marshal(p.FilterConditions)
	if err != nil {
		return nil, fmt.Errorf("marshal filter_conditions: %w", err)
	}

	if _, err := r.db.ExecContext(
		ctx,
		`INSERT INTO agent_tasks (
			id, user_id, name, search_query, filter_conditions, action_mode,
			target_negotiation_price, interval_minutes, is_active, next_run_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.UserID, p.Name, p.SearchQuery, string(filterBytes), p.ActionMode,
		p.TargetNegotiationPrice, p.IntervalMinutes, p.IsActive, p.NextRunAt,
	); err != nil {
		return nil, fmt.Errorf("insert agent_tasks: %w", err)
	}

	return r.FindTaskByID(ctx, p.ID, p.UserID)
}

func (r *AgentRepository) UpdateTask(ctx context.Context, taskID, ownerUserID string, p UpdateAgentTaskParams) (*model.AgentTask, error) {
	if _, err := r.FindTaskByID(ctx, taskID, ownerUserID); err != nil {
		return nil, err
	}

	sets := make([]string, 0, 8)
	args := make([]any, 0, 9)

	if p.Name.Set && !p.Name.Null {
		sets = append(sets, "name = ?")
		args = append(args, p.Name.Value)
	}
	if p.SearchQuery.Set && !p.SearchQuery.Null {
		sets = append(sets, "search_query = ?")
		args = append(args, p.SearchQuery.Value)
	}
	if p.FilterConditions.Set {
		if p.FilterConditions.Null {
			sets = append(sets, "filter_conditions = NULL")
		} else {
			b, err := json.Marshal(p.FilterConditions.Value)
			if err != nil {
				return nil, fmt.Errorf("marshal filter_conditions: %w", err)
			}
			sets = append(sets, "filter_conditions = ?")
			args = append(args, string(b))
		}
	}
	if p.ActionMode.Set && !p.ActionMode.Null {
		sets = append(sets, "action_mode = ?")
		args = append(args, p.ActionMode.Value)
	}
	if p.TargetNegotiationPrice.Set {
		if p.TargetNegotiationPrice.Null {
			sets = append(sets, "target_negotiation_price = NULL")
		} else {
			sets = append(sets, "target_negotiation_price = ?")
			args = append(args, p.TargetNegotiationPrice.Value)
		}
	}
	if p.IntervalMinutes.Set && !p.IntervalMinutes.Null {
		sets = append(sets, "interval_minutes = ?")
		args = append(args, p.IntervalMinutes.Value)
	}
	if p.IsActive.Set && !p.IsActive.Null {
		sets = append(sets, "is_active = ?")
		args = append(args, p.IsActive.Value)
	}
	if p.NextRunAt.Set {
		if p.NextRunAt.Null {
			sets = append(sets, "next_run_at = NULL")
		} else {
			sets = append(sets, "next_run_at = ?")
			args = append(args, p.NextRunAt.Value.UTC())
		}
	}

	if len(sets) > 0 {
		args = append(args, taskID)
		query := "UPDATE agent_tasks SET " + strings.Join(sets, ", ") + " WHERE id = ?"
		if _, err := r.db.ExecContext(ctx, query, args...); err != nil {
			return nil, fmt.Errorf("update agent_tasks: %w", err)
		}
	}

	return r.FindTaskByID(ctx, taskID, ownerUserID)
}

func (r *AgentRepository) DeleteTask(ctx context.Context, taskID, ownerUserID string) error {
	if _, err := r.FindTaskByID(ctx, taskID, ownerUserID); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, `DELETE FROM agent_tasks WHERE id = ? AND user_id = ?`, taskID, ownerUserID); err != nil {
		return fmt.Errorf("delete agent_tasks: %w", err)
	}
	return nil
}

func (r *AgentRepository) ListLogsByTask(ctx context.Context, taskID, ownerUserID string, limit int) ([]model.AgentExecutionLog, error) {
	if _, err := r.FindTaskByID(ctx, taskID, ownerUserID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, agent_task_id, status, matched_item_ids, actions_taken, summary, executed_at
		 FROM agent_execution_logs
		 WHERE agent_task_id = ?
		 ORDER BY executed_at DESC, id DESC
		 LIMIT ?`,
		taskID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query agent_execution_logs: %w", err)
	}
	defer rows.Close()

	logs := make([]model.AgentExecutionLog, 0)
	for rows.Next() {
		var (
			l          model.AgentExecutionLog
			matchedRaw sql.NullString
			actionsRaw sql.NullString
			summary    sql.NullString
			executedAt time.Time
		)
		if err := rows.Scan(&l.ID, &l.AgentTaskID, &l.Status, &matchedRaw, &actionsRaw, &summary, &executedAt); err != nil {
			return nil, fmt.Errorf("scan agent_execution_log: %w", err)
		}
		l.MatchedItemIDs = decodeJSONStringSlice(matchedRaw)
		l.ActionsTaken = decodeAgentActions(actionsRaw)
		l.Summary = summary.String
		l.ExecutedAt = executedAt.UTC().Format(time.RFC3339)
		logs = append(logs, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate agent_execution_logs: %w", err)
	}
	return logs, nil
}

func (r *AgentRepository) SaveExecutionLogAndAdvanceSchedule(
	ctx context.Context,
	p CreateAgentExecutionLogParams,
	nextRunAt time.Time,
) (*model.AgentExecutionLog, error) {
	matched := p.MatchedItemIDs
	if matched == nil {
		matched = []string{}
	}
	actions := p.ActionsTaken
	if actions == nil {
		actions = []model.AgentActionTaken{}
	}

	matchedBytes, err := json.Marshal(matched)
	if err != nil {
		return nil, fmt.Errorf("marshal matched_item_ids: %w", err)
	}
	actionsBytes, err := json.Marshal(actions)
	if err != nil {
		return nil, fmt.Errorf("marshal actions_taken: %w", err)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	executedAt := p.ExecutedAt.UTC()
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO agent_execution_logs (id, agent_task_id, status, matched_item_ids, actions_taken, summary, executed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.AgentTaskID, p.Status, string(matchedBytes), string(actionsBytes), p.Summary, executedAt,
	); err != nil {
		return nil, fmt.Errorf("insert agent_execution_logs: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE agent_tasks SET last_run_at = ?, next_run_at = ? WHERE id = ?`,
		executedAt, nextRunAt.UTC(), p.AgentTaskID,
	); err != nil {
		return nil, fmt.Errorf("update agent_tasks schedule: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	return &model.AgentExecutionLog{
		ID:             p.ID,
		AgentTaskID:    p.AgentTaskID,
		Status:         p.Status,
		MatchedItemIDs: matched,
		ActionsTaken:   actions,
		Summary:        p.Summary,
		ExecutedAt:     executedAt.Format(time.RFC3339),
	}, nil
}

func (r *AgentRepository) ListDueActiveTaskIDs(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id
		 FROM agent_tasks
		 WHERE is_active = 1 AND (next_run_at IS NULL OR next_run_at <= ?)
		 ORDER BY COALESCE(next_run_at, created_at) ASC, id ASC`,
		now.UTC(),
	)
	if err != nil {
		return nil, fmt.Errorf("query due agent_tasks: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan due agent_task id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate due agent_tasks: %w", err)
	}
	return ids, nil
}

// GetUserItemEngagementSets は二重アクション防止のため、対象商品群に対する既存ウィッシュリスト・交渉・購入状態をまとめて取得する。
func (r *AgentRepository) GetUserItemEngagementSets(ctx context.Context, userID string, itemIDs []string) (*UserItemEngagementSets, error) {
	sets := &UserItemEngagementSets{
		Wishlisted: make(map[string]bool),
		Negotiated: make(map[string]bool),
		Ordered:    make(map[string]bool),
	}
	if len(itemIDs) == 0 {
		return sets, nil
	}

	placeholders := make([]string, len(itemIDs))
	args := make([]any, 0, len(itemIDs)+1)
	args = append(args, userID)
	for i, id := range itemIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	inClause := strings.Join(placeholders, ",")

	// 1. wishlists
	if err := r.collectItemIDSet(ctx, `SELECT item_id FROM wishlists WHERE user_id = ? AND item_id IN (`+inClause+`)`, args, sets.Wishlisted); err != nil {
		return nil, err
	}
	// 2. negotiation_threads
	if err := r.collectItemIDSet(ctx, `SELECT item_id FROM negotiation_threads WHERE buyer_id = ? AND item_id IN (`+inClause+`)`, args, sets.Negotiated); err != nil {
		return nil, err
	}
	// 3. orders (キャンセル以外)
	if err := r.collectItemIDSet(ctx, `SELECT item_id FROM orders WHERE buyer_id = ? AND shipping_status != 'cancelled' AND item_id IN (`+inClause+`)`, args, sets.Ordered); err != nil {
		return nil, err
	}

	return sets, nil
}

func (r *AgentRepository) GetUserWalletBalance(ctx context.Context, userID string) (int, error) {
	var balance int
	if err := r.db.QueryRowContext(ctx, `SELECT balance FROM user_wallets WHERE user_id = ?`, userID).Scan(&balance); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("query user wallet balance: %w", err)
	}
	return balance, nil
}

func (r *AgentRepository) collectItemIDSet(ctx context.Context, query string, args []any, dest map[string]bool) error {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query engagement set: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("scan engagement item id: %w", err)
		}
		dest[id] = true
	}
	return rows.Err()
}

func (r *AgentRepository) findLatestLogSummariesByTaskIDs(ctx context.Context, taskIDs []string) (map[string]model.AgentTaskLatestLogSummary, error) {
	placeholders := make([]string, len(taskIDs))
	args := make([]any, len(taskIDs))
	for i, id := range taskIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	query := `
		SELECT id, agent_task_id, status, matched_item_ids, summary, executed_at
		FROM (
			SELECT
				l.*,
				ROW_NUMBER() OVER (PARTITION BY l.agent_task_id ORDER BY l.executed_at DESC, l.id DESC) AS rn
			FROM agent_execution_logs l
			WHERE l.agent_task_id IN (` + strings.Join(placeholders, ",") + `)
		) AS latest
		WHERE latest.rn = 1
	`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query latest agent logs: %w", err)
	}
	defer rows.Close()

	result := make(map[string]model.AgentTaskLatestLogSummary, len(taskIDs))
	for rows.Next() {
		var (
			s          model.AgentTaskLatestLogSummary
			taskID     string
			matchedRaw sql.NullString
			summary    sql.NullString
			executedAt time.Time
		)
		if err := rows.Scan(&s.ID, &taskID, &s.Status, &matchedRaw, &summary, &executedAt); err != nil {
			return nil, fmt.Errorf("scan latest agent log: %w", err)
		}
		s.MatchedCount = len(decodeJSONStringSlice(matchedRaw))
		s.Summary = summary.String
		s.ExecutedAt = executedAt.UTC().Format(time.RFC3339)
		result[taskID] = s
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate latest agent logs: %w", err)
	}
	return result, nil
}

type taskScanner interface {
	Scan(dest ...any) error
}

func scanAgentTask(rows *sql.Rows) (model.AgentTask, error) {
	return scanAgentTaskFrom(rows)
}

func scanAgentTaskRow(row *sql.Row) (model.AgentTask, error) {
	return scanAgentTaskFrom(row)
}

func scanAgentTaskFrom(sc taskScanner) (model.AgentTask, error) {
	var (
		t          model.AgentTask
		filterRaw  sql.NullString
		targetNeg  sql.NullInt64
		lastRunAt  sql.NullTime
		nextRunAt  sql.NullTime
		createdAt  time.Time
		updatedAt  time.Time
	)
	if err := sc.Scan(
		&t.ID,
		&t.UserID,
		&t.Name,
		&t.SearchQuery,
		&filterRaw,
		&t.ActionMode,
		&targetNeg,
		&t.IntervalMinutes,
		&t.IsActive,
		&lastRunAt,
		&nextRunAt,
		&createdAt,
		&updatedAt,
	); err != nil {
		return model.AgentTask{}, err
	}

	if filterRaw.Valid && strings.TrimSpace(filterRaw.String) != "" {
		_ = json.Unmarshal([]byte(filterRaw.String), &t.FilterConditions)
	}
	t.TargetNegotiationPrice = nullInt64ToIntPtr(targetNeg)
	t.LastRunAt = nullTimeToRFC3339Ptr(lastRunAt)
	t.NextRunAt = nullTimeToRFC3339Ptr(nextRunAt)
	t.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	t.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	return t, nil
}

func decodeAgentActions(raw sql.NullString) []model.AgentActionTaken {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return []model.AgentActionTaken{}
	}
	var out []model.AgentActionTaken
	if err := json.Unmarshal([]byte(raw.String), &out); err != nil || out == nil {
		return []model.AgentActionTaken{}
	}
	return out
}