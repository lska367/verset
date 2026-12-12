package repomap

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
)

var tsKeywords = map[string]struct{}{
	"abstract": {}, "any": {}, "as": {}, "async": {}, "await": {}, "bigint": {}, "boolean": {},
	"break": {}, "case": {}, "catch": {}, "class": {}, "const": {}, "continue": {}, "debugger": {},
	"declare": {}, "default": {}, "delete": {}, "do": {}, "else": {}, "enum": {}, "export": {},
	"extends": {}, "false": {}, "finally": {}, "for": {}, "from": {}, "function": {}, "get": {},
	"if": {}, "implements": {}, "import": {}, "in": {}, "infer": {}, "instanceof": {}, "interface": {},
	"keyof": {}, "let": {}, "module": {}, "namespace": {}, "never": {}, "new": {}, "null": {},
	"number": {}, "object": {}, "of": {}, "override": {}, "package": {}, "private": {}, "protected": {},
	"public": {}, "readonly": {}, "require": {}, "return": {}, "set": {}, "static": {}, "string": {},
	"super": {}, "switch": {}, "symbol": {}, "this": {}, "throw": {}, "true": {}, "try": {},
	"type": {}, "typeof": {}, "undefined": {}, "unique": {}, "unknown": {}, "var": {}, "void": {},
	"while": {}, "with": {}, "yield": {},
}

var (
	tsDeclStartRe = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:declare\s+)?(?:abstract\s+)?(interface|type|class|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	tsFuncDeclRe     = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:declare\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\(`)
	tsArrowFuncRe    = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:function\s*\*?(?:\s+[A-Za-z_$][A-Za-z0-9_$]*)?\s*\(|(?:<[^>]*>\s*)?\([^)]*\)\s*(?::\s*[^=]+)?\s*=>|[A-Za-z_$][A-Za-z0-9_$]*\s*=>)`)
	tsMethodRe       = regexp.MustCompile(`^(?:(?:public|private|protected|static|readonly|override|abstract|async|get|set)\s+)*([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\(`)
)

// TSExtractor parses TypeScript & JavaScript using a comment/string/template-literal-stripping
// state machine, guaranteeing comments and string literals cannot produce false declarations.
type TSExtractor struct{}

// NewTSExtractor constructs the pure-Go TypeScript/JavaScript structural extractor.
func NewTSExtractor() *TSExtractor { return &TSExtractor{} }

func (e *TSExtractor) Name() string { return "ts-js-statemachine" }

func (e *TSExtractor) Match(relPath string) (string, bool) {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript", true
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript", true
	default:
		return "", false
	}
}

func (e *TSExtractor) Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lang, _ := e.Match(relPath)

	strippedBytes, lineDepths, imports := stripTSJS(content)
	stripped := string(strippedBytes)
	lines := strings.Split(stripped, "\n")

	out := &ExtractedFile{
		Language: lang,
		Imports:  dedupeStringsLimit(imports, maxImportsPerFile),
	}

	classBodyDepth := -1
	for i := 0; i < len(lines); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		depth := 0
		if i < len(lineDepths) {
			depth = lineDepths[i]
		}
		if classBodyDepth >= 0 && depth < classBodyDepth {
			classBodyDepth = -1
		}

		// Top-level (or namespace depth 1) structural declarations.
		if depth == 0 || (classBodyDepth < 0 && depth == 1) {
			if m := tsDeclStartRe.FindStringSubmatch(trimmed); len(m) == 3 {
				kind, name := m[1], m[2]
				sig := collectUntilDelimiters(lines, i, 5, "{", ";")
				if kind == "type" {
					sig = collectUntilDelimiters(lines, i, 5, ";", "{")
				}
				out.Symbols = append(out.Symbols, RepoMapSymbol{
					Kind:      kind,
					Name:      name,
					Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
					Line:      i + 1,
				})
				if kind == "class" {
					classBodyDepth = depth + 1
				}
				continue
			}

			if m := tsFuncDeclRe.FindStringSubmatch(trimmed); len(m) == 2 {
				sig := collectBalancedSignature(lines, i, 6, "{", ";")
				out.Symbols = append(out.Symbols, RepoMapSymbol{
					Kind:      "func",
					Name:      m[1],
					Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
					Line:      i + 1,
				})
				continue
			}

			if m := tsArrowFuncRe.FindStringSubmatch(trimmed); len(m) == 2 {
				sig := collectBalancedSignature(lines, i, 5, "{", ";")
				if idx := strings.Index(sig, "=>"); idx > 0 {
					sig = strings.TrimSpace(sig[:idx+2])
				}
				out.Symbols = append(out.Symbols, RepoMapSymbol{
					Kind:      "func",
					Name:      m[1],
					Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
					Line:      i + 1,
				})
				continue
			}
		}

		if classBodyDepth >= 0 && depth == classBodyDepth {
			if m := tsMethodRe.FindStringSubmatch(trimmed); len(m) == 2 {
				name := m[1]
				if _, isKW := tsKeywords[name]; !isKW && !strings.HasPrefix(trimmed, "return ") {
					sig := collectBalancedSignature(lines, i, 5, "{", ";")
					if strings.Contains(sig, "{") || strings.Contains(sig, "):") || strings.HasSuffix(strings.TrimSpace(sig), ")") {
						out.Symbols = append(out.Symbols, RepoMapSymbol{
							Kind:      "method",
							Name:      name,
							Signature: compactSignature(trimTrailingBraceOrSemi(sig)),
							Line:      i + 1,
						})
					}
				}
			}
		}
	}

	defSet := buildSymbolDefSet(out.Symbols)
	out.Refs = extractIdentifiersFromCode(stripped, tsKeywords, defSet)
	return out, nil
}

