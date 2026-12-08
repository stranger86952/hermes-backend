// File: internal/repository/order_repository.go
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/stranger86952/hermes-backend/internal/model"
)

const (
	platformFeeRateDecimal = 0.1000
	platformFeePercent     = 10
)

var (
	ErrItemNotAvailable       = errors.New("item not available")
	ErrSelfPurchaseNotAllowed = errors.New("self purchase not allowed")
	ErrInsufficientBalance    = errors.New("insufficient balance")
	ErrInsufficientPoints     = errors.New("insufficient points")
	ErrShippingAddressMissing = errors.New("shipping address missing")
	ErrPointsExceedItemPrice  = errors.New("points exceed item price")
	ErrPointsPaymentMismatch  = errors.New("points payment requires full points")
	ErrOrderNotFound          = errors.New("order not found")
	ErrOrderForbidden         = errors.New("order forbidden")
	ErrInvalidOrderStatus     = errors.New("invalid order status transition")
	ErrOrderNotCompleted      = errors.New("order not completed")
	ErrReviewAlreadyExists    = errors.New("review already exists")
)

type OrderCursor struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"t"` // UnixMilli
}

type CreateOrderParams struct {
	OrderID             string
	BuyerID             string
	ItemID              string
	PaymentMethod       string
	PointsToUse         *int
	NegotiationThreadID *string
	EventID             *string
	ShippingAddress     *model.ShippingAddress
	PurchasedBy         string // "user" | "agent"
	Now                 time.Time
}

type PreviewOrderParams struct {
	BuyerID             string
	ItemID              string
	PaymentMethod       string
	PointsToUse         *int
	NegotiationThreadID *string
	EventID             *string
	Now                 time.Time
}

type ListOrdersFilter struct {
	UserID string
	Role   string // "buyer" | "seller"
	Limit  int
	Cursor *OrderCursor
}

type ListOrdersRow struct {
	Summary   model.OrderSummary
	CreatedAt time.Time
}

type OrderRepository struct {
	db *sql.DB
}

func NewOrderRepository(db *sql.DB) *OrderRepository {
	return &OrderRepository{db: db}
}

// OrderPricingResult は PreviewOrder / CreateOrder 共通の価格計算結果。
type OrderPricingResult struct {
	ResolvedBase         model.ResolvedBasePrice
	DiscountAmount       int
	AfterDiscountPrice   int
	PointsUsed           int
	TotalPaidAmount      int
	PlatformFeeAmount    int
	SellerPayoutAmount   int
	BaseRewardPoints     int
	ExpectedEarnedPoints int
}

// ComputeOrderPricing は確定した基準価格・イベント割引・利用ポイント・ポイント倍率から
// プレビューと購入確定の双方で1円もズレない同一計算結果を返す。
func ComputeOrderPricing(
	resolvedBase model.ResolvedBasePrice,
	discountAmount int,
	paymentMethod string,
	requestedPointsToUse *int,
	pointMultiplier float64,
) (OrderPricingResult, error) {
	if discountAmount < 0 {
		discountAmount = 0
	}
	if discountAmount > resolvedBase.Price {
		discountAmount = resolvedBase.Price
	}

	afterDiscountPrice := resolvedBase.Price - discountAmount
	if afterDiscountPrice < 0 {
		afterDiscountPrice = 0
	}

	pointsToUse := 0
	if requestedPointsToUse != nil {
		pointsToUse = *requestedPointsToUse
	} else if paymentMethod == "points" {
		pointsToUse = afterDiscountPrice
	}

	if pointsToUse < 0 || pointsToUse > afterDiscountPrice {
		return OrderPricingResult{}, ErrPointsExceedItemPrice
	}
	if paymentMethod == "points" && pointsToUse != afterDiscountPrice {
		return OrderPricingResult{}, ErrPointsPaymentMismatch
	}

	totalPaidAmount := afterDiscountPrice - pointsToUse
	platformFeeAmount := afterDiscountPrice * platformFeePercent / 100
	sellerPayoutAmount := afterDiscountPrice - platformFeeAmount
	baseRewardPoints, expectedEarnedPoints := computeEarnedRewardPoints(afterDiscountPrice, pointMultiplier)

	return OrderPricingResult{
		ResolvedBase:         resolvedBase,
		DiscountAmount:       discountAmount,
		AfterDiscountPrice:   afterDiscountPrice,
		PointsUsed:           pointsToUse,
		TotalPaidAmount:      totalPaidAmount,
		PlatformFeeAmount:    platformFeeAmount,
		SellerPayoutAmount:   sellerPayoutAmount,
		BaseRewardPoints:     baseRewardPoints,
		ExpectedEarnedPoints: expectedEarnedPoints,
	}, nil
}

// resolveNegotiationAgreementTx は二者間交渉の合意価格を解決する。
// requestedThreadID 明示時は厳格検証を行い、未指定時でも同一購入者・商品の合意済みスレッドがあれば最優先で自動適用する。
func resolveNegotiationAgreementTx(
	ctx context.Context,
	tx *sql.Tx,
	itemID, buyerID, sellerID string,
	requestedThreadID *string,
	forUpdate bool,
) (*string, *int, error) {
	lockClause := ""
	if forUpdate {
		lockClause = " FOR UPDATE"
	}

	if requestedThreadID != nil && strings.TrimSpace(*requestedThreadID) != "" {
		threadID := strings.TrimSpace(*requestedThreadID)
		var (
			ntItemID      string
			ntBuyerID     string
			ntSellerID    string
			ntAgreedPrice sql.NullInt64
			ntStatus      string
		)
		err := tx.QueryRowContext(
			ctx,
			`SELECT item_id, buyer_id, seller_id, agreed_price, status
			 FROM negotiation_threads
			 WHERE id = ?`+lockClause,
			threadID,
		).Scan(&ntItemID, &ntBuyerID, &ntSellerID, &ntAgreedPrice, &ntStatus)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, ErrNegotiationNotFound
			}
			return nil, nil, fmt.Errorf("query negotiation thread: %w", err)
		}
		if ntBuyerID != buyerID {
			return nil, nil, ErrNegotiationForbidden
		}
		if ntItemID != itemID || ntSellerID != sellerID {
			return nil, nil, ErrInvalidNegotiationThread
		}
		if ntStatus != "agreed" || !ntAgreedPrice.Valid || ntAgreedPrice.Int64 <= 0 {
			return nil, nil, ErrNegotiationNotAgreed
		}
		agreed := int(ntAgreedPrice.Int64)
		return &threadID, &agreed, nil
	}

	// threadID 未指定でも、対象商品・購入者間の合意済みスレッドがあれば最優先適用する
	var (
		threadID      string
		ntAgreedPrice sql.NullInt64
	)
	err := tx.QueryRowContext(
		ctx,
		`SELECT id, agreed_price
		 FROM negotiation_threads
		 WHERE item_id = ? AND buyer_id = ? AND seller_id = ? AND status = 'agreed' AND agreed_price IS NOT NULL AND agreed_price > 0
		 LIMIT 1`+lockClause,
		itemID, buyerID, sellerID,
	).Scan(&threadID, &ntAgreedPrice)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("query agreed negotiation thread: %w", err)
	}
	if !ntAgreedPrice.Valid || ntAgreedPrice.Int64 <= 0 {
		return nil, nil, nil
	}
	agreed := int(ntAgreedPrice.Int64)
	return &threadID, &agreed, nil
}

// PreviewOrder は購入実行時と同一ロジックで価格・割引・利用ポイント・獲得予定ポイントを算出して返す。
func (r *OrderRepository) PreviewOrder(ctx context.Context, p PreviewOrderParams) (*model.OrderPreviewResponse, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin readonly tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	nowUTC := p.Now.UTC()

	var (
		sellerID     string
		categoryID   uint32
		title        string
		basePrice    int
		salePrice    sql.NullInt64
		saleStartsAt sql.NullTime
		saleEndsAt   sql.NullTime
		visibility   string
		saleStatus   string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, category_id, title, base_price, sale_price, sale_starts_at, sale_ends_at, visibility, sale_status
		 FROM items
		 WHERE id = ?`,
		p.ItemID,
	).Scan(&sellerID, &categoryID, &title, &basePrice, &salePrice, &saleStartsAt, &saleEndsAt, &visibility, &saleStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("query item for preview: %w", err)
	}

	if visibility == "deleted" {
		return nil, ErrItemNotFound
	}

	warnings := make([]string, 0)
	canPurchase := true

	if sellerID == p.BuyerID {
		canPurchase = false
		warnings = append(warnings, "自分が出品した商品は購入できません。")
	}
	if visibility != "public" || saleStatus != "on_sale" {
		canPurchase = false
		warnings = append(warnings, "この商品は現在購入できません。")
	}

	// 1. 基準価格決定（優先順位: 交渉合意 > 出品者セール > 通常価格）
	_, agreedPrice, err := resolveNegotiationAgreementTx(ctx, tx, p.ItemID, p.BuyerID, sellerID, p.NegotiationThreadID, false)
	if err != nil {
		return nil, err
	}
	salePricePtr := nullInt64ToIntPtr(salePrice)
	resolvedBase := model.ResolveOrderBasePrice(
		basePrice,
		salePricePtr,
		nullTimeToPtr(saleStartsAt),
		nullTimeToPtr(saleEndsAt),
		agreedPrice,
		nowUTC,
	)

	// 2. イベント割引・ポイント倍率を基準価格に対して一貫適用
	appliedEvent, discountAmount, err := ResolveApplicableDiscountEventTx(ctx, tx, p.EventID, resolvedBase.Price, categoryID, nowUTC)
	if err != nil {
		return nil, err
	}
	multEvent, pointMultiplier, err := FindActivePointMultiplierEventTx(ctx, tx, nowUTC)
	if err != nil {
		return nil, err
	}

	paymentMethod := strings.TrimSpace(p.PaymentMethod)
	if paymentMethod == "" {
		paymentMethod = "wallet_balance"
	}

	pricing, err := ComputeOrderPricing(resolvedBase, discountAmount, paymentMethod, p.PointsToUse, pointMultiplier)
	if err != nil {
		return nil, err
	}

	var (
		buyerBalance int
		buyerPoints  int
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT balance, points FROM user_wallets WHERE user_id = ?`,
		p.BuyerID,
	).Scan(&buyerBalance, &buyerPoints); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("query buyer wallet for preview: %w", err)
	}

	maxUsablePoints := buyerPoints
	if pricing.AfterDiscountPrice < maxUsablePoints {
		maxUsablePoints = pricing.AfterDiscountPrice
	}

	if buyerPoints < pricing.PointsUsed {
		canPurchase = false
		warnings = append(warnings, "保有ポイントが不足しています。")
	}
	if paymentMethod == "wallet_balance" && buyerBalance < pricing.TotalPaidAmount {
		canPurchase = false
		warnings = append(warnings, "ウォレット残高が不足しています。")
	}

	return &model.OrderPreviewResponse{
		ItemID:                 p.ItemID,
		ItemTitle:              title,
		OriginalPrice:          basePrice,
		BasePrice:              pricing.ResolvedBase.Price,
		PriceSource:            pricing.ResolvedBase.Source,
		IsNegotiatedPrice:      pricing.ResolvedBase.IsNegotiatedPrice,
		IsSellerSaleApplied:    pricing.ResolvedBase.IsSellerSale,
		SalePrice:              salePricePtr,
		SaleEndsAt:             nullTimeToRFC3339Ptr(saleEndsAt),
		AppliedEvent:           appliedEvent,
		AppliedMultiplierEvent: multEvent,
		DiscountAmount:         pricing.DiscountAmount,
		AfterDiscountPrice:     pricing.AfterDiscountPrice,
		AvailablePoints:        buyerPoints,
		AvailableBalance:       buyerBalance,
		MaxUsablePoints:        maxUsablePoints,
		PointsUsed:             pricing.PointsUsed,
		TotalPaidAmount:        pricing.TotalPaidAmount,
		PlatformFeeRate:        platformFeeRateDecimal,
		PlatformFeeAmount:      pricing.PlatformFeeAmount,
		SellerPayoutAmount:     pricing.SellerPayoutAmount,
		BaseRewardPoints:       pricing.BaseRewardPoints,
		PointMultiplier:        pointMultiplier,
		ExpectedEarnedPoints:   pricing.ExpectedEarnedPoints,
		CanPurchase:            canPurchase,
		ValidationWarnings:     warnings,
	}, nil
}

func (r *OrderRepository) CreateOrder(ctx context.Context, p CreateOrderParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	nowUTC := p.Now.UTC()

	// 1. 商品行を FOR UPDATE でロックして販売状態・公開状態を検証
	var (
		sellerID     string
		categoryID   uint32
		basePrice    int
		salePrice    sql.NullInt64
		saleStartsAt sql.NullTime
		saleEndsAt   sql.NullTime
		visibility   string
		saleStatus   string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, category_id, base_price, sale_price, sale_starts_at, sale_ends_at, visibility, sale_status
		 FROM items
		 WHERE id = ?
		 FOR UPDATE`,
		p.ItemID,
	).Scan(&sellerID, &categoryID, &basePrice, &salePrice, &saleStartsAt, &saleEndsAt, &visibility, &saleStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrItemNotFound
		}
		return fmt.Errorf("lock item for order: %w", err)
	}

	if sellerID == p.BuyerID {
		return ErrSelfPurchaseNotAllowed
	}
	if visibility != "public" || saleStatus != "on_sale" {
		return ErrItemNotAvailable
	}

	// 2. 基準商品価格を決定（優先順位: 1. 交渉合意 > 2. 有効な出品者セール > 3. 通常価格）
	appliedThreadID, agreedPrice, err := resolveNegotiationAgreementTx(ctx, tx, p.ItemID, p.BuyerID, sellerID, p.NegotiationThreadID, true)
	if err != nil {
		return err
	}
	resolvedBase := model.ResolveOrderBasePrice(
		basePrice,
		nullInt64ToIntPtr(salePrice),
		nullTimeToPtr(saleStartsAt),
		nullTimeToPtr(saleEndsAt),
		agreedPrice,
		nowUTC,
	)

	// 3. 開催中イベント割引の検証・算出
	appliedEvent, discountAmount, err := ResolveApplicableDiscountEventTx(ctx, tx, p.EventID, resolvedBase.Price, categoryID, nowUTC)
	if err != nil {
		return err
	}
	var appliedEventID *string
	if appliedEvent != nil {
		eid := appliedEvent.ID
		appliedEventID = &eid
	}

	// 4. 金額・手数料を ComputeOrderPricing で確定する。ポイント倍率は
	// 注文時点では 1.0 で計算し、獲得ポイントは取引完了時にその時点で
	// 有効な倍率で再計算する（PreviewOrder の獲得予定ポイント表示と
	// 乖離する場合がある）
	pricing, err := ComputeOrderPricing(resolvedBase, discountAmount, p.PaymentMethod, p.PointsToUse, 1.0)
	if err != nil {
		return err
	}

	// 5. 配送先スナップショットを決定（未指定時は user_private_profiles を参照）
	addr := model.ShippingAddress{}
	if p.ShippingAddress != nil {
		addr.PostalCode = strings.TrimSpace(p.ShippingAddress.PostalCode)
		addr.Address = strings.TrimSpace(p.ShippingAddress.Address)
	}
	if addr.PostalCode == "" && addr.Address == "" {
		var (
			profilePostal  sql.NullString
			profileAddress sql.NullString
		)
		err = tx.QueryRowContext(
			ctx,
			`SELECT postal_code, address FROM user_private_profiles WHERE user_id = ?`,
			p.BuyerID,
		).Scan(&profilePostal, &profileAddress)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("query buyer private profile: %w", err)
		}
		if profilePostal.Valid {
			addr.PostalCode = strings.TrimSpace(profilePostal.String)
		}
		if profileAddress.Valid {
			addr.Address = strings.TrimSpace(profileAddress.String)
		}
	}
	if addr.Address == "" {
		return ErrShippingAddressMissing
	}

	addrSnapshotBytes, err := json.Marshal(addr)
	if err != nil {
		return fmt.Errorf("marshal shipping address snapshot: %w", err)
	}

	// 6. 購入者ウォレットを FOR UPDATE でロックして残高・ポイントを検証・減算
	var (
		buyerBalance int
		buyerPoints  int
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT balance, points FROM user_wallets WHERE user_id = ? FOR UPDATE`,
		p.BuyerID,
	).Scan(&buyerBalance, &buyerPoints)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lock buyer wallet: %w", err)
	}

	if buyerPoints < pricing.PointsUsed {
		return ErrInsufficientPoints
	}

	balanceSpent := 0
	if p.PaymentMethod == "wallet_balance" {
		if buyerBalance < pricing.TotalPaidAmount {
			return ErrInsufficientBalance
		}
		balanceSpent = pricing.TotalPaidAmount
	}

	if balanceSpent > 0 || pricing.PointsUsed > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE user_wallets SET balance = balance - ?, points = points - ? WHERE user_id = ?`,
			balanceSpent, pricing.PointsUsed, p.BuyerID,
		); err != nil {
			return fmt.Errorf("deduct buyer wallet: %w", err)
		}
	}

	// 7. 商品ステータスを sold に更新
	if _, err := tx.ExecContext(ctx, `UPDATE items SET sale_status = 'sold' WHERE id = ?`, p.ItemID); err != nil {
		return fmt.Errorf("mark item sold: %w", err)
	}

	purchasedBy := strings.TrimSpace(p.PurchasedBy)
	if purchasedBy != "agent" {
		purchasedBy = "user"
	}

	// 8. 取引レコード作成（スナップショット保存）
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO orders (
			id, item_id, buyer_id, seller_id, negotiation_thread_id, applied_event_id,
			payment_method, item_price, discount_amount, points_used, total_paid_amount,
			platform_fee_rate, platform_fee_amount, seller_payout_amount,
			shipping_status, shipping_address_snapshot, purchased_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending_shipment', ?, ?)`,
		p.OrderID, p.ItemID, p.BuyerID, sellerID, appliedThreadID, appliedEventID,
		p.PaymentMethod, pricing.ResolvedBase.Price, pricing.DiscountAmount, pricing.PointsUsed, pricing.TotalPaidAmount,
		platformFeeRateDecimal, pricing.PlatformFeeAmount, pricing.SellerPayoutAmount,
		string(addrSnapshotBytes), purchasedBy,
	); err != nil {
		return fmt.Errorf("insert orders: %w", err)
	}

	// 9. ウォレット履歴記録
	if balanceSpent > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id, event_id)
			 VALUES (?, ?, 'balance', ?, 'purchase', ?, ?)`,
			uuid.NewString(), p.BuyerID, -balanceSpent, p.OrderID, appliedEventID,
		); err != nil {
			return fmt.Errorf("insert balance wallet_transaction: %w", err)
		}
	}
	if pricing.PointsUsed > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id, event_id)
			 VALUES (?, ?, 'points', ?, 'purchase', ?, ?)`,
			uuid.NewString(), p.BuyerID, -pricing.PointsUsed, p.OrderID, appliedEventID,
		); err != nil {
			return fmt.Errorf("insert points wallet_transaction: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (r *OrderRepository) ListByUser(ctx context.Context, f ListOrdersFilter) ([]ListOrdersRow, error) {
	var (
		userColumn         string
		counterpartyColumn string
	)
	if f.Role == "seller" {
		userColumn = "o.seller_id"
		counterpartyColumn = "o.buyer_id"
	} else {
		userColumn = "o.buyer_id"
		counterpartyColumn = "o.seller_id"
	}

	where := []string{userColumn + " = ?"}
	args := []any{f.UserID}

	if f.Cursor != nil {
		ct := time.UnixMilli(f.Cursor.CreatedAt).UTC()
		where = append(where, "(o.created_at < ? OR (o.created_at = ? AND o.id < ?))")
		args = append(args, ct, ct, f.Cursor.ID)
	}

	query := `
		SELECT
			o.id,
			o.item_id,
			o.applied_event_id,
			i.title,
			(
				SELECT ii.image_url
				FROM item_images ii
				WHERE ii.item_id = o.item_id
				ORDER BY ii.display_order ASC, ii.id ASC
				LIMIT 1
			) AS thumbnail_url,
			cp.id,
			cp.display_name,
			cp.avatar_url,
			o.payment_method,
			o.item_price,
			o.discount_amount,
			o.points_used,
			o.total_paid_amount,
			o.platform_fee_rate,
			o.platform_fee_amount,
			o.seller_payout_amount,
			o.shipping_status,
			o.purchased_by,
			o.shipped_at,
			o.completed_at,
			o.created_at,
			o.updated_at
		FROM orders o
		INNER JOIN items i ON i.id = o.item_id
		INNER JOIN users cp ON cp.id = ` + counterpartyColumn + `
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY o.created_at DESC, o.id DESC
		LIMIT ?
	`
	args = append(args, f.Limit+1)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query orders: %w", err)
	}
	defer rows.Close()

	result := make([]ListOrdersRow, 0, f.Limit+1)
	for rows.Next() {
		var (
			s              model.OrderSummary
			appliedEventID sql.NullString
			thumbnailURL   sql.NullString
			cpAvatarURL    sql.NullString
			feeRateRaw     []byte
			shippedAt      sql.NullTime
			completedAt    sql.NullTime
			createdAt      time.Time
			updatedAt      time.Time
		)
		if err := rows.Scan(
			&s.ID,
			&s.ItemID,
			&appliedEventID,
			&s.Item.Title,
			&thumbnailURL,
			&s.Counterparty.ID,
			&s.Counterparty.DisplayName,
			&cpAvatarURL,
			&s.PaymentMethod,
			&s.ItemPrice,
			&s.DiscountAmount,
			&s.PointsUsed,
			&s.TotalPaidAmount,
			&feeRateRaw,
			&s.PlatformFeeAmount,
			&s.SellerPayoutAmount,
			&s.ShippingStatus,
			&s.PurchasedBy,
			&shippedAt,
			&completedAt,
			&createdAt,
			&updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan order summary: %w", err)
		}

		feeRate, err := parseDecimalBytes(feeRateRaw)
		if err != nil {
			return nil, fmt.Errorf("parse platform_fee_rate: %w", err)
		}

		s.Role = f.Role
		s.AppliedEventID = nullStringToPtr(appliedEventID)
		s.Item.ID = s.ItemID
		s.Item.ThumbnailURL = nullStringToPtr(thumbnailURL)
		s.Counterparty.AvatarURL = nullStringToPtr(cpAvatarURL)
		s.PlatformFeeRate = feeRate
		s.ShippedAt = nullTimeToRFC3339Ptr(shippedAt)
		s.CompletedAt = nullTimeToRFC3339Ptr(completedAt)
		s.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		s.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)

		result = append(result, ListOrdersRow{
			Summary:   s,
			CreatedAt: createdAt.UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate orders: %w", err)
	}
	return result, nil
}

func (r *OrderRepository) FindDetailByID(ctx context.Context, orderID, viewerUserID string) (*model.OrderDetailResponse, error) {
	const query = `
		SELECT
			o.id,
			o.item_id,
			o.buyer_id,
			o.seller_id,
			o.negotiation_thread_id,
			o.applied_event_id,
			i.title,
			(
				SELECT ii.image_url
				FROM item_images ii
				WHERE ii.item_id = o.item_id
				ORDER BY ii.display_order ASC, ii.id ASC
				LIMIT 1
			) AS thumbnail_url,
			buyer.display_name,
			buyer.avatar_url,
			seller.display_name,
			seller.avatar_url,
			o.payment_method,
			o.item_price,
			o.discount_amount,
			o.points_used,
			o.total_paid_amount,
			o.platform_fee_rate,
			o.platform_fee_amount,
			o.seller_payout_amount,
			o.shipping_status,
			o.shipping_address_snapshot,
			o.purchased_by,
			o.shipped_at,
			o.completed_at,
			o.created_at,
			o.updated_at
		FROM orders o
		INNER JOIN items i ON i.id = o.item_id
		INNER JOIN users buyer ON buyer.id = o.buyer_id
		INNER JOIN users seller ON seller.id = o.seller_id
		WHERE o.id = ?
	`
	var (
		res             model.OrderDetailResponse
		negThreadID     sql.NullString
		appliedEventID  sql.NullString
		thumbnailURL    sql.NullString
		buyerAvatarURL  sql.NullString
		sellerAvatarURL sql.NullString
		feeRateRaw      []byte
		addrJSON        sql.NullString
		shippedAt       sql.NullTime
		completedAt     sql.NullTime
		createdAt       time.Time
		updatedAt       time.Time
	)

	err := r.db.QueryRowContext(ctx, query, orderID).Scan(
		&res.ID,
		&res.ItemID,
		&res.BuyerID,
		&res.SellerID,
		&negThreadID,
		&appliedEventID,
		&res.Item.Title,
		&thumbnailURL,
		&res.Buyer.DisplayName,
		&buyerAvatarURL,
		&res.Seller.DisplayName,
		&sellerAvatarURL,
		&res.PaymentMethod,
		&res.ItemPrice,
		&res.DiscountAmount,
		&res.PointsUsed,
		&res.TotalPaidAmount,
		&feeRateRaw,
		&res.PlatformFeeAmount,
		&res.SellerPayoutAmount,
		&res.ShippingStatus,
		&addrJSON,
		&res.PurchasedBy,
		&shippedAt,
		&completedAt,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, fmt.Errorf("query order detail: %w", err)
	}

	if res.BuyerID != viewerUserID && res.SellerID != viewerUserID {
		return nil, ErrOrderForbidden
	}

	feeRate, err := parseDecimalBytes(feeRateRaw)
	if err != nil {
		return nil, fmt.Errorf("parse platform_fee_rate: %w", err)
	}

	if addrJSON.Valid && strings.TrimSpace(addrJSON.String) != "" {
		if err := json.Unmarshal([]byte(addrJSON.String), &res.ShippingAddressSnapshot); err != nil {
			return nil, fmt.Errorf("unmarshal shipping_address_snapshot: %w", err)
		}
	}

	res.NegotiationThreadID = nullStringToPtr(negThreadID)
	res.AppliedEventID = nullStringToPtr(appliedEventID)
	res.Item.ID = res.ItemID
	res.Item.ThumbnailURL = nullStringToPtr(thumbnailURL)
	res.Buyer.ID = res.BuyerID
	res.Buyer.AvatarURL = nullStringToPtr(buyerAvatarURL)
	res.Seller.ID = res.SellerID
	res.Seller.AvatarURL = nullStringToPtr(sellerAvatarURL)
	res.PlatformFeeRate = feeRate
	res.ShippedAt = nullTimeToRFC3339Ptr(shippedAt)
	res.CompletedAt = nullTimeToRFC3339Ptr(completedAt)
	res.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	res.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)

	// 付与済みポイントまたは付与予定ポイントを算出
	var earnedPoints int
	_ = r.db.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(amount_delta), 0)
		 FROM wallet_transactions
		 WHERE order_id = ? AND currency_type = 'points' AND reason = 'purchase_reward'`,
		orderID,
	).Scan(&earnedPoints)
	res.EarnedPoints = earnedPoints

	afterDiscount := res.ItemPrice - res.DiscountAmount
	if afterDiscount < 0 {
		afterDiscount = 0
	}
	if res.ShippingStatus == "completed" {
		res.ExpectedEarnedPoints = earnedPoints
	} else if res.ShippingStatus != "cancelled" {
		_, expectedPts := computeEarnedRewardPoints(afterDiscount, 1.0)
		res.ExpectedEarnedPoints = expectedPts
	}

	reviews, err := r.listReviewsByOrderID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	res.Reviews = reviews
	for _, rev := range reviews {
		if rev.ReviewerID == viewerUserID {
			res.HasReviewedByMe = true
			break
		}
	}

	return &res, nil
}

func (r *OrderRepository) listReviewsByOrderID(ctx context.Context, orderID string) ([]model.ReviewResponse, error) {
	const query = `
		SELECT id, order_id, reviewer_id, reviewee_id, rating, comment, created_at
		FROM reviews
		WHERE order_id = ?
		ORDER BY created_at ASC, id ASC
	`
	rows, err := r.db.QueryContext(ctx, query, orderID)
	if err != nil {
		return nil, fmt.Errorf("query reviews: %w", err)
	}
	defer rows.Close()

	reviews := make([]model.ReviewResponse, 0)
	for rows.Next() {
		var (
			rev       model.ReviewResponse
			comment   sql.NullString
			createdAt time.Time
		)
		if err := rows.Scan(
			&rev.ID,
			&rev.OrderID,
			&rev.ReviewerID,
			&rev.RevieweeID,
			&rev.Rating,
			&comment,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan review: %w", err)
		}
		rev.Comment = nullStringToPtr(comment)
		rev.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		reviews = append(reviews, rev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reviews: %w", err)
	}
	return reviews, nil
}

func (r *OrderRepository) UpdateStatus(ctx context.Context, orderID, actorUserID, targetStatus string, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	nowUTC := now.UTC()

	var (
		itemID             string
		itemTitle          string
		buyerID            string
		sellerID           string
		paymentMethod      string
		itemPrice          int
		discountAmount     int
		pointsUsed         int
		totalPaidAmount    int
		sellerPayoutAmount int
		currentStatus      string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT
			o.item_id,
			i.title,
			o.buyer_id,
			o.seller_id,
			o.payment_method,
			o.item_price,
			o.discount_amount,
			o.points_used,
			o.total_paid_amount,
			o.seller_payout_amount,
			o.shipping_status
		 FROM orders o
		 INNER JOIN items i ON i.id = o.item_id
		 WHERE o.id = ?
		 FOR UPDATE`,
		orderID,
	).Scan(
		&itemID,
		&itemTitle,
		&buyerID,
		&sellerID,
		&paymentMethod,
		&itemPrice,
		&discountAmount,
		&pointsUsed,
		&totalPaidAmount,
		&sellerPayoutAmount,
		&currentStatus,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOrderNotFound
		}
		return fmt.Errorf("lock order for status update: %w", err)
	}

	if actorUserID != buyerID && actorUserID != sellerID {
		return ErrOrderForbidden
	}

	switch targetStatus {
	case "shipped":
		if currentStatus != "pending_shipment" {
			return ErrInvalidOrderStatus
		}
		if actorUserID != sellerID {
			return ErrOrderForbidden
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET shipping_status = 'shipped', shipped_at = ? WHERE id = ?`,
			nowUTC, orderID,
		); err != nil {
			return fmt.Errorf("mark order shipped: %w", err)
		}

	case "completed":
		if currentStatus != "shipped" {
			return ErrInvalidOrderStatus
		}
		if actorUserID != buyerID {
			return ErrOrderForbidden
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET shipping_status = 'completed', completed_at = ? WHERE id = ?`,
			nowUTC, orderID,
		); err != nil {
			return fmt.Errorf("mark order completed: %w", err)
		}

		// 1. 出品者へ売上入金
		var sellerBalance int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT balance FROM user_wallets WHERE user_id = ? FOR UPDATE`,
			sellerID,
		).Scan(&sellerBalance); err != nil {
			return fmt.Errorf("lock seller wallet: %w", err)
		}

		if sellerPayoutAmount > 0 {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE user_wallets SET balance = balance + ? WHERE user_id = ?`,
				sellerPayoutAmount, sellerID,
			); err != nil {
				return fmt.Errorf("credit seller wallet: %w", err)
			}
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id)
				 VALUES (?, ?, 'balance', ?, 'sale_payout', ?)`,
				uuid.NewString(), sellerID, sellerPayoutAmount, orderID,
			); err != nil {
				return fmt.Errorf("insert sale_payout wallet_transaction: %w", err)
			}
		}

		// 2. 購入者へのポイント付与（基本1%切り捨て × 開催中ポイント倍率イベント、二重付与厳禁）
		var alreadyGrantedCount int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT COUNT(*)
			 FROM wallet_transactions
			 WHERE order_id = ? AND currency_type = 'points' AND reason = 'purchase_reward'
			 FOR UPDATE`,
			orderID,
		).Scan(&alreadyGrantedCount); err != nil {
			return fmt.Errorf("check duplicate purchase_reward: %w", err)
		}

		if alreadyGrantedCount == 0 {
			afterDiscountPrice := itemPrice - discountAmount
			if afterDiscountPrice < 0 {
				afterDiscountPrice = 0
			}
			multEvent, multiplier, multErr := FindActivePointMultiplierEventTx(ctx, tx, nowUTC)
			if multErr != nil {
				return multErr
			}
			_, earnedPoints := computeEarnedRewardPoints(afterDiscountPrice, multiplier)

			if earnedPoints > 0 {
				var buyerPoints int
				if err := tx.QueryRowContext(
					ctx,
					`SELECT points FROM user_wallets WHERE user_id = ? FOR UPDATE`,
					buyerID,
				).Scan(&buyerPoints); err != nil {
					return fmt.Errorf("lock buyer wallet for reward points: %w", err)
				}

				if _, err := tx.ExecContext(
					ctx,
					`UPDATE user_wallets SET points = points + ? WHERE user_id = ?`,
					earnedPoints, buyerID,
				); err != nil {
					return fmt.Errorf("credit buyer reward points: %w", err)
				}

				var rewardEventID *string
				if multEvent != nil {
					eid := multEvent.ID
					rewardEventID = &eid
				}

				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id, event_id)
					 VALUES (?, ?, 'points', ?, 'purchase_reward', ?, ?)`,
					uuid.NewString(), buyerID, earnedPoints, orderID, rewardEventID,
				); err != nil {
					return fmt.Errorf("insert purchase_reward wallet_transaction: %w", err)
				}

				// ポイント付与時は通知レコードも同一トランザクション内で確実に作成
				notifyBody := fmt.Sprintf("「%s」の取引完了により、%dptを獲得しました。", itemTitle, earnedPoints)
				if multEvent != nil && multiplier > 1.0 {
					notifyBody = fmt.Sprintf("「%s」の取引完了（%s適用）により、%dptを獲得しました。", itemTitle, multEvent.Title, earnedPoints)
				}
				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO notifications (id, user_id, notification_type, title, body, link_url, is_read)
					 VALUES (?, ?, 'points_earned', ?, ?, ?, 0)`,
					uuid.NewString(),
					buyerID,
					"購入ポイントを獲得しました",
					notifyBody,
					"/orders/"+orderID,
				); err != nil {
					return fmt.Errorf("insert points_earned notification: %w", err)
				}
			}
		}

	case "cancelled":
		if currentStatus != "pending_shipment" {
			return ErrInvalidOrderStatus
		}
		var lockedItemID string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM items WHERE id = ? FOR UPDATE`, itemID).Scan(&lockedItemID); err != nil {
			return fmt.Errorf("lock item for cancel: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE items SET sale_status = 'on_sale' WHERE id = ?`, itemID); err != nil {
			return fmt.Errorf("restore item sale_status: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET shipping_status = 'cancelled' WHERE id = ?`, orderID); err != nil {
			return fmt.Errorf("mark order cancelled: %w", err)
		}

		refundBalance := 0
		if paymentMethod == "wallet_balance" {
			refundBalance = totalPaidAmount
		}
		refundPoints := pointsUsed

		if refundBalance > 0 || refundPoints > 0 {
			var buyerBalance int
			if err := tx.QueryRowContext(
				ctx,
				`SELECT balance FROM user_wallets WHERE user_id = ? FOR UPDATE`,
				buyerID,
			).Scan(&buyerBalance); err != nil {
				return fmt.Errorf("lock buyer wallet for refund: %w", err)
			}

			if _, err := tx.ExecContext(
				ctx,
				`UPDATE user_wallets SET balance = balance + ?, points = points + ? WHERE user_id = ?`,
				refundBalance, refundPoints, buyerID,
			); err != nil {
				return fmt.Errorf("refund buyer wallet: %w", err)
			}
			if refundBalance > 0 {
				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id)
					 VALUES (?, ?, 'balance', ?, 'order_cancel_refund', ?)`,
					uuid.NewString(), buyerID, refundBalance, orderID,
				); err != nil {
					return fmt.Errorf("insert balance refund wallet_transaction: %w", err)
				}
			}
			if refundPoints > 0 {
				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id)
					 VALUES (?, ?, 'points', ?, 'order_cancel_refund', ?)`,
					uuid.NewString(), buyerID, refundPoints, orderID,
				); err != nil {
					return fmt.Errorf("insert points refund wallet_transaction: %w", err)
				}
			}
		}

	default:
		return ErrInvalidOrderStatus
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (r *OrderRepository) CreateReview(ctx context.Context, orderID, reviewerID string, rating int, comment *string) (*model.ReviewResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var (
		buyerID        string
		sellerID       string
		shippingStatus string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT buyer_id, seller_id, shipping_status FROM orders WHERE id = ? FOR UPDATE`,
		orderID,
	).Scan(&buyerID, &sellerID, &shippingStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, fmt.Errorf("lock order for review: %w", err)
	}

	var revieweeID string
	switch reviewerID {
	case buyerID:
		revieweeID = sellerID
	case sellerID:
		revieweeID = buyerID
	default:
		return nil, ErrOrderForbidden
	}

	if shippingStatus != "completed" {
		return nil, ErrOrderNotCompleted
	}

	reviewID := uuid.NewString()
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO reviews (id, order_id, reviewer_id, reviewee_id, rating, comment)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		reviewID, orderID, reviewerID, revieweeID, rating, comment,
	); err != nil {
		if isMySQLDuplicateErr(err) {
			return nil, ErrReviewAlreadyExists
		}
		return nil, fmt.Errorf("insert review: %w", err)
	}

	var lockedRevieweeID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id = ? FOR UPDATE`, revieweeID).Scan(&lockedRevieweeID); err != nil {
		return nil, fmt.Errorf("lock reviewee user: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE users
		 SET
			rating_count = (SELECT COUNT(*) FROM reviews WHERE reviewee_id = ?),
			rating_avg   = COALESCE((SELECT ROUND(AVG(rating), 2) FROM reviews WHERE reviewee_id = ?), 0.00)
		 WHERE id = ?`,
		revieweeID, revieweeID, revieweeID,
	); err != nil {
		return nil, fmt.Errorf("recalculate user rating: %w", err)
	}

	var (
		res       model.ReviewResponse
		dbComment sql.NullString
		createdAt time.Time
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT id, order_id, reviewer_id, reviewee_id, rating, comment, created_at
		 FROM reviews
		 WHERE id = ?`,
		reviewID,
	).Scan(&res.ID, &res.OrderID, &res.ReviewerID, &res.RevieweeID, &res.Rating, &dbComment, &createdAt); err != nil {
		return nil, fmt.Errorf("query created review: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	res.Comment = nullStringToPtr(dbComment)
	res.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	return &res, nil
}
