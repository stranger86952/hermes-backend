// File: internal/service/ai_service.go
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/ai"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	maxAIImagesPerRequest = 4
	maxChatHistoryCount   = 12
	maxToolCallRounds     = 3
)

var (
	compareObjectPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,50}$`)
	itemPathPattern      = regexp.MustCompile(`^/items/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})(?:[/?#]|$)`)
	dynamicAllowedPaths  = regexp.MustCompile(`^/(items|orders|negotiations)/[0-9a-fA-F-]{36}$`)
)

// ItemSearcher は商品検索・詳細取得を抽象化するインターフェース（Phase 5 でハイブリッド検索へ差し替え可能）。
type ItemSearcher interface {
	List(ctx context.Context, in ListItemsInput) (*model.ItemListResponse, error)
	GetDetail(ctx context.Context, itemID, viewerUserID string) (*model.ItemDetailResponse, error)
}

// WishlistManager はウィッシュリスト操作を抽象化するインターフェース。
type WishlistManager interface {
	UpsertWishlistWithSource(ctx context.Context, userID, itemID, addedBy string, agentTaskID *string, rawNote *string) (*model.WishlistEntry, bool, error)
	DeleteWishlist(ctx context.Context, userID, itemID string) error
}

type AIService struct {
	aiRepo      *repository.AIRepository
	gemini      *ai.GeminiClient
	itemSearch  ItemSearcher
	wishlistMgr WishlistManager
}

func NewAIService(
	aiRepo *repository.AIRepository,
	gemini *ai.GeminiClient,
	itemSearch ItemSearcher,
	wishlistMgr WishlistManager,
) *AIService {
	return &AIService{
		aiRepo:      aiRepo,
		gemini:      gemini,
		itemSearch:  itemSearch,
		wishlistMgr: wishlistMgr,
	}
}

// ==========================================
// AI設定
// ==========================================

func (s *AIService) GetSettings(ctx context.Context, userID string) (*model.AISettings, error) {
	settings, err := s.aiRepo.GetOrCreateSettings(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return settings, nil
}

func (s *AIService) UpdateSettings(ctx context.Context, userID string, req model.UpdateAISettingsRequest) (*model.AISettings, error) {
	fieldErrors := map[string]any{}
	params := repository.UpdateAISettingsParams{}

	if req.CustomInstructions.Set {
		if req.CustomInstructions.Null {
			params.CustomInstructions = model.Optional[string]{Set: true, Null: true}
		} else {
			v := strings.TrimSpace(req.CustomInstructions.Value)
			if utf8.RuneCountInString(v) > 2000 {
				fieldErrors["customInstructions"] = "カスタム指示は2000文字以内で入力してください。"
			} else if v == "" {
				params.CustomInstructions = model.Optional[string]{Set: true, Null: true}
			} else {
				params.CustomInstructions = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.DefaultCompareObject.Set {
		if req.DefaultCompareObject.Null {
			fieldErrors["defaultCompareObject"] = "defaultCompareObjectはnullにできません。"
		} else {
			v := strings.TrimSpace(req.DefaultCompareObject.Value)
			if !compareObjectPattern.MatchString(v) {
				fieldErrors["defaultCompareObject"] = "defaultCompareObjectの形式が不正です。"
			} else {
				params.DefaultCompareObject = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.AllowAutoWishlist.Set {
		if req.AllowAutoWishlist.Null {
			fieldErrors["allowAutoWishlist"] = "allowAutoWishlistはnullにできません。"
		} else {
			params.AllowAutoWishlist = req.AllowAutoWishlist
		}
	}

	if req.AllowAutoNegotiation.Set {
		if req.AllowAutoNegotiation.Null {
			fieldErrors["allowAutoNegotiation"] = "allowAutoNegotiationはnullにできません。"
		} else {
			params.AllowAutoNegotiation = req.AllowAutoNegotiation
		}
	}

	if req.AllowAutoPurchase.Set {
		if req.AllowAutoPurchase.Null {
			fieldErrors["allowAutoPurchase"] = "allowAutoPurchaseはnullにできません。"
		} else {
			params.AllowAutoPurchase = req.AllowAutoPurchase
		}
	}

	if req.MaxAutoPurchasePrice.Set {
		if req.MaxAutoPurchasePrice.Null || req.MaxAutoPurchasePrice.Value < 0 {
			fieldErrors["maxAutoPurchasePrice"] = "maxAutoPurchasePriceは0以上の整数で指定してください。"
		} else {
			params.MaxAutoPurchasePrice = req.MaxAutoPurchasePrice
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	updated, err := s.aiRepo.UpdateSettings(ctx, userID, params)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return updated, nil
}

// ==========================================
// セッション履歴
// ==========================================

func (s *AIService) ListSessions(ctx context.Context, userID string) (*model.AISessionListResponse, error) {
	items, err := s.aiRepo.ListSessionsByUser(ctx, userID, 50)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.AISessionListResponse{Items: items}, nil
}

func (s *AIService) ListSessionMessages(ctx context.Context, sessionID, userID string) (*model.AIMessageListResponse, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "チャットセッションが見つかりません。", nil)
	}

	session, err := s.aiRepo.FindSessionByID(ctx, id, userID)
	if err != nil {
		if errors.Is(err, repository.ErrAISessionNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "チャットセッションが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrAISessionForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このチャットセッションを閲覧する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	messages, err := s.aiRepo.ListMessagesBySession(ctx, id)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	return &model.AIMessageListResponse{
		Session: *session,
		Items:   messages,
	}, nil
}

// ==========================================
// 出品時AIサイズ推定（POST /api/v1/ai/estimate-size）
// ==========================================

type listingDraftEstimate struct {
	model.EstimateSizeResponse
	SuggestedCategoryID *uint32 `json:"suggestedCategoryId"`
	SuggestedPrice      *int    `json:"suggestedPrice"`
}

func (s *AIService) EstimateSize(ctx context.Context, req model.EstimateSizeRequest) (*model.EstimateSizeResponse, error) {
	if !s.gemini.IsConfigured() {
		return nil, model.NewAppError(http.StatusServiceUnavailable, model.ErrCodeAIUnavailable, "AI機能が現在利用できません（GEMINI_API_KEY未設定）。", nil)
	}

	fieldErrors := map[string]any{}
	title := strings.TrimSpace(req.Title)
	desc := strings.TrimSpace(req.Description)
	imageURLs := cleanImageURLs(req.ImageUrls, fieldErrors)

	if len(imageURLs) == 0 && title == "" && desc == "" {
		fieldErrors["input"] = "画像（imageUrls）または商品名・説明文のいずれかを指定してください。"
	}
	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	categories, err := s.aiRepo.ListCategoriesForPrompt(ctx)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	draft, err := s.runSizeAndDraftEstimation(ctx, imageURLs, title, desc, req.CategoryID, categories)
	if err != nil {
		return nil, err
	}
	return &draft.EstimateSizeResponse, nil
}

func (s *AIService) runSizeAndDraftEstimation(
	ctx context.Context,
	imageURLs []string,
	title, description string,
	categoryID *uint32,
	categories []repository.PromptCategory,
) (*listingDraftEstimate, error) {
	parts := make([]ai.Part, 0, len(imageURLs)+1)

	loadedImages := 0
	for _, u := range imageURLs {
		inline, err := s.gemini.LoadImageAsInlineData(ctx, u)
		if err != nil {
			log.Printf("estimate-size skip image %s: %v", u, err)
			continue
		}
		parts = append(parts, ai.Part{InlineData: inline})
		loadedImages++
	}
	if len(imageURLs) > 0 && loadedImages == 0 && title == "" && description == "" {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "指定された画像を読み込めませんでした。URLを確認してください。", nil)
	}

	var catLines []string
	selectedCatName := ""
	for _, c := range categories {
		catLines = append(catLines, fmt.Sprintf("- %d: %s", c.ID, c.Name))
		if categoryID != nil && *categoryID == c.ID {
			selectedCatName = c.Name
		}
	}

	var prompt strings.Builder
	prompt.WriteString("フリマアプリの出品補助として、提供された商品画像や情報から商品の実寸（ミリメートル単位）と出品案を推定し、指定されたJSON形式で出力してください。\n")
	if title != "" {
		prompt.WriteString("商品名・メモ: " + title + "\n")
	}
	if description != "" {
		prompt.WriteString("商品説明・補足: " + description + "\n")
	}
	if selectedCatName != "" {
		prompt.WriteString(fmt.Sprintf("指定カテゴリ: %s (ID=%d)\n", selectedCatName, *categoryID))
	}
	if len(catLines) > 0 {
		prompt.WriteString("利用可能なカテゴリ一覧:\n" + strings.Join(catLines, "\n") + "\n")
	}
	prompt.WriteString("注意:\n")
	prompt.WriteString("- widthMm（幅）, depthMm（奥行/厚み）, heightMm（高さ）は必ず正の実数（mm）で現実的な推定値を返してください。\n")
	prompt.WriteString("- weightG は推定重量（グラム整数、不明なら null）。\n")
	prompt.WriteString("- sizeLabel は「A4相当」「Mサイズ」「コンパクト」等の短い目安表記（不要なら null）。\n")
	prompt.WriteString("- confidence は high / medium / low のいずれか。\n")
	prompt.WriteString("- reasoning, suggestedTitle, suggestedDescription は自然な日本語で記述してください。\n")
	prompt.WriteString("- suggestedCategoryId は最も適切なカテゴリID（整数）、suggestedPrice は一般的な中古目安価格（円・整数）。\n")

	parts = append(parts, ai.Part{Text: prompt.String()})

	temp := 0.2
	resp, err := s.gemini.GenerateContent(ctx, ai.GenerateContentRequest{
		Contents: []ai.Content{{Role: "user", Parts: parts}},
		GenerationConfig: &ai.GenerationConfig{
			Temperature:      &temp,
			ResponseMimeType: "application/json",
			ResponseSchema:   estimateSizeResponseSchema(),
		},
	})
	if err != nil {
		if errors.Is(err, ai.ErrAPIKeyNotConfigured) {
			return nil, model.NewAppError(http.StatusServiceUnavailable, model.ErrCodeAIUnavailable, "AI機能が現在利用できません。", nil)
		}
		log.Printf("gemini estimate-size error: %v", err)
		return nil, model.NewAppError(http.StatusBadGateway, model.ErrCodeAIUpstreamError, "AIサイズ推定の呼び出しに失敗しました。", nil)
	}

	rawJSON := extractJSONText(ai.ExtractText(resp))
	var parsed listingDraftEstimate
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		log.Printf("gemini estimate-size invalid json (%v): %s", err, rawJSON)
		return nil, model.NewAppError(http.StatusBadGateway, model.ErrCodeAIUpstreamError, "AIサイズ推定結果の解析に失敗しました。", nil)
	}

	normalizeEstimate(&parsed, title, description)
	return &parsed, nil
}

func estimateSizeResponseSchema() map[string]any {
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"widthMm":              map[string]any{"type": "NUMBER"},
			"depthMm":              map[string]any{"type": "NUMBER"},
			"heightMm":             map[string]any{"type": "NUMBER"},
			"weightG":              map[string]any{"type": "INTEGER", "nullable": true},
			"sizeLabel":            map[string]any{"type": "STRING", "nullable": true},
			"confidence":           map[string]any{"type": "STRING", "enum": []string{"high", "medium", "low"}},
			"reasoning":            map[string]any{"type": "STRING"},
			"suggestedTitle":       map[string]any{"type": "STRING"},
			"suggestedDescription": map[string]any{"type": "STRING"},
			"suggestedCategoryId":  map[string]any{"type": "INTEGER", "nullable": true},
			"suggestedPrice":       map[string]any{"type": "INTEGER", "nullable": true},
		},
		"required": []string{
			"widthMm", "depthMm", "heightMm", "confidence", "reasoning", "suggestedTitle", "suggestedDescription",
		},
	}
}

func normalizeEstimate(est *listingDraftEstimate, fallbackTitle, fallbackDesc string) {
	est.WidthMM = roundOneDecimal(clampPositive(est.WidthMM, 150))
	est.DepthMM = roundOneDecimal(clampPositive(est.DepthMM, 50))
	est.HeightMM = roundOneDecimal(clampPositive(est.HeightMM, 200))

	if est.WeightG != nil && *est.WeightG <= 0 {
		est.WeightG = nil
	}
	if est.SizeLabel != nil {
		v := strings.TrimSpace(*est.SizeLabel)
		if v == "" {
			est.SizeLabel = nil
		} else {
			est.SizeLabel = &v
		}
	}
	switch strings.ToLower(strings.TrimSpace(est.Confidence)) {
	case "high", "medium", "low":
		est.Confidence = strings.ToLower(strings.TrimSpace(est.Confidence))
	default:
		est.Confidence = "low"
	}
	est.Reasoning = strings.TrimSpace(est.Reasoning)
	if est.Reasoning == "" {
		est.Reasoning = "一般的な同等品のサイズを目安に推定しました。"
	}
	est.SuggestedTitle = strings.TrimSpace(est.SuggestedTitle)
	if est.SuggestedTitle == "" {
		est.SuggestedTitle = fallbackTitle
	}
	est.SuggestedDescription = strings.TrimSpace(est.SuggestedDescription)
	if est.SuggestedDescription == "" {
		est.SuggestedDescription = fallbackDesc
	}
	if est.SuggestedPrice != nil && *est.SuggestedPrice <= 0 {
		est.SuggestedPrice = nil
	}
}

// ==========================================
// AI単一窓口チャット（POST /api/v1/ai/chat）
// ==========================================

func (s *AIService) Chat(ctx context.Context, userID string, req model.AIChatRequest) (*model.AIChatResponse, error) {
	if !s.gemini.IsConfigured() {
		return nil, model.NewAppError(http.StatusServiceUnavailable, model.ErrCodeAIUnavailable, "AI機能が現在利用できません（GEMINI_API_KEY未設定）。", nil)
	}

	fieldErrors := map[string]any{}
	imageURLs := cleanImageURLs(req.ImageUrls, fieldErrors)

	msgText := strings.TrimSpace(req.Message)
	if msgText == "" && len(imageURLs) > 0 {
		msgText = "添付した画像の内容を確認してください。"
	}
	if n := utf8.RuneCountInString(msgText); n == 0 || n > 4000 {
		fieldErrors["message"] = "メッセージは1文字以上4000文字以内で入力してください。"
	}
	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	// 1. セッション解決（新規作成 or 所有者検証）
	var sessionID string
	if req.SessionID == nil || strings.TrimSpace(*req.SessionID) == "" {
		sessionID = uuid.NewString()
		title := truncateRunes(msgText, 30)
		if _, err := s.aiRepo.CreateSession(ctx, sessionID, userID, &title); err != nil {
			return nil, model.WrapInternalError(err)
		}
	} else {
		sessionID = strings.TrimSpace(*req.SessionID)
		if _, err := s.aiRepo.FindSessionByID(ctx, sessionID, userID); err != nil {
			if errors.Is(err, repository.ErrAISessionNotFound) {
				return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "チャットセッションが見つかりません。", nil)
			}
			if errors.Is(err, repository.ErrAISessionForbidden) {
				return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このチャットセッションへアクセスする権限がありません。", nil)
			}
			return nil, model.WrapInternalError(err)
		}
	}

	// 2. 直近履歴を取得してから最新ユーザー発言を保存
	recentHistory, err := s.aiRepo.ListRecentMessagesBySession(ctx, sessionID, maxChatHistoryCount)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	if err := s.aiRepo.CreateMessage(ctx, repository.CreateAIMessageParams{
		ID:                uuid.NewString(),
		SessionID:         sessionID,
		Role:              "user",
		Content:           msgText,
		AttachedImageURLs: imageURLs,
	}); err != nil {
		return nil, model.WrapInternalError(err)
	}

	// 3. コンテキスト収集（AI設定・カテゴリ・閲覧中商品）
	settings, err := s.aiRepo.GetOrCreateSettings(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	categories, err := s.aiRepo.ListCategoriesForPrompt(ctx)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	var currentItem *model.ItemDetailResponse
	if itemID := extractItemIDFromPath(req.CurrentPath); itemID != "" {
		if detail, detailErr := s.itemSearch.GetDetail(ctx, itemID, userID); detailErr == nil {
			currentItem = detail
		}
	}

	systemPrompt := buildChatSystemPrompt(settings, categories, req.CurrentPath, currentItem)

	// 4. Gemini 入力 Contents を組み立て（直近履歴＋最新ユーザー発話＋添付画像）
	contents := make([]ai.Content, 0, len(recentHistory)+1)
	for _, h := range recentHistory {
		role := "user"
		if h.Role == "assistant" {
			role = "model"
		}
		text := strings.TrimSpace(h.Content)
		if text == "" {
			continue
		}
		contents = append(contents, ai.Content{
			Role:  role,
			Parts: []ai.Part{{Text: text}},
		})
	}

	latestParts := make([]ai.Part, 0, len(imageURLs)+1)
	for _, u := range imageURLs {
		inline, imgErr := s.gemini.LoadImageAsInlineData(ctx, u)
		if imgErr != nil {
			log.Printf("ai chat skip image %s: %v", u, imgErr)
			continue
		}
		latestParts = append(latestParts, ai.Part{InlineData: inline})
	}
	latestParts = append(latestParts, ai.Part{Text: msgText})
	contents = append(contents, ai.Content{
		Role:  "user",
		Parts: latestParts,
	})

	// 5. Gemini Function Calling ループ（最大3回）
	tools := buildChatTools()
	toolCallsLog := make([]model.AIToolCallRecord, 0)
	uiActions := make([]model.UIAction, 0)

	execCtx := &toolExecContext{
		userID:      userID,
		settings:    settings,
		categories:  categories,
		currentItem: currentItem,
		imageURLs:   imageURLs,
	}

	var assistantText string
	temp := 0.3

	for round := 0; round < maxToolCallRounds; round++ {
		resp, callErr := s.gemini.GenerateContent(ctx, ai.GenerateContentRequest{
			SystemInstruction: &ai.Content{Parts: []ai.Part{{Text: systemPrompt}}},
			Contents:          contents,
			Tools:             tools,
			GenerationConfig:  &ai.GenerationConfig{Temperature: &temp},
		})
		if callErr != nil {
			log.Printf("gemini chat error (round=%d): %v", round, callErr)
			return nil, model.NewAppError(http.StatusBadGateway, model.ErrCodeAIUpstreamError, "AI応答の生成に失敗しました。時間をおいて再度お試しください。", nil)
		}

		calls := ai.ExtractFunctionCalls(resp)
		if len(calls) == 0 {
			assistantText = ai.ExtractText(resp)
			break
		}

		// モデル応答（thoughtSignature 含む）をそのまま次ターン履歴に追加
		modelContent := resp.Candidates[0].Content
		if modelContent.Role == "" {
			modelContent.Role = "model"
		}
		contents = append(contents, modelContent)

		responseParts := make([]ai.Part, 0, len(calls))
		for _, fc := range calls {
			result, producedActions := s.executeTool(ctx, execCtx, fc.Name, fc.Args)
			toolCallsLog = append(toolCallsLog, model.AIToolCallRecord{
				Name:   fc.Name,
				Args:   fc.Args,
				Result: result,
			})
			uiActions = append(uiActions, producedActions...)
			responseParts = append(responseParts, ai.Part{
				FunctionResponse: &ai.FunctionResponse{
					Name:     fc.Name,
					Response: result,
				},
			})
		}

		contents = append(contents, ai.Content{
			Role:  "user",
			Parts: responseParts,
		})
	}

	// ツール呼び出し上限に達してまだ応答本文がない場合は、ツール無しで最終テキスト生成
	if assistantText == "" && len(toolCallsLog) > 0 {
		resp, callErr := s.gemini.GenerateContent(ctx, ai.GenerateContentRequest{
			SystemInstruction: &ai.Content{Parts: []ai.Part{{Text: systemPrompt}}},
			Contents:          contents,
			GenerationConfig:  &ai.GenerationConfig{Temperature: &temp},
		})
		if callErr == nil {
			assistantText = ai.ExtractText(resp)
		}
	}

	if strings.TrimSpace(assistantText) == "" {
		assistantText = buildFallbackAssistantMessage(uiActions)
	}

	// 6. アシスタント応答を保存
	if err := s.aiRepo.CreateMessage(ctx, repository.CreateAIMessageParams{
		ID:        uuid.NewString(),
		SessionID: sessionID,
		Role:      "assistant",
		Content:   assistantText,
		ToolCalls: toolCallsLog,
		UIActions: uiActions,
	}); err != nil {
		return nil, model.WrapInternalError(err)
	}

	return &model.AIChatResponse{
		SessionID: sessionID,
		Message:   assistantText,
		UIActions: uiActions,
	}, nil
}

// ==========================================
// ツール定義・実行ロジック（7ツール）
// ==========================================

type toolExecContext struct {
	userID      string
	settings    *model.AISettings
	categories  []repository.PromptCategory
	currentItem *model.ItemDetailResponse
	imageURLs   []string
}

func buildChatSystemPrompt(
	settings *model.AISettings,
	categories []repository.PromptCategory,
	currentPath string,
	currentItem *model.ItemDetailResponse,
) string {
	var b strings.Builder
	b.WriteString("あなたはフリマアプリ「Hermes」の単一AIアシスタントです。\n")
	b.WriteString("ユーザーの要望に応じて適切なツールを呼び出し、商品検索・画面案内・実寸サイズ比較・出品下書き作成・ウィッシュリスト管理・値下げ交渉提案を支援します。\n\n")
	b.WriteString("【応答ルール】\n")
	b.WriteString("- 簡潔で丁寧な自然な日本語で応答してください。\n")
	b.WriteString("- 内部のツール名、UUID、JSONキー、BM25やRAGなどの技術用語をユーザー向け本文へ決して露出させないでください。\n")
	b.WriteString("- 確認が必要な操作（値下げ交渉オファーの提案、出品フォーム入力案の作成）を行った場合は、画面の確認カードから内容を確認のうえ実行できる旨を短く案内してください。\n")
	b.WriteString("- 商品検索を依頼されたら必ず search_items を呼び出してください。\n")
	b.WriteString("- サイズ比較を依頼されたら必ず open_size_compare を呼び出してください。\n\n")

	if settings != nil {
		b.WriteString(fmt.Sprintf("【ユーザーAI設定】\n- デフォルト比較対象: %s\n", settings.DefaultCompareObject))
		if settings.CustomInstructions != nil && strings.TrimSpace(*settings.CustomInstructions) != "" {
			b.WriteString("- ユーザーカスタム指示: " + strings.TrimSpace(*settings.CustomInstructions) + "\n")
		}
		b.WriteString("\n")
	}

	if len(categories) > 0 {
		b.WriteString("【カテゴリ一覧（id: 名称）】\n")
		for _, c := range categories {
			b.WriteString(fmt.Sprintf("- %d: %s\n", c.ID, c.Name))
		}
		b.WriteString("\n")
	}

	if p := strings.TrimSpace(currentPath); p != "" {
		b.WriteString("【現在の閲覧画面パス】\n- " + p + "\n")
	}

	if currentItem != nil {
		b.WriteString("【現在閲覧中の商品（ユーザーが「この商品」「これ」と言った場合はこの itemId を使うこと）】\n")
		b.WriteString(fmt.Sprintf("- itemId: %s\n", currentItem.ID))
		b.WriteString(fmt.Sprintf("- 商品名: %s\n", currentItem.Title))
		b.WriteString(fmt.Sprintf("- カテゴリ: %s (ID=%d)\n", currentItem.Category.Name, currentItem.CategoryID))
		b.WriteString(fmt.Sprintf("- 現在価格: ¥%d（販売状態: %s, 商品の状態: %s）\n", currentItem.EffectivePrice, currentItem.SaleStatus, currentItem.ItemCondition))
		if currentItem.WidthMM != nil && currentItem.DepthMM != nil && currentItem.HeightMM != nil {
			b.WriteString(fmt.Sprintf("- 登録済み実寸: 幅%.1fmm × 奥行%.1fmm × 高さ%.1fmm\n", *currentItem.WidthMM, *currentItem.DepthMM, *currentItem.HeightMM))
		} else {
			b.WriteString("- 登録済み実寸: 未登録（open_size_compare 実行時に自動推定可能）\n")
		}
		b.WriteString("- 説明抜粋: " + truncateRunes(currentItem.Description, 200) + "\n")
	}

	return b.String()
}

func buildChatTools() []ai.Tool {
	return []ai.Tool{
		{
			FunctionDeclarations: []ai.FunctionDeclaration{
				{
					Name:        "search_items",
					Description: "商品を検索し、検索結果一覧画面への遷移とおすすめ商品カード表示を行う。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"query":      map[string]any{"type": "STRING", "description": "検索キーワード"},
							"categoryId": map[string]any{"type": "INTEGER", "description": "カテゴリID"},
							"minPrice":   map[string]any{"type": "INTEGER", "description": "最低価格（円）"},
							"maxPrice":   map[string]any{"type": "INTEGER", "description": "最高価格（円）"},
							"saleStatus": map[string]any{"type": "STRING", "enum": []string{"on_sale", "sold", "all"}, "description": "販売状態フィルタ（デフォルト on_sale）"},
						},
					},
				},
				{
					Name:        "navigate_page",
					Description: "アプリ内の指定ページへ画面遷移する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"path":   map[string]any{"type": "STRING", "description": "遷移先パス（/items, /sell, /negotiations, /wishlists, /orders, /mypage, /agents 等）"},
							"reason": map[string]any{"type": "STRING", "description": "ユーザー向け遷移案内テキスト"},
						},
						"required": []string{"path", "reason"},
					},
				},
				{
					Name:        "open_size_compare",
					Description: "指定した商品の実寸サイズ比較ビューを開く。寸法未登録の商品でも自動推定して比較表示する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"itemId":          map[string]any{"type": "STRING", "description": "対象商品のUUID"},
							"referenceObject": map[string]any{"type": "STRING", "description": "比較対象オブジェクトID（例: a4_paper, smartphone, pet_bottle_500ml, credit_card, laptop_13inch）"},
						},
						"required": []string{"itemId"},
					},
				},
				{
					Name:        "prepare_listing_draft",
					Description: "添付画像や説明メモから商品のサイズ・タイトル・説明・カテゴリを推定し、出品フォームの下書き確認カードを提示する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"imageUrls": map[string]any{
								"type":        "ARRAY",
								"items":       map[string]any{"type": "STRING"},
								"description": "商品画像のURL一覧（省略時はユーザーが添付した画像を使用）",
							},
							"note": map[string]any{"type": "STRING", "description": "商品名や状態などの補足メモ"},
						},
					},
				},
				{
					Name:        "manage_wishlist",
					Description: "対象商品をウィッシュリストへ追加または削除する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"action": map[string]any{"type": "STRING", "enum": []string{"add", "remove"}, "description": "操作種別"},
							"itemId": map[string]any{"type": "STRING", "description": "対象商品のUUID"},
							"note":   map[string]any{"type": "STRING", "description": "追加時のメモ（任意）"},
						},
						"required": []string{"action", "itemId"},
					},
				},
				{
					Name:        "propose_negotiation",
					Description: "販売中商品への値下げ交渉オファー案を作成し、送信前の確認カードをユーザーへ提示する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"itemId":        map[string]any{"type": "STRING", "description": "対象商品のUUID"},
							"proposedPrice": map[string]any{"type": "INTEGER", "description": "希望購入価格（円）"},
							"message":       map[string]any{"type": "STRING", "description": "出品者へ送る丁寧な交渉メッセージ案"},
						},
						"required": []string{"itemId", "proposedPrice", "message"},
					},
				},
				{
					Name:        "create_agent_task",
					Description: "定期実行の自動探索エージェント登録を受け付ける。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"name":        map[string]any{"type": "STRING", "description": "エージェントタスク名"},
							"searchQuery": map[string]any{"type": "STRING", "description": "監視する検索キーワード"},
							"maxPrice":    map[string]any{"type": "INTEGER", "description": "希望上限価格（円）"},
							"actionMode":  map[string]any{"type": "STRING", "enum": []string{"notify", "wishlist", "negotiate", "purchase"}, "description": "発見時の動作モード"},
						},
						"required": []string{"name", "searchQuery"},
					},
				},
			},
		},
	}
}

