package repomap

import (
	"fmt"
	"math"
	"path"
	"sort"
	"strings"
)

const (
	pageRankAlpha      = 0.85
	pageRankIterations = 30
	maxHintsCount      = 20
)

type weightedEdge struct {
	to     int
	weight float64
}

// rankAndRenderRepoMap constructs the File <-> Symbol bipartite dependency graph over snap,
// executes Personalized PageRank weighted by focus_paths and symbol_hints, and greedily renders
// symbol skeletons until reaching the clamped token budget.
func rankAndRenderRepoMap(snap *RepoTopologySnapshot, req RepoMapRequest, snapshotID string, cacheHit bool, defaultMaxTokens int) *RepoMapResult {
	maxTokens := ClampRepoMapTokens(req.MaxTokens, defaultMaxTokens)
	if snap == nil || len(snap.Files) == 0 {
		return &RepoMapResult{
			SnapshotID:      snapshotID,
			TreeSHA:         treeSHAFromSnap(snap),
			CacheHit:        cacheHit,
			EstimatedTokens: 0,
			MaxTokens:       maxTokens,
			Truncated:       false,
			OmittedFiles:    0,
			RepoMapText:     "",
			Entries:         []RepoMapEntry{},
		}
	}

	files := snap.Files
	n := len(files)

	// Index defining files per symbol name and package/stem keys per import target.
	symDefiners := make(map[string][]int)
	pathStemIndex := make(map[string][]int)

	for i, f := range files {
		cleanP := strings.TrimPrefix(path.Clean(f.Path), "./")
		dir := path.Dir(cleanP)
		base := strings.TrimSuffix(path.Base(cleanP), path.Ext(cleanP))
		for _, key := range []string{cleanP, dir, base} {
			if key != "" && key != "." {
				pathStemIndex[strings.ToLower(key)] = append(pathStemIndex[strings.ToLower(key)], i)
			}
		}
		for _, sym := range f.Symbols {
			if sym.Kind == "package" || len(sym.Name) < 3 {
				continue
			}
			symDefiners[sym.Name] = append(symDefiners[sym.Name], i)
		}
	}

	// Build sparse directed weighted adjacency list (outEdges[u] -> (v, weight)).
	outEdges := make([][]weightedEdge, n)
	outWeightSums := make([]float64, n)

	for u, f := range files {
		edgeWeights := make(map[int]float64)

		for _, imp := range f.Imports {
			normImp := strings.ToLower(strings.Trim(strings.TrimSpace(imp), "./"))
			if normImp == "" {
				continue
			}
			baseImp := path.Base(normImp)
			for _, candidate := range append(append([]int(nil), pathStemIndex[normImp]...), pathStemIndex[baseImp]...) {
				if candidate != u {
					edgeWeights[candidate] += 2.0
				}
			}
		}

		for _, ref := range f.Refs {
			definers := symDefiners[ref]
			if len(definers) == 0 {
				continue
			}
			w := 1.0 / float64(len(definers))
			for _, v := range definers {
				if v != u {
					edgeWeights[v] += w
				}
			}
		}

		if len(edgeWeights) > 0 {
			edges := make([]weightedEdge, 0, len(edgeWeights))
			sum := 0.0
			for v, w := range edgeWeights {
				edges = append(edges, weightedEdge{to: v, weight: w})
				sum += w
			}
			outEdges[u] = edges
			outWeightSums[u] = sum
		}
	}

	focusList := normalizeHints(req.FocusPaths, maxHintsCount)
	hintList := normalizeHints(req.SymbolHints, maxHintsCount)

	personal := make([]float64, n)
	directBoost := make([]bool, n)
	var personalSum float64
	for i, f := range files {
		p := 1.0
		if len(f.Symbols) > 0 {
			p += 0.5
		}
		if matchesAnyFocus(f.Path, focusList) {
			p += 25.0
			directBoost[i] = true
		}
		if matchesAnySymbolHint(f, hintList) {
			p += 20.0
			directBoost[i] = true
		} else if matchesAnyRefHint(f, hintList) {
			p += 6.0
		}
		personal[i] = p
		personalSum += p
	}
	if personalSum > 0 {
		for i := range personal {
			personal[i] /= personalSum
		}
	}

	ranks := make([]float64, n)
	nextRanks := make([]float64, n)
	copy(ranks, personal)

	for iter := 0; iter < pageRankIterations; iter++ {
		for i := range nextRanks {
			nextRanks[i] = (1.0 - pageRankAlpha) * personal[i]
		}
		danglingSum := 0.0
		for u := 0; u < n; u++ {
			if outWeightSums[u] <= 0 {
				danglingSum += ranks[u]
				continue
			}
			contribBase := pageRankAlpha * ranks[u] / outWeightSums[u]
			for _, edge := range outEdges[u] {
				nextRanks[edge.to] += contribBase * edge.weight
			}
		}
		if danglingSum > 0 {
			danglingAdd := pageRankAlpha * danglingSum
			for i := range nextRanks {
				nextRanks[i] += danglingAdd * personal[i]
			}
		}
		diff := 0.0
		for i := range ranks {
			diff += math.Abs(nextRanks[i] - ranks[i])
			ranks[i] = nextRanks[i]
		}
		if diff < 1e-7 {
			break
		}
	}

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		ia, ib := order[a], order[b]
		if directBoost[ia] != directBoost[ib] {
			return directBoost[ia]
		}
		if math.Abs(ranks[ia]-ranks[ib]) > 1e-12 {
			return ranks[ia] > ranks[ib]
		}
		hasSymA := len(files[ia].Symbols) > 0
		hasSymB := len(files[ib].Symbols) > 0
		if hasSymA != hasSymB {
			return hasSymA
		}
		return files[ia].Path < files[ib].Path
	})

	var buf strings.Builder
	entries := make([]RepoMapEntry, 0, minInt(n, 64))
	omittedFiles := 0
	truncated := false

	for idxPos, fileIdx := range order {
		f := files[fileIdx]
		header := fmt.Sprintf("%s (%s):\n", f.Path, f.Language)
		candidateWhole := buf.String() + header

		if len(f.Symbols) == 0 {
			if EstimateTokens(candidateWhole) > maxTokens {
				omittedFiles = n - idxPos
				truncated = true
				break
			}
			buf.WriteString(header)
			entries = append(entries, RepoMapEntry{
				Path:      f.Path,
				Language:  f.Language,
				RankScore: roundRank(ranks[fileIdx]),
				Symbols:   []RepoMapSymbol{},
			})
			continue
		}

		// Try appending header + symbols greedily without overflowing maxTokens.
		if EstimateTokens(candidateWhole) > maxTokens {
			omittedFiles = n - idxPos
			truncated = true
			break
		}

		var renderedSyms []RepoMapSymbol
		var fileSection strings.Builder
		fileSection.WriteString(header)

		budgetHitInsideFile := false
		for _, sym := range f.Symbols {
			symLine := fmt.Sprintf("  %s # L%d\n", sym.Signature, sym.Line)
			if sym.Signature == "" {
				symLine = fmt.Sprintf("  %s %s # L%d\n", sym.Kind, sym.Name, sym.Line)
			}
			if EstimateTokens(buf.String()+fileSection.String()+symLine) > maxTokens {
				budgetHitInsideFile = true
				break
			}
			fileSection.WriteString(symLine)
			renderedSyms = append(renderedSyms, sym)
		}

		if len(renderedSyms) == 0 {
			// Not even one symbol of this file fit cleanly within remaining budget.
			omittedFiles = n - idxPos
			truncated = true
			break
		}

		buf.WriteString(fileSection.String())
		entries = append(entries, RepoMapEntry{
			Path:      f.Path,
			Language:  f.Language,
			RankScore: roundRank(ranks[fileIdx]),
			Symbols:   renderedSyms,
		})
		if budgetHitInsideFile {
			truncated = true
			omittedFiles = n - idxPos - 1
			break
		}
	}

	text := strings.TrimRight(buf.String(), "\n")
	est := EstimateTokens(text)
	if est > maxTokens {
		text, est, _ = TruncateToTokenBudget(text, maxTokens)
		truncated = true
	}
	return &RepoMapResult{
		SnapshotID:      snapshotID,
		TreeSHA:         snap.TreeSHA,
		CacheHit:        cacheHit,
		EstimatedTokens: est,
		MaxTokens:       maxTokens,
		Truncated:       truncated,
		OmittedFiles:    omittedFiles,
		RepoMapText:     text,
		Entries:         entries,
	}
}

