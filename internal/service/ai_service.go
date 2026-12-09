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
	maxAIChatMessageLength   = 4000
	maxCustomInstructionsLen = 2000
	maxAttachedImagesPerTurn = 4
	maxChatHistoryMessages   = 12
	maxToolCallRounds        = 4
)

var itemDetailPathRegex = regexp.MustCompile(`^/items/([0-9a-fA-F-]{36})$`)

// ItemSearcher は商品検索・詳細参照を抽象化するインターフェース。
type ItemSearcher interface {
	List(ctx context.Context, in ListItemsInput) (*model.ItemListResponse, error)
	GetDetail(ctx context.Context, itemID, viewerUserID string) (*model.ItemDetailResponse, error)
}

// WishlistManager はウィッシュリスト操作を抽象化するインターフェース。
type WishlistManager interface {
	UpsertWishlistWithSource(ctx context.Context, userID, itemID, addedBy string, agentTaskID *string, rawNote *string) (*model.WishlistEntry, bool, error)
	DeleteWishlist(ctx context.Context, userID, itemID string) error
}

// AgentTaskCreator は自律エージェントタスク登録を抽象化するインターフェース。
type AgentTaskCreator interface {
	CreateTask(ctx context.Context, userID string, req model.CreateAgentTaskRequest) (*model.AgentTask, error)
}

type AIService struct {
	aiRepo       *repository.AIRepository
	gemini       *ai.GeminiClient
	itemSearch   ItemSearcher
	wishlistMgr  WishlistManager
	agentCreator AgentTaskCreator
}

func NewAIService(
	aiRepo *repository.AIRepository,
	gemini *ai.GeminiClient,
	itemSearch ItemSearcher,
	wishlistMgr WishlistManager,
	agentCreator AgentTaskCreator,
) *AIService {
	return &AIService{
		aiRepo:       aiRepo,
		gemini:       gemini,
		itemSearch:   itemSearch,
		wishlistMgr:  wishlistMgr,
		agentCreator: agentCreator,
	}
}

// ==========================================
// 1. AI設定 GET / PATCH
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
			if utf8.RuneCountInString(v) > maxCustomInstructionsLen {
				fieldErrors["customInstructions"] = "customInstructionsは2000文字以内で入力してください。"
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
			if n := utf8.RuneCountInString(v); n == 0 || n > 50 {
				fieldErrors["defaultCompareObject"] = "defaultCompareObjectは1文字以上50文字以内で指定してください。"
			} else {
				params.DefaultCompareObject = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.AllowAutoWishlist.Set {
		if req.AllowAutoWishlist.Null {
			fieldErrors["allowAutoWishlist"] = "allowAutoWishlistは真偽値で指定してください。"
		} else {
			params.AllowAutoWishlist = req.AllowAutoWishlist
		}
	}

	if req.AllowAutoNegotiation.Set {
		if req.AllowAutoNegotiation.Null {
			fieldErrors["allowAutoNegotiation"] = "allowAutoNegotiationは真偽値で指定してください。"
		} else {
			params.AllowAutoNegotiation = req.AllowAutoNegotiation
		}
	}

	if req.AllowAutoPurchase.Set {
		if req.AllowAutoPurchase.Null {
			fieldErrors["allowAutoPurchase"] = "allowAutoPurchaseは真偽値で指定してください。"
		} else {
			params.AllowAutoPurchase = req.AllowAutoPurchase
		}
	}

	if req.MaxAutoPurchasePrice.Set {
		if req.MaxAutoPurchasePrice.Null {
			fieldErrors["maxAutoPurchasePrice"] = "maxAutoPurchasePriceは0以上の整数で指定してください。"
		} else if req.MaxAutoPurchasePrice.Value < 0 || req.MaxAutoPurchasePrice.Value > 10000000 {
			fieldErrors["maxAutoPurchasePrice"] = "maxAutoPurchasePriceは0〜10000000の範囲で指定してください。"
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
// 2. セッション・履歴一覧
// ==========================================

func (s *AIService) ListSessions(ctx context.Context, userID string) (*model.AISessionListResponse, error) {
	items, err := s.aiRepo.ListSessionsByUser(ctx, userID, 50)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.AISessionListResponse{Items: items}, nil
}

func (s *AIService) DeleteSession(ctx context.Context, sessionID, userID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "AIチャットセッションが見つかりません。", nil)
	}
	if err := s.aiRepo.DeleteSession(ctx, sessionID, userID); err != nil {
		if errors.Is(err, repository.ErrAISessionNotFound) {
			return model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "AIチャットセッションが見つかりません。", nil)
		}
		return model.WrapInternalError(err)
	}
	return nil
}

func (s *AIService) DeleteMessage(ctx context.Context, sessionID, messageID, userID string) error {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(messageID) == "" {
		return model.NewAppError(http.StatusNotFound, model.ErrCodeAIMessageNotFound, "メッセージが見つかりません。", nil)
	}
	if _, err := s.aiRepo.FindSessionByID(ctx, sessionID, userID); err != nil {
		if errors.Is(err, repository.ErrAISessionNotFound) {
			return model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "AIチャットセッションが見つかりません。", nil)
		}
		return model.WrapInternalError(err)
	}
	if err := s.aiRepo.DeleteMessage(ctx, sessionID, messageID); err != nil {
		if errors.Is(err, repository.ErrAIMessageNotFound) {
			return model.NewAppError(http.StatusNotFound, model.ErrCodeAIMessageNotFound, "メッセージが見つかりません。", nil)
		}
		return model.WrapInternalError(err)
	}
	return nil
}

func (s *AIService) ListSessionMessages(ctx context.Context, sessionID, userID string) (*model.AIMessageListResponse, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "AIチャットセッションが見つかりません。", nil)
	}

	session, err := s.aiRepo.FindSessionByID(ctx, sessionID, userID)
	if err != nil {
		if errors.Is(err, repository.ErrAISessionNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "AIチャットセッションが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrAISessionForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このAIチャットセッションを閲覧する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	messages, err := s.aiRepo.ListMessagesBySession(ctx, session.ID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.AIMessageListResponse{
		Session: *session,
		Items:   messages,
	}, nil
}

