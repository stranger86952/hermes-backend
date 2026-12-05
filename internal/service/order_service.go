// File: internal/service/order_service.go
package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
)

const (
	defaultOrderListLimit = 20
	maxOrderListLimit     = 50
)

type ListOrdersInput struct {
	UserID string
	Role   string
	Limit  int
	Cursor string
}

type OrderService struct {
	orderRepo *repository.OrderRepository
	notifySvc *NotificationService
}

func NewOrderService(orderRepo *repository.OrderRepository, notifySvc *NotificationService) *OrderService {
	return &OrderService{
		orderRepo: orderRepo,
		notifySvc: notifySvc,
	}
}

// Preview は購入確定前に価格・イベント割引・利用ポイント・獲得予定ポイントを算出して返す。
func (s *OrderService) Preview(ctx context.Context, buyerID string, req model.OrderPreviewRequest) (*model.OrderPreviewResponse, error) {
	fieldErrors := map[string]any{}

	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		fieldErrors["itemId"] = "itemIdを指定してください。"
	}

	paymentMethod := strings.TrimSpace(req.PaymentMethod)
	switch paymentMethod {
	case "", "wallet_balance", "mock_card", "points":
	default:
		fieldErrors["paymentMethod"] = "paymentMethodは wallet_balance, mock_card, points のいずれかを指定してください。"
	}

	pointsToUse := req.PointsToUse
	if pointsToUse == nil {
		pointsToUse = req.UsePoints
	}
	if pointsToUse != nil && *pointsToUse < 0 {
		fieldErrors["pointsToUse"] = "pointsToUseは0以上の整数で指定してください。"
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	res, err := s.orderRepo.PreviewOrder(ctx, repository.PreviewOrderParams{
		BuyerID:             buyerID,
		ItemID:              itemID,
		PaymentMethod:       paymentMethod,
		PointsToUse:         pointsToUse,
		NegotiationThreadID: req.NegotiationThreadID,
		EventID:             req.EventID,
		Now:                 time.Now().UTC(),
	})
	if err != nil {
		return nil, mapOrderRepositoryError(err)
	}
	return res, nil
}

func (s *OrderService) Create(ctx context.Context, buyerID string, req model.CreateOrderRequest) (*model.OrderDetailResponse, error) {
	return s.CreateWithPurchasedBy(ctx, buyerID, "user", req)
}

// CreateWithPurchasedBy は purchasedBy（"user" または "agent"）を指定して注文を作成する。
func (s *OrderService) CreateWithPurchasedBy(ctx context.Context, buyerID, purchasedBy string, req model.CreateOrderRequest) (*model.OrderDetailResponse, error) {
	fieldErrors := map[string]any{}

	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		fieldErrors["itemId"] = "itemIdを指定してください。"
	}

	paymentMethod := strings.TrimSpace(req.PaymentMethod)
	switch paymentMethod {
	case "wallet_balance", "mock_card", "points":
	default:
		fieldErrors["paymentMethod"] = "paymentMethodは wallet_balance, mock_card, points のいずれかを指定してください。"
	}

	pointsToUse := req.ResolvedPointsToUse()
	if pointsToUse != nil && *pointsToUse < 0 {
		fieldErrors["pointsToUse"] = "pointsToUseは0以上の整数で指定してください。"
	}

	if req.ShippingAddress != nil {
		if utf8.RuneCountInString(strings.TrimSpace(req.ShippingAddress.PostalCode)) > 16 {
			fieldErrors["shippingAddress.postalCode"] = "郵便番号は16文字以内で入力してください。"
		}
		if utf8.RuneCountInString(strings.TrimSpace(req.ShippingAddress.Address)) > 500 {
			fieldErrors["shippingAddress.address"] = "住所は500文字以内で入力してください。"
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	if strings.TrimSpace(purchasedBy) != "agent" {
		purchasedBy = "user"
	}

	orderID := uuid.NewString()
	err := s.orderRepo.CreateOrder(ctx, repository.CreateOrderParams{
		OrderID:             orderID,
		BuyerID:             buyerID,
		ItemID:              itemID,
		PaymentMethod:       paymentMethod,
		PointsToUse:         pointsToUse,
		NegotiationThreadID: req.NegotiationThreadID,
		EventID:             req.EventID,
		ShippingAddress:     req.ShippingAddress,
		PurchasedBy:         purchasedBy,
		Now:                 time.Now().UTC(),
	})
	if err != nil {
		return nil, mapOrderRepositoryError(err)
	}

	detail, err := s.GetDetail(ctx, orderID, buyerID)
	if err != nil {
		return nil, err
	}

	s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
		UserID:           detail.SellerID,
		NotificationType: "order_purchased",
		Title:            "商品が購入されました",
		Body:             fmt.Sprintf("「%s」が購入されました。発送手続きを行ってください。", detail.Item.Title),
		LinkURL:          "/orders/" + detail.ID,
	})

	return detail, nil
}

