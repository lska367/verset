package repomap

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	sqlCreateRe     = regexp.MustCompile(`(?is)^create\s+(?:or\s+replace\s+)?(?:temp(?:orary)?\s+)?(?:unique\s+)?(table|index|view|trigger|function|procedure)\s+(?:if\s+not\s+exists\s+)?(["` + "`" + `\[]?[A-Za-z_][A-Za-z0-9_.$]*["` + "`" + `\]]?)`)
	yamlTopKeyRe    = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*:`)
	tomlSectionRe   = regexp.MustCompile(`^(\[\[?[^\]\r\n]+\]?\])`)
	tomlTopKeyRe    = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*=`)
	cLikeClassRe    = regexp.MustCompile(`^(?:public|private|protected|abstract|final|static|\s)*(class|interface|enum|struct)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	cLikeFuncRe     = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_<>*&\s\[\],]*?)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	cLikeKeywords   = map[string]struct{}{"if": {}, "else": {}, "for": {}, "while": {}, "switch": {}, "case": {}, "catch": {}, "return": {}, "sizeof": {}}
)

// GenericExtractor handles structural definitions in SQL, Markdown, YAML, TOML, and C/C++/Java.
type GenericExtractor struct{}

// NewGenericExtractor creates a pure-Go extractor for auxiliary configuration, schema, and C/Java languages.
func NewGenericExtractor() *GenericExtractor { return &GenericExtractor{} }

func (e *GenericExtractor) Name() string { return "generic-structured" }

func (e *GenericExtractor) Match(relPath string) (string, bool) {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".sql":
		return "sql", true
	case ".md", ".markdown":
		return "markdown", true
	case ".yaml", ".yml":
		return "yaml", true
	case ".toml":
		return "toml", true
	case ".c", ".h":
		return "c", true
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp", true
	case ".java":
		return "java", true
	default:
		return "", false
	}
}

func (e *GenericExtractor) Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lang, ok := e.Match(relPath)
	if !ok {
		return nil, nil
	}
	switch lang {
	case "sql":
		return extractSQL(ctx, content)
	case "markdown":
		return extractMarkdown(ctx, content)
	case "yaml":
		return extractYAML(ctx, content)
	case "toml":
		return extractTOML(ctx, content)
	default:
		return extractCLike(ctx, lang, content)
	}
}

func extractSQL(ctx context.Context, content []byte) (*ExtractedFile, error) {
	stripped := string(stripSQLCommentsAndStrings(content))
	lines := strings.Split(stripped, "\n")
	out := &ExtractedFile{Language: "sql"}
	for i := 0; i < len(lines); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if m := sqlCreateRe.FindStringSubmatch(trimmed); len(m) == 3 {
			kind := strings.ToLower(m[1])
			if kind == "function" || kind == "procedure" {
				kind = "func"
			}
			name := strings.Trim(m[2], "`\"[]")
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      kind,
				Name:      name,
				Signature: compactSignature(trimTrailingBraceOrSemi(trimmed)),
				Line:      i + 1,
			})
		}
	}
	defSet := buildSymbolDefSet(out.Symbols)
	out.Refs = extractIdentifiersFromCode(stripped, map[string]struct{}{
		"create": {}, "table": {}, "index": {}, "view": {}, "trigger": {}, "select": {}, "from": {}, "where": {}, "null": {}, "text": {}, "integer": {}, "not": {},
	}, defSet)
	return out, nil
}

func stripSQLCommentsAndStrings(src []byte) []byte {
	n := len(src)
	dst := make([]byte, n)
	copy(dst, src)
	for i := 0; i < n; {
		if src[i] == '-' && i+1 < n && src[i+1] == '-' {
			start := i
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}
		if src[i] == '/' && i+1 < n && src[i+1] == '*' {
			start := i
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}
		if src[i] == '\'' {
			start := i
			i++
			for i < n {
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}
		i++
	}
	return dst
}

func extractMarkdown(ctx context.Context, content []byte) (*ExtractedFile, error) {
	lines := strings.Split(string(content), "\n")
	out := &ExtractedFile{Language: "markdown"}
	inFence := false
	for i, line := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			hashes := 0
			for hashes < len(trimmed) && trimmed[hashes] == '#' {
				hashes++
			}
			if hashes >= 1 && hashes <= 4 && hashes < len(trimmed) && trimmed[hashes] == ' ' {
				title := strings.TrimSpace(trimmed[hashes+1:])
				if title != "" {
					out.Symbols = append(out.Symbols, RepoMapSymbol{
						Kind:      "heading",
						Name:      title,
						Signature: compactSignature(trimmed),
						Line:      i + 1,
					})
				}
			}
		}
	}
	return out, nil
}