func (s *AIService) executeTool(
	ctx context.Context,
	ec *toolExecContext,
	name string,
	args map[string]any,
) (map[string]any, []model.UIAction) {
	switch name {
	case "search_items":
		return s.toolSearchItems(ctx, ec, args)
	case "navigate_page":
		return s.toolNavigatePage(args)
	case "open_size_compare":
		return s.toolOpenSizeCompare(ctx, ec, args)
	case "prepare_listing_draft":
		return s.toolPrepareListingDraft(ctx, ec, args)
	case "manage_wishlist":
		return s.toolManageWishlist(ctx, ec, args)
	case "propose_negotiation":
		return s.toolProposeNegotiation(ctx, ec, args)
	case "create_agent_task":
		return s.toolCreateAgentTask(args)
	default:
		return map[string]any{"error": "unknown tool"}, nil
	}
}

func (s *AIService) toolSearchItems(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	queryStr := getArgString(args, "query")
	saleStatus := getArgString(args, "saleStatus")
	if saleStatus == "" {
		saleStatus = "on_sale"
	}

	var (
		categoryID *uint32
		minPrice   *int
		maxPrice   *int
	)
	if v, ok := getArgInt(args, "categoryId"); ok && v > 0 {
		u := uint32(v)
		categoryID = &u
	}
	if v, ok := getArgInt(args, "minPrice"); ok && v >= 0 {
		minPrice = &v
	}
	if v, ok := getArgInt(args, "maxPrice"); ok && v >= 0 {
		maxPrice = &v
	}

	listResp, err := s.itemSearch.List(ctx, ListItemsInput{
		Query:         queryStr,
		SearchMode:    "sql",
		CategoryID:    categoryID,
		MinPrice:      minPrice,
		MaxPrice:      maxPrice,
		SaleStatus:    saleStatus,
		Limit:         10,
		CurrentUserID: ec.userID,
	})
	if err != nil {
		return map[string]any{"error": "商品検索に失敗しました。"}, nil
	}

	urlQuery := map[string]string{}
	var descParts []string
	if queryStr != "" {
		urlQuery["q"] = queryStr
		descParts = append(descParts, "「"+queryStr+"」")
	}
	if categoryID != nil {
		urlQuery["categoryId"] = strconv.FormatUint(uint64(*categoryID), 10)
	}
	if minPrice != nil {
		urlQuery["minPrice"] = strconv.Itoa(*minPrice)
		descParts = append(descParts, fmt.Sprintf("¥%d以上", *minPrice))
	}
	if maxPrice != nil {
		urlQuery["maxPrice"] = strconv.Itoa(*maxPrice)
		descParts = append(descParts, fmt.Sprintf("¥%d以下", *maxPrice))
	}
	if saleStatus != "" {
		urlQuery["saleStatus"] = saleStatus
	}

	announcement := "検索結果を表示しています"
	if len(descParts) > 0 {
		announcement = "検索結果（" + strings.Join(descParts, "・") + "）を表示しています"
	}

	actions := []model.UIAction{
		{
			Type:          "NAVIGATE",
			ExecutionMode: "auto",
			Announcement:  announcement,
			Payload: map[string]any{
				"path":  "/items",
				"query": urlQuery,
			},
		},
	}

	topItems := listResp.Items
	if len(topItems) > 4 {
		topItems = topItems[:4]
	}
	if len(topItems) > 0 {
		actions = append(actions, model.UIAction{
			Type:          "SHOW_ITEM_CARDS",
			ExecutionMode: "auto",
			Payload: map[string]any{
				"items": topItems,
			},
		})
	}

	summaries := make([]map[string]any, 0, len(topItems))
	for _, it := range topItems {
		summaries = append(summaries, map[string]any{
			"id":             it.ID,
			"title":          it.Title,
			"effectivePrice": it.EffectivePrice,
			"itemCondition":  it.ItemCondition,
			"saleStatus":     it.SaleStatus,
		})
	}

	return map[string]any{
		"totalShown": len(listResp.Items),
		"topItems":   summaries,
	}, actions
}