func normalizeHints(items []string, capLen int) []string {
	var out []string
	for _, s := range items {
		t := strings.ToLower(strings.Trim(strings.TrimSpace(s), "/"))
		if t == "" {
			continue
		}
		out = append(out, t)
		if len(out) >= capLen {
			break
		}
	}
	return out
}

func matchesAnyFocus(relPath string, focus []string) bool {
	if len(focus) == 0 {
		return false
	}
	lp := strings.ToLower(strings.TrimPrefix(relPath, "./"))
	for _, fp := range focus {
		fpClean := strings.TrimSuffix(fp, "/**")
		fpClean = strings.TrimSuffix(fpClean, "/*")
		if fpClean == "" {
			continue
		}
		if lp == fpClean || strings.HasPrefix(lp, fpClean+"/") || strings.Contains(lp, fpClean) {
			return true
		}
	}
	return false
}

func matchesAnySymbolHint(f FileTopology, hints []string) bool {
	if len(hints) == 0 {
		return false
	}
	for _, sym := range f.Symbols {
		ln := strings.ToLower(sym.Name)
		for _, h := range hints {
			if ln == h || strings.Contains(ln, h) {
				return true
			}
		}
	}
	return false
}

func matchesAnyRefHint(f FileTopology, hints []string) bool {
	if len(hints) == 0 {
		return false
	}
	for _, ref := range f.Refs {
		lr := strings.ToLower(ref)
		for _, h := range hints {
			if lr == h {
				return true
			}
		}
	}
	return false
}

func roundRank(v float64) float64 {
	return math.Round(v*1000000) / 1000000
}

func treeSHAFromSnap(snap *RepoTopologySnapshot) string {
	if snap == nil {
		return ""
	}
	return snap.TreeSHA
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
