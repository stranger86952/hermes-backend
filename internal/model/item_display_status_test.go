package model

import "testing"

func TestComputeDisplayStatus(t *testing.T) {
	cases := []struct {
		visibility string
		saleStatus string
		want       string
	}{
		{"draft", "on_sale", "draft"},
		{"private", "on_sale", "private"},
		{"public", "on_sale", "on_sale"},
		{"public", "reserved", "reserved"},
		{"public", "sold", "sold"},
	}
	for _, c := range cases {
		if got := ComputeDisplayStatus(c.visibility, c.saleStatus); got != c.want {
			t.Errorf("ComputeDisplayStatus(%q, %q) = %q, want %q", c.visibility, c.saleStatus, got, c.want)
		}
	}
}
