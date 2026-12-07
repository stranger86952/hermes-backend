package search

import (
	"math"
	"testing"
)

// BM25ヒットがなく類似度も低い候補は、無関係として返さない。
func TestRankHybridNoBM25HitLowSimilarityReturnsEmpty(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{
		{ID: "a", SearchText: "数学 参考書 セット", Embedding: []float32{0.1, 0.995}},
	}
	got := RankHybrid("存在しない商品zzz123", queryVec, candidates)
	if len(got) != 0 {
		t.Fatalf("expected no results, got %d", len(got))
	}
}

// BM25ヒットがある候補は従来どおり返る。
func TestRankHybridBM25HitReturnsResult(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{
		{ID: "a", SearchText: "数学 参考書 セット", Embedding: []float32{0.99, 0.1}},
	}
	got := RankHybrid("数学の本", queryVec, candidates)
	if len(got) == 0 {
		t.Fatal("expected at least one result")
	}
}

// ベクトルのみの採用は「絶対下限」「最上位からの近さ」「順位上限」で決まる。
// 最上位 0.95 に対して 0.935 は帯域内 (採用)、0.90 は帯域外 (不採用)。
func TestRankHybridVecOnlyRelativeBand(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{
		{ID: "top", SearchText: "alpha", Embedding: []float32{0.95, 0.3122}},
		{ID: "near", SearchText: "beta", Embedding: []float32{0.935, 0.3546}},
		{ID: "far", SearchText: "gamma", Embedding: []float32{0.90, 0.4359}},
	}
	got := RankHybrid("クエリ", queryVec, candidates)
	ids := map[string]bool{}
	for _, r := range got {
		ids[r.ID] = true
	}
	if !ids["top"] || !ids["near"] {
		t.Fatalf("expected top and near to be included, got %v", ids)
	}
	if ids["far"] {
		t.Fatalf("expected far to be excluded, got %v", ids)
	}
}

// 帯域内に候補が密集していても、ベクトルのみ候補は上位10件までに限られる。
func TestRankHybridVecOnlyRankCap(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{}
	for k := 0; k < 15; k++ {
		s := 0.95 - 0.002*float64(k)
		candidates = append(candidates, HybridCandidate{
			ID:         string(rune('a' + k)),
			SearchText: "alpha",
			Embedding:  []float32{float32(s), float32(math.Sqrt(1 - s*s))},
		})
	}
	got := RankHybrid("クエリ", queryVec, candidates)
	if len(got) != vecOnlyMaxRank {
		t.Fatalf("expected %d results, got %d", vecOnlyMaxRank, len(got))
	}
}

// カテゴリ名だけが一致する商品は BM25 でヒットしない
// （カテゴリ「バッグ・リュック」の財布が「リュック」に出ない）。
func TestRankHybridCategoryLineIgnoredForBM25(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{
		{ID: "backpack", SearchText: "バックパック リュック 20L\nカテゴリ: バッグ・リュック", Embedding: []float32{0.1, 0.995}},
		{ID: "wallet", SearchText: "長財布 本革 ブラック\nカテゴリ: バッグ・リュック", Embedding: []float32{0.1, 0.995}},
	}
	got := RankHybrid("リュック", queryVec, candidates)
	ids := map[string]bool{}
	for _, r := range got {
		ids[r.ID] = true
	}
	if !ids["backpack"] {
		t.Fatalf("expected backpack to be included, got %v", ids)
	}
	if ids["wallet"] {
		t.Fatalf("expected wallet to be excluded, got %v", ids)
	}
}

// バイグラムが1つだけ一致する弱いマッチは相対下限で落ちる
// （「キーボード」に「USBケーブル」が混ざらない）。
func TestRankHybridWeakBigramMatchFiltered(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{
		{ID: "keyboard", SearchText: "メカニカルキーボード 茶軸 テンキーレス", Embedding: []float32{0.1, 0.995}},
		{ID: "cable", SearchText: "USBケーブル Type-C 1m", Embedding: []float32{0.1, 0.995}},
	}
	got := RankHybrid("キーボード", queryVec, candidates)
	ids := map[string]bool{}
	for _, r := range got {
		ids[r.ID] = true
	}
	if !ids["keyboard"] {
		t.Fatalf("expected keyboard to be included, got %v", ids)
	}
	if ids["cable"] {
		t.Fatalf("expected cable to be excluded, got %v", ids)
	}
}

// 全候補の類似度が低いナンセンスなクエリでは結果を返さない。
func TestRankHybridAllLowSimilarityReturnsEmpty(t *testing.T) {
	queryVec := []float32{1, 0}
	candidates := []HybridCandidate{
		{ID: "a", SearchText: "alpha", Embedding: []float32{0.5, 0.8660}},
		{ID: "b", SearchText: "beta", Embedding: []float32{0.4, 0.9165}},
	}
	got := RankHybrid("クエリ", queryVec, candidates)
	if len(got) != 0 {
		t.Fatalf("expected no results, got %d", len(got))
	}
}
