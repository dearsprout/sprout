package prompts

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Walk all internal packages, including future domains. Catalog registration
// alone is insufficient if a new caller caches a template before instance
// startup, or bypasses captured context when assembling model instructions.
func TestAllInternalPromptConsumersUseCatalog(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../.."))
	known := Defaults().values
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		alias, modelAlias := "", ""
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			name := ""
			if imp.Name != nil {
				name = imp.Name.Name
			}
			switch p {
			case "github.com/dearsprout/sprout/internal/features/prompts/contract":
				alias = name
				if alias == "" {
					alias = "promptdata"
				}
			case "github.com/dearsprout/sprout/internal/runtime/llm":
				modelAlias = name
				if modelAlias == "" {
					modelAlias = "llm"
				}
			}
		}
		lookup := func(call *ast.CallExpr) string {
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return ""
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != alias || alias == "" {
				return ""
			}
			return sel.Sel.Name
		}
		for _, decl := range file.Decls {
			if global, ok := decl.(*ast.GenDecl); ok && global.Tok == token.VAR {
				ast.Inspect(global, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok && (lookup(call) == "Block" || lookup(call) == "Resolve") {
						t.Errorf("%s: cache IDs, not prompt text", fset.Position(call.Pos()))
					}
					return true
				})
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					method := lookup(call)
					if method == "Block" {
						t.Errorf("%s: resolve runtime instructions from context", fset.Position(call.Pos()))
					}
					if method == "Resolve" && len(call.Args) > 1 {
						if id, ok := call.Args[1].(*ast.BasicLit); ok && id.Kind == token.STRING {
							name, _ := strconv.Unquote(id.Value)
							if _, ok := known[name]; !ok {
								t.Errorf("%s: unknown prompt %s", fset.Position(id.Pos()), name)
							}
						}
					}
				}
				lit, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				typ, ok := lit.Type.(*ast.SelectorExpr)
				if !ok || typ.Sel.Name != "Request" {
					return true
				}
				pkg, ok := typ.X.(*ast.Ident)
				if !ok || pkg.Name != modelAlias || modelAlias == "" {
					return true
				}
				for _, item := range lit.Elts {
					field, ok := item.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					name, ok := field.Key.(*ast.Ident)
					if !ok || name.Name != "System" {
						continue
					}
					if value, ok := field.Value.(*ast.BasicLit); ok && value.Kind == token.STRING {
						t.Errorf("%s: fixed model instructions belong in the catalog", fset.Position(value.Pos()))
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
