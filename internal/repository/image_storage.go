// File: internal/repository/image_storage.go
package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"cloud.google.com/go/storage"
)

var safeFilenameRegex = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// ImageStorage は画像保存先（GCS / ローカルFS）を抽象化するインターフェース。
type ImageStorage interface {
	Save(ctx context.Context, filename string, contentType string, data []byte) (string, error)
}

// LocalImageStorage はローカルディレクトリへ保存し、API経由で配信する実装。
type LocalImageStorage struct {
	baseDir   string
	urlPrefix string
}

func NewLocalImageStorage(baseDir, urlPrefix string) (*LocalImageStorage, error) {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = "./uploads"
	}
	if strings.TrimSpace(urlPrefix) == "" {
		urlPrefix = "/api/v1/uploads/files"
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, fmt.Errorf("create upload dir %q: %w", baseDir, err)
	}
	return &LocalImageStorage{
		baseDir:   baseDir,
		urlPrefix: strings.TrimRight(urlPrefix, "/"),
	}, nil
}

func (s *LocalImageStorage) Save(_ context.Context, filename string, _ string, data []byte) (string, error) {
	fullPath, err := s.FilePath(filename)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write local image: %w", err)
	}
	return s.urlPrefix + "/" + filename, nil
}

func (s *LocalImageStorage) FilePath(filename string) (string, error) {
	if filename == "" || strings.Contains(filename, "..") || filepath.Base(filename) != filename || !safeFilenameRegex.MatchString(filename) {
		return "", errors.New("invalid filename")
	}
	return filepath.Join(s.baseDir, filename), nil
}

// GCSImageStorage は Google Cloud Storage へ画像を保存する実装。
type GCSImageStorage struct {
	client        *storage.Client
	bucketName    string
	objectPrefix  string
	publicBaseURL string
}

func NewGCSImageStorage(ctx context.Context, bucketName, objectPrefix, publicBaseURL string) (*GCSImageStorage, error) {
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("create gcs client: %w", err)
	}
	prefix := strings.Trim(strings.TrimSpace(objectPrefix), "/")
	if prefix == "" {
		prefix = "uploads"
	}
	return &GCSImageStorage{
		client:        client,
		bucketName:    bucketName,
		objectPrefix:  prefix,
		publicBaseURL: strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
	}, nil
}

func (s *GCSImageStorage) Save(ctx context.Context, filename string, contentType string, data []byte) (string, error) {
	if filename == "" || strings.Contains(filename, "..") || !safeFilenameRegex.MatchString(filename) {
		return "", errors.New("invalid filename")
	}
	objectName := path.Join(s.objectPrefix, filename)

	writer := s.client.Bucket(s.bucketName).Object(objectName).NewWriter(ctx)
	writer.ContentType = contentType
	writer.CacheControl = "public, max-age=31536000"

	if _, err := writer.Write(data); err != nil {
		_ = writer.Close()
		return "", fmt.Errorf("write gcs object: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("close gcs object writer: %w", err)
	}

	if s.publicBaseURL != "" {
		return s.publicBaseURL + "/" + objectName, nil
	}
	return fmt.Sprintf("https://storage.googleapis.com/%s/%s", s.bucketName, objectName), nil
}

func (s *GCSImageStorage) Close() error {
	if s.client != nil {
		return s.client.Close()
	}
	return nil
}