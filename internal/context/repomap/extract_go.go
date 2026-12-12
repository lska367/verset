package repomap

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path"
	"path/filepath"
	"strings"
)

var goBuiltinsAndNoise = map[string]struct{}{
	"any": {}, "append": {}, "bool": {}, "byte": {}, "cap": {}, "clear": {}, "close": {},
	"comparable": {}, "complex": {}, "complex128": {}, "complex64": {}, "copy": {}, "ctx": {},
	"delete": {}, "err": {}, "error": {}, "false": {}, "float32": {}, "float64": {}, "fmt": {},
	"imag": {}, "int": {}, "int16": {}, "int32": {}, "int64": {}, "int8": {}, "len": {},
	"make": {}, "max": {}, "min": {}, "new": {}, "nil": {}, "panic": {}, "print": {}, "println": {},
	"real": {}, "recover": {}, "req": {}, "res": {}, "rune": {}, "string": {}, "strings": {},
	"true": {}, "uint": {}, "uint16": {}, "uint32": {}, "uint64": {}, "uint8": {}, "uintptr": {},
}

// GoExtractor parses Go source files deterministically via standard library go/parser + go/ast.
type GoExtractor struct{}

// NewGoExtractor creates a pure-Go AST extractor for .go files.
func NewGoExtractor() *GoExtractor { return &GoExtractor{} }

func (e *GoExtractor) Name() string { return "go-ast" }

func (e *GoExtractor) Match(relPath string) (string, bool) {
	if strings.EqualFold(filepath.Ext(relPath), ".go") {
		return "go", true
	}
	return "", false
}

func (e *GoExtractor) Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	file, parseErr := parser.ParseFile(fset, relPath, content, parser.SkipObjectResolution)
	if file == nil {
		return nil, parseErr
	}

	out := &ExtractedFile{Language: "go"}
	defSet := make(map[string]struct{})

	if file.Name != nil && file.Name.Name != "" {
		pkgLine := fset.Position(file.Package).Line
		if pkgLine <= 0 {
			pkgLine = 1
		}
		out.Symbols = append(out.Symbols, RepoMapSymbol{
			Kind:      "package",
			Name:      file.Name.Name,
			Signature: "package " + file.Name.Name,
			Line:      pkgLine,
		})
	}

	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		impPath := strings.Trim(imp.Path.Value, `"`)
		if impPath != "" {
			out.Imports = append(out.Imports, impPath)
			if base := path.Base(impPath); base != "" && base != "." {
				out.Imports = append(out.Imports, base)
			}
		}
	}

	for _, decl := range file.Decls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				line := fset.Position(ts.Pos()).Line
				kind, sig := formatGoTypeSpec(fset, ts)
				out.Symbols = append(out.Symbols, RepoMapSymbol{
					Kind:      kind,
					Name:      ts.Name.Name,
					Signature: compactSignature(sig),
					Line:      line,
				})
				defSet[ts.Name.Name] = struct{}{}
			}
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			line := fset.Position(d.Pos()).Line
			kind := "func"
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
			}
			sig := formatGoFuncSignature(fset, d)
			out.Symbols = append(out.Symbols, RepoMapSymbol{
				Kind:      kind,
				Name:      d.Name.Name,
				Signature: compactSignature(sig),
				Line:      line,
			})
			defSet[d.Name.Name] = struct{}{}
		}
	}

	refCounts := make(map[string]int)
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.SelectorExpr:
			if node.Sel != nil && len(node.Sel.Name) >= 3 {
				name := node.Sel.Name
				if _, skip := goBuiltinsAndNoise[name]; !skip {
					if _, def := defSet[name]; !def {
						refCounts[name]++
					}
				}
			}
			if id, ok := node.X.(*ast.Ident); ok && len(id.Name) >= 3 {
				if _, skip := goBuiltinsAndNoise[id.Name]; !skip {
					if _, def := defSet[id.Name]; !def {
						refCounts[id.Name]++
					}
				}
			}
		case *ast.Ident:
			if len(node.Name) < 3 {
				return true
			}
			if _, skip := goBuiltinsAndNoise[node.Name]; skip {
				return true
			}
			if _, def := defSet[node.Name]; def {
				return true
			}
			refCounts[node.Name]++
		}
		return true
	})

	out.Refs = rankAndLimitRefs(refCounts, maxRefsPerFile)
	out.Imports = dedupeStringsLimit(out.Imports, maxImportsPerFile)
	return out, nil
}

