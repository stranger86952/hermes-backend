// File: internal/service/category_service.go
package service

import (
	"context"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

type CategoryService struct {
	repo *repository.CategoryRepository
}

func NewCategoryService(repo *repository.CategoryRepository) *CategoryService {
	return &CategoryService{repo: repo}
}

func (s *CategoryService) List(ctx context.Context) (*model.CategoryListResponse, error) {
	items, err := s.repo.ListAll(ctx)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.CategoryListResponse{Items: items}, nil
}