package assistant

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A new role must resolve its instructions from the work context. A package
// initializer silently freezes defaults before any instance has a snapshot.
func TestPromptConsumptionBoundaries(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	executionDir := filepath.Dir(source)
	for _, dir := range []string{executionDir, filepath.Join(executionDir, "session"), filepath.Join(executionDir, "..", "idea")} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			fs := token.NewFileSet()
			file, err := parser.ParseFile(fs, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range file.Decls {
				if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.VAR {
					ast.Inspect(gen, func(n ast.Node) bool {
						call, ok := n.(*ast.CallExpr)
						if !ok {
							return true
						}
						if promptLookup(call, "Block") || promptLookup(call, "Resolve") {
							t.Errorf("%s: package initializer caches a prompt", fs.Position(call.Pos()))
						}
						return true
					})
				}
				function, _ := decl.(*ast.FuncDecl)
				ast.Inspect(decl, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok && promptLookup(call, "Block") {
						// This lookup recognizes an old persisted hint; new output uses Resolve.
						legacyStrip := filepath.Base(path) == "prompt.go" && filepath.Base(dir) == "session" && function != nil && function.Name.Name == "SkillGuidance"
						if !legacyStrip {
							t.Errorf("%s: runtime instruction bypasses the captured context", fs.Position(call.Pos()))
						}
					}
					literal, ok := n.(*ast.CompositeLit)
					if !ok {
						return true
					}
					typ, ok := literal.Type.(*ast.SelectorExpr)
					if !ok || typ.Sel.Name != "Request" {
						return true
					}
					for _, element := range literal.Elts {
						field, ok := element.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						name, ok := field.Key.(*ast.Ident)
						if !ok || name.Name != "System" {
							continue
						}
						if text, ok := field.Value.(*ast.BasicLit); ok && text.Kind == token.STRING {
							t.Errorf("%s: model system instruction must use the prompt catalog", fs.Position(text.Pos()))
						}
					}
					return true
				})
			}
		}
	}
}

func promptLookup(call *ast.CallExpr, name string) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	owner, ok := selector.X.(*ast.Ident)
	return ok && owner.Name == "prompt"
}
