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
	ShippingAddress     *model.ShippingAddress
	PurchasedBy         string // "user" | "agent"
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

func (r *OrderRepository) CreateOrder(ctx context.Context, p CreateOrderParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// 1. 商品行を FOR UPDATE でロックして販売状態・公開状態を検証
	var (
		sellerID     string
		basePrice    int
		salePrice    sql.NullInt64
		saleStartsAt sql.NullTime
		saleEndsAt   sql.NullTime
		visibility   string
		saleStatus   string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT seller_id, base_price, sale_price, sale_starts_at, sale_ends_at, visibility, sale_status
		 FROM items
		 WHERE id = ?
		 FOR UPDATE`,
		p.ItemID,
	).Scan(&sellerID, &basePrice, &salePrice, &saleStartsAt, &saleEndsAt, &visibility, &saleStatus)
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

	// 2. 有効商品価格を決定（negotiationThreadId 指定時は合意価格を検証・適用）
	var (
		itemPrice       int
		appliedThreadID *string
	)
	if p.NegotiationThreadID != nil && strings.TrimSpace(*p.NegotiationThreadID) != "" {
		threadID := strings.TrimSpace(*p.NegotiationThreadID)
		var (
			ntItemID      string
			ntBuyerID     string
			ntSellerID    string
			ntAgreedPrice sql.NullInt64
			ntStatus      string
		)
		err = tx.QueryRowContext(
			ctx,
			`SELECT item_id, buyer_id, seller_id, agreed_price, status
			 FROM negotiation_threads
			 WHERE id = ?
			 FOR UPDATE`,
			threadID,
		).Scan(&ntItemID, &ntBuyerID, &ntSellerID, &ntAgreedPrice, &ntStatus)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNegotiationNotFound
			}
			return fmt.Errorf("lock negotiation thread for order: %w", err)
		}
		if ntBuyerID != p.BuyerID {
			return ErrNegotiationForbidden
		}
		if ntItemID != p.ItemID || ntSellerID != sellerID {
			return ErrInvalidNegotiationThread
		}
		if ntStatus != "agreed" || !ntAgreedPrice.Valid || ntAgreedPrice.Int64 <= 0 {
			return ErrNegotiationNotAgreed
		}

		itemPrice = int(ntAgreedPrice.Int64)
		appliedThreadID = &threadID
	} else {
		itemPrice, _ = model.ComputeEffectivePrice(
			basePrice,
			nullInt64ToIntPtr(salePrice),
			nullTimeToPtr(saleStartsAt),
			nullTimeToPtr(saleEndsAt),
			p.Now.UTC(),
		)
	}

	// 3. ポイント利用額と支払額を検証・算出
	pointsToUse := 0
	if p.PointsToUse != nil {
		pointsToUse = *p.PointsToUse
	} else if p.PaymentMethod == "points" {
		pointsToUse = itemPrice
	}

	if pointsToUse < 0 || pointsToUse > itemPrice {
		return ErrPointsExceedItemPrice
	}
	if p.PaymentMethod == "points" && pointsToUse != itemPrice {
		return ErrPointsPaymentMismatch
	}

	discountAmount := 0
	totalPaidAmount := itemPrice - pointsToUse

	// 4. 手数料・運営利益・出品者売上を確定値として算出
	platformFeeAmount := itemPrice * platformFeePercent / 100
	sellerPayoutAmount := itemPrice - platformFeeAmount

	// 配送先スナップショットを決定（未指定時は user_private_profiles を参照）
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

	// 5. 購入者ウォレットを FOR UPDATE でロックして残高・ポイントを検証・減算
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

	if buyerPoints < pointsToUse {
		return ErrInsufficientPoints
	}

	balanceSpent := 0
	if p.PaymentMethod == "wallet_balance" {
		if buyerBalance < totalPaidAmount {
			return ErrInsufficientBalance
		}
		balanceSpent = totalPaidAmount
	}

	if balanceSpent > 0 || pointsToUse > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE user_wallets SET balance = balance - ?, points = points - ? WHERE user_id = ?`,
			balanceSpent, pointsToUse, p.BuyerID,
		); err != nil {
			return fmt.Errorf("deduct buyer wallet: %w", err)
		}
	}

	// 6. 商品ステータスを sold に更新
	if _, err := tx.ExecContext(ctx, `UPDATE items SET sale_status = 'sold' WHERE id = ?`, p.ItemID); err != nil {
		return fmt.Errorf("mark item sold: %w", err)
	}

	purchasedBy := strings.TrimSpace(p.PurchasedBy)
	if purchasedBy != "agent" {
		purchasedBy = "user"
	}

	// 7. 取引レコード作成
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO orders (
			id, item_id, buyer_id, seller_id, negotiation_thread_id,
			payment_method, item_price, discount_amount, points_used, total_paid_amount,
			platform_fee_rate, platform_fee_amount, seller_payout_amount,
			shipping_status, shipping_address_snapshot, purchased_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending_shipment', ?, ?)`,
		p.OrderID, p.ItemID, p.BuyerID, sellerID, appliedThreadID,
		p.PaymentMethod, itemPrice, discountAmount, pointsToUse, totalPaidAmount,
		platformFeeRateDecimal, platformFeeAmount, sellerPayoutAmount,
		string(addrSnapshotBytes), purchasedBy,
	); err != nil {
		return fmt.Errorf("insert orders: %w", err)
	}

	// 8. ウォレット履歴記録
	if balanceSpent > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id)
			 VALUES (?, ?, 'balance', ?, 'purchase', ?)`,
			uuid.NewString(), p.BuyerID, -balanceSpent, p.OrderID,
		); err != nil {
			return fmt.Errorf("insert balance wallet_transaction: %w", err)
		}
	}
	if pointsToUse > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wallet_transactions (id, user_id, currency_type, amount_delta, reason, order_id)
			 VALUES (?, ?, 'points', ?, 'purchase', ?)`,
			uuid.NewString(), p.BuyerID, -pointsToUse, p.OrderID,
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
			s            model.OrderSummary
			thumbnailURL sql.NullString
			cpAvatarURL  sql.NullString
			feeRateRaw   []byte
			shippedAt    sql.NullTime
			completedAt  sql.NullTime
			createdAt    time.Time
			updatedAt    time.Time
		)
		if err := rows.Scan(
			&s.ID,
			&s.ItemID,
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

	var (
		itemID             string
		buyerID            string
		sellerID           string
		paymentMethod      string
		pointsUsed         int
		totalPaidAmount    int
		sellerPayoutAmount int
		currentStatus      string
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT item_id, buyer_id, seller_id, payment_method, points_used, total_paid_amount, seller_payout_amount, shipping_status
		 FROM orders
		 WHERE id = ?
		 FOR UPDATE`,
		orderID,
	).Scan(&itemID, &buyerID, &sellerID, &paymentMethod, &pointsUsed, &totalPaidAmount, &sellerPayoutAmount, &currentStatus)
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
			now.UTC(), orderID,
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
			now.UTC(), orderID,
		); err != nil {
			return fmt.Errorf("mark order completed: %w", err)
		}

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