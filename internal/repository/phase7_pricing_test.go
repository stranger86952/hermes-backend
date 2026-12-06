// File: internal/repository/phase7_pricing_test.go
package repository

import (
	"errors"
	"testing"
	"time"

	"github.com/stranger86952/hermes-backend/internal/model"
)

func TestResolveOrderBasePrice_Priority(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	past := now.Add(-1 * time.Hour)
	future := now.Add(24 * time.Hour)
	expired := now.Add(-10 * time.Minute)
	upcoming := now.Add(2 * time.Hour)

	salePrice := 8000
	agreedPrice := 7500
	invalidHighSale := 10000

	// 1. 交渉合意価格 > 出品者セール > 通常価格
	got := model.ResolveOrderBasePrice(10000, &salePrice, &past, &future, &agreedPrice, now)
	if got.Price != 7500 || got.Source != "negotiation" || !got.IsNegotiatedPrice || got.IsSellerSale {
		t.Fatalf("expected negotiation priority: got %+v", got)
	}

	// 2. 合意価格なし + 有効なセール期間内 -> セール価格
	got = model.ResolveOrderBasePrice(10000, &salePrice, &past, &future, nil, now)
	if got.Price != 8000 || got.Source != "seller_sale" || got.IsNegotiatedPrice || !got.IsSellerSale {
		t.Fatalf("expected seller_sale priority: got %+v", got)
	}

	// 3. セール期間終了後 -> 通常価格
	got = model.ResolveOrderBasePrice(10000, &salePrice, &past, &expired, nil, now)
	if got.Price != 10000 || got.Source != "base" || got.IsSellerSale {
		t.Fatalf("expected base price after sale expired: got %+v", got)
	}

	// 4. セール開始前 -> 通常価格
	got = model.ResolveOrderBasePrice(10000, &salePrice, &upcoming, &future, nil, now)
	if got.Price != 10000 || got.Source != "base" || got.IsSellerSale {
		t.Fatalf("expected base price before sale starts: got %+v", got)
	}

	// 5. セール価格が通常価格以上なら無効扱い -> 通常価格
	got = model.ResolveOrderBasePrice(10000, &invalidHighSale, &past, &future, nil, now)
	if got.Price != 10000 || got.Source != "base" || got.IsSellerSale {
		t.Fatalf("expected base price when salePrice >= basePrice: got %+v", got)
	}
}

func TestComputeOrderPricing_ConsistencyWithEventsAndPoints(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	past := now.Add(-1 * time.Hour)
	future := now.Add(24 * time.Hour)
	salePrice := 8000
	pts := 500

	// 出品者セール(8,000円) -> イベント10%割引(800円) -> 割引後7,200円 -> ポイント500pt利用 -> 支払6,700円 / 2倍還元=144pt
	resolved := model.ResolveOrderBasePrice(10000, &salePrice, &past, &future, nil, now)
	eventDiscount := computeEventDiscountAmount(resolved.Price, 0.10)

	pricing, err := ComputeOrderPricing(resolved, eventDiscount, "wallet_balance", &pts, 2.0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pricing.DiscountAmount != 800 {
		t.Fatalf("DiscountAmount = %d; want 800", pricing.DiscountAmount)
	}
	if pricing.AfterDiscountPrice != 7200 {
		t.Fatalf("AfterDiscountPrice = %d; want 7200", pricing.AfterDiscountPrice)
	}
	if pricing.PointsUsed != 500 || pricing.TotalPaidAmount != 6700 {
		t.Fatalf("PointsUsed=%d TotalPaidAmount=%d; want 500, 6700", pricing.PointsUsed, pricing.TotalPaidAmount)
	}
	if pricing.PlatformFeeAmount != 720 || pricing.SellerPayoutAmount != 6480 {
		t.Fatalf("PlatformFee=%d SellerPayout=%d; want 720, 6480", pricing.PlatformFeeAmount, pricing.SellerPayoutAmount)
	}
	if pricing.BaseRewardPoints != 72 || pricing.ExpectedEarnedPoints != 144 {
		t.Fatalf("BaseReward=%d ExpectedEarned=%d; want 72, 144", pricing.BaseRewardPoints, pricing.ExpectedEarnedPoints)
	}

	// 利用ポイントが割引後価格を超える場合はエラー
	tooManyPts := 7201
	_, err = ComputeOrderPricing(resolved, eventDiscount, "wallet_balance", &tooManyPts, 1.0)
	if !errors.Is(err, ErrPointsExceedItemPrice) {
		t.Fatalf("expected ErrPointsExceedItemPrice, got %v", err)
	}
}