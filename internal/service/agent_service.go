// File: internal/service/agent_service.go
package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/ai"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	defaultAgentIntervalMinutes = 60
	minAgentIntervalMinutes     = 5
	maxAgentIntervalMinutes     = 10080 // 7 days
	maxAgentWishlistPerRun      = 3
	maxAgentNotifyPerRun        = 3
)

type AgentService struct {
	agentRepo      *repository.AgentRepository
	aiRepo         *repository.AIRepository
	itemSvc        *ItemService
	engagementSvc  *EngagementService
	negotiationSvc *NegotiationService
	orderSvc       *OrderService
	notifySvc      *NotificationService
	gemini         *ai.GeminiClient
}

func NewAgentService(
	agentRepo *repository.AgentRepository,
	aiRepo *repository.AIRepository,
	itemSvc *ItemService,
	engagementSvc *EngagementService,
	negotiationSvc *NegotiationService,
	orderSvc *OrderService,
	notifySvc *NotificationService,
	gemini *ai.GeminiClient,
) *AgentService {
	return &AgentService{
		agentRepo:      agentRepo,
		aiRepo:         aiRepo,
		itemSvc:        itemSvc,
		engagementSvc:  engagementSvc,
		negotiationSvc: negotiationSvc,
		orderSvc:       orderSvc,
		notifySvc:      notifySvc,
		gemini:         gemini,
	}
}

// ==========================================
// タスク CRUD・ログ取得
// ==========================================

