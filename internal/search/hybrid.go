// File: internal/search/hybrid.go
package search

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	bm25K1               = 1.5
	bm25B                = 0.75
	rrfK                 = 60.0
	minSemanticCosineSim = 0.45
	// ベクトルのみで候補に採用する絶対下限。これ未満は無関係として扱う。
	vecOnlyFloorSim = 0.62
	// ベクトルのみで採用する相対条件: 最上位の類似度からこの範囲以内。
	vecOnlyBandSim = 0.03
	// ベクトルのみで採用する順位の上限。類似度が密集していても
	// 上位数件だけに絞るための条件。
	vecOnlyMaxRank = 10
	// BM25 ヒットの相対下限: 最上位スコアのこの割合未満の弱いマッチは
	// ヒットとして扱わない（バイグラムの偶然の一致を落とす）。
	bm25RelFloor = 0.4
)

type HybridCandidate struct {
	ID         string
	SearchText string
	Embedding  []float32
	CreatedAt  time.Time
}

type RankedResult struct {
	Index      int
	ID         string
	RRFScore   float64
	BM25Score  float64
	CosineSim  float64
	HasBM25Hit bool
	HasVecHit  bool
}

// NormalizeText は全角英数字を半角へ正規化し、小文字化する。
func NormalizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			r = r - 0xFEE0
		case r == 0x3000:
			r = ' '
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// Tokenize は英数字単語トークンと日本語（漢字・ひらがな・カタカナ）の2-gram（1文字語は1-gram）を生成する。
func Tokenize(text string) []string {
	norm := NormalizeText(text)
	tokens := make([]string, 0, 32)

	var (
		alnumBuf []rune
		jpBuf    []rune
	)

	flushAlnum := func() {
		if len(alnumBuf) > 0 {
			tokens = append(tokens, string(alnumBuf))
			alnumBuf = alnumBuf[:0]
		}
	}

	flushJP := func() {
		n := len(jpBuf)
		if n == 0 {
			return
		}
		if n == 1 {
			tokens = append(tokens, string(jpBuf))
		} else {
			for i := 0; i < n-1; i++ {
				tokens = append(tokens, string(jpBuf[i:i+2]))
			}
		}
		jpBuf = jpBuf[:0]
	}

	for _, r := range norm {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			flushJP()
			alnumBuf = append(alnumBuf, r)
		case isJapaneseRune(r):
			flushAlnum()
			jpBuf = append(jpBuf, r)
		default:
			flushAlnum()
			flushJP()
		}
	}
	flushAlnum()
	flushJP()

	return tokens
}

func isJapaneseRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) || r == 'ー'
}

// CosineSimilarity は次元一致する2つのベクトルのコサイン類似度を算出する。
func CosineSimilarity(a, b []float32) (float64, bool) {
	if len(a) == 0 || len(a) != len(b) {
		return 0, false
	}
	var dot, normA, normB float64
	for i := range a {
		fa := float64(a[i])
		fb := float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0, false
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB)), true
}

