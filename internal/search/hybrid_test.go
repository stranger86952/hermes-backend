package search

import "testing"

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