func (s *AIService) toolNavigatePage(args map[string]any) (map[string]any, []model.UIAction) {
	path := strings.TrimSpace(getArgString(args, "path"))
	reason := strings.TrimSpace(getArgString(args, "reason"))
	if !isAllowedNavigatePath(path) {
		return map[string]any{"error": "指定された遷移先パスは許可されていません。"}, nil
	}
	if reason == "" {
		reason = "指定された画面を表示しています"
	}

	action := model.UIAction{
		Type:          "NAVIGATE",
		ExecutionMode: "auto",
		Announcement:  reason,
		Payload: map[string]any{
			"path": path,
		},
	}
	return map[string]any{"ok": true, "path": path}, []model.UIAction{action}
}

func (s *AIService) toolOpenSizeCompare(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	itemID := strings.TrimSpace(getArgString(args, "itemId"))
	if itemID == "" && ec.currentItem != nil {
		itemID = ec.currentItem.ID
	}
	if itemID == "" {
		return map[string]any{"error": "比較する商品が特定できませんでした。商品ページを開くか対象商品を指定してください。"}, nil
	}

	detail, err := s.itemSearch.GetDetail(ctx, itemID, ec.userID)
	if err != nil {
		return map[string]any{"error": "対象商品が見つかりませんでした。"}, nil
	}

	refObj := strings.TrimSpace(getArgString(args, "referenceObject"))
	if refObj == "" || !compareObjectPattern.MatchString(refObj) {
		if ec.settings != nil && ec.settings.DefaultCompareObject != "" {
			refObj = ec.settings.DefaultCompareObject
		} else {
			refObj = "a4_paper"
		}
	}

	var mainImageURL string
	if len(detail.Images) > 0 {
		mainImageURL = detail.Images[0].ImageURL
	}

	var (
		widthMM     float64
		depthMM     float64
		heightMM    float64
		sizeLabel   any = nil
		isEstimated     = false
	)
	if detail.SizeLabel != nil {
		sizeLabel = *detail.SizeLabel
	}

	if detail.WidthMM != nil && detail.DepthMM != nil && detail.HeightMM != nil {
		widthMM = *detail.WidthMM
		depthMM = *detail.DepthMM
		heightMM = *detail.HeightMM
	} else {
		// 寸法未登録の商品でも画像・タイトルから自動推定して比較ビューを開けるようにする
		var imgInputs []string
		if mainImageURL != "" {
			imgInputs = []string{mainImageURL}
		}
		catID := detail.CategoryID
		est, estErr := s.runSizeAndDraftEstimation(ctx, imgInputs, detail.Title, detail.Description, &catID, ec.categories)
		if estErr == nil && est != nil {
			widthMM = est.WidthMM
			depthMM = est.DepthMM
			heightMM = est.HeightMM
			if est.SizeLabel != nil {
				sizeLabel = *est.SizeLabel
			}
			isEstimated = true
		} else {
			widthMM, depthMM, heightMM = 150, 50, 200
			isEstimated = true
		}
	}

	action := model.UIAction{
		Type:          "OPEN_SIZE_COMPARE",
		ExecutionMode: "auto",
		Announcement:  fmt.Sprintf("「%s」のサイズ比較ビューを表示しています", detail.Title),
		Payload: map[string]any{
			"itemId":          detail.ID,
			"itemTitle":       detail.Title,
			"imageUrl":        mainImageURL,
			"widthMm":         widthMM,
			"depthMm":         depthMM,
			"heightMm":        heightMM,
			"sizeLabel":       sizeLabel,
			"isEstimated":     isEstimated,
			"referenceObject": refObj,
		},
	}

	return map[string]any{
		"ok":              true,
		"itemTitle":       detail.Title,
		"widthMm":         widthMM,
		"depthMm":         depthMM,
		"heightMm":        heightMM,
		"isEstimated":     isEstimated,
		"referenceObject": refObj,
	}, []model.UIAction{action}
}