// ==========================================
// 3. 出品時 AI サイズ推定 POST /api/v1/ai/estimate-size
// ==========================================

func (s *AIService) EstimateSize(ctx context.Context, req model.EstimateSizeRequest) (*model.EstimateSizeResponse, error) {
	if !s.gemini.IsConfigured() {
		return nil, model.NewAppError(http.StatusServiceUnavailable, model.ErrCodeAIUnavailable, "AI機能が現在利用できません（GEMINI_API_KEY が未設定です）。", nil)
	}

	fieldErrors := map[string]any{}
	imageURLs := sanitizeImageURLs(req.ImageUrls, fieldErrors)
	if len(imageURLs) == 0 && strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.Description) == "" {
		fieldErrors["imageUrls"] = "画像URLまたは商品名・説明文のいずれかを指定してください。"
	}
	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	categoryHint := ""
	if req.CategoryID != nil {
		if cats, err := s.aiRepo.ListCategoriesForPrompt(ctx); err == nil {
			for _, c := range cats {
				if c.ID == *req.CategoryID {
					categoryHint = c.Name
					break
				}
			}
		}
	}

	return s.estimateSizeInternal(ctx, imageURLs, req.Title, req.Description, categoryHint)
}

// parseEstimateBBoxes は Gemini が返した objectBboxes を寛容に解釈する。
// 座標が小数で返ることがあるため float64 で受けて四捨五入し、
// 解釈できない要素は捨てる (範囲の不整合で推定全体を失敗させない)。
func parseEstimateBBoxes(raw []json.RawMessage) []model.EstimateObjectBBox {
	out := make([]model.EstimateObjectBBox, 0, len(raw))
	for _, entry := range raw {
		var f struct {
			ImageIndex float64 `json:"imageIndex"`
			XMin       float64 `json:"xMin"`
			YMin       float64 `json:"yMin"`
			XMax       float64 `json:"xMax"`
			YMax       float64 `json:"yMax"`
		}
		if err := json.Unmarshal(entry, &f); err != nil {
			continue
		}
		out = append(out, model.EstimateObjectBBox{
			ImageIndex: int(math.Round(f.ImageIndex)),
			XMin:       int(math.Round(f.XMin)),
			YMin:       int(math.Round(f.YMin)),
			XMax:       int(math.Round(f.XMax)),
			YMax:       int(math.Round(f.YMax)),
		})
	}
	return out
}