func mapOrderRepositoryError(err error) error {
	switch {
	case errors.Is(err, repository.ErrItemNotFound):
		return model.NewAppError(http.StatusNotFound, model.ErrCodeItemNotFound, "商品が見つかりません。", nil)
	case errors.Is(err, repository.ErrSelfPurchaseNotAllowed):
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeSelfPurchaseNotAllowed, "自分が出品した商品は購入できません。", nil)
	case errors.Is(err, repository.ErrItemNotAvailable):
		return model.NewAppError(http.StatusConflict, model.ErrCodeItemNotAvailable, "この商品は現在購入できません。", nil)
	case errors.Is(err, repository.ErrNegotiationNotFound):
		return model.NewAppError(http.StatusNotFound, model.ErrCodeNegotiationNotFound, "指定された交渉スレッドが見つかりません。", nil)
	case errors.Is(err, repository.ErrNegotiationForbidden):
		return model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この交渉スレッドを使用する権限がありません。", nil)
	case errors.Is(err, repository.ErrInvalidNegotiationThread):
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeInvalidNegotiationThread, "交渉スレッドが対象商品と一致しません。", nil)
	case errors.Is(err, repository.ErrNegotiationNotAgreed):
		return model.NewAppError(http.StatusConflict, model.ErrCodeNegotiationNotAgreed, "交渉が合意済み（agreed）ではないため合意価格で購入できません。", nil)
	case errors.Is(err, repository.ErrEventNotFound):
		return model.NewAppError(http.StatusNotFound, model.ErrCodeEventNotFound, "指定されたイベントが見つかりません。", map[string]any{"eventId": "not found"})
	case errors.Is(err, repository.ErrEventNotApplicable):
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeEventNotApplicable, "指定されたイベントはこの購入には適用できません。", map[string]any{"eventId": "not applicable"})
	case errors.Is(err, repository.ErrPointsExceedItemPrice):
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "利用ポイントは0以上かつ割引後の商品価格以下で指定してください。", map[string]any{"pointsToUse": "out of range"})
	case errors.Is(err, repository.ErrPointsPaymentMismatch):
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "ポイント決済（points）では割引後の商品価格と同額のポイント利用が必要です。", map[string]any{"pointsToUse": "must equal afterDiscountPrice"})
	case errors.Is(err, repository.ErrShippingAddressMissing):
		return model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "配送先住所が設定されていません。shippingAddressを指定するかプロフィールに住所を登録してください。", map[string]any{"shippingAddress": "required"})
	case errors.Is(err, repository.ErrInsufficientBalance):
		return model.NewAppError(http.StatusConflict, model.ErrCodeInsufficientBalance, "残高が不足しています。", nil)
	case errors.Is(err, repository.ErrInsufficientPoints):
		return model.NewAppError(http.StatusConflict, model.ErrCodeInsufficientPoints, "ポイントが不足しています。", nil)
	case errors.Is(err, repository.ErrOrderNotFound):
		return model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
	case errors.Is(err, repository.ErrOrderForbidden):
		return model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この取引を閲覧する権限がありません。", nil)
	case errors.Is(err, repository.ErrInvalidOrderStatus):
		return model.NewAppError(http.StatusConflict, model.ErrCodeInvalidOrderStatus, "現在の取引ステータスからはその状態へ遷移できません。", nil)
	case errors.Is(err, repository.ErrOrderNotCompleted):
		return model.NewAppError(http.StatusConflict, model.ErrCodeOrderNotCompleted, "取引完了後にのみ評価を投稿できます。", nil)
	case errors.Is(err, repository.ErrReviewAlreadyExists):
		return model.NewAppError(http.StatusConflict, model.ErrCodeReviewAlreadyExists, "この取引の評価はすでに投稿済みです。", nil)
	case errors.Is(err, repository.ErrUserNotFound):
		return model.NewAppError(http.StatusNotFound, model.ErrCodeUserNotFound, "ユーザーが見つかりません。", nil)
	default:
		return model.WrapInternalError(err)
	}
}