func (s *AIService) toolPrepareListingDraft(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	note := strings.TrimSpace(getArgString(args, "note"))
	argURLs := getArgStringSlice(args, "imageUrls")
	if len(argURLs) == 0 {
		argURLs = ec.imageURLs
	}

	fieldErrors := map[string]any{}
	imageURLs := cleanImageURLs(argURLs, fieldErrors)
	if len(fieldErrors) > 0 || (len(imageURLs) == 0 && note == "") {
		return map[string]any{"error": "出品下書きを作成するための商品画像または説明メモが必要です。"}, nil
	}

	est, err := s.runSizeAndDraftEstimation(ctx, imageURLs, note, "", nil, ec.categories)
	if err != nil {
		return map[string]any{"error": "商品情報とサイズの推定に失敗しました。"}, nil
	}

	payload := map[string]any{
		"title":       est.SuggestedTitle,
		"description": est.SuggestedDescription,
		"widthMm":     est.WidthMM,
		"depthMm":     est.DepthMM,
		"heightMm":    est.HeightMM,
		"sizeSource":  "ai_estimated",
		"imageUrls":   imageURLs,
	}
	if est.SuggestedCategoryID != nil {
		payload["categoryId"] = *est.SuggestedCategoryID
	}
	if est.SuggestedPrice != nil {
		payload["basePrice"] = *est.SuggestedPrice
	}
	if est.WeightG != nil {
		payload["weightG"] = *est.WeightG
	}
	if est.SizeLabel != nil {
		payload["sizeLabel"] = *est.SizeLabel
	}

	action := model.UIAction{
		Type:          "FILL_LISTING_FORM",
		ExecutionMode: "confirm",
		Announcement:  "出品フォームの下書き案を作成しました",
		Payload:       payload,
	}

	return map[string]any{
		"ok":          true,
		"title":       est.SuggestedTitle,
		"widthMm":     est.WidthMM,
		"depthMm":     est.DepthMM,
		"heightMm":    est.HeightMM,
		"confidence":  est.Confidence,
		"reasoning":   est.Reasoning,
		"imageCounts": len(imageURLs),
	}, []model.UIAction{action}
}