func extractYAML(ctx context.Context, content []byte) (*ExtractedFile, error) {
	lines := strings.Split(string(content), "\n")
	out := &ExtractedFile{Language: "yaml"}
	for i, line := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...") {
			continue
		}
		if m := yamlTopKeyRe.FindStringSubmatch(line); len(m) == 2 {
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      "key",
				Name:      m[1],
				Signature: compactSignature(m[1] + ":"),
				Line:      i + 1,
			})
		}
	}
	return out, nil
}

func extractTOML(ctx context.Context, content []byte) (*ExtractedFile, error) {
	lines := strings.Split(string(content), "\n")
	out := &ExtractedFile{Language: "toml"}
	for i, line := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := tomlSectionRe.FindStringSubmatch(trimmed); len(m) == 2 {
			name := strings.Trim(m[1], "[]")
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      "section",
				Name:      name,
				Signature: compactSignature(m[1]),
				Line:      i + 1,
			})
			continue
		}
		if m := tomlTopKeyRe.FindStringSubmatch(trimmed); len(m) == 2 {
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      "key",
				Name:      m[1],
				Signature: compactSignature(m[1]),
				Line:      i + 1,
			})
		}
	}
	return out, nil
}

func extractCLike(ctx context.Context, lang string, content []byte) (*ExtractedFile, error) {
	strippedBytes := stripCCommentsAndStrings(content)
	stripped := string(strippedBytes)
	lineDepths := computeLineBraceDepths(strippedBytes)
	lines := strings.Split(stripped, "\n")

	out := &ExtractedFile{Language: lang}
	classDepth := -1
	for i := 0; i < len(lines); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "package ") || strings.HasPrefix(trimmed, "import ") {
			continue
		}
		depth := 0
		if i < len(lineDepths) {
			depth = lineDepths[i]
		}
		if classDepth >= 0 && depth < classDepth {
			classDepth = -1
		}
		if depth == 0 {
			if m := cLikeClassRe.FindStringSubmatch(trimmed); len(m) == 3 {
				sig := collectUntilDelimiters(lines, i, 4, "{", ";")
				out.Symbols = append(out.Symbols, RepoMapSymbol{
					Kind:      m[1],
					Name:      m[2],
					Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
					Line:      i + 1,
				})
				classDepth = depth + 1
				continue
			}
		}
		if depth == 0 || (classDepth >= 0 && depth == classDepth) {
			if m := cLikeFuncRe.FindStringSubmatch(trimmed); len(m) == 2 {
				if _, skip := cLikeKeywords[m[1]]; skip {
					continue
				}
				sig := collectBalancedSignature(lines, i, 4, "{", ";")
				if strings.Contains(sig, "{") || strings.HasSuffix(strings.TrimSpace(sig), ")") || strings.Contains(trimmed, ";") {
					kind := "func"
					if classDepth >= 0 && depth == classDepth {
						kind = "method"
					}
					out.Symbols = append(out.Symbols, RepoMapSymbol{
						Kind:      kind,
						Name:      m[1],
						Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
						Line:      i + 1,
					})
				}
			}
		}
	}
	defSet := buildSymbolDefSet(out.Symbols)
	out.Refs = extractIdentifiersFromCode(stripped, cLikeKeywords, defSet)
	return out, nil
}

func stripCCommentsAndStrings(src []byte) []byte {
	n := len(src)
	dst := make([]byte, n)
	copy(dst, src)
	for i := 0; i < n; {
		if src[i] == '/' && i+1 < n && src[i+1] == '/' {
			start := i
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}
		if src[i] == '/' && i+1 < n && src[i+1] == '*' {
			start := i
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}
		if src[i] == '"' || src[i] == '\'' {
			q := src[i]
			start := i
			i++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == q {
					i++
					break
				}
				if src[i] == '\n' {
					break
				}
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}
		i++
	}
	return dst
}