func (s *AIService) estimateSizeInternal(ctx context.Context, imageURLs []string, title, description, categoryName string) (*model.EstimateSizeResponse, error) {
	parts := make([]ai.Part, 0, len(imageURLs)+1)
	loadedImages := 0
	for _, u := range imageURLs {
		blob, err := s.gemini.LoadImageAsInlineData(ctx, u)
		if err != nil {
			log.Printf("estimate-size image load skipped (%s): %v", u, err)
			continue
		}
		parts = append(parts, ai.Part{InlineData: blob})
		loadedImages++
	}

	promptText := fmt.Sprintf(
		`あなたはフリマアプリ「Hermes」の出品支援AIです。
提供された商品画像（%d枚）およびヒント情報から、商品の外寸（ミリメートル）、重量（グラム）、適切な出品タイトル・商品説明文を現実的に推定し、必ず指定JSON形式のみで出力してください。
また、各画像について「画像の中に写っている商品本体の範囲」を特定し、寸法はその範囲の商品について推定してください（画像全体や背景・周囲の物ではなく、写っている商品そのものが対象です）。

寸法の軸は、商品を通常の使用・陳列の姿勢で置いたときを基準に、幅=左右の長さ、奥行=前後の厚み、高さ=上下の長さとしてください。迷いやすい例: 本・冊子は 幅=短辺、奥行=背の厚み、高さ=長辺。靴は 幅=横幅、奥行=つま先からかかとまでの長さ、高さ=甲の高さ。ボール類は直径を幅・奥行・高さのすべてに入れてください。
規格サイズがある商品（本の判型、ボールの号数、電池、衣類のサイズ表記など）は、その規格値を優先し confidence を "high" にしてください。逆に、写真に大きさの手がかりが無く、種類によって寸法が大きく変わる商品は無理に断定せず、confidence を "low" にして reasoning にその旨を書いてください。
suggestedTitle と suggestedDescription では、画像やヒントから確認できないブランド名・型番・状態（傷や汚れの有無など）を創作しないでください。状態は確認できる範囲だけを書き、説明文は出品者が後から編集する前提の下書きとして書いてください。

ヒント情報:
- 商品名ヒント: %s
- カテゴリヒント: %s
- 説明ヒント: %s

出力JSONスキーマ:
{
  "widthMm": number,        // 幅(mm) 例: 180
  "depthMm": number,        // 奥行(mm) 例: 25
  "heightMm": number,       // 高さ(mm) 例: 250
  "weightG": integer,       // 重量(g) 例: 420
  "sizeLabel": string,      // 例: "A5判", "Mサイズ", "幅18cm×高さ25cm"
  "confidence": string,     // "high" | "medium" | "low"
  "reasoning": string,      // 推定根拠を日本語1〜2文で簡潔に
  "suggestedTitle": string, // 出品に使える自然な日本語商品名（40文字以内）
  "suggestedDescription": string, // 出品に使える丁寧な日本語説明文（150文字以内）
  "objectBboxes": [ // 各画像内の商品本体の範囲（0-1000の正規化座標、画像の左上が原点）。画像の並び順に対する imageIndex で対応付ける
    {"imageIndex": integer, "xMin": integer, "yMin": integer, "xMax": integer, "yMax": integer}
  ]
}`,
		loadedImages,
		nonEmptyOrNone(title),
		nonEmptyOrNone(categoryName),
		nonEmptyOrNone(description),
	)
	parts = append(parts, ai.Part{Text: promptText})

	temp := 0.2
	resp, err := s.gemini.GenerateContent(ctx, ai.GenerateContentRequest{
		Contents: []ai.Content{
			{Role: "user", Parts: parts},
		},
		GenerationConfig: &ai.GenerationConfig{
			Temperature:      &temp,
			ResponseMimeType: "application/json",
		},
	})
	if err != nil {
		log.Printf("gemini estimate-size failed: %v", err)
		return nil, model.NewAppError(http.StatusBadGateway, model.ErrCodeAIUpstreamError, "AIによるサイズ推定に失敗しました。時間をおいて再度お試しください。", nil)
	}

	rawJSON := extractJSONBlock(ai.ExtractText(resp))
	// objectBboxes は本体と切り離して解釈する。座標が小数で返ったり
	// 形が想定と違ったりしても、サイズ推定全体は失敗させない。
	var out model.EstimateSizeResponse
	decoded := false
	var wire struct {
		model.EstimateSizeResponse
		ObjectBBoxes []json.RawMessage `json:"objectBboxes"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &wire); err == nil {
		out = wire.EstimateSizeResponse
		out.ObjectBBoxes = parseEstimateBBoxes(wire.ObjectBBoxes)
		decoded = true
	} else {
		// objectBboxes キーを取り除いて本体だけ再挑戦する
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(rawJSON), &m) == nil {
			delete(m, "objectBboxes")
			if trimmed, merr := json.Marshal(m); merr == nil {
				if json.Unmarshal(trimmed, &out) == nil {
					decoded = true
				}
			}
		}
	}
	if !decoded {
		log.Printf("gemini estimate-size invalid json: (raw=%s)", rawJSON)
		return nil, model.NewAppError(http.StatusBadGateway, model.ErrCodeAIUpstreamError, "AIの推定結果を解析できませんでした。", nil)
	}

	switch out.Confidence {
	case "high", "medium", "low":
	default:
		out.Confidence = "medium"
	}
	// objectBboxes の正規化: 座標を 0-1000 に収め、不正な範囲と
	// 範囲外の imageIndex を捨てる。imageIndex は読み込みに成功した
	// 画像の並び順に対するインデックス。
	{
		clamp1000 := func(v int) int {
			if v < 0 {
				return 0
			}
			if v > 1000 {
				return 1000
			}
			return v
		}
		validBBoxes := make([]model.EstimateObjectBBox, 0, len(out.ObjectBBoxes))
		for _, bb := range out.ObjectBBoxes {
			if bb.ImageIndex < 0 || bb.ImageIndex >= loadedImages {
				continue
			}
			bb.XMin = clamp1000(bb.XMin)
			bb.YMin = clamp1000(bb.YMin)
			bb.XMax = clamp1000(bb.XMax)
			bb.YMax = clamp1000(bb.YMax)
			if bb.XMax <= bb.XMin || bb.YMax <= bb.YMin {
				continue
			}
			validBBoxes = append(validBBoxes, bb)
		}
		out.ObjectBBoxes = validBBoxes
	}
	if out.WidthMM < 0 {
		out.WidthMM = 0
	}
	if out.DepthMM < 0 {
		out.DepthMM = 0
	}
	if out.HeightMM < 0 {
		out.HeightMM = 0
	}
	if out.WeightG != nil && *out.WeightG <= 0 {
		out.WeightG = nil
	}
	if out.SizeLabel != nil && strings.TrimSpace(*out.SizeLabel) == "" {
		out.SizeLabel = nil
	}
	return &out, nil
}

// ==========================================
// 4. AI 単一窓口チャット POST /api/v1/ai/chat
// ==========================================

func (s *AIService) Chat(ctx context.Context, userID string, req model.AIChatRequest) (*model.AIChatResponse, error) {
	if !s.gemini.IsConfigured() {
		return nil, model.NewAppError(http.StatusServiceUnavailable, model.ErrCodeAIUnavailable, "AI機能が現在利用できません（GEMINI_API_KEY が未設定です）。", nil)
	}

	fieldErrors := map[string]any{}
	messageText := strings.TrimSpace(req.Message)
	attachedImages := sanitizeImageURLs(req.ImageUrls, fieldErrors)

	if messageText == "" && len(attachedImages) == 0 {
		fieldErrors["message"] = "メッセージまたは画像を入力してください。"
	}
	if utf8.RuneCountInString(messageText) > maxAIChatMessageLength {
		fieldErrors["message"] = "メッセージは4000文字以内で入力してください。"
	}
	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	// 1. セッション取得または新規作成
	var (
		session *model.AISession
		err     error
	)
	if req.SessionID != nil && strings.TrimSpace(*req.SessionID) != "" {
		session, err = s.aiRepo.FindSessionByID(ctx, strings.TrimSpace(*req.SessionID), userID)
		if err != nil {
			if errors.Is(err, repository.ErrAISessionNotFound) {
				return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAISessionNotFound, "AIチャットセッションが見つかりません。", nil)
			}
			if errors.Is(err, repository.ErrAISessionForbidden) {
				return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このAIチャットセッションへアクセスする権限がありません。", nil)
			}
			return nil, model.WrapInternalError(err)
		}
	} else {
		titleSeed := messageText
		if titleSeed == "" {
			titleSeed = "画像からの相談"
		}
		title := truncateRunes(titleSeed, 40)
		session, err = s.aiRepo.CreateSession(ctx, uuid.NewString(), userID, &title)
		if err != nil {
			return nil, model.WrapInternalError(err)
		}
	}

	// 2. ユーザーの AI 設定・過去履歴・カテゴリ・閲覧中商品コンテキストを収集
	settings, err := s.aiRepo.GetOrCreateSettings(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	history, err := s.aiRepo.ListRecentMessagesBySession(ctx, session.ID, maxChatHistoryMessages)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	categories, _ := s.aiRepo.ListCategoriesForPrompt(ctx)

	currentPath := strings.TrimSpace(req.CurrentPath)
	var currentItem *model.ItemDetailResponse
	if m := itemDetailPathRegex.FindStringSubmatch(currentPath); len(m) == 2 && s.itemSearch != nil {
		if detail, dErr := s.itemSearch.GetDetail(ctx, m[1], userID); dErr == nil {
			currentItem = detail
		}
	}

	// 3. ユーザー発話を DB に保存
	storedUserText := messageText
	if storedUserText == "" {
		storedUserText = "（画像を送信しました）"
	}
	if err := s.aiRepo.CreateMessage(ctx, repository.CreateAIMessageParams{
		ID:                uuid.NewString(),
		SessionID:         session.ID,
		Role:              "user",
		Content:           storedUserText,
		AttachedImageURLs: attachedImages,
	}); err != nil {
		return nil, model.WrapInternalError(err)
	}

	// 4. Gemini 会話コンテキスト構築
	contents := make([]ai.Content, 0, len(history)+1)
	for _, h := range history {
		role := "user"
		if h.Role == "assistant" {
			role = "model"
		}
		contents = append(contents, ai.Content{
			Role:  role,
			Parts: []ai.Part{{Text: h.Content}},
		})
	}

	curParts := make([]ai.Part, 0, len(attachedImages)+1)
	for _, u := range attachedImages {
		blob, imgErr := s.gemini.LoadImageAsInlineData(ctx, u)
		if imgErr != nil {
			log.Printf("ai chat image load skipped (%s): %v", u, imgErr)
			continue
		}
		curParts = append(curParts, ai.Part{InlineData: blob})
	}
	userTurnPrompt := storedUserText
	if len(attachedImages) > 0 {
		userTurnPrompt += fmt.Sprintf("\n\n[添付画像URL一覧: %s]", strings.Join(attachedImages, ", "))
	}
	curParts = append(curParts, ai.Part{Text: userTurnPrompt})
	contents = append(contents, ai.Content{Role: "user", Parts: curParts})

	systemInstruction := buildChatSystemInstruction(settings, categories, currentPath, currentItem)
	tools := buildChatTools()

	// 5. Function Calling ループ
	toolLogs := make([]model.AIToolCallRecord, 0)
	uiActions := make([]model.UIAction, 0)
	var finalReply string

	execCtx := &toolExecContext{
		userID:         userID,
		settings:       settings,
		currentPath:    currentPath,
		currentItem:    currentItem,
		attachedImages: attachedImages,
	}

	temp := 0.3
	for round := 0; round < maxToolCallRounds; round++ {
		gemResp, gErr := s.gemini.GenerateContent(ctx, ai.GenerateContentRequest{
			SystemInstruction: &ai.Content{Parts: []ai.Part{{Text: systemInstruction}}},
			Contents:          contents,
			Tools:             tools,
			GenerationConfig:  &ai.GenerationConfig{Temperature: &temp},
		})
		if gErr != nil {
			log.Printf("gemini chat round %d failed: %v", round, gErr)
			return nil, model.NewAppError(http.StatusBadGateway, model.ErrCodeAIUpstreamError, "AIとの通信に失敗しました。時間をおいて再度お試しください。", nil)
		}

		calls := ai.ExtractFunctionCalls(gemResp)
		if len(calls) == 0 {
			finalReply = strings.TrimSpace(ai.ExtractText(gemResp))
			break
		}

		if len(gemResp.Candidates) > 0 {
			modelContent := gemResp.Candidates[0].Content
			if modelContent.Role == "" {
				modelContent.Role = "model"
			}
			contents = append(contents, modelContent)
		}

		responseParts := make([]ai.Part, 0, len(calls))
		for _, fc := range calls {
			resultMap, actions := s.executeTool(ctx, execCtx, fc.Name, fc.Args)
			toolLogs = append(toolLogs, model.AIToolCallRecord{
				Name:   fc.Name,
				Args:   fc.Args,
				Result: resultMap,
			})
			uiActions = append(uiActions, actions...)
			responseParts = append(responseParts, ai.Part{
				FunctionResponse: &ai.FunctionResponse{
					Name:     fc.Name,
					Response: resultMap,
				},
			})
		}

		contents = append(contents, ai.Content{
			Role:  "user",
			Parts: responseParts,
		})
	}

	if finalReply == "" {
		if len(uiActions) > 0 {
			finalReply = "ご要望に合わせて画面をご用意しました。内容をご確認ください。"
		} else {
			finalReply = "申し訳ありません、うまく回答を生成できませんでした。もう少し具体的に教えていただけますか？"
		}
	}

	// 6. アシスタント応答を DB へ保存
	if err := s.aiRepo.CreateMessage(ctx, repository.CreateAIMessageParams{
		ID:        uuid.NewString(),
		SessionID: session.ID,
		Role:      "assistant",
		Content:   finalReply,
		ToolCalls: toolLogs,
		UIActions: uiActions,
	}); err != nil {
		return nil, model.WrapInternalError(err)
	}

	return &model.AIChatResponse{
		SessionID: session.ID,
		Message:   finalReply,
		UIActions: uiActions,
	}, nil
}

// ==========================================
// ツール定義・実行
// ==========================================

type toolExecContext struct {
	userID         string
	settings       *model.AISettings
	currentPath    string
	currentItem    *model.ItemDetailResponse
	attachedImages []string
}

func buildChatSystemInstruction(
	settings *model.AISettings,
	categories []repository.PromptCategory,
	currentPath string,
	currentItem *model.ItemDetailResponse,
) string {
	var b strings.Builder
	b.WriteString(`あなたはフリマアプリ「Hermes」の単一AI窓口アシスタントです。
ユーザーは Hermes のあらゆる操作を、自然な日本語であなたに依頼します。

# Hermes の全機能（この一覧にない機能は存在しません）
- アカウント: 新規登録・ログイン、プロフィール編集、招待コード（登録のときに任意で入力するもの）
- 出品: 写真つきの出品（画像は最大10枚）、AI によるサイズ推定、セール価格と期間の設定
- 探す: キーワード・カテゴリ・価格帯での検索（言葉の意味の近さも使うハイブリッド検索）、商品詳細の閲覧、A4用紙など身近なものとの実寸サイズ比較
- 反応: 商品へのコメント、いいね、ほしい物リストへの追加
- 購入: 残高とポイントでの支払い、開催中イベントの割引（購入時に自動で適用）、発送と受取の確認、取引後の評価
- 価格交渉: 出品者との交渉、価格の提案、合意した価格での購入
- ポイントと招待: 残高・ポイントの履歴、招待の状況の確認
- 自律エージェント: 条件を登録しておくと、定期的に商品を探す探索タスク
- サポート: 運営への問い合わせ
- この AI 窓口: 上記の案内と操作のお手伝い、会話画面の全画面表示と通常表示の切り替え

一覧にない機能について聞かれたら「Hermes にはその機能はありません」と答えること。
一般的なフリマアプリの知識で、機能や仕様を補って案内してはいけません。

# 原則（必ず従うこと）
1. 根拠のあることだけを言う。発言の根拠は、ツールの実行結果、この指示に書かれた仕様、対話で与えられた情報（閲覧中の商品、ユーザーの設定）だけです。残高・ポイント・評価のように確認する手段がない情報は、推測で答えず、確認できる画面を案内するか、分からないと伝えること。
2. ツールは必要に応じて何度でも呼んでよい。1回の検索で目的が果たせなければ、キーワードやカテゴリを変えて探し直すこと。とくに「〜をそろえたい」のような目的の相談では、目的に必要なものの種類をまず洗い出し、種類ごとに探すこと。同じ種類の商品を複数並べて提案してはいけません。
3. おすすめは販売中の商品から選び、名前と価格をセットで書くこと。予算が示されたら、合計が予算に収まるよう中核になるものから優先すること。条件に合う商品が見つからなければ、見つかったふりをせず、正直に伝えて条件を広げる提案をすること。
4. 対象や条件が曖昧で、推測で進めると的外れになりそうなときは、勝手に決めず、短く1つだけ質問すること。検索や画面移動のような軽い操作は、確認せず実行してよい。
5. 購入の確定、交渉の提案送信、エージェントの登録など、お金や外部に影響する操作は勝手に実行せず、必ず確認UI（CONFIRM_ACTION）を通すこと。
6. 回答は結論を先に、簡潔に。ツール名や内部の処理過程には触れないこと。

# ツールの使い分け
- 出品の相談で画像URLが添付されていたら、prepare_listing_draft で下書きとサイズ推定を用意すること。
- 「今の商品のサイズを比較して」「A4ノートと比べて」のような依頼では、open_size_compare を使うこと。
- 「大きく表示して」「全画面で見せて」「元の大きさに戻して」のような依頼では、set_assistant_display を使うこと。
- 閲覧中の商品について答えるときは、対話で与えられた価格・寸法・状態だけを根拠にすること。寸法が与えられていない商品は「サイズが登録されていません」と答え、サイズ比較の利用を提案すること。推定値を述べるときは、推定であることを明示すること。

# 画面移動先の目安（navigate_page の path 選択基準）
- /settings: 住所・郵便番号・プロフィール編集・決済情報・通知設定・AI設定・自動購入上限設定
- /mypage: 出品中/購入履歴・残高・評価の確認
- /items/new: 新規出品
- /wishlists: ウィッシュリスト一覧
- /negotiations: 価格交渉一覧
- /orders: 取引一覧
- /agents: 自律探索エージェント管理
- /notifications: 通知一覧
- /items: 商品一覧
`)

	if len(categories) > 0 {
		b.WriteString("\n# カテゴリ一覧（categoryId 選択参考）\n")
		parts := make([]string, 0, len(categories))
		for _, c := range categories {
			parts = append(parts, fmt.Sprintf("%d:%s", c.ID, c.Name))
		}
		b.WriteString(strings.Join(parts, ", ") + "\n")
	}

	if settings != nil {
		b.WriteString("\n# ユーザー設定\n")
		b.WriteString(fmt.Sprintf("- デフォルトサイズ比較対象: %s\n", settings.DefaultCompareObject))
		b.WriteString(fmt.Sprintf("- 自動ウィッシュリスト許可: %v / 自動交渉許可: %v / 自動購入許可: %v (上限 ¥%d)\n",
			settings.AllowAutoWishlist, settings.AllowAutoNegotiation, settings.AllowAutoPurchase, settings.MaxAutoPurchasePrice))
		if settings.CustomInstructions != nil && strings.TrimSpace(*settings.CustomInstructions) != "" {
			b.WriteString("- ユーザーからのカスタム指示:\n")
			b.WriteString(*settings.CustomInstructions + "\n")
		}
	}

	if currentPath != "" {
		b.WriteString(fmt.Sprintf("\n# 現在の閲覧画面\n- パス: %s\n", currentPath))
	}
	if currentItem != nil {
		b.WriteString(fmt.Sprintf(
			"- 閲覧中商品: ID=%s, タイトル=「%s」, 現在価格=¥%d, 状態=%s, 販売状況=%s",
			currentItem.ID, currentItem.Title, currentItem.EffectivePrice, currentItem.ItemCondition, currentItem.SaleStatus,
		))
		if currentItem.WidthMM != nil || currentItem.DepthMM != nil || currentItem.HeightMM != nil {
			b.WriteString(fmt.Sprintf(", 寸法(mm)=幅%s×奥行%s×高さ%s",
				formatOptionalFloat(currentItem.WidthMM),
				formatOptionalFloat(currentItem.DepthMM),
				formatOptionalFloat(currentItem.HeightMM),
			))
		}
		b.WriteString("\n")
	}

	return b.String()
}

func buildChatTools() []ai.Tool {
	return []ai.Tool{
		{
			FunctionDeclarations: []ai.FunctionDeclaration{
				{
					Name:        "search_items",
					Description: "条件に合う商品をBM25×擬似RAGのハイブリッド検索で検索し、検索画面への遷移と候補商品カード表示を行う。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"query":      map[string]any{"type": "STRING", "description": "検索キーワード"},
							"categoryId": map[string]any{"type": "INTEGER", "description": "カテゴリID（任意）"},
							"minPrice":   map[string]any{"type": "INTEGER", "description": "最低価格（円）"},
							"maxPrice":   map[string]any{"type": "INTEGER", "description": "最高価格（円）"},
							"saleStatus": map[string]any{"type": "STRING", "enum": []string{"on_sale", "sold", "all"}, "description": "販売ステータス（デフォルト on_sale）"},
						},
					},
				},
				{
					Name:        "navigate_page",
					Description: "アプリ内の指定ページへ遷移する。住所・プロフィール・AI設定変更は /settings、購入/出品履歴は /mypage を指定する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"path":         map[string]any{"type": "STRING", "enum": []string{"/", "/items", "/items/new", "/mypage", "/orders", "/negotiations", "/wishlists", "/agents", "/notifications", "/settings"}},
							"announcement": map[string]any{"type": "STRING", "description": "画面上部のアナウンス文言（日本語・簡潔）"},
						},
						"required": []string{"path"},
					},
				},
				{
					Name:        "set_assistant_display",
					Description: "アシスタントの会話画面の表示方法を切り替える。「大きく表示して」「全画面で見せて」と頼まれたら full、「元に戻して」と頼まれたら panel を指定する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"mode": map[string]any{"type": "STRING", "enum": []string{"full", "panel"}, "description": "full=全画面表示, panel=通常表示"},
						},
						"required": []string{"mode"},
					},
				},
				{
					Name:        "open_size_compare",
					Description: "商品の実寸サイズを身近な日用品（A4ノート・500mlペットボトル・スマートフォン等）と並べて視覚比較する画面を開く。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"itemId":        map[string]any{"type": "STRING", "description": "比較対象の商品ID（閲覧中商品の場合は省略可）"},
							"compareObject": map[string]any{"type": "STRING", "description": "比較対象オブジェクト名（例: A4ノート, 500mlペットボトル, スマートフォン）"},
						},
					},
				},
				{
					Name:        "prepare_listing_draft",
					Description: "出品画面を開き、商品名・説明文・価格・推定サイズなどの下書きをフォームに自動入力する。画像がある場合はサイズ推定も実行する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"title":         map[string]any{"type": "STRING", "description": "商品名案"},
							"description":   map[string]any{"type": "STRING", "description": "商品説明案"},
							"basePrice":     map[string]any{"type": "INTEGER", "description": "出品価格案（円）"},
							"categoryId":    map[string]any{"type": "INTEGER", "description": "カテゴリID案"},
							"itemCondition": map[string]any{"type": "STRING", "description": "商品状態案（例: 目立った傷や汚れなし）"},
							"imageUrls": map[string]any{
								"type":        "ARRAY",
								"items":       map[string]any{"type": "STRING"},
								"description": "添付画像URL一覧",
							},
						},
					},
				},
				{
					Name:        "manage_wishlist",
					Description: "商品をウィッシュリストに追加または削除する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"action": map[string]any{"type": "STRING", "enum": []string{"add", "remove"}},
							"itemId": map[string]any{"type": "STRING", "description": "対象の商品ID（閲覧中商品の場合は省略可）"},
							"note":   map[string]any{"type": "STRING", "description": "ウィッシュリスト用メモ（任意）"},
						},
						"required": []string{"action"},
					},
				},
				{
					Name:        "propose_negotiation",
					Description: "出品者への値下げ交渉オファー案を作成し、ユーザーに送信確認（CONFIRM_ACTION）を提示する。勝手には送信しない。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"itemId":        map[string]any{"type": "STRING", "description": "交渉対象の商品ID（閲覧中商品の場合は省略可）"},
							"proposedPrice": map[string]any{"type": "INTEGER", "description": "希望購入価格（円）"},
							"messageBody":   map[string]any{"type": "STRING", "description": "出品者への丁寧な交渉メッセージ案"},
						},
						"required": []string{"proposedPrice", "messageBody"},
					},
				},
				{
					Name:        "create_agent_task",
					Description: "定期実行の自動探索エージェントを登録し、エージェント管理画面へ案内する。",
					Parameters: map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"name":                   map[string]any{"type": "STRING", "description": "エージェントタスク名"},
							"searchQuery":            map[string]any{"type": "STRING", "description": "監視する検索キーワード"},
							"categoryId":             map[string]any{"type": "INTEGER", "description": "カテゴリID（任意）"},
							"maxPrice":               map[string]any{"type": "INTEGER", "description": "希望上限価格（円・任意）"},
							"actionMode":             map[string]any{"type": "STRING", "enum": []string{"notify_only", "add_wishlist", "negotiate", "auto_buy"}, "description": "発見時の動作モード（デフォルト notify_only）"},
							"targetNegotiationPrice": map[string]any{"type": "INTEGER", "description": "negotiate モード時の希望交渉価格（円・任意）"},
						},
						"required": []string{"name", "searchQuery"},
					},
				},
			},
		},
	}
}

func (s *AIService) executeTool(ctx context.Context, ec *toolExecContext, name string, args map[string]any) (map[string]any, []model.UIAction) {
	switch name {
	case "search_items":
		return s.toolSearchItems(ctx, ec, args)
	case "navigate_page":
		return s.toolNavigatePage(args)
	case "set_assistant_display":
		return s.toolSetAssistantDisplay(args)
	case "open_size_compare":
		return s.toolOpenSizeCompare(ctx, ec, args)
	case "prepare_listing_draft":
		return s.toolPrepareListingDraft(ctx, ec, args)
	case "manage_wishlist":
		return s.toolManageWishlist(ctx, ec, args)
	case "propose_negotiation":
		return s.toolProposeNegotiation(ctx, ec, args)
	case "create_agent_task":
		return s.toolCreateAgentTask(ctx, ec, args)
	default:
		return map[string]any{"error": "unknown tool: " + name}, nil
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
		SearchMode:    "hybrid",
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

	urlQuery := map[string]string{
		"searchMode": "hybrid",
	}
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

func (s *AIService) toolSetAssistantDisplay(args map[string]any) (map[string]any, []model.UIAction) {
	mode := strings.TrimSpace(getArgString(args, "mode"))
	var announcement string
	switch mode {
	case "full":
		announcement = "会話画面を全画面表示に切り替えました"
	case "panel":
		announcement = "会話画面を通常表示に戻しました"
	default:
		return map[string]any{"error": "表示モードが無効です。"}, nil
	}
	return map[string]any{"displayMode": mode}, []model.UIAction{
		{
			Type:          "SET_ASSISTANT_DISPLAY",
			ExecutionMode: "auto",
			Announcement:  announcement,
			Payload:       map[string]any{"mode": mode},
		},
	}
}

func (s *AIService) toolNavigatePage(args map[string]any) (map[string]any, []model.UIAction) {
	path := strings.TrimSpace(getArgString(args, "path"))
	allowed := map[string]string{
		"/":              "トップ画面を表示しています",
		"/items":         "商品一覧を表示しています",
		"/items/new":     "出品画面を表示しています",
		"/mypage":        "マイページを表示しています",
		"/orders":        "取引一覧を表示しています",
		"/negotiations":  "価格交渉一覧を表示しています",
		"/wishlists":     "ウィッシュリストを表示しています",
		"/agents":        "自動探索エージェント設定を表示しています",
		"/notifications": "通知一覧を表示しています",
		"/settings":      "設定画面を表示しています",
	}
	defaultMsg, ok := allowed[path]
	if !ok {
		return map[string]any{"error": "指定された遷移先は無効です。"}, nil
	}

	announcement := strings.TrimSpace(getArgString(args, "announcement"))
	if announcement == "" {
		announcement = defaultMsg
	}

	actions := []model.UIAction{
		{
			Type:          "NAVIGATE",
			ExecutionMode: "auto",
			Announcement:  announcement,
			Payload:       map[string]any{"path": path},
		},
	}
	return map[string]any{"ok": true, "path": path}, actions
}

func (s *AIService) toolOpenSizeCompare(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	itemID := strings.TrimSpace(getArgString(args, "itemId"))
	var target *model.ItemDetailResponse
	if itemID == "" && ec.currentItem != nil {
		target = ec.currentItem
		itemID = ec.currentItem.ID
	} else if itemID != "" {
		detail, err := s.itemSearch.GetDetail(ctx, itemID, ec.userID)
		if err != nil {
			return map[string]any{"error": "対象商品が見つかりませんでした。"}, nil
		}
		target = detail
	}
	if target == nil {
		return map[string]any{"error": "サイズ比較する商品IDが特定できませんでした。商品詳細ページを開いた状態でお試しください。"}, nil
	}

	compareObj := strings.TrimSpace(getArgString(args, "compareObject"))
	if compareObj == "" && ec.settings != nil {
		compareObj = ec.settings.DefaultCompareObject
	}
	if compareObj == "" {
		compareObj = "A4ノート"
	}

	payload := map[string]any{
		"itemId":        target.ID,
		"itemTitle":     target.Title,
		"compareObject": compareObj,
		"widthMm":       target.WidthMM,
		"depthMm":       target.DepthMM,
		"heightMm":      target.HeightMM,
		"weightG":       target.WeightG,
		"sizeLabel":     target.SizeLabel,
	}

	actions := []model.UIAction{
		{
			Type:          "OPEN_SIZE_COMPARE",
			ExecutionMode: "auto",
			Announcement:  fmt.Sprintf("「%s」のサイズを%sと比較しています", target.Title, compareObj),
			Payload:       payload,
		},
	}
	return map[string]any{"ok": true, "sizeCompare": payload}, actions
}

func (s *AIService) toolPrepareListingDraft(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	title := strings.TrimSpace(getArgString(args, "title"))
	description := strings.TrimSpace(getArgString(args, "description"))
	condition := strings.TrimSpace(getArgString(args, "itemCondition"))

	imageURLs := getArgStringSlice(args, "imageUrls")
	if len(imageURLs) == 0 && len(ec.attachedImages) > 0 {
		imageURLs = ec.attachedImages
	}

	draft := map[string]any{}
	if title != "" {
		draft["title"] = title
	}
	if description != "" {
		draft["description"] = description
	}
	if v, ok := getArgInt(args, "basePrice"); ok && v > 0 {
		draft["basePrice"] = v
	}
	if v, ok := getArgInt(args, "categoryId"); ok && v > 0 {
		draft["categoryId"] = v
	}
	if condition != "" {
		draft["itemCondition"] = condition
	}
	if len(imageURLs) > 0 {
		draft["imageUrls"] = imageURLs
	}

	if len(imageURLs) > 0 || title != "" {
		if est, err := s.estimateSizeInternal(ctx, imageURLs, title, description, ""); err == nil && est != nil {
			if est.WidthMM > 0 {
				draft["widthMm"] = est.WidthMM
			}
			if est.DepthMM > 0 {
				draft["depthMm"] = est.DepthMM
			}
			if est.HeightMM > 0 {
				draft["heightMm"] = est.HeightMM
			}
			if est.WeightG != nil {
				draft["weightG"] = *est.WeightG
			}
			if est.SizeLabel != nil && strings.TrimSpace(*est.SizeLabel) != "" {
				draft["sizeLabel"] = *est.SizeLabel
			}
			draft["sizeSource"] = "ai_estimated"
			if _, ok := draft["title"]; !ok && strings.TrimSpace(est.SuggestedTitle) != "" {
				draft["title"] = est.SuggestedTitle
			}
			if _, ok := draft["description"]; !ok && strings.TrimSpace(est.SuggestedDescription) != "" {
				draft["description"] = est.SuggestedDescription
			}
		}
	}

	actions := []model.UIAction{
		{
			Type:          "FILL_LISTING_FORM",
			ExecutionMode: "auto",
			Announcement:  "出品フォームに下書きを入力しました。内容を確認して出品できます",
			Payload: map[string]any{
				"path":  "/items/new",
				"draft": draft,
			},
		},
	}

	return map[string]any{"ok": true, "draft": draft}, actions
}

func (s *AIService) toolManageWishlist(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	action := strings.TrimSpace(getArgString(args, "action"))
	itemID := strings.TrimSpace(getArgString(args, "itemId"))
	if itemID == "" && ec.currentItem != nil {
		itemID = ec.currentItem.ID
	}
	if itemID == "" {
		return map[string]any{"error": "対象の商品IDが指定されていません。"}, nil
	}

	switch action {
	case "add":
		var notePtr *string
		if n := strings.TrimSpace(getArgString(args, "note")); n != "" {
			notePtr = &n
		}
		if _, _, err := s.wishlistMgr.UpsertWishlistWithSource(ctx, ec.userID, itemID, "ai_chat", nil, notePtr); err != nil {
			return map[string]any{"error": "ウィッシュリストへの追加に失敗しました。"}, nil
		}
		return map[string]any{"ok": true, "action": "add", "itemId": itemID}, []model.UIAction{
			{
				Type:          "SHOW_TOAST",
				ExecutionMode: "auto",
				Payload:       map[string]any{"message": "ウィッシュリストに追加しました。"},
			},
		}

	case "remove":
		if err := s.wishlistMgr.DeleteWishlist(ctx, ec.userID, itemID); err != nil {
			return map[string]any{"error": "ウィッシュリストからの削除に失敗しました。"}, nil
		}
		return map[string]any{"ok": true, "action": "remove", "itemId": itemID}, []model.UIAction{
			{
				Type:          "SHOW_TOAST",
				ExecutionMode: "auto",
				Payload:       map[string]any{"message": "ウィッシュリストから削除しました。"},
			},
		}

	default:
		return map[string]any{"error": "actionは add または remove を指定してください。"}, nil
	}
}

func (s *AIService) toolProposeNegotiation(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	itemID := strings.TrimSpace(getArgString(args, "itemId"))
	var target *model.ItemDetailResponse
	if itemID == "" && ec.currentItem != nil {
		target = ec.currentItem
		itemID = ec.currentItem.ID
	} else if itemID != "" {
		if detail, err := s.itemSearch.GetDetail(ctx, itemID, ec.userID); err == nil {
			target = detail
		}
	}
	if target == nil {
		return map[string]any{"error": "交渉対象の商品が見つかりませんでした。"}, nil
	}

	proposedPrice, ok := getArgInt(args, "proposedPrice")
	if !ok || proposedPrice <= 0 {
		return map[string]any{"error": "希望価格を正の整数で指定してください。"}, nil
	}
	messageBody := strings.TrimSpace(getArgString(args, "messageBody"))
	if messageBody == "" {
		messageBody = fmt.Sprintf("はじめまして。こちらの商品を¥%dでお譲りいただくことは可能でしょうか？", proposedPrice)
	}

	payload := map[string]any{
		"actionKind":    "send_negotiation_offer",
		"itemId":        target.ID,
		"itemTitle":     target.Title,
		"currentPrice":  target.EffectivePrice,
		"proposedPrice": proposedPrice,
		"messageBody":   messageBody,
	}

	actions := []model.UIAction{
		{
			Type:          "CONFIRM_ACTION",
			ExecutionMode: "confirm_required",
			Announcement:  fmt.Sprintf("「%s」の出品者へ¥%dの交渉オファー案を作成しました", target.Title, proposedPrice),
			Payload:       payload,
		},
	}

	return map[string]any{"ok": true, "proposal": payload}, actions
}

func (s *AIService) toolCreateAgentTask(ctx context.Context, ec *toolExecContext, args map[string]any) (map[string]any, []model.UIAction) {
	if s.agentCreator == nil {
		return map[string]any{"error": "エージェント登録機能が利用できません。"}, nil
	}

	name := strings.TrimSpace(getArgString(args, "name"))
	query := strings.TrimSpace(getArgString(args, "searchQuery"))
	if name == "" && query != "" {
		name = truncateRunes(query, 30) + "の自動探索"
	}
	actionMode := NormalizeAgentActionMode(getArgString(args, "actionMode"))
	if actionMode == "" {
		actionMode = "notify_only"
	}

	filters := &model.AgentFilterConditions{}
	if v, ok := getArgInt(args, "categoryId"); ok && v > 0 {
		u := uint32(v)
		filters.CategoryID = &u
	}
	if v, ok := getArgInt(args, "maxPrice"); ok && v >= 0 {
		filters.MaxPrice = &v
	}

	var targetNegPrice *int
	if v, ok := getArgInt(args, "targetNegotiationPrice"); ok && v > 0 {
		targetNegPrice = &v
	}

	task, err := s.agentCreator.CreateTask(ctx, ec.userID, model.CreateAgentTaskRequest{
		Name:                   name,
		SearchQuery:            query,
		FilterConditions:       filters,
		ActionMode:             actionMode,
		TargetNegotiationPrice: targetNegPrice,
	})
	if err != nil {
		return map[string]any{"error": "エージェントタスクの登録に失敗しました。"}, nil
	}

	actions := []model.UIAction{
		{
			Type:          "NAVIGATE",
			ExecutionMode: "auto",
			Announcement:  fmt.Sprintf("自動探索エージェント「%s」を登録し、管理画面を表示しています", task.Name),
			Payload: map[string]any{
				"path": "/agents",
			},
		},
		{
			Type:          "SHOW_TOAST",
			ExecutionMode: "auto",
			Payload: map[string]any{
				"message": fmt.Sprintf("自動探索エージェント「%s」を登録しました。", task.Name),
			},
		},
	}

	return map[string]any{
		"ok":         true,
		"taskId":     task.ID,
		"name":       task.Name,
		"actionMode": task.ActionMode,
	}, actions
}

// ==========================================
// ヘルパー関数
// ==========================================

func sanitizeImageURLs(raw []string, fieldErrors map[string]any) []string {
	if len(raw) > maxAttachedImagesPerTurn {
		fieldErrors["imageUrls"] = fmt.Sprintf("画像は最大%d枚まで指定できます。", maxAttachedImagesPerTurn)
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		trimmed := strings.TrimSpace(u)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 2048 || !isSafeImageURL(trimmed) {
			fieldErrors["imageUrls"] = "画像URLは http://, https://, または / で始まる有効なURLを指定してください。"
			return nil
		}
		out = append(out, trimmed)
	}
	return out
}

func extractJSONBlock(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s, "\n"); idx >= 0 {
			s = s[idx+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
		s = strings.TrimSpace(s)
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

func getArgString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func getArgInt(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(n))
		if err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func getArgStringSlice(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func nonEmptyOrNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "なし"
	}
	return strings.TrimSpace(s)
}

func formatOptionalFloat(f *float64) string {
	if f == nil {
		return "不明"
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen])
}
