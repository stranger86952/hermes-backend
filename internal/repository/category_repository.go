// File: internal/repository/category_repository.go
package repository

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/stranger86952/hermes-backend/internal/model"
)

type CategoryRepository struct {
	db *sql.DB
}

func NewCategoryRepository(db *sql.DB) *CategoryRepository {
	return &CategoryRepository{db: db}
}

func (r *CategoryRepository) ListAll(ctx context.Context) ([]model.Category, error) {
	const query = `
		SELECT id, parent_id, name, slug, display_order
		FROM categories
		ORDER BY display_order ASC, id ASC
	`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query categories: %w", err)
	}
	defer rows.Close()

	items := make([]model.Category, 0)
	for rows.Next() {
		var (
			c        model.Category
			parentID sql.NullInt64
		)
		if err := rows.Scan(&c.ID, &parentID, &c.Name, &c.Slug, &c.DisplayOrder); err != nil {
			return nil, fmt.Errorf("scan category: %w", err)
		}
		if parentID.Valid {
			v := uint32(parentID.Int64)
			c.ParentID = &v
		}
		items = append(items, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate categories: %w", err)
	}

	return items, nil
}