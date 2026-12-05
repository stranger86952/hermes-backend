// File: internal/ai/gemini_client.go
package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultGeminiModel   = "gemini-2.5-flash"
	geminiAPIBaseURL     = "https://generativelanguage.googleapis.com/v1beta/models"
	maxImageFetchBytes   = 5 * 1024 * 1024 // 5MB
	localUploadURLPrefix = "/api/v1/uploads/files/"
)

var (
	ErrAPIKeyNotConfigured = errors.New("GEMINI_API_KEY is not configured")
	ErrImageTooLarge       = errors.New("image exceeds 5MB limit")
	ErrUnsupportedImage    = errors.New("unsupported image content type")
)

type GeminiClient struct {
	apiKey         string
	model          string
	localUploadDir string
	apiHTTPClient  *http.Client
	imgHTTPClient  *http.Client
}

func NewGeminiClientFromEnv(localUploadDir string) *GeminiClient {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	modelName := strings.TrimSpace(os.Getenv("GEMINI_MODEL"))
	if modelName == "" {
		modelName = defaultGeminiModel
	}
	if strings.TrimSpace(localUploadDir) == "" {
		localUploadDir = "./uploads"
	}
	if apiKey == "" {
		log.Println("WARNING: GEMINI_API_KEY is not set; AI endpoints (/api/v1/ai/chat, /api/v1/ai/estimate-size) will return 503 until configured")
	}

	return &GeminiClient{
		apiKey:         apiKey,
		model:          modelName,
		localUploadDir: localUploadDir,
		apiHTTPClient: &http.Client{
			Timeout: 60 * time.Second,
		},
		imgHTTPClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (c *GeminiClient) IsConfigured() bool {
	return c != nil && c.apiKey != ""
}

func (c *GeminiClient) ModelName() string {
	if c == nil {
		return defaultGeminiModel
	}
	return c.model
}

// ==========================================
// Gemini REST API (v1beta) 型定義
// ==========================================

type GenerateContentRequest struct {
	SystemInstruction *Content          `json:"systemInstruction,omitempty"`
	Contents          []Content         `json:"contents"`
	Tools             []Tool            `json:"tools,omitempty"`
	GenerationConfig  *GenerationConfig `json:"generationConfig,omitempty"`
}

type GenerationConfig struct {
	Temperature      *float64       `json:"temperature,omitempty"`
	ResponseMimeType string         `json:"responseMimeType,omitempty"`
	ResponseSchema   map[string]any `json:"responseSchema,omitempty"`
}

type Tool struct {
	FunctionDeclarations []FunctionDeclaration `json:"functionDeclarations,omitempty"`
}

type FunctionDeclaration struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type Content struct {
	Role  string `json:"role,omitempty"`
	Parts []Part `json:"parts"`
}

type Part struct {
	Text             string            `json:"text,omitempty"`
	InlineData       *InlineData       `json:"inlineData,omitempty"`
	FunctionCall     *FunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *FunctionResponse `json:"functionResponse,omitempty"`
	Thought          *bool             `json:"thought,omitempty"`
	ThoughtSignature string            `json:"thoughtSignature,omitempty"`
}

type InlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type FunctionCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type FunctionResponse struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type GenerateContentResponse struct {
	Candidates []Candidate `json:"candidates"`
	Error      *APIError   `json:"error,omitempty"`
}

type Candidate struct {
	Content      Content `json:"content"`
	FinishReason string  `json:"finishReason,omitempty"`
}

type APIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

func (c *GeminiClient) GenerateContent(ctx context.Context, req GenerateContentRequest) (*GenerateContentResponse, error) {
	if !c.IsConfigured() {
		return nil, ErrAPIKeyNotConfigured
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal gemini request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/%s:generateContent", geminiAPIBaseURL, url.PathEscape(c.model))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create gemini http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", c.apiKey)

	resp, err := c.apiHTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call gemini api: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read gemini response: %w", err)
	}

	var parsed GenerateContentResponse
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("gemini api http %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		}
		return nil, fmt.Errorf("unmarshal gemini response: %w", err)
	}

	if resp.StatusCode >= 400 {
		if parsed.Error != nil {
			return nil, fmt.Errorf("gemini api error (%d %s): %s", parsed.Error.Code, parsed.Error.Status, parsed.Error.Message)
		}
		return nil, fmt.Errorf("gemini api http %d", resp.StatusCode)
	}

	if len(parsed.Candidates) == 0 {
		return nil, fmt.Errorf("gemini returned no candidates")
	}

	return &parsed, nil
}

// ExtractText は候補レスポンスから思考パート（thought=true）を除いたテキストを結合して返す。
func ExtractText(resp *GenerateContentResponse) string {
	if resp == nil || len(resp.Candidates) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range resp.Candidates[0].Content.Parts {
		if p.Thought != nil && *p.Thought {
			continue
		}
		if p.Text != "" {
			b.WriteString(p.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

// ExtractFunctionCalls は候補レスポンスから全 FunctionCall を抽出する。
func ExtractFunctionCalls(resp *GenerateContentResponse) []FunctionCall {
	if resp == nil || len(resp.Candidates) == 0 {
		return nil
	}
	calls := make([]FunctionCall, 0)
	for _, p := range resp.Candidates[0].Content.Parts {
		if p.FunctionCall != nil && p.FunctionCall.Name != "" {
			calls = append(calls, *p.FunctionCall)
		}
	}
	return calls
}

// LoadImageAsInlineData は画像URLを Gemini マルチモーダル入力用の InlineData へ変換する。
// ローカル配信URL (/api/v1/uploads/files/{filename}) は自己HTTPを避けて localUploadDir から直接読み込む。
func (c *GeminiClient) LoadImageAsInlineData(ctx context.Context, rawURL string) (*InlineData, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return nil, fmt.Errorf("empty image url")
	}

	// クエリ文字列が付いていてもファイル名抽出できるよう分離する
	cleanPath := u
	if idx := strings.IndexByte(cleanPath, '?'); idx >= 0 {
		cleanPath = cleanPath[:idx]
	}

	var (
		data []byte
		err  error
	)

	if strings.HasPrefix(cleanPath, localUploadURLPrefix) {
		filename := strings.TrimPrefix(cleanPath, localUploadURLPrefix)
		if filename == "" || strings.Contains(filename, "/") || strings.Contains(filename, "\\") || strings.Contains(filename, "..") {
			return nil, fmt.Errorf("invalid local upload filename")
		}
		fullPath := filepath.Join(c.localUploadDir, filename)
		info, statErr := os.Stat(fullPath)
		if statErr != nil {
			return nil, fmt.Errorf("stat local image %s: %w", filename, statErr)
		}
		if info.Size() > maxImageFetchBytes {
			return nil, ErrImageTooLarge
		}
		data, err = os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read local image %s: %w", filename, err)
		}
	} else if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if reqErr != nil {
			return nil, fmt.Errorf("create image fetch request: %w", reqErr)
		}
		resp, doErr := c.imgHTTPClient.Do(req)
		if doErr != nil {
			return nil, fmt.Errorf("fetch image url: %w", doErr)
		}
		defer resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("fetch image returned http %d", resp.StatusCode)
		}
		limited, readErr := io.ReadAll(io.LimitReader(resp.Body, maxImageFetchBytes+1))
		if readErr != nil {
			return nil, fmt.Errorf("read image body: %w", readErr)
		}
		if len(limited) > maxImageFetchBytes {
			return nil, ErrImageTooLarge
		}
		data = limited
	} else {
		return nil, fmt.Errorf("unsupported image url scheme")
	}

	if len(data) == 0 {
		return nil, fmt.Errorf("empty image data")
	}

	mimeType := detectImageMIME(data)
	if mimeType == "" {
		return nil, ErrUnsupportedImage
	}

	return &InlineData{
		MimeType: mimeType,
		Data:     base64.StdEncoding.EncodeToString(data),
	}, nil
}

func detectImageMIME(data []byte) string {
	detected := http.DetectContentType(data)
	switch detected {
	case "image/jpeg", "image/png", "image/webp":
		return detected
	}
	// Go の DetectContentType は WebP を判別するが念のため RIFF+WEBP ヘッダも確認
	if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}