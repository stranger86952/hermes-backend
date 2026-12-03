// File: internal/model/category.go
package model

type Category struct {
	ID           uint32  `db:"id" json:"id"`
	ParentID     *uint32 `db:"parent_id" json:"parentId"`
	Name         string  `db:"name" json:"name"`
	Slug         string  `db:"slug" json:"slug"`
	DisplayOrder int     `db:"display_order" json:"displayOrder"`
}

type CategoryListResponse struct {
	Items []Category `json:"items"`
}