func (s *AIService) toolManageWishlist(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	act := strings.TrimSpace(getArgString(args, "action"))
	itemID := strings.TrimSpace(getArgString(args, "itemId"))
	if itemID == "" && ec.currentItem != nil {
		itemID = ec.currentItem.ID
	}
	if itemID == "" {
		return map[string]any{"error": "対象商品が特定できませんでした。"}, nil
	}

	switch act {
	case "add":
		var notePtr *string
		if note := strings.TrimSpace(getArgString(args, "note")); note != "" {
			notePtr = &note
		}
		entry, _, err := s.wishlistMgr.UpsertWishlistWithSource(ctx, ec.userID, itemID, "ai", nil, notePtr)
		if err != nil {
			return map[string]any{"error": "ウィッシュリストへの追加に失敗しました。"}, nil
		}
		action := model.UIAction{
			Type:          "SHOW_TOAST",
			ExecutionMode: "auto",
			Payload: map[string]any{
				"message": fmt.Sprintf("「%s」をウィッシュリストに追加しました。", entry.Item.Title),
			},
		}
		return map[string]any{"ok": true, "action": "add", "itemTitle": entry.Item.Title}, []model.UIAction{action}

	case "remove":
		if err := s.wishlistMgr.DeleteWishlist(ctx, ec.userID, itemID); err != nil {
			return map[string]any{"error": "ウィッシュリストからの削除に失敗しました。"}, nil
		}
		action := model.UIAction{
			Type:          "SHOW_TOAST",
			ExecutionMode: "auto",
			Payload: map[string]any{
				"message": "ウィッシュリストから削除しました。",
			},
		}
		return map[string]any{"ok": true, "action": "remove"}, []model.UIAction{action}

	default:
		return map[string]any{"error": "actionは add または remove を指定してください。"}, nil
	}
}