// stripTSJS masks // line comments, /* */ block comments, single/double quotes, template literal
// strings (preserving ${...} interpolations cleanly), and regex literals while recording brace depth per line.
func stripTSJS(src []byte) (stripped []byte, lineStartDepths []int, imports []string) {
	n := len(src)
	dst := make([]byte, n)
	copy(dst, src)

	type tplFrame struct {
		braceDepth int
	}
	var tplStack []tplFrame
	depth := 0
	lineStartDepths = append(lineStartDepths, 0)
	canStartRegex := true

	for i := 0; i < n; {
		b := src[i]
		if b == '\n' {
			i++
			lineStartDepths = append(lineStartDepths, depth)
			continue
		}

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

		// Block comment /* ... */
		if b == '/' && i+1 < n && src[i+1] == '*' {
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

		// Single or double quoted string.
		if b == '\'' || b == '"' {
			quote := b
			start := i
			i++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				if src[i] == '\n' {
					break
				}
				i++
			}
			if i-1 > start && src[i-1] == quote && isTSImportPrefix(dst[:start]) {
				if spec := strings.TrimSpace(string(src[start+1 : i-1])); spec != "" {
					imports = append(imports, spec)
				}
			}
			maskRangeWithSpaces(dst, src, start, i)
			canStartRegex = false
			continue
		}

		// Template literal `...` (with ${...} interpolation awareness).
		if b == '`' {
			start := i
			i++
			inExpr := false
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '$' && i+1 < n && src[i+1] == '{' {
					maskRangeWithSpaces(dst, src, start, i+2)
					depth++
					tplStack = append(tplStack, tplFrame{braceDepth: depth})
					i += 2
					inExpr = true
					canStartRegex = true
					break
				}
				if src[i] == '`' {
					i++
					break
				}
				i++
			}
			if !inExpr {
				maskRangeWithSpaces(dst, src, start, i)
				canStartRegex = false
			}
			continue
		}

		// Regex literal /pattern/flags when `/` occurs in prefix/expression position.
		if b == '/' && canStartRegex && !(i+1 < n && (src[i+1] == '/' || src[i+1] == '*')) {
			start := i
			i++
			inClass := false
			closed := false
			for i < n && src[i] != '\n' {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '[' {
					inClass = true
				} else if src[i] == ']' {
					inClass = false
				} else if src[i] == '/' && !inClass {
					i++
					for i < n && ((src[i] >= 'a' && src[i] <= 'z') || (src[i] >= 'A' && src[i] <= 'Z')) {
						i++
					}
					closed = true
					break
				}
				i++
			}
			if closed {
				maskRangeWithSpaces(dst, src, start, i)
				canStartRegex = false
				continue
			}
			// Not actually a regex literal: restore scan right after `/`.
			i = start + 1
		}

		if b == '{' {
			depth++
			canStartRegex = true
			i++
			continue
		}
		if b == '}' {
			if len(tplStack) > 0 && depth == tplStack[len(tplStack)-1].braceDepth {
				// Resume template string tail after ${...}.
				tplStack = tplStack[:len(tplStack)-1]
				depth--
				start := i
				i++
				inExpr := false
				for i < n {
					if src[i] == '\\' && i+1 < n {
						i += 2
						continue
					}
					if src[i] == '$' && i+1 < n && src[i+1] == '{' {
						maskRangeWithSpaces(dst, src, start, i+2)
						depth++
						tplStack = append(tplStack, tplFrame{braceDepth: depth})
						i += 2
						inExpr = true
						canStartRegex = true
						break
					}
					if src[i] == '`' {
						i++
						break
					}
					i++
				}
				if !inExpr {
					maskRangeWithSpaces(dst, src, start, i)
					canStartRegex = false
				}
				continue
			}
			if depth > 0 {
				depth--
			}
			canStartRegex = false
			i++
			continue
		}

		if b == ' ' || b == '\t' || b == '\r' {
			i++
			continue
		}
		switch b {
		case '(', '[', ',', ';', ':', '=', '!', '?', '&', '|', '~', '^', '+', '-', '*', '%', '<', '>':
			canStartRegex = true
		default:
			canStartRegex = false
		}
		i++
	}

	// Recompute lineStartDepths accurately over actual newlines (handles multi-line template/block spans cleanly).
	lineStartDepths = computeLineBraceDepths(dst)
	return dst, lineStartDepths, imports
}

