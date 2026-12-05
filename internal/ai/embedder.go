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
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	EmbeddingModelName        = "gemini-embedding-001"
	EmbeddingDimensions       = 768
	TaskTypeRetrievalDocument = "RETRIEVAL_DOCUMENT"
	TaskTypeRetrievalQuery    = "RETRIEVAL_QUERY"
	defaultQueryEmbedTimeout  = 4 * time.Second
	defaultBatchEmbedTimeout  = 20 * time.Second
	maxBatchEmbedChunkSize    = 100
)

var ErrEmbedderUnavailable = errors.New("no embedding provider available")

type BatchEmbedDocumentInput struct {
	Title string
	Text  string
}

// Embedder は gemini-embedding-001 (768次元・L2正規化済み) の抽象インターフェース。
type Embedder interface {
	// Embed は既存呼び出し互換用（RETRIEVAL_DOCUMENT として扱う）。
	Embed(ctx context.Context, text string) ([]float32, string, error)
	// EmbedDocument は商品登録・更新時（RETRIEVAL_DOCUMENT + title）の埋め込みを生成する。
	EmbedDocument(ctx context.Context, title, text string) ([]float32, string, error)
	// EmbedQuery は検索クエリ時（RETRIEVAL_QUERY、タイムアウト 4 秒）の埋め込みを生成する。
	EmbedQuery(ctx context.Context, query string) ([]float32, string, error)
	// BatchEmbedDocuments は batchEmbedContents で複数商品の埋め込みを一括生成する。
	BatchEmbedDocuments(ctx context.Context, docs []BatchEmbedDocumentInput) ([][]float32, string, error)
	ModelName() string
	Enabled() bool
}

// NormalizeL2 はベクトルを L2 正規化して返す（ゼロベクトルの場合はそのまま返す）。
func NormalizeL2(vec []float32) []float32 {
	if len(vec) == 0 {
		return nil
	}
	var sumSq float64
	for _, v := range vec {
		f := float64(v)
		sumSq += f * f
	}
	if sumSq == 0 {
		out := make([]float32, len(vec))
		copy(out, vec)
		return out
	}
	invNorm := 1.0 / math.Sqrt(sumSq)
	out := make([]float32, len(vec))
	for i, v := range vec {
		out[i] = float32(float64(v) * invNorm)
	}
	return out
}

// NewEmbedderFromEnv は GEMINI_API_KEY から gemini-embedding-001 専用の Embedder を構築する。
func NewEmbedderFromEnv() Embedder {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		log.Println("INFO: GEMINI_API_KEY is not set; hybrid search will safely fall back to BM25")
		return &noopEmbedder{}
	}
	return &geminiEmbedder{
		apiKey:      apiKey,
		model:       EmbeddingModelName,
		queryClient: &http.Client{Timeout: defaultQueryEmbedTimeout},
		batchClient: &http.Client{Timeout: defaultBatchEmbedTimeout},
	}
}

type noopEmbedder struct{}

func (n *noopEmbedder) Enabled() bool     { return false }
func (n *noopEmbedder) ModelName() string { return EmbeddingModelName }
func (n *noopEmbedder) Embed(_ context.Context, _ string) ([]float32, string, error) {
	return nil, "", ErrEmbedderUnavailable
}
func (n *noopEmbedder) EmbedDocument(_ context.Context, _, _ string) ([]float32, string, error) {
	return nil, "", ErrEmbedderUnavailable
}
func (n *noopEmbedder) EmbedQuery(_ context.Context, _ string) ([]float32, string, error) {
	return nil, "", ErrEmbedderUnavailable
}
func (n *noopEmbedder) BatchEmbedDocuments(_ context.Context, _ []BatchEmbedDocumentInput) ([][]float32, string, error) {
	return nil, "", ErrEmbedderUnavailable
}

type geminiEmbedder struct {
	apiKey      string
	model       string
	queryClient *http.Client
	batchClient *http.Client
}

func (e *geminiEmbedder) Enabled() bool     { return e.apiKey != "" }
func (e *geminiEmbedder) ModelName() string { return e.model }

func (e *geminiEmbedder) Embed(ctx context.Context, text string) ([]float32, string, error) {
	return e.EmbedDocument(ctx, "", text)
}

