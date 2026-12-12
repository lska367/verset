package repomap

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
)

var pythonKeywords = map[string]struct{}{
	"False": {}, "None": {}, "True": {}, "and": {}, "as": {}, "assert": {}, "async": {},
	"await": {}, "break": {}, "class": {}, "continue": {}, "def": {}, "del": {}, "elif": {},
	"else": {}, "except": {}, "finally": {}, "for": {}, "from": {}, "global": {}, "if": {},
	"import": {}, "in": {}, "is": {}, "lambda": {}, "nonlocal": {}, "not": {}, "or": {},
	"pass": {}, "raise": {}, "return": {}, "self": {}, "cls": {}, "str": {}, "int": {},
	"bool": {}, "float": {}, "dict": {}, "list": {}, "tuple": {}, "set": {}, "try": {},
	"while": {}, "with": {}, "yield": {},
}

var (
	pyImportRe = regexp.MustCompile(`^(?:from\s+([A-Za-z0-9_.]+)\s+import|import\s+([A-Za-z0-9_.]+))`)
	pyClassRe  = regexp.MustCompile(`^class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	pyDefRe    = regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

// PythonExtractor parses Python files with docstring/string/comment stripping and indentation-aware scopes.
type PythonExtractor struct{}

// NewPythonExtractor constructs the pure-Go Python structural extractor.
func NewPythonExtractor() *PythonExtractor { return &PythonExtractor{} }

func (e *PythonExtractor) Name() string { return "python-statemachine" }

func (e *PythonExtractor) Match(relPath string) (string, bool) {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".py", ".pyi":
		return "python", true
	default:
		return "", false
	}
}

func (e *PythonExtractor) Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rawLines := strings.Split(string(content), "\n")
	strippedBytes := stripPythonCommentsAndStrings(content)
	stripped := string(strippedBytes)
	lines := strings.Split(stripped, "\n")

	out := &ExtractedFile{Language: "python"}
	var imports []string
	var classIndents []int

	for i := 0; i < len(lines); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		// Preserve imports from the raw non-comment code line because `import`/`from` statements don't rely on quotes.
		rawTrimmed := strings.TrimSpace(rawLines[i])
		if m := pyImportRe.FindStringSubmatch(rawTrimmed); len(m) == 3 {
			mod := strings.TrimPrefix(m[1]+m[2], ".")
			if mod != "" {
				imports = append(imports, mod)
				if parts := strings.Split(mod, "."); len(parts) > 0 {
					imports = append(imports, parts[len(parts)-1])
				}
			}
			continue
		}

		indent := countLeadingIndent(line)
		for len(classIndents) > 0 && indent <= classIndents[len(classIndents)-1] {
			classIndents = classIndents[:len(classIndents)-1]
		}

		if m := pyClassRe.FindStringSubmatch(trimmed); len(m) == 2 {
			sig := collectPythonHeader(lines, i, 5)
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      "class",
				Name:      m[1],
				Signature: compactSignature(sig),
				Line:      i + 1,
			})
			classIndents = append(classIndents, indent)
			continue
		}

		if m := pyDefRe.FindStringSubmatch(trimmed); len(m) == 2 {
			kind := "func"
			if len(classIndents) > 0 {
				kind = "method"
			}
			sig := collectPythonHeader(lines, i, 6)
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      kind,
				Name:      m[1],
				Signature: compactSignature(sig),
				Line:      i + 1,
			})
		}
	}

	out.Imports = dedupeStringsLimit(imports, maxImportsPerFile)
	defSet := buildSymbolDefSet(out.Symbols)
	out.Refs = extractIdentifiersFromCode(stripped, pythonKeywords, defSet)
	return out, nil
}

func stripPythonCommentsAndStrings(src []byte) []byte {
	n := len(src)
	dst := make([]byte, n)
	copy(dst, src)

	for i := 0; i < n; {
		b := src[i]
		if b == '#' {
			start := i
			i++
			for i < n && src[i] != '\n' {
				i++
			}
			maskRangeWithSpaces(dst, src, start, i)
			continue
		}

		// Detect optional string prefix (r, f, b, u, fr, rf, rb, br) right before quote.
		quotePos := -1
		if b == '\'' || b == '"' {
			quotePos = i
		} else if (i == 0 || !isIdentCont(src[i-1])) && isPyStringPrefixByte(b) {
			if i+1 < n && (src[i+1] == '\'' || src[i+1] == '"') {
				quotePos = i + 1
			} else if i+2 < n && isPyStringPrefixByte(src[i+1]) && (src[i+2] == '\'' || src[i+2] == '"') {
				quotePos = i + 2
			}
		}

		if quotePos >= 0 {
			q := src[quotePos]
			start := i
			if quotePos+2 < n && src[quotePos+1] == q && src[quotePos+2] == q {
				// Triple-quoted string / docstring """...""" or '''...'''.
				i = quotePos + 3
				for i < n {
					if src[i] == '\\' && i+1 < n {
						i += 2
						continue
					}
					if i+2 < n && src[i] == q && src[i+1] == q && src[i+2] == q {
						i += 3
						break
					}
					i++
				}
				maskRangeWithSpaces(dst, src, start, i)
				continue
			}
			// Single-line string '...' or "...".
			i = quotePos + 1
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

func isPyStringPrefixByte(b byte) bool {
	switch b {
	case 'r', 'R', 'f', 'F', 'b', 'B', 'u', 'U':
		return true
	default:
		return false
	}
}

func countLeadingIndent(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

func collectPythonHeader(lines []string, startLine, maxSpan int) string {
	var b strings.Builder
	end := startLine + maxSpan
	if end > len(lines) {
		end = len(lines)
	}
	parenDepth := 0
	bracketDepth := 0
	for i := startLine; i < end; i++ {
		if i > startLine {
			b.WriteByte(' ')
		}
		line := lines[i]
		for j := 0; j < len(line); j++ {
			c := line[j]
			switch c {
			case '(':
				parenDepth++
			case ')':
				if parenDepth > 0 {
					parenDepth--
				}
			case '[':
				bracketDepth++
			case ']':
				if bracketDepth > 0 {
					bracketDepth--
				}
			case ':':
				if parenDepth == 0 && bracketDepth == 0 {
					return strings.TrimSpace(b.String()) + ":"
				}
			}
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}