func (s *AIService) toolProposeNegotiation(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	itemID := strings.TrimSpace(getArgString(args, "itemId"))
	if itemID == "" && ec.currentItem != nil {
		itemID = ec.currentItem.ID
	}
	proposedPrice, ok := getArgInt(args, "proposedPrice")
	message := strings.TrimSpace(getArgString(args, "message"))

	if itemID == "" {
		return map[string]any{"error": "交渉対象の商品が特定できませんでした。"}, nil
	}
	if !ok || proposedPrice <= 0 {
		return map[string]any{"error": "希望価格は1円以上の整数で指定してください。"}, nil
	}

	detail, err := s.itemSearch.GetDetail(ctx, itemID, ec.userID)
	if err != nil {
		return map[string]any{"error": "対象商品が見つかりませんでした。"}, nil
	}
	if detail.SellerID == ec.userID {
		return map[string]any{"error": "自分が出品した商品には交渉オファーを送れません。"}, nil
	}
	if detail.SaleStatus != "on_sale" {
		return map[string]any{"error": "この商品は現在販売中ではないため交渉できません。"}, nil
	}

	if message == "" {
		message = fmt.Sprintf("はじめまして。こちらの商品を ¥%d でお譲りいただくことは可能でしょうか？ご検討よろしくお願いいたします。", proposedPrice)
	}

	action := model.UIAction{
		Type:          "CONFIRM_ACTION",
		ExecutionMode: "confirm",
		Announcement:  fmt.Sprintf("「%s」への ¥%d 交渉オファー案を作成しました", detail.Title, proposedPrice),
		Payload: map[string]any{
			"actionType":    "SEND_NEGOTIATION_OFFER",
			"title":         fmt.Sprintf("¥%d で値下げ交渉オファーを送信", proposedPrice),
			"description":   fmt.Sprintf("「%s」（現在価格 ¥%d）の出品者へ ¥%d のオファーを送信します。", detail.Title, detail.EffectivePrice, proposedPrice),
			"itemId":        detail.ID,
			"itemTitle":     detail.Title,
			"proposedPrice": proposedPrice,
			"message":       message,
		},
	}

	return map[string]any{
		"ok":            true,
		"itemTitle":     detail.Title,
		"currentPrice":  detail.EffectivePrice,
		"proposedPrice": proposedPrice,
	}, []model.UIAction{action}
}