func (s *AgentService) ListTasks(ctx context.Context, userID string) (*model.AgentTaskListResponse, error) {
	items, err := s.agentRepo.ListTasksByUser(ctx, userID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return &model.AgentTaskListResponse{Items: items}, nil
}

func (s *AgentService) CreateTask(ctx context.Context, userID string, req model.CreateAgentTaskRequest) (*model.AgentTask, error) {
	fieldErrors := map[string]any{}

	name := strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 150 {
		fieldErrors["name"] = "タスク名は1文字以上150文字以内で入力してください。"
	}

	searchQuery := strings.TrimSpace(req.SearchQuery)
	if n := utf8.RuneCountInString(searchQuery); n == 0 || n > 1000 {
		fieldErrors["searchQuery"] = "検索クエリは1文字以上1000文字以内で入力してください。"
	}

	actionMode := NormalizeAgentActionMode(req.ActionMode)
	if !isAllowedAgentActionMode(actionMode) {
		fieldErrors["actionMode"] = "actionModeは notify_only, add_wishlist, negotiate, auto_buy のいずれかを指定してください。"
	}

	if req.TargetNegotiationPrice != nil && *req.TargetNegotiationPrice <= 0 {
		fieldErrors["targetNegotiationPrice"] = "targetNegotiationPriceは1円以上の整数で指定してください。"
	}

	interval := defaultAgentIntervalMinutes
	if req.IntervalMinutes != nil {
		interval = *req.IntervalMinutes
	}
	if interval < minAgentIntervalMinutes || interval > maxAgentIntervalMinutes {
		fieldErrors["intervalMinutes"] = fmt.Sprintf("intervalMinutesは%d〜%d分の範囲で指定してください。", minAgentIntervalMinutes, maxAgentIntervalMinutes)
	}

	var filters model.AgentFilterConditions
	if req.FilterConditions != nil {
		filters = *req.FilterConditions
		validateAgentFilters(filters, fieldErrors)
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var nextRunAt *time.Time
	if isActive {
		t := time.Now().UTC().Add(time.Duration(interval) * time.Minute)
		nextRunAt = &t
	}

	task, err := s.agentRepo.CreateTask(ctx, repository.CreateAgentTaskParams{
		ID:                     uuid.NewString(),
		UserID:                 userID,
		Name:                   name,
		SearchQuery:            searchQuery,
		FilterConditions:       filters,
		ActionMode:             actionMode,
		TargetNegotiationPrice: req.TargetNegotiationPrice,
		IntervalMinutes:        interval,
		IsActive:               isActive,
		NextRunAt:              nextRunAt,
	})
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return task, nil
}

func (s *AgentService) UpdateTask(ctx context.Context, taskID, userID string, req model.UpdateAgentTaskRequest) (*model.AgentTask, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
	}

	fieldErrors := map[string]any{}
	params := repository.UpdateAgentTaskParams{}

	if req.Name.Set {
		if req.Name.Null {
			fieldErrors["name"] = "タスク名はnullにできません。"
		} else {
			v := strings.TrimSpace(req.Name.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 150 {
				fieldErrors["name"] = "タスク名は1文字以上150文字以内で入力してください。"
			} else {
				params.Name = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.SearchQuery.Set {
		if req.SearchQuery.Null {
			fieldErrors["searchQuery"] = "検索クエリはnullにできません。"
		} else {
			v := strings.TrimSpace(req.SearchQuery.Value)
			if n := utf8.RuneCountInString(v); n == 0 || n > 1000 {
				fieldErrors["searchQuery"] = "検索クエリは1文字以上1000文字以内で入力してください。"
			} else {
				params.SearchQuery = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.FilterConditions.Set {
		if req.FilterConditions.Null {
			params.FilterConditions = model.Optional[model.AgentFilterConditions]{Set: true, Null: true}
		} else {
			validateAgentFilters(req.FilterConditions.Value, fieldErrors)
			params.FilterConditions = req.FilterConditions
		}
	}

	if req.ActionMode.Set {
		if req.ActionMode.Null {
			fieldErrors["actionMode"] = "actionModeはnullにできません。"
		} else {
			v := NormalizeAgentActionMode(req.ActionMode.Value)
			if !isAllowedAgentActionMode(v) {
				fieldErrors["actionMode"] = "actionModeは notify_only, add_wishlist, negotiate, auto_buy のいずれかを指定してください。"
			} else {
				params.ActionMode = model.Optional[string]{Set: true, Value: v}
			}
		}
	}

	if req.TargetNegotiationPrice.Set {
		if req.TargetNegotiationPrice.Null {
			params.TargetNegotiationPrice = model.Optional[int]{Set: true, Null: true}
		} else if req.TargetNegotiationPrice.Value <= 0 {
			fieldErrors["targetNegotiationPrice"] = "targetNegotiationPriceは1円以上の整数で指定してください。"
		} else {
			params.TargetNegotiationPrice = req.TargetNegotiationPrice
		}
	}

	if req.IntervalMinutes.Set {
		if req.IntervalMinutes.Null || req.IntervalMinutes.Value < minAgentIntervalMinutes || req.IntervalMinutes.Value > maxAgentIntervalMinutes {
			fieldErrors["intervalMinutes"] = fmt.Sprintf("intervalMinutesは%d〜%d分の範囲で指定してください。", minAgentIntervalMinutes, maxAgentIntervalMinutes)
		} else {
			params.IntervalMinutes = req.IntervalMinutes
		}
	}

	if req.IsActive.Set {
		if req.IsActive.Null {
			fieldErrors["isActive"] = "isActiveはnullにできません。"
		} else {
			params.IsActive = req.IsActive
			if req.IsActive.Value {
				// 有効化時に次回実行予定を現在時刻ベースで再設定
				interval := defaultAgentIntervalMinutes
				if req.IntervalMinutes.Set && !req.IntervalMinutes.Null {
					interval = req.IntervalMinutes.Value
				}
				params.NextRunAt = model.Optional[time.Time]{Set: true, Value: time.Now().UTC().Add(time.Duration(interval) * time.Minute)}
			} else {
				params.NextRunAt = model.Optional[time.Time]{Set: true, Null: true}
			}
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	updated, err := s.agentRepo.UpdateTask(ctx, taskID, userID, params)
	if err != nil {
		if errors.Is(err, repository.ErrAgentTaskNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrAgentTaskForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このエージェントタスクを編集する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return updated, nil
}

func (s *AgentService) DeleteTask(ctx context.Context, taskID, userID string) error {
	if strings.TrimSpace(taskID) == "" {
		return model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
	}
	if err := s.agentRepo.DeleteTask(ctx, taskID, userID); err != nil {
		if errors.Is(err, repository.ErrAgentTaskNotFound) {
			return model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrAgentTaskForbidden) {
			return model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このエージェントタスクを削除する権限がありません。", nil)
		}
		return model.WrapInternalError(err)
	}
	return nil
}

func (s *AgentService) ListLogs(ctx context.Context, taskID, userID string) (*model.AgentExecutionLogListResponse, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
	}
	logs, err := s.agentRepo.ListLogsByTask(ctx, taskID, userID, 20)
	if err != nil {
		if errors.Is(err, repository.ErrAgentTaskNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrAgentTaskForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この実行履歴を閲覧する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return &model.AgentExecutionLogListResponse{Items: logs}, nil
}

// RunTaskByUser は所有者を検証して対象タスクを即時1回実行する（デモ・手動検証用）。
func (s *AgentService) RunTaskByUser(ctx context.Context, taskID, userID string) (*model.AgentExecutionLog, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
	}
	if _, err := s.agentRepo.FindTaskByID(ctx, taskID, userID); err != nil {
		if errors.Is(err, repository.ErrAgentTaskNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrAgentTaskForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "このエージェントタスクを実行する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return s.ExecuteTask(ctx, taskID)
}

// ExecuteDueTasks は Cloud Scheduler tick 用に実行期限到来の全有効タスクを順次実行する。
func (s *AgentService) ExecuteDueTasks(ctx context.Context) (*model.AgentTickResponse, error) {
	now := time.Now().UTC()
	taskIDs, err := s.agentRepo.ListDueActiveTaskIDs(ctx, now)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	resp := &model.AgentTickResponse{
		DueTasks: len(taskIDs),
	}
	for _, taskID := range taskIDs {
		resp.Executed++
		if _, execErr := s.ExecuteTask(ctx, taskID); execErr != nil {
			log.Printf("agent tick execute failed (task=%s): %v", taskID, execErr)
			resp.Failed++
			continue
		}
		resp.Succeeded++
	}
	return resp, nil
}

// ==========================================
// エージェント実行エンジン（ExecuteTask）
// ==========================================

func (s *AgentService) ExecuteTask(ctx context.Context, taskID string) (*model.AgentExecutionLog, error) {
	task, err := s.agentRepo.FindTaskByID(ctx, taskID, "")
	if err != nil {
		if errors.Is(err, repository.ErrAgentTaskNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeAgentTaskNotFound, "エージェントタスクが見つかりません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}

	settings, err := s.aiRepo.GetOrCreateSettings(ctx, task.UserID)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	now := time.Now().UTC()
	nextRunAt := now.Add(time.Duration(task.IntervalMinutes) * time.Minute)

	// 1. ハイブリッド検索（販売中・自分の出品を除外）
	searchResp, err := s.itemSvc.List(ctx, ListItemsInput{
		Query:           task.SearchQuery,
		SearchMode:      "hybrid",
		CategoryID:      task.FilterConditions.CategoryID,
		MinPrice:        task.FilterConditions.MinPrice,
		MaxPrice:        task.FilterConditions.MaxPrice,
		MaxWidthMM:      task.FilterConditions.MaxWidthMM,
		MaxDepthMM:      task.FilterConditions.MaxDepthMM,
		MaxHeightMM:     task.FilterConditions.MaxHeightMM,
		SaleStatus:      "on_sale",
		ExcludeSellerID: task.UserID,
		Limit:           20,
		CurrentUserID:   task.UserID,
	})
	if err != nil {
		logEntry, saveErr := s.agentRepo.SaveExecutionLogAndAdvanceSchedule(ctx, repository.CreateAgentExecutionLogParams{
			ID:             uuid.NewString(),
			AgentTaskID:    task.ID,
			Status:         "error",
			MatchedItemIDs: []string{},
			ActionsTaken:   []model.AgentActionTaken{},
			Summary:        "商品検索中にエラーが発生しました。",
			ExecutedAt:     now,
		}, nextRunAt)
		if saveErr != nil {
			return nil, model.WrapInternalError(saveErr)
		}
		return logEntry, nil
	}

	// 2. 0件ヒット時
	if len(searchResp.Items) == 0 {
		logEntry, saveErr := s.agentRepo.SaveExecutionLogAndAdvanceSchedule(ctx, repository.CreateAgentExecutionLogParams{
			ID:             uuid.NewString(),
			AgentTaskID:    task.ID,
			Status:         "no_match",
			MatchedItemIDs: []string{},
			ActionsTaken:   []model.AgentActionTaken{},
			Summary:        "条件に一致する販売中の商品は見つかりませんでした。",
			ExecutedAt:     now,
		}, nextRunAt)
		if saveErr != nil {
			return nil, model.WrapInternalError(saveErr)
		}
		return logEntry, nil
	}

	matchedIDs := make([]string, 0, len(searchResp.Items))
	for _, it := range searchResp.Items {
		matchedIDs = append(matchedIDs, it.ID)
	}

	// 3. 二重アクション防止のため既存のウィッシュリスト・交渉・注文状態を取得
	engagementSets, err := s.agentRepo.GetUserItemEngagementSets(ctx, task.UserID, matchedIDs)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	actions := make([]model.AgentActionTaken, 0)
	status := "success"
	var summary string

	switch task.ActionMode {
	case "notify_only":
		limit := len(searchResp.Items)
		if limit > maxAgentNotifyPerRun {
			limit = maxAgentNotifyPerRun
		}
		titles := make([]string, 0, limit)
		for _, it := range searchResp.Items[:limit] {
			price := it.EffectivePrice
			actions = append(actions, model.AgentActionTaken{
				ActionType: "notify",
				ItemID:     it.ID,
				ItemTitle:  it.Title,
				Price:      &price,
				Detail:     "条件一致商品を通知しました。",
			})
			titles = append(titles, fmt.Sprintf("「%s」(¥%d)", it.Title, it.EffectivePrice))
		}
		linkURL := "/items/" + searchResp.Items[0].ID
		summary = fmt.Sprintf("「%s」に一致する商品を%d件発見し通知しました。", task.Name, len(searchResp.Items))
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           task.UserID,
			NotificationType: "agent_match",
			Title:            fmt.Sprintf("エージェント「%s」が商品を発見しました", task.Name),
			Body:             fmt.Sprintf("%s など計%d件が見つかりました。", strings.Join(titles, "、"), len(searchResp.Items)),
			LinkURL:          linkURL,
		})

	case "add_wishlist":
		if !settings.AllowAutoWishlist {
			status = "skipped"
			top := searchResp.Items[0]
			price := top.EffectivePrice
			actions = append(actions, model.AgentActionTaken{
				ActionType: "skip_wishlist",
				ItemID:     top.ID,
				ItemTitle:  top.Title,
				Price:      &price,
				Detail:     "AI設定で自動ウィッシュリスト追加がOFFのため見送りました。",
			})
			summary = "条件一致商品を発見しましたが、AI設定で自動ウィッシュリスト追加がOFFのため通知のみ行いました。"
			s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
				UserID:           task.UserID,
				NotificationType: "agent_skipped",
				Title:            fmt.Sprintf("エージェント「%s」: 商品を発見しました", task.Name),
				Body:             fmt.Sprintf("「%s」(¥%d) を見つけましたが、自動ウィッシュリスト追加がOFFのため見送りました。", top.Title, top.EffectivePrice),
				LinkURL:          "/items/" + top.ID,
			})
		} else {
			added := 0
			for _, it := range searchResp.Items {
				if added >= maxAgentWishlistPerRun {
					break
				}
				if engagementSets.Wishlisted[it.ID] || engagementSets.Ordered[it.ID] {
					continue
				}
				note := fmt.Sprintf("エージェント「%s」（検索: %s）が発見", task.Name, task.SearchQuery)
				if _, _, wErr := s.engagementSvc.UpsertWishlistWithSource(ctx, task.UserID, it.ID, "agent", &task.ID, &note); wErr != nil {
					log.Printf("agent add_wishlist failed (task=%s, item=%s): %v", task.ID, it.ID, wErr)
					continue
				}
				engagementSets.Wishlisted[it.ID] = true
				added++
				price := it.EffectivePrice
				actions = append(actions, model.AgentActionTaken{
					ActionType: "add_wishlist",
					ItemID:     it.ID,
					ItemTitle:  it.Title,
					Price:      &price,
					Detail:     "ウィッシュリストへ自動追加しました。",
				})
			}
			if added == 0 {
				status = "skipped"
				summary = "条件一致商品はすべて既にウィッシュリスト登録済みまたは購入済みでした。"
			} else {
				summary = fmt.Sprintf("条件一致商品%d件をウィッシュリストへ自動追加しました。", added)
				s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
					UserID:           task.UserID,
					NotificationType: "agent_wishlist",
					Title:            fmt.Sprintf("エージェント「%s」がウィッシュリストに追加しました", task.Name),
					Body:             fmt.Sprintf("条件に一致した商品%d件をウィッシュリストへ追加しました。", added),
					LinkURL:          "/wishlists",
				})
			}
		}

	case "negotiate":
		var target *model.ItemSummary
		for i := range searchResp.Items {
			it := searchResp.Items[i]
			if engagementSets.Negotiated[it.ID] || engagementSets.Ordered[it.ID] {
				continue
			}
			target = &it
			break
		}

		if target == nil {
			status = "skipped"
			summary = "条件一致商品はすべて既に交渉済みまたは購入済みでした。"
		} else if !settings.AllowAutoNegotiation {
			status = "skipped"
			price := target.EffectivePrice
			actions = append(actions, model.AgentActionTaken{
				ActionType: "skip_negotiate",
				ItemID:     target.ID,
				ItemTitle:  target.Title,
				Price:      &price,
				Detail:     "AI設定で自動交渉がOFFのため交渉を見送りました。",
			})
			summary = fmt.Sprintf("「%s」(¥%d) を発見しましたが、自動交渉権限がOFFのため通知のみ行いました。", target.Title, target.EffectivePrice)
			s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
				UserID:           task.UserID,
				NotificationType: "agent_skipped",
				Title:            fmt.Sprintf("エージェント「%s」: 交渉候補を発見しました", task.Name),
				Body:             fmt.Sprintf("「%s」(¥%d) が見つかりましたが、AI設定の自動交渉がOFFのため見送りました。", target.Title, target.EffectivePrice),
				LinkURL:          "/items/" + target.ID,
			})
		} else {
			offerPrice := computeAgentOfferPrice(target.EffectivePrice, task.TargetNegotiationPrice)
			thread, _, tErr := s.negotiationSvc.StartOrGetThread(ctx, target.ID, task.UserID)
			if tErr != nil {
				status = "error"
				summary = fmt.Sprintf("「%s」の交渉スレッド開始に失敗しました。", target.Title)
			} else {
				msgBody := s.buildAgentNegotiationMessage(ctx, target.Title, target.EffectivePrice, offerPrice)
				if _, mErr := s.negotiationSvc.SendMessage(ctx, thread.ID, task.UserID, "agent", model.CreateNegotiationMessageRequest{
					Body:          msgBody,
					ProposedPrice: &offerPrice,
				}); mErr != nil {
					status = "error"
					summary = fmt.Sprintf("「%s」への交渉オファー送信に失敗しました。", target.Title)
				} else {
					tid := thread.ID
					actions = append(actions, model.AgentActionTaken{
						ActionType: "negotiate",
						ItemID:     target.ID,
						ItemTitle:  target.Title,
						Price:      &offerPrice,
						ThreadID:   &tid,
						Detail:     fmt.Sprintf("¥%d で値下げ交渉オファーを自動送信しました。", offerPrice),
					})
					summary = fmt.Sprintf("「%s」(現在¥%d) に対して ¥%d で値下げ交渉オファーを自動送信しました。", target.Title, target.EffectivePrice, offerPrice)
					s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
						UserID:           task.UserID,
						NotificationType: "agent_negotiation",
						Title:            fmt.Sprintf("エージェント「%s」が値下げ交渉を送信しました", task.Name),
						Body:             fmt.Sprintf("「%s」の出品者へ ¥%d のオファーを送信しました。", target.Title, offerPrice),
						LinkURL:          "/negotiations/" + thread.ID,
					})
				}
			}
		}

	case "auto_buy":
		var target *model.ItemSummary
		for i := range searchResp.Items {
			it := searchResp.Items[i]
			if engagementSets.Ordered[it.ID] {
				continue
			}
			target = &it
			break
		}

		if target == nil {
			status = "skipped"
			summary = "条件一致商品はすべて購入済みでした。"
		} else {
			price := target.EffectivePrice
			skipReason := ""

			switch {
			case !settings.AllowAutoPurchase:
				skipReason = "AI設定で自動購入がOFFになっているため見送りました。"
			case settings.MaxAutoPurchasePrice <= 0 || price > settings.MaxAutoPurchasePrice:
				skipReason = fmt.Sprintf("商品価格 ¥%d が自動購入上限（¥%d）を超えているため見送りました。", price, settings.MaxAutoPurchasePrice)
			default:
				balance, bErr := s.agentRepo.GetUserWalletBalance(ctx, task.UserID)
				if bErr != nil {
					return nil, model.WrapInternalError(bErr)
				}
				if balance < price {
					skipReason = fmt.Sprintf("ウォレット残高（¥%d）が商品価格（¥%d）に対して不足しているため見送りました。", balance, price)
				}
			}

			if skipReason == "" {
				order, oErr := s.orderSvc.CreateWithPurchasedBy(ctx, task.UserID, "agent", model.CreateOrderRequest{
					ItemID:        target.ID,
					PaymentMethod: "wallet_balance",
				})
				if oErr != nil {
					var appErr *model.AppError
					if errors.As(oErr, &appErr) {
						skipReason = "自動購入を実行できませんでした: " + appErr.Message
					} else {
						skipReason = "自動購入の実行中にエラーが発生したため見送りました。"
					}
				} else {
					oid := order.ID
					actions = append(actions, model.AgentActionTaken{
						ActionType: "auto_buy",
						ItemID:     target.ID,
						ItemTitle:  target.Title,
						Price:      &price,
						OrderID:    &oid,
						Detail:     fmt.Sprintf("ウォレット残高で ¥%d の自動購入を確定しました。", price),
					})
					summary = fmt.Sprintf("「%s」を ¥%d で自動購入しました。", target.Title, price)
					s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
						UserID:           task.UserID,
						NotificationType: "agent_auto_buy",
						Title:            fmt.Sprintf("エージェント「%s」が商品を自動購入しました", task.Name),
						Body:             fmt.Sprintf("「%s」を ¥%d で自動購入しました。取引画面から発送状況を確認できます。", target.Title, price),
						LinkURL:          "/orders/" + order.ID,
					})
				}
			}

			// 権限OFF・上限超過・残高不足・住所未設定等で見送り時はウィッシュリスト追加＋見送り理由を通知
			if skipReason != "" {
				status = "skipped"
				actions = append(actions, model.AgentActionTaken{
					ActionType: "skip_buy",
					ItemID:     target.ID,
					ItemTitle:  target.Title,
					Price:      &price,
					Detail:     skipReason,
				})
				if !engagementSets.Wishlisted[target.ID] {
					note := fmt.Sprintf("自動購入見送り（%s）", skipReason)
					if _, _, wErr := s.engagementSvc.UpsertWishlistWithSource(ctx, task.UserID, target.ID, "agent", &task.ID, &note); wErr == nil {
						actions = append(actions, model.AgentActionTaken{
							ActionType: "add_wishlist",
							ItemID:     target.ID,
							ItemTitle:  target.Title,
							Price:      &price,
							Detail:     "自動購入見送りにつきウィッシュリストへ退避しました。",
						})
					}
				}
				summary = fmt.Sprintf("「%s」(¥%d) の自動購入を見送り、ウィッシュリストへ保存しました。理由: %s", target.Title, price, skipReason)
				s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
					UserID:           task.UserID,
					NotificationType: "agent_auto_buy_skipped",
					Title:            fmt.Sprintf("エージェント「%s」: 自動購入を見送りました", task.Name),
					Body:             fmt.Sprintf("「%s」(¥%d) を発見しましたが自動購入を見送り、ウィッシュリストへ追加しました。%s", target.Title, price, skipReason),
					LinkURL:          "/items/" + target.ID,
				})
			}
		}
	}

	logEntry, err := s.agentRepo.SaveExecutionLogAndAdvanceSchedule(ctx, repository.CreateAgentExecutionLogParams{
		ID:             uuid.NewString(),
		AgentTaskID:    task.ID,
		Status:         status,
		MatchedItemIDs: matchedIDs,
		ActionsTaken:   actions,
		Summary:        summary,
		ExecutedAt:     now,
	}, nextRunAt)
	if err != nil {
		return nil, model.WrapInternalError(err)
	}
	return logEntry, nil
}

func (s *AgentService) buildAgentNegotiationMessage(ctx context.Context, itemTitle string, currentPrice, offerPrice int) string {
	fallback := fmt.Sprintf("はじめまして。「%s」の購入を検討しております。もしよろしければ ¥%d でお譲りいただけないでしょうか？ご検討よろしくお願いいたします。", itemTitle, offerPrice)
	if s.gemini == nil || !s.gemini.IsConfigured() {
		return fallback
	}

	temp := 0.4
	prompt := fmt.Sprintf(
		"フリマアプリの購入希望者として、出品者へ送る丁寧で簡潔な値下げ交渉メッセージ（2〜3文・120文字以内・絵文字なし・日本語）を本文のみ作成してください。\n商品名: %s\n現在価格: %d円\n希望価格: %d円",
		itemTitle, currentPrice, offerPrice,
	)
	resp, err := s.gemini.GenerateContent(ctx, ai.GenerateContentRequest{
		Contents:         []ai.Content{{Role: "user", Parts: []ai.Part{{Text: prompt}}}},
		GenerationConfig: &ai.GenerationConfig{Temperature: &temp},
	})
	if err != nil {
		return fallback
	}
	text := strings.TrimSpace(ai.ExtractText(resp))
	if text == "" || utf8.RuneCountInString(text) > 300 {
		return fallback
	}
	return text
}

func computeAgentOfferPrice(currentPrice int, target *int) int {
	if target != nil && *target > 0 {
		if *target < currentPrice {
			return *target
		}
		return currentPrice
	}
	// 未指定時は現在価格の10%オフ（100円単位丸め、最低1円）
	p := int(float64(currentPrice) * 0.9)
	if p >= 1000 {
		p = (p / 100) * 100
	}
	if p <= 0 {
		p = 1
	}
	return p
}

// NormalizeAgentActionMode はAIツールやクライアントからの表記揺れを正規化する。
func NormalizeAgentActionMode(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "notify", "notify_only":
		return "notify_only"
	case "wishlist", "add_wishlist":
		return "add_wishlist"
	case "negotiate":
		return "negotiate"
	case "purchase", "auto_buy":
		return "auto_buy"
	default:
		return strings.TrimSpace(raw)
	}
}

func isAllowedAgentActionMode(mode string) bool {
	switch mode {
	case "notify_only", "add_wishlist", "negotiate", "auto_buy":
		return true
	default:
		return false
	}
}

func validateAgentFilters(f model.AgentFilterConditions, fieldErrors map[string]any) {
	if f.CategoryID != nil && *f.CategoryID == 0 {
		fieldErrors["filterConditions.categoryId"] = "categoryIdは正の整数で指定してください。"
	}
	if f.MinPrice != nil && *f.MinPrice < 0 {
		fieldErrors["filterConditions.minPrice"] = "minPriceは0以上の整数で指定してください。"
	}
	if f.MaxPrice != nil && *f.MaxPrice < 0 {
		fieldErrors["filterConditions.maxPrice"] = "maxPriceは0以上の整数で指定してください。"
	}
	if f.MinPrice != nil && f.MaxPrice != nil && *f.MinPrice > *f.MaxPrice {
		fieldErrors["filterConditions.minPrice"] = "minPriceはmaxPrice以下にしてください。"
	}
	if f.MaxWidthMM != nil && (*f.MaxWidthMM <= 0 || *f.MaxWidthMM > maxDimensionMM) {
		fieldErrors["filterConditions.maxWidthMm"] = "maxWidthMmは正の数値で指定してください。"
	}
	if f.MaxDepthMM != nil && (*f.MaxDepthMM <= 0 || *f.MaxDepthMM > maxDimensionMM) {
		fieldErrors["filterConditions.maxDepthMm"] = "maxDepthMmは正の数値で指定してください。"
	}
	if f.MaxHeightMM != nil && (*f.MaxHeightMM <= 0 || *f.MaxHeightMM > maxDimensionMM) {
		fieldErrors["filterConditions.maxHeightMm"] = "maxHeightMmは正の数値で指定してください。"
	}
}