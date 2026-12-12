package repomap

import (
	"bytes"
	"context"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxSignatureChars   = 140
	maxRefsPerFile      = 128
	maxImportsPerFile   = 64
	binaryProbeByteSize = 8192
)

// ExtractorRegistry routes source files to registered pure-Go SymbolExtractors.
type ExtractorRegistry struct {
	extractors []SymbolExtractor
}

// DefaultExtractorRegistry builds the canonical pure-Go multi-language registry:
// Go AST + TS/JS state machine + Python + Rust + Generic (SQL/Markdown/YAML/TOML/C/C++/Java).
func DefaultExtractorRegistry() *ExtractorRegistry {
	return NewExtractorRegistry(
		NewGoExtractor(),
		NewTSExtractor(),
		NewPythonExtractor(),
		NewRustExtractor(),
		NewGenericExtractor(),
	)
}

// NewExtractorRegistry builds an ExtractorRegistry from extractors evaluated in order.
func NewExtractorRegistry(extractors ...SymbolExtractor) *ExtractorRegistry {
	var clean []SymbolExtractor
	for _, ext := range extractors {
		if ext != nil {
			clean = append(clean, ext)
		}
	}
	return &ExtractorRegistry{extractors: clean}
}

// Match finds the first SymbolExtractor handling relPath.
func (r *ExtractorRegistry) Match(relPath string) (SymbolExtractor, string, bool) {
	for _, ext := range r.extractors {
		if lang, ok := ext.Match(relPath); ok {
			return ext, lang, true
		}
	}
	return nil, "", false
}

// Extract dispatches relPath to its matching SymbolExtractor after checking for binary content.
func (r *ExtractorRegistry) Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error) {
	if isBinaryContent(content) {
		return nil, nil
	}
	ext, _, ok := r.Match(relPath)
	if !ok {
		return nil, nil
	}
	return ext.Extract(ctx, relPath, content)
}

func isBinaryContent(content []byte) bool {
	probe := content
	if len(probe) > binaryProbeByteSize {
		probe = probe[:binaryProbeByteSize]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

func compactSignature(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	joined := strings.Join(fields, " ")
	if utf8.RuneCountInString(joined) <= maxSignatureChars {
		return joined
	}
	var count, byteIdx int
	for i := range joined {
		if count == maxSignatureChars-3 {
			byteIdx = i
			break
		}
		count++
	}
	return strings.TrimSpace(joined[:byteIdx]) + "..."
}

func dedupeStringsLimit(items []string, limit int) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentCont(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// extractIdentifiersFromCode scans already comment/string-stripped code for multi-character
// non-keyword identifiers to construct File <-> Symbol cross-reference edges.
func extractIdentifiersFromCode(stripped string, keywords map[string]struct{}, excludeDefs map[string]struct{}) []string {
	counts := make(map[string]int)
	n := len(stripped)
	for i := 0; i < n; {
		if !isIdentStart(stripped[i]) {
			i++
			continue
		}
		// Skip identifiers attached directly to numeric prefixes.
		if i > 0 && stripped[i-1] >= '0' && stripped[i-1] <= '9' {
			for i < n && isIdentCont(stripped[i]) {
				i++
			}
			continue
		}
		start := i
		i++
		for i < n && isIdentCont(stripped[i]) {
			i++
		}
		ident := stripped[start:i]
		if len(ident) < 3 {
			continue
		}
		if _, kw := keywords[ident]; kw {
			continue
		}
		if _, def := excludeDefs[ident]; def {
			continue
		}
		// Skip ALL_CAPS pure noise constants if desired? Keep meaningful multi-char symbols, just dedupe by frequency.
		counts[ident]++
	}
	if len(counts) == 0 {
		return nil
	}
	type pair struct {
		name string
		freq int
	}
	pairs := make([]pair, 0, len(counts))
	for k, v := range counts {
		pairs = append(pairs, pair{name: k, freq: v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].freq != pairs[j].freq {
			return pairs[i].freq > pairs[j].freq
		}
		return pairs[i].name < pairs[j].name
	})
	limit := maxRefsPerFile
	if len(pairs) < limit {
		limit = len(pairs)
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, pairs[i].name)
	}
	return out
}

func buildSymbolDefSet(syms []RepoMapSymbol) map[string]struct{} {
	set := make(map[string]struct{}, len(syms))
	for _, s := range syms {
		if s.Name != "" {
			set[s.Name] = struct{}{}
		}
	}
	return set
}

// lineOfOffset maps a byte offset against sorted line-start offsets (0-indexed array -> 1-based lines).
func lineStartOffsets(s string) []int {
	starts := []int{0}
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func lineNumberAt(starts []int, offset int) int {
	idx := sort.Search(len(starts), func(i int) bool { return starts[i] > offset })
	return idx // since starts[0]==0 <= offset, idx >= 1
}

// appendSpaces preserves newlines and replaces all other bytes with ASCII spaces so
// regex/scanner passes match exact 1-based line numbers without seeing stripped text.
func maskRangeWithSpaces(dst []byte, src []byte, start, end int) {
	for i := start; i < end && i < len(dst); i++ {
		if src[i] == '\n' {
			dst[i] = '\n'
		} else {
			dst[i] = ' '
		}
	}
}

func trimTrailingBraceOrSemi(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "{")
	s = strings.TrimSuffix(s, ";")
	return strings.TrimSpace(s)
}

func isWordBoundary(s string, pos int) bool {
	if pos < 0 || pos >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[pos:])
	return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_')
}