func (s *AIService) toolCreateAgentTask(args map[string]any) (map[string]any, []model.UIAction) {
	name := strings.TrimSpace(getArgString(args, "name"))
	query := strings.TrimSpace(getArgString(args, "searchQuery"))
	action := model.UIAction{
		Type:          "NAVIGATE",
		ExecutionMode: "auto",
		Announcement:  "自動探索エージェント画面へ移動しています",
		Payload: map[string]any{
			"path": "/agents",
		},
	}
	return map[string]any{
		"status":      "coming_soon",
		"message":     "自動探索エージェント登録機能は現在準備中です。エージェント画面へ案内しました。",
		"name":        name,
		"searchQuery": query,
	}, []model.UIAction{action}
}

// ==========================================
// ヘルパー関数
// ==========================================

func isAllowedNavigatePath(path string) bool {
	switch path {
	case "/", "/items", "/sell", "/negotiations", "/wishlists", "/orders", "/mypage", "/agents", "/settings", "/notifications":
		return true
	}
	return dynamicAllowedPaths.MatchString(path)
}

func extractItemIDFromPath(currentPath string) string {
	m := itemPathPattern.FindStringSubmatch(strings.TrimSpace(currentPath))
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func cleanImageURLs(raw []string, fieldErrors map[string]any) []string {
	if len(raw) > maxAIImagesPerRequest {
		fieldErrors["imageUrls"] = fmt.Sprintf("画像は最大%d枚まで指定できます。", maxAIImagesPerRequest)
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		trimmed := strings.TrimSpace(u)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 2048 || !isSafeImageURL(trimmed) {
			fieldErrors["imageUrls"] = "imageUrlsには http://, https://, または / で始まる有効なURLを指定してください。"
			return nil
		}
		out = append(out, trimmed)
	}
	return out
}

func getArgString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func getArgInt(args map[string]any, key string) (int, bool) {
	if args == nil {
		return 0, false
	}
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int(math.Round(t)), true
	case int:
		return t, true
	case int64:
		return int(t), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func getArgStringSlice(args map[string]any, key string) []string {
	if args == nil {
		return nil
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	slice, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(slice))
	for _, elem := range slice {
		if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func extractJSONText(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func clampPositive(v, fallback float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return fallback
	}
	if v > 100000 {
		return 100000
	}
	return v
}

func roundOneDecimal(v float64) float64 {
	return math.Round(v*10) / 10
}

func truncateRunes(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}

func buildFallbackAssistantMessage(actions []model.UIAction) string {
	for _, a := range actions {
		if strings.TrimSpace(a.Announcement) != "" {
			return a.Announcement + "。"
		}
	}
	return "ご要望を受け付けました。"
}