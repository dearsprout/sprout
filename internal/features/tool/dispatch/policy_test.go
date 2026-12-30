package dispatch

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestDispatchUsesDeclarations(t *testing.T) {
	names := regexp.MustCompile(`\b[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*\b`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		imports := map[string]bool{}
		for _, spec := range f.Imports {
			pkg := filepath.Base(strings.Trim(spec.Path.Value, "\""))
			if spec.Name != nil {
				pkg = spec.Name.Name
			}
			imports[pkg] = true
		}
		// Exclude import paths. The namespace loader is itself part of dispatch.
		for _, decl := range f.Decls {
			if g, ok := decl.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						v, _ := strconv.Unquote(x.Value)
						if names.MatchString(v) {
							t.Errorf("%s: tool literal %q", fs.Position(x.Pos()), v)
						}
					}
				case *ast.BinaryExpr:
					if x.Op != token.EQL && x.Op != token.NEQ {
						break
					}
					for _, pair := range [][2]ast.Expr{{x.X, x.Y}, {x.Y, x.X}} {
						field, ok := pair[0].(*ast.SelectorExpr)
						if !ok || field.Sel.Name != "Name" {
							continue
						}
						value, ok := pair[1].(*ast.SelectorExpr)
						if !ok {
							continue
						}
						pkg, ok := value.X.(*ast.Ident)
						if ok && imports[pkg.Name] && !(pkg.Name == "discovery" && value.Sel.Name == "LoadToolNamespace") {
							t.Errorf("%s: name comparison against a domain constant", fs.Position(n.Pos()))
						}
					}
				case *ast.SelectorExpr:
					switch x.Sel.Name {
					case "IsPageTool", "SetupTool", "OfferQuickReplies", "InvokeConnector":
						t.Errorf("%s: use declaration metadata", fs.Position(x.Pos()))
					}
				}
				return true
			})
		}
	}
}

func TestReceiptPolicy(t *testing.T) {
	for _, tc := range []struct {
		receipt                 tooldata.Receipt
		failed, trusted, retain bool
	}{
		{0, false, false, false},
		{tooldata.TrustedReceipt, false, true, true},
		{tooldata.TrustedReceipt, true, false, false},
		{tooldata.QuickReplies, false, false, true},
		{tooldata.QuickReplies, true, false, true},
	} {
		r := New()
		const name = "example.read"
		r.Add(name, "fixture", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Always, tooldata.Standard, tooldata.Show(tooldata.Read, "read", "reading", "read")).WithReceipt(tc.receipt), nil, func(context.Context, roles.Invocation, rttool.Arguments) (any, error) {
			if tc.failed {
				return nil, errors.New("unavailable")
			}
			return "ok", nil
		})
		h := r.Handler(name, work.Work{Submission: work.Submission{Kind: work.KindChat}}, new(permissions.Action), func(context.Context, map[string]string) error { return nil }, func([]agent.Item) map[string]string { return nil })
		got, err := h(t.Context(), rttool.Action{Call: rttool.Call{ToolCall: llm.ToolCall{Name: name, Arguments: "{}"}}})
		if err != nil || got.IsError != tc.failed || got.Trusted != tc.trusted || got.Retain != tc.retain {
			t.Errorf("%+v: %+v %v", tc, got, err)
		}
	}
}