func formatGoTypeSpec(fset *token.FileSet, ts *ast.TypeSpec) (kind, sig string) {
	name := ts.Name.Name
	typeParams := ""
	if ts.TypeParams != nil && len(ts.TypeParams.List) > 0 {
		typeParams = "[" + formatGoFieldList(fset, ts.TypeParams) + "]"
	}

	switch t := ts.Type.(type) {
	case *ast.StructType:
		kind = "struct"
		fieldCount := 0
		var preview []string
		if t.Fields != nil {
			for _, f := range t.Fields.List {
				fieldCount++
				if len(preview) < 4 {
					preview = append(preview, renderASTNode(fset, f))
				}
			}
		}
		if len(preview) == 0 {
			return kind, fmt.Sprintf("type %s%s struct {}", name, typeParams)
		}
		more := ""
		if fieldCount > len(preview) {
			more = "; ..."
		}
		return kind, fmt.Sprintf("type %s%s struct { %s%s }", name, typeParams, strings.Join(preview, "; "), more)

	case *ast.InterfaceType:
		kind = "interface"
		var methods []string
		if t.Methods != nil {
			for _, m := range t.Methods.List {
				if len(methods) >= 5 {
					methods = append(methods, "...")
					break
				}
				if len(m.Names) > 0 {
					methods = append(methods, m.Names[0].Name+strings.TrimPrefix(renderASTNode(fset, m.Type), "func"))
				} else {
					methods = append(methods, renderASTNode(fset, m.Type))
				}
			}
		}
		if len(methods) == 0 {
			return kind, fmt.Sprintf("type %s%s interface {}", name, typeParams)
		}
		return kind, fmt.Sprintf("type %s%s interface { %s }", name, typeParams, strings.Join(methods, "; "))

	default:
		kind = "type"
		op := " "
		if ts.Assign.IsValid() {
			op = " = "
		}
		return kind, fmt.Sprintf("type %s%s%s%s", name, typeParams, op, renderASTNode(fset, ts.Type))
	}
}

func formatGoFuncSignature(fset *token.FileSet, fn *ast.FuncDecl) string {
	var b strings.Builder
	b.WriteString("func ")
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		b.WriteByte('(')
		b.WriteString(formatGoFieldList(fset, fn.Recv))
		b.WriteString(") ")
	}
	b.WriteString(fn.Name.Name)
	if fn.Type != nil {
		if fn.Type.TypeParams != nil && len(fn.Type.TypeParams.List) > 0 {
			b.WriteByte('[')
			b.WriteString(formatGoFieldList(fset, fn.Type.TypeParams))
			b.WriteByte(']')
		}
		sigType := renderASTNode(fset, &ast.FuncType{
			Params:  fn.Type.Params,
			Results: fn.Type.Results,
		})
		b.WriteString(strings.TrimPrefix(sigType, "func"))
	}
	return b.String()
}

func formatGoFieldList(fset *token.FileSet, fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	parts := make([]string, 0, len(fl.List))
	for _, f := range fl.List {
		parts = append(parts, renderASTNode(fset, f))
	}
	return strings.Join(parts, ", ")
}

func renderASTNode(fset *token.FileSet, node any) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, fset, node)
	return strings.Join(strings.Fields(buf.String()), " ")
}

func rankAndLimitRefs(counts map[string]int, limit int) []string {
	if len(counts) == 0 {
		return nil
	}
	type pair struct {
		name string
		freq int
	}
	pairs := make([]pair, 0, len(counts))
	for name, freq := range counts {
		pairs = append(pairs, pair{name: name, freq: freq})
	}
	// Deterministic frequency + name sort without importing sort twice if desired, use strings-sorted slice.
	for i := 1; i < len(pairs); i++ {
		cur := pairs[i]
		j := i - 1
		for j >= 0 && (pairs[j].freq < cur.freq || (pairs[j].freq == cur.freq && pairs[j].name > cur.name)) {
			pairs[j+1] = pairs[j]
			j--
		}
		pairs[j+1] = cur
	}
	if limit > 0 && len(pairs) > limit {
		pairs = pairs[:limit]
	}
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.name)
	}
	return out
}