func (s *OrderService) List(ctx context.Context, in ListOrdersInput) (*model.OrderListResponse, error) {
	fieldErrors := map[string]any{}

	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = "buyer"
	}
	if role != "buyer" && role != "seller" {
		fieldErrors["role"] = "roleは buyer または seller を指定してください。"
	}

	limit := in.Limit
	if limit == 0 {
		limit = defaultOrderListLimit
	} else if limit < 0 {
		fieldErrors["limit"] = "limitは1以上の整数を指定してください。"
	} else if limit > maxOrderListLimit {
		limit = maxOrderListLimit
	}

	var decodedCursor *repository.OrderCursor
	if strings.TrimSpace(in.Cursor) != "" {
		c, err := decodeOrderCursor(in.Cursor)
		if err != nil || c.ID == "" {
			fieldErrors["cursor"] = "cursorが不正です。"
		} else {
			decodedCursor = c
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "クエリパラメータを確認してください。", fieldErrors)
	}

	rows, err := s.orderRepo.ListByUser(ctx, repository.ListOrdersFilter{
		UserID: in.UserID,
		Role:   role,
		Limit:  limit,
		Cursor: decodedCursor,
	})
	if err != nil {
		return nil, model.WrapInternalError(err)
	}

	var nextCursor *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		encoded, err := encodeOrderCursor(repository.OrderCursor{
			ID:        last.Summary.ID,
			CreatedAt: last.CreatedAt.UTC().UnixMilli(),
		})
		if err != nil {
			return nil, model.WrapInternalError(err)
		}
		nextCursor = &encoded
	}

	items := make([]model.OrderSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, row.Summary)
	}

	return &model.OrderListResponse{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (s *OrderService) GetDetail(ctx context.Context, orderID, viewerUserID string) (*model.OrderDetailResponse, error) {
	if strings.TrimSpace(orderID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
	}

	detail, err := s.orderRepo.FindDetailByID(ctx, orderID, viewerUserID)
	if err != nil {
		if errors.Is(err, repository.ErrOrderNotFound) {
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
		}
		if errors.Is(err, repository.ErrOrderForbidden) {
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この取引を閲覧する権限がありません。", nil)
		}
		return nil, model.WrapInternalError(err)
	}
	return detail, nil
}

func (s *OrderService) UpdateStatus(ctx context.Context, orderID, actorUserID string, req model.UpdateOrderStatusRequest) (*model.OrderDetailResponse, error) {
	if strings.TrimSpace(orderID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
	}

	status := strings.TrimSpace(req.Status)
	switch status {
	case "shipped", "completed", "cancelled":
	default:
		return nil, model.NewAppError(
			http.StatusBadRequest,
			model.ErrCodeValidationError,
			"statusは shipped, completed, cancelled のいずれかを指定してください。",
			map[string]any{"status": "invalid value"},
		)
	}

	err := s.orderRepo.UpdateStatus(ctx, orderID, actorUserID, status, time.Now().UTC())
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrOrderNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
		case errors.Is(err, repository.ErrOrderForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この取引ステータスを更新する権限がありません。", nil)
		case errors.Is(err, repository.ErrInvalidOrderStatus):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeInvalidOrderStatus, "現在の取引ステータスからはその状態へ遷移できません。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	detail, err := s.GetDetail(ctx, orderID, actorUserID)
	if err != nil {
		return nil, err
	}

	switch status {
	case "shipped":
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           detail.BuyerID,
			NotificationType: "order_shipped",
			Title:            "商品が発送されました",
			Body:             fmt.Sprintf("「%s」が発送されました。到着後に受取確認を行ってください。", detail.Item.Title),
			LinkURL:          "/orders/" + detail.ID,
		})
	case "completed":
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           detail.SellerID,
			NotificationType: "order_completed",
			Title:            "受取確認が完了しました",
			Body:             fmt.Sprintf("「%s」の受取が完了し、売上 ¥%d が反映されました。購入者を評価してください。", detail.Item.Title, detail.SellerPayoutAmount),
			LinkURL:          "/orders/" + detail.ID,
		})
	case "cancelled":
		recipientID := detail.BuyerID
		if actorUserID == detail.BuyerID {
			recipientID = detail.SellerID
		}
		s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
			UserID:           recipientID,
			NotificationType: "order_cancelled",
			Title:            "取引がキャンセルされました",
			Body:             fmt.Sprintf("「%s」の取引がキャンセルされました。", detail.Item.Title),
			LinkURL:          "/orders/" + detail.ID,
		})
	}

	return detail, nil
}

