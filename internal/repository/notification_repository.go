// File: internal/repository/notification_repository.go
package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/stranger86952/hermes-backend/internal/model"
)

var (
	ErrNotificationNotFound  = errors.New("notification not found")
	ErrNotificationForbidden = errors.New("notification forbidden")
)

type CreateNotificationParams struct {
	ID               string
	UserID           string
	NotificationType string
	Title            string
	Body             string
	LinkURL          *string
}

type NotificationRepository struct {
	db *sql.DB
}

func NewNotificationRepository(db *sql.DB) *NotificationRepository {
	return &NotificationRepository{db: db}
}

func (r *NotificationRepository) Create(ctx context.Context, p CreateNotificationParams) error {
	if _, err := r.db.ExecContext(
		ctx,
		`INSERT INTO notifications (id, user_id, notification_type, title, body, link_url, is_read)
		 VALUES (?, ?, ?, ?, ?, ?, 0)`,
		p.ID, p.UserID, p.NotificationType, p.Title, p.Body, p.LinkURL,
	); err != nil {
		return fmt.Errorf("insert notification: %w", err)
	}
	return nil
}

func (r *NotificationRepository) List(ctx context.Context, userID string, unreadOnly bool, limit int) ([]model.Notification, int, error) {
	where := []string{"user_id = ?"}
	args := []any{userID}
	if unreadOnly {
		where = append(where, "is_read = 0")
	}
	args = append(args, limit)

	query := `
		SELECT id, user_id, notification_type, title, body, link_url, is_read, created_at
		FROM notifications
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY created_at DESC, id DESC
		LIMIT ?
	`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("query notifications: %w", err)
	}
	defer rows.Close()

	items := make([]model.Notification, 0)
	for rows.Next() {
		var (
			n         model.Notification
			linkURL   sql.NullString
			createdAt time.Time
		)
		if err := rows.Scan(
			&n.ID,
			&n.UserID,
			&n.NotificationType,
			&n.Title,
			&n.Body,
			&linkURL,
			&n.IsRead,
			&createdAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan notification: %w", err)
		}
		n.LinkURL = nullStringToPtr(linkURL)
		n.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		items = append(items, n)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate notifications: %w", err)
	}

	unreadCount, err := r.CountUnread(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	return items, unreadCount, nil
}

func (r *NotificationRepository) CountUnread(ctx context.Context, userID string) (int, error) {
	var count int
	if err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND is_read = 0`,
		userID,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count unread notifications: %w", err)
	}
	return count, nil
}

func (r *NotificationRepository) MarkAllRead(ctx context.Context, userID string) error {
	if _, err := r.db.ExecContext(
		ctx,
		`UPDATE notifications SET is_read = 1 WHERE user_id = ? AND is_read = 0`,
		userID,
	); err != nil {
		return fmt.Errorf("mark all notifications read: %w", err)
	}
	return nil
}

func (r *NotificationRepository) MarkOneRead(ctx context.Context, notificationID, userID string) (*model.Notification, error) {
	var (
		n         model.Notification
		linkURL   sql.NullString
		createdAt time.Time
	)
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, user_id, notification_type, title, body, link_url, is_read, created_at
		 FROM notifications
		 WHERE id = ?`,
		notificationID,
	).Scan(
		&n.ID,
		&n.UserID,
		&n.NotificationType,
		&n.Title,
		&n.Body,
		&linkURL,
		&n.IsRead,
		&createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotificationNotFound
		}
		return nil, fmt.Errorf("query notification by id: %w", err)
	}
	if n.UserID != userID {
		return nil, ErrNotificationForbidden
	}

	if !n.IsRead {
		if _, err := r.db.ExecContext(
			ctx,
			`UPDATE notifications SET is_read = 1 WHERE id = ? AND user_id = ?`,
			notificationID, userID,
		); err != nil {
			return nil, fmt.Errorf("mark notification read: %w", err)
		}
		n.IsRead = true
	}

	n.LinkURL = nullStringToPtr(linkURL)
	n.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	return &n, nil
}