func isTSImportPrefix(before []byte) bool {
	j := len(before)
	for j > 0 && (before[j-1] == ' ' || before[j-1] == '\t' || before[j-1] == '\r' || before[j-1] == '\n') {
		j--
	}
	if j > 0 && before[j-1] == '(' {
		j--
		for j > 0 && (before[j-1] == ' ' || before[j-1] == '\t') {
			j--
		}
		return endsWithTSWord(before[:j], "require") || endsWithTSWord(before[:j], "import")
	}
	return endsWithTSWord(before[:j], "from") || endsWithTSWord(before[:j], "import")
}

func endsWithTSWord(b []byte, word string) bool {
	if len(b) < len(word) {
		return false
	}
	start := len(b) - len(word)
	if string(b[start:]) != word {
		return false
	}
	if start == 0 {
		return true
	}
	prev := b[start-1]
	return !isIdentCont(prev) && prev != '.' && prev != '$'
}

func computeLineBraceDepths(stripped []byte) []int {
	depths := []int{0}
	d := 0
	for i := 0; i < len(stripped); i++ {
		switch stripped[i] {
		case '{':
			d++
		case '}':
			if d > 0 {
				d--
			}
		case '\n':
			depths = append(depths, d)
		}
	}
	return depths
}

func collectUntilDelimiters(lines []string, startLine, maxSpan int, delims ...string) string {
	var b strings.Builder
	end := startLine + maxSpan
	if end > len(lines) {
		end = len(lines)
	}
	for i := startLine; i < end; i++ {
		if i > startLine {
			b.WriteByte(' ')
		}
		line := lines[i]
		cutIdx := -1
		for _, delim := range delims {
			if idx := strings.Index(line, delim); idx >= 0 {
				if cutIdx < 0 || idx < cutIdx {
					cutIdx = idx
				}
			}
		}
		if cutIdx >= 0 {
			b.WriteString(line[:cutIdx])
			return b.String()
		}
		b.WriteString(line)
	}
	return b.String()
}

func collectBalancedSignature(lines []string, startLine, maxSpan int, stopChars ...string) string {
	var b strings.Builder
	end := startLine + maxSpan
	if end > len(lines) {
		end = len(lines)
	}
	parenDepth := 0
	angleDepth := 0
	for i := startLine; i < end; i++ {
		if i > startLine {
			b.WriteByte(' ')
		}
		line := lines[i]
		for j := 0; j < len(line); j++ {
			c := line[j]
			if c == '(' {
				parenDepth++
			} else if c == ')' && parenDepth > 0 {
				parenDepth--
			} else if c == '<' {
				angleDepth++
			} else if c == '>' && angleDepth > 0 && !(j > 0 && line[j-1] == '=') {
				angleDepth--
			}
			if parenDepth == 0 && angleDepth == 0 {
				for _, stop := range stopChars {
					if len(stop) == 1 && c == stop[0] {
						return b.String()
					}
				}
			}
			b.WriteByte(c)
		}
	}
	return b.String()
}