func (s *OrderService) CreateReview(ctx context.Context, orderID, reviewerID string, req model.CreateReviewRequest) (*model.ReviewResponse, error) {
	if strings.TrimSpace(orderID) == "" {
		return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
	}

	fieldErrors := map[string]any{}
	if req.Rating < 1 || req.Rating > 5 {
		fieldErrors["rating"] = "ratingは1〜5の整数で指定してください。"
	}

	var comment *string
	if req.Comment != nil {
		trimmed := strings.TrimSpace(*req.Comment)
		if utf8.RuneCountInString(trimmed) > 1000 {
			fieldErrors["comment"] = "コメントは1000文字以内で入力してください。"
		} else if trimmed != "" {
			comment = &trimmed
		}
	}

	if len(fieldErrors) > 0 {
		return nil, model.NewAppError(http.StatusBadRequest, model.ErrCodeValidationError, "入力内容を確認してください。", fieldErrors)
	}

	review, err := s.orderRepo.CreateReview(ctx, orderID, reviewerID, req.Rating, comment)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrOrderNotFound):
			return nil, model.NewAppError(http.StatusNotFound, model.ErrCodeOrderNotFound, "取引が見つかりません。", nil)
		case errors.Is(err, repository.ErrOrderForbidden):
			return nil, model.NewAppError(http.StatusForbidden, model.ErrCodeForbidden, "この取引を評価する権限がありません。", nil)
		case errors.Is(err, repository.ErrOrderNotCompleted):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeOrderNotCompleted, "取引完了後にのみ評価を投稿できます。", nil)
		case errors.Is(err, repository.ErrReviewAlreadyExists):
			return nil, model.NewAppError(http.StatusConflict, model.ErrCodeReviewAlreadyExists, "この取引の評価はすでに投稿済みです。", nil)
		default:
			return nil, model.WrapInternalError(err)
		}
	}

	s.notifySvc.NotifyBestEffort(ctx, CreateNotificationInput{
		UserID:           review.RevieweeID,
		NotificationType: "order_reviewed",
		Title:            "取引相手から評価が届きました",
		Body:             "取引の評価が投稿されました。取引詳細からご確認ください。",
		LinkURL:          "/orders/" + orderID,
	})

	return review, nil
}

func encodeOrderCursor(c repository.OrderCursor) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decodeOrderCursor(raw string) (*repository.OrderCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	var c repository.OrderCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
