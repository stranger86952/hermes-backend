// File: internal/repository/events_logic_test.go
package repository

import (
	"testing"

	"github.com/stranger86952/hermes-backend/internal/model"
)

func TestComputeEventDiscountAmount(t *testing.T) {
	tests := []struct {
		name         string
		itemPrice    int
		discountRate float64
		want         int
	}{
		{name: "10% discount on 10000", itemPrice: 10000, discountRate: 0.10, want: 1000},
		{name: "10% discount floors fraction", itemPrice: 1999, discountRate: 0.10, want: 199},
		{name: "zero rate returns 0", itemPrice: 5000, discountRate: 0, want: 0},
		{name: "over 100% caps at itemPrice", itemPrice: 3000, discountRate: 1.5, want: 3000},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeEventDiscountAmount(tc.itemPrice, tc.discountRate)
			if got != tc.want {
				t.Fatalf("computeEventDiscountAmount(%d, %v) = %d; want %d", tc.itemPrice, tc.discountRate, got, tc.want)
			}
		})
	}
}

func TestComputeEarnedRewardPoints(t *testing.T) {
	tests := []struct {
		name               string
		afterDiscountPrice int
		multiplier         float64
		wantBase           int
		wantTotal          int
	}{
		{name: "normal 1% on 10000", afterDiscountPrice: 10000, multiplier: 1.0, wantBase: 100, wantTotal: 100},
		{name: "black friday 2x on 9000", afterDiscountPrice: 9000, multiplier: 2.0, wantBase: 90, wantTotal: 180},
		{name: "under 100 yen gives 0", afterDiscountPrice: 99, multiplier: 2.0, wantBase: 0, wantTotal: 0},
		{name: "floor fractional multiplier", afterDiscountPrice: 1500, multiplier: 1.5, wantBase: 15, wantTotal: 22},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotBase, gotTotal := computeEarnedRewardPoints(tc.afterDiscountPrice, tc.multiplier)
			if gotBase != tc.wantBase || gotTotal != tc.wantTotal {
				t.Fatalf("computeEarnedRewardPoints(%d, %v) = (%d, %d); want (%d, %d)",
					tc.afterDiscountPrice, tc.multiplier, gotBase, gotTotal, tc.wantBase, tc.wantTotal)
			}
		})
	}
}

func TestMatchesEventConditions(t *testing.T) {
	min1000 := 1000
	cond := &model.EventConditions{
		MinItemPrice: &min1000,
		CategoryIDs:  []uint32{1, 2},
	}

	if !matchesEventConditions(cond, 1000, 1) {
		t.Fatal("expected exact minItemPrice and matching category to pass")
	}
	if matchesEventConditions(cond, 999, 1) {
		t.Fatal("expected itemPrice below minItemPrice to fail")
	}
	if matchesEventConditions(cond, 2000, 99) {
		t.Fatal("expected non-matching categoryID to fail")
	}
	if !matchesEventConditions(nil, 100, 1) {
		t.Fatal("expected nil conditions to pass")
	}
}