// bm25Text は BM25 用に検索テキストから「カテゴリ:」行を取り除く。
// カテゴリ名は同カテゴリの全商品に共通するため、語彙マッチのノイズになる
// （例: カテゴリ「バッグ・リュック」の財布が「リュック」でヒットする）。
// 埋め込みに使う SearchText 自体は変更しない。
func bm25Text(searchText string) string {
	lines := strings.Split(searchText, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "カテゴリ:") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// RankHybrid は候補群に対して BM25 とコサイン類似度を算出し、RRF で統合ソートして返す。
// queryVec が nil の場合は BM25 単体ランキングへ安全にフォールバックする。
func RankHybrid(query string, queryVec []float32, candidates []HybridCandidate) []RankedResult {
	n := len(candidates)
	if n == 0 {
		return nil
	}

	queryTokens := uniqueStrings(Tokenize(query))

	// 1. 全候補をトークナイズして BM25 スコアを算出
	docTFs := make([]map[string]int, n)
	docLens := make([]int, n)
	df := make(map[string]int, len(queryTokens))
	totalLen := 0

	if len(queryTokens) > 0 {
		qSet := make(map[string]struct{}, len(queryTokens))
		for _, qt := range queryTokens {
			qSet[qt] = struct{}{}
		}
		for i, c := range candidates {
			toks := Tokenize(bm25Text(c.SearchText))
			docLens[i] = len(toks)
			totalLen += len(toks)
			tf := make(map[string]int)
			for _, tok := range toks {
				if _, ok := qSet[tok]; ok {
					tf[tok]++
				}
			}
			for tok := range tf {
				df[tok]++
			}
			docTFs[i] = tf
		}
	}

	avgdl := 1.0
	if totalLen > 0 {
		avgdl = float64(totalLen) / float64(n)
	}

	bm25Scores := make([]float64, n)
	bm25Indices := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if len(docTFs[i]) == 0 {
			continue
		}
		var score float64
		dl := float64(docLens[i])
		for _, qt := range queryTokens {
			freq := float64(docTFs[i][qt])
			if freq == 0 {
				continue
			}
			dfVal := float64(df[qt])
			idf := math.Log(((float64(n) - dfVal + 0.5) / (dfVal + 0.5)) + 1.0)
			denom := freq + bm25K1*(1.0-bm25B+bm25B*(dl/avgdl))
			score += idf * (freq * (bm25K1 + 1.0) / denom)
		}
		if score > 0 {
			bm25Scores[i] = score
			bm25Indices = append(bm25Indices, i)
		}
	}

	// BM25 の相対下限: 最上位スコアの一定割合に満たない弱いマッチは
	// ヒットとして扱わない。スコアも 0 に戻し、ベクトル側の
	// 「BM25 の裏付けあり」判定にも使わせない。
	if len(bm25Indices) > 0 {
		topBM25 := 0.0
		for _, idx := range bm25Indices {
			if bm25Scores[idx] > topBM25 {
				topBM25 = bm25Scores[idx]
			}
		}
		floor := bm25RelFloor * topBM25
		kept := bm25Indices[:0]
		for _, idx := range bm25Indices {
			if bm25Scores[idx] >= floor {
				kept = append(kept, idx)
			} else {
				bm25Scores[idx] = 0
			}
		}
		bm25Indices = kept
	}

	sort.Slice(bm25Indices, func(a, b int) bool {
		ia, ib := bm25Indices[a], bm25Indices[b]
		if bm25Scores[ia] != bm25Scores[ib] {
			return bm25Scores[ia] > bm25Scores[ib]
		}
		if !candidates[ia].CreatedAt.Equal(candidates[ib].CreatedAt) {
			return candidates[ia].CreatedAt.After(candidates[ib].CreatedAt)
		}
		return candidates[ia].ID > candidates[ib].ID
	})

	bm25Rank := make(map[int]int, len(bm25Indices))
	for rankIdx, docIdx := range bm25Indices {
		bm25Rank[docIdx] = rankIdx + 1
	}

	// 2. ベクトル類似度順位を算出（queryVec があり次元一致する候補のみ）
	vecSims := make([]float64, n)
	vecIndices := make([]int, 0, n)
	if len(queryVec) > 0 {
		// まず全候補の類似度を計算し、最上位値を把握する。
		topSim := 0.0
		for i, c := range candidates {
			sim, ok := CosineSimilarity(queryVec, c.Embedding)
			if !ok {
				continue
			}
			vecSims[i] = sim
			if sim > topSim {
				topSim = sim
			}
		}
		// 埋め込みの類似度は無関係なテキスト同士でも高めに出て密集するため、
		// ベクトルのみで採用する場合は「絶対下限」「最上位からの近さ」
		// 「類似度順位の上限」の3つをすべて満たすことを求める。
		// BM25 ヒットがある候補は語彙的な裏付けがあるため、従来どおり緩めに扱う。
		allBySim := make([]int, 0, n)
		for i := range candidates {
			if vecSims[i] > 0 {
				allBySim = append(allBySim, i)
			}
		}
		sort.Slice(allBySim, func(a, b int) bool {
			ia, ib := allBySim[a], allBySim[b]
			if vecSims[ia] != vecSims[ib] {
				return vecSims[ia] > vecSims[ib]
			}
			if !candidates[ia].CreatedAt.Equal(candidates[ib].CreatedAt) {
				return candidates[ia].CreatedAt.After(candidates[ib].CreatedAt)
			}
			return candidates[ia].ID > candidates[ib].ID
		})
		simRank := make(map[int]int, len(allBySim))
		for r, docIdx := range allBySim {
			simRank[docIdx] = r + 1
		}
		vecOnlyThreshold := math.Max(vecOnlyFloorSim, topSim-vecOnlyBandSim)
		for i := range candidates {
			sim := vecSims[i]
			if sim <= 0 {
				continue
			}
			if bm25Scores[i] > 0 {
				if sim >= minSemanticCosineSim {
					vecIndices = append(vecIndices, i)
				}
			} else if sim >= vecOnlyThreshold && simRank[i] <= vecOnlyMaxRank {
				vecIndices = append(vecIndices, i)
			}
		}
		sort.Slice(vecIndices, func(a, b int) bool {
			ia, ib := vecIndices[a], vecIndices[b]
			if vecSims[ia] != vecSims[ib] {
				return vecSims[ia] > vecSims[ib]
			}
			if !candidates[ia].CreatedAt.Equal(candidates[ib].CreatedAt) {
				return candidates[ia].CreatedAt.After(candidates[ib].CreatedAt)
			}
			return candidates[ia].ID > candidates[ib].ID
		})
	}

	vecRank := make(map[int]int, len(vecIndices))
	for rankIdx, docIdx := range vecIndices {
		vecRank[docIdx] = rankIdx + 1
	}

	// 3. RRF 統合スコア計算
	results := make([]RankedResult, 0, n)
	for i := 0; i < n; i++ {
		rBM25, hasBM25 := bm25Rank[i]
		rVec, hasVec := vecRank[i]
		if !hasBM25 && !hasVec {
			continue
		}
		var rrf float64
		if hasBM25 {
			rrf += 1.0 / (rrfK + float64(rBM25))
		}
		if hasVec {
			rrf += 1.0 / (rrfK + float64(rVec))
		}
		results = append(results, RankedResult{
			Index:      i,
			ID:         candidates[i].ID,
			RRFScore:   rrf,
			BM25Score:  bm25Scores[i],
			CosineSim:  vecSims[i],
			HasBM25Hit: hasBM25,
			HasVecHit:  hasVec,
		})
	}

	sort.Slice(results, func(a, b int) bool {
		if results[a].RRFScore != results[b].RRFScore {
			return results[a].RRFScore > results[b].RRFScore
		}
		if results[a].BM25Score != results[b].BM25Score {
			return results[a].BM25Score > results[b].BM25Score
		}
		ia, ib := results[a].Index, results[b].Index
		if !candidates[ia].CreatedAt.Equal(candidates[ib].CreatedAt) {
			return candidates[ia].CreatedAt.After(candidates[ib].CreatedAt)
		}
		return candidates[ia].ID > candidates[ib].ID
	})

	return results
}

func uniqueStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
