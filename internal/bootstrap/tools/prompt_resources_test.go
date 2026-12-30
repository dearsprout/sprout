package tools

import (
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Tool registration must retain resource IDs, never a description captured at
// construction time. This guard covers optional tool families as source too.
func TestToolRegistrationUsesPromptResources(t *testing.T) {
	known := map[string]bool{}
	for _, item := range prompt.Defaults().List() {
		known[item.ID] = true
	}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range files {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if fn, ok := node.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == "add" {
				t.Errorf("%s: inline-description registration is forbidden; use addPrompt", fset.Position(fn.Pos()))
			}
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method := ""
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				method = fun.Sel.Name
				if ident, ok := fun.X.(*ast.Ident); ok && ident.Name == "prompt" && method == "Block" {
					t.Errorf("%s: runtime tool consumers must Resolve from context", fset.Position(call.Pos()))
				}
			case *ast.Ident:
				method = fun.Name
			}
			if method == "add" {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if recv, ok := sel.X.(*ast.Ident); ok && recv.Name == "r" {
						t.Errorf("%s: use addPrompt", fset.Position(call.Pos()))
					}
				}
			}
			switch method {
			case "addPrompt", "addForegroundAppTool", "add", "action":
			default:
				return true
			}
			if len(call.Args) < 2 {
				return true
			}
			literal, ok := call.Args[1].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			id, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			if !known[id] {
				t.Errorf("%s: %q must be an existing prompt resource ID", fset.Position(literal.Pos()), id)
			}
			return true
		})
	}
}