func (e *geminiEmbedder) EmbedDocument(ctx context.Context, title, text string) ([]float32, string, error) {
	return e.embedSingle(ctx, e.batchClient, text, TaskTypeRetrievalDocument, title)
}

func (e *geminiEmbedder) EmbedQuery(ctx context.Context, query string) ([]float32, string, error) {
	qCtx, cancel := context.WithTimeout(ctx, defaultQueryEmbedTimeout)
	defer cancel()
	return e.embedSingle(qCtx, e.queryClient, query, TaskTypeRetrievalQuery, "")
}

func (e *geminiEmbedder) buildEmbedRequest(text, taskType, title string) map[string]any {
	reqBody := map[string]any{
		"model": "models/" + e.model,
		"content": map[string]any{
			"parts": []map[string]string{
				{"text": text},
			},
		},
		"taskType":             taskType,
		"outputDimensionality": EmbeddingDimensions,
	}
	if taskType == TaskTypeRetrievalDocument && strings.TrimSpace(title) != "" {
		reqBody["title"] = strings.TrimSpace(title)
	}
	return reqBody
}

func (e *geminiEmbedder) embedSingle(ctx context.Context, client *http.Client, text, taskType, title string) ([]float32, string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, "", fmt.Errorf("empty text for embedding")
	}

	payload, err := json.Marshal(e.buildEmbedRequest(trimmed, taskType, title))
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

	resp, err := client.Do(req)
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
	if parsed.Embedding == nil || len(parsed.Embedding.Values) != EmbeddingDimensions {
		return nil, "", fmt.Errorf("gemini embed returned unexpected dimensions")
	}

	return NormalizeL2(parsed.Embedding.Values), e.model, nil
}

func (e *geminiEmbedder) BatchEmbedDocuments(ctx context.Context, docs []BatchEmbedDocumentInput) ([][]float32, string, error) {
	if len(docs) == 0 {
		return nil, e.model, nil
	}

	allVecs := make([][]float32, 0, len(docs))
	for start := 0; start < len(docs); start += maxBatchEmbedChunkSize {
		end := start + maxBatchEmbedChunkSize
		if end > len(docs) {
			end = len(docs)
		}
		chunk := docs[start:end]

		requests := make([]map[string]any, 0, len(chunk))
		for _, d := range chunk {
			requests = append(requests, e.buildEmbedRequest(strings.TrimSpace(d.Text), TaskTypeRetrievalDocument, d.Title))
		}
		payload, err := json.Marshal(map[string]any{"requests": requests})
		if err != nil {
			return nil, "", fmt.Errorf("marshal gemini batch embed request: %w", err)
		}

		endpoint := fmt.Sprintf("%s/%s:batchEmbedContents", geminiAPIBaseURL, url.PathEscape(e.model))
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, "", fmt.Errorf("create gemini batch embed request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", e.apiKey)

		resp, err := e.batchClient.Do(req)
		if err != nil {
			return nil, "", fmt.Errorf("call gemini batch embed api: %w", err)
		}
		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			return nil, "", fmt.Errorf("read gemini batch embed response: %w", readErr)
		}

		var parsed struct {
			Embeddings []struct {
				Values []float32 `json:"values"`
			} `json:"embeddings"`
			Error *APIError `json:"error,omitempty"`
		}
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			if resp.StatusCode >= 400 {
				return nil, "", fmt.Errorf("gemini batch embed http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
			}
			return nil, "", fmt.Errorf("unmarshal gemini batch embed response: %w", err)
		}
		if resp.StatusCode >= 400 {
			if parsed.Error != nil {
				return nil, "", fmt.Errorf("gemini batch embed error (%d %s): %s", parsed.Error.Code, parsed.Error.Status, parsed.Error.Message)
			}
			return nil, "", fmt.Errorf("gemini batch embed http %d", resp.StatusCode)
		}
		if len(parsed.Embeddings) != len(chunk) {
			return nil, "", fmt.Errorf("gemini batch embed count mismatch: got %d want %d", len(parsed.Embeddings), len(chunk))
		}

		for _, emb := range parsed.Embeddings {
			if len(emb.Values) != EmbeddingDimensions {
				return nil, "", fmt.Errorf("gemini batch embed unexpected dimension: %d", len(emb.Values))
			}
			allVecs = append(allVecs, NormalizeL2(emb.Values))
		}
	}

	return allVecs, e.model, nil
}
