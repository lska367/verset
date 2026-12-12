package repomap

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
)

var rustKeywords = map[string]struct{}{
	"Self": {}, "abstract": {}, "as": {}, "async": {}, "await": {}, "become": {}, "bool": {},
	"box": {}, "break": {}, "char": {}, "const": {}, "continue": {}, "crate": {}, "do": {},
	"dyn": {}, "else": {}, "enum": {}, "extern": {}, "f32": {}, "f64": {}, "false": {},
	"final": {}, "fn": {}, "for": {}, "i16": {}, "i32": {}, "i64": {}, "i8": {}, "if": {},
	"impl": {}, "in": {}, "isize": {}, "let": {}, "loop": {}, "macro": {}, "match": {},
	"mod": {}, "move": {}, "mut": {}, "override": {}, "priv": {}, "pub": {}, "ref": {},
	"return": {}, "self": {}, "static": {}, "str": {}, "struct": {}, "super": {}, "trait": {},
	"true": {}, "try": {}, "type": {}, "typeof": {}, "u16": {}, "u32": {}, "u64": {}, "u8": {},
	"unsafe": {}, "unsized": {}, "use": {}, "usize": {}, "virtual": {}, "where": {}, "while": {},
	"yield": {},
}

var (
	rustUseRe       = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?use\s+([^;{]+)`)
	rustModRe       = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?mod\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\{|;)`)
	rustTypeItemRe  = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(struct|enum|trait|type)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rustImplRe      = regexp.MustCompile(`^(?:unsafe\s+)?impl(?:<[^>]*>)?\s+(.+)`)
	rustFnRe        = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(?:const\s+)?(?:async\s+)?(?:unsafe\s+)?(?:extern\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]*>)?\s*\(`)
)

// RustExtractor parses Rust sources while stripping nested /* /* */ */ block comments,
// raw strings r#"..."#, byte strings, and normal strings without tripping on lifetimes ('a).
type RustExtractor struct{}

// NewRustExtractor constructs the pure-Go Rust structural extractor.
func NewRustExtractor() *RustExtractor { return &RustExtractor{} }

func (e *RustExtractor) Name() string { return "rust-statemachine" }

func (e *RustExtractor) Match(relPath string) (string, bool) {
	if strings.EqualFold(filepath.Ext(relPath), ".rs") {
		return "rust", true
	}
	return "", false
}

func (e *RustExtractor) Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	strippedBytes := stripRustCommentsAndStrings(content)
	stripped := string(strippedBytes)
	lineDepths := computeLineBraceDepths(strippedBytes)
	lines := strings.Split(stripped, "\n")

	out := &ExtractedFile{Language: "rust"}
	var imports []string
	var blockContainerDepths []int

	for i := 0; i < len(lines); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#[") || strings.HasPrefix(trimmed, "#![") {
			continue
		}
		depth := 0
		if i < len(lineDepths) {
			depth = lineDepths[i]
		}
		for len(blockContainerDepths) > 0 && depth < blockContainerDepths[len(blockContainerDepths)-1] {
			blockContainerDepths = blockContainerDepths[:len(blockContainerDepths)-1]
		}

		if m := rustUseRe.FindStringSubmatch(trimmed); len(m) == 2 {
			target := strings.TrimSpace(m[1])
			target = strings.ReplaceAll(target, "::", "/")
			if target != "" {
				imports = append(imports, target)
			}
			continue
		}

		if m := rustModRe.FindStringSubmatch(trimmed); len(m) == 2 {
			imports = append(imports, m[1])
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      "mod",
				Name:      m[1],
				Signature: compactSignature(trimTrailingBraceOrSemi(trimmed)),
				Line:      i + 1,
			})
			continue
		}

		if m := rustTypeItemRe.FindStringSubmatch(trimmed); len(m) == 3 && depth == 0 {
			sig := collectUntilDelimiters(lines, i, 5, "{", ";")
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      m[1],
				Name:      m[2],
				Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
				Line:      i + 1,
			})
			if m[1] == "trait" {
				blockContainerDepths = append(blockContainerDepths, depth+1)
			}
			continue
		}

		if m := rustImplRe.FindStringSubmatch(trimmed); len(m) == 2 && depth == 0 {
			sig := collectUntilDelimiters(lines, i, 4, "{")
			implName := extractRustImplName(m[1])
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      "impl",
				Name:      implName,
				Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
				Line:      i + 1,
			})
			blockContainerDepths = append(blockContainerDepths, depth+1)
			continue
		}

		if m := rustFnRe.FindStringSubmatch(trimmed); len(m) == 2 {
			inMethodContainer := len(blockContainerDepths) > 0 && depth == blockContainerDepths[len(blockContainerDepths)-1]
			if depth == 0 || inMethodContainer {
				kind := "func"
				if inMethodContainer {
					kind = "method"
				}
				sig := collectBalancedSignature(lines, i, 6, "{", ";")
				out.Symbols = append(out.Symbols, RepoMapSymbol{
					Kind:      kind,
					Name:      m[1],
					Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
					Line:      i + 1,
				})
			}
		}
	}

	out.Imports = dedupeStringsLimit(imports, maxImportsPerFile)
	defSet := buildSymbolDefSet(out.Symbols)
	out.Refs = extractIdentifiersFromCode(stripped, rustKeywords, defSet)
	return out, nil
}

func extractRustImplName(rest string) string {
	clean := trimTrailingBraceOrSemi(rest)
	if idx := strings.Index(clean, " for "); idx >= 0 {
		clean = strings.TrimSpace(clean[idx+5:])
	}
	if whereIdx := strings.Index(clean, " where "); whereIdx >= 0 {
		clean = strings.TrimSpace(clean[:whereIdx])
	}
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return "impl"
	}
	name := fields[0]
	if lt := strings.IndexByte(name, '<'); lt >= 0 {
		name = name[:lt]
	}
	return name
}

func stripRustCommentsAndStrings(src []byte) []byte {
	n := len(src)
	dst := make([]byte, n)
	copy(dst, src)

	for i := 0; i < n; {
		b := src[i]

		// Line comment //
		if b == '/' && i+1 < n && src[i+1] == '/' {
			start := i
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}

		// Nested block comment /* /* ... */ */
		if b == '/' && i+1 < n && src[i+1] == '*' {
			start := i
			depth := 1
			i += 2
			for i < n && depth > 0 {
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}

		// Raw strings: r"...", r#"..."#, br#"..."#, cr#"..."#
		if (b == 'r' || ((b == 'b' || b == 'c') && i+1 < n && src[i+1] == 'r')) &&
			(i == 0 || !isIdentCont(src[i-1])) {
			j := i
			if b == 'b' || b == 'c' {
				j++
			}
			if j < n && src[j] == 'r' {
				j++
				hashes := 0
				for j < n && src[j] == '#' {
					hashes++
					j++
				}
				if j < n && src[j] == '"' {
					start := i
					i = j + 1
					for i < n {
						if src[i] == '"' {
							matched := true
							for k := 0; k < hashes; k++ {
								if i+1+k >= n || src[i+1+k] != '#' {
									matched = false
									break
								}
							}
							if matched {
								i += 1 + hashes
								break
							}
						}
						i++
					}
					maskRangeWithSpaces(dst, src, start, i)
					continue
				}
			}
		}

		// Byte / C string b"...", c"...", normal "..."
		if b == '"' || ((b == 'b' || b == 'c') && i+1 < n && src[i+1] == '"' && (i == 0 || !isIdentCont(src[i-1]))) {
			start := i
			if b != '"' {
				i++
			}
			i++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '"' {
					i++
					break
				}
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}

		// Char literal 'x' / '\n' without falsely stripping lifetimes like 'a or 'static.
		if b == '\'' {
			if i+2 < n && src[i+1] != '\\' && src[i+2] == '\'' && src[i+1] != '\'' {
				maskRangeWithSpaces(dst, src, i, i+3)
				i += 3
				continue
			}
			if i+3 < n && src[i+1] == '\\' {
				end := i + 2
				for end < n && end <= i+6 && src[end] != '\'' && src[end] != '\n' {
					end++
				}
				if end < n && src[end] == '\'' {
					maskRangeWithSpaces(dst, src, i, end+1)
					i = end + 1
					continue
				}
			}
		}

		i++
	}
	return dst
}
