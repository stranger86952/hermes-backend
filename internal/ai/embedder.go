// File: internal/ai/embedder.go
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultEmbeddingModel = "gemini-embedding-001"

var ErrEmbedderUnavailable = errors.New("no embedding provider available")

// Embedder はテキストをベクトルへ変換する抽象インターフェース。
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, string, error)
	Enabled() bool
}

// NewEmbedderFromEnv は環境変数から優先順に従って Embedder を構築する。
// 優先順: 1. CUSTOM_EMBEDDING_URL -> 2. GEMINI_API_KEY (Gemini Embedding REST API) -> 3. Noop (BM25フォールバック)
func NewEmbedderFromEnv() Embedder {
	providers := make([]Embedder, 0, 2)

	if customURL := strings.TrimSpace(os.Getenv("CUSTOM_EMBEDDING_URL")); customURL != "" {
		log.Printf("INFO: Custom embedding provider enabled: %s", customURL)
		providers = append(providers, &customHTTPEmbedder{
			endpoint: customURL,
			client:   &http.Client{Timeout: 15 * time.Second},
		})
	}

	if apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); apiKey != "" {
		modelName := strings.TrimSpace(os.Getenv("EMBEDDING_MODEL"))
		if modelName == "" {
			modelName = defaultEmbeddingModel
		}
		providers = append(providers, &geminiEmbedder{
			apiKey: apiKey,
			model:  modelName,
			client: &http.Client{Timeout: 15 * time.Second},
		})
	}

	if len(providers) == 0 {
		log.Println("INFO: Neither CUSTOM_EMBEDDING_URL nor GEMINI_API_KEY is set; hybrid search will safely fall back to BM25")
		return &noopEmbedder{}
	}

	return &chainEmbedder{providers: providers}
}

type chainEmbedder struct {
	providers []Embedder
}

func (c *chainEmbedder) Enabled() bool {
	return len(c.providers) > 0
}

func (c *chainEmbedder) Embed(ctx context.Context, text string) ([]float32, string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, "", fmt.Errorf("empty text for embedding")
	}

	var lastErr error
	for _, p := range c.providers {
		vec, modelName, err := p.Embed(ctx, trimmed)
		if err == nil && len(vec) > 0 {
			return vec, modelName, nil
		}
		lastErr = err
		log.Printf("embedding provider failed (falling back if possible): %v", err)
	}
	if lastErr == nil {
		lastErr = ErrEmbedderUnavailable
	}
	return nil, "", lastErr
}

type noopEmbedder struct{}

func (n *noopEmbedder) Enabled() bool { return false }

func (n *noopEmbedder) Embed(_ context.Context, _ string) ([]float32, string, error) {
	return nil, "", ErrEmbedderUnavailable
}

// ==========================================
// 1. カスタム外部 Embedding エンドポイント
// ==========================================

type customHTTPEmbedder struct {
	endpoint string
	client   *http.Client
}

func (e *customHTTPEmbedder) Enabled() bool { return e.endpoint != "" }

func (e *customHTTPEmbedder) Embed(ctx context.Context, text string) ([]float32, string, error) {
	bodyBytes, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return nil, "", fmt.Errorf("marshal custom embedding request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, "", fmt.Errorf("create custom embedding request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("call custom embedding endpoint: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, "", fmt.Errorf("read custom embedding response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("custom embedding http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed struct {
		Embedding []float32 `json:"embedding"`
		Model     string    `json:"model"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, "", fmt.Errorf("unmarshal custom embedding response: %w", err)
	}
	if len(parsed.Embedding) == 0 {
		return nil, "", fmt.Errorf("custom embedding returned empty vector")
	}

	modelName := strings.TrimSpace(parsed.Model)
	if modelName == "" {
		modelName = "custom-embedding"
	}
	return parsed.Embedding, modelName, nil
}

// ==========================================
// 2. Gemini Embedding REST API (v1beta/models/{model}:embedContent)
// ==========================================

type geminiEmbedder struct {
	apiKey string
	model  string
	client *http.Client
}

func (e *geminiEmbedder) Enabled() bool { return e.apiKey != "" }

func (e *geminiEmbedder) Embed(ctx context.Context, text string) ([]float32, string, error) {
	reqBody := map[string]any{
		"model": "models/" + e.model,
		"content": map[string]any{
			"parts": []map[string]string{
				{"text": text},
			},
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, "", fmt.Errorf("marshal gemini embed request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/%s:embedContent", geminiAPIBaseURL, url.PathEscape(e.model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, "", fmt.Errorf("create gemini embed request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", e.apiKey)

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("call gemini embed api: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, "", fmt.Errorf("read gemini embed response: %w", err)
	}

	var parsed struct {
		Embedding *struct {
			Values []float32 `json:"values"`
		} `json:"embedding"`
		Error *APIError `json:"error,omitempty"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		if resp.StatusCode >= 400 {
			return nil, "", fmt.Errorf("gemini embed http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
		}
		return nil, "", fmt.Errorf("unmarshal gemini embed response: %w", err)
	}
	if resp.StatusCode >= 400 {
		if parsed.Error != nil {
			return nil, "", fmt.Errorf("gemini embed error (%d %s): %s", parsed.Error.Code, parsed.Error.Status, parsed.Error.Message)
		}
		return nil, "", fmt.Errorf("gemini embed http %d", resp.StatusCode)
	}
	if parsed.Embedding == nil || len(parsed.Embedding.Values) == 0 {
		return nil, "", fmt.Errorf("gemini embed returned empty values")
	}

	return parsed.Embedding.Values, e.model, nil
}