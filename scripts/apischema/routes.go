// Package apischema reads the server's compiled Go types and route declarations.
package apischema

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

type Source struct {
	Set       *token.FileSet
	Info      *types.Info
	Files     []*ast.File
	Package   *types.Package
	Functions map[types.Object]*ast.FuncDecl
	Routes    map[string]ast.Expr
}

func Load(root string) (*Source, error) {
	const pkg = "github.com/dearsprout/sprout/internal/transport/http"
	cmd := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}} {{.Export}}", pkg)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list Go exports: %w", err)
	}
	exports := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		key, path, _ := strings.Cut(line, " ")
		exports[key] = path
	}
	s := &Source{Set: token.NewFileSet(), Info: &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}, Functions: map[types.Object]*ast.FuncDecl{}, Routes: map[string]ast.Expr{}}
	paths, err := filepath.Glob(filepath.Join(root, "internal/transport/http/*.go"))
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(s.Set, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		s.Files = append(s.Files, f)
	}
	cfg := types.Config{Importer: importer.ForCompiler(s.Set, "gc", func(path string) (io.ReadCloser, error) { return os.Open(exports[path]) })}
	s.Package, err = cfg.Check(pkg, s.Set, s.Files, s.Info)
	if err != nil {
		return nil, err
	}
	for _, f := range s.Files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				s.Functions[s.Info.Defs[fn.Name]] = fn
			}
		}
	}
	return s, s.routes()
}
func (s *Source) String(e ast.Expr) string {
	if v := s.Info.Types[e].Value; v != nil && v.Kind() == constant.String {
		return constant.StringVal(v)
	}
	return ""
}
func (s *Source) Object(e ast.Expr) types.Object {
	switch x := e.(type) {
	case *ast.Ident:
		return s.Info.ObjectOf(x)
	case *ast.SelectorExpr:
		return s.Info.ObjectOf(x.Sel)
	}
	return nil
}
func (s *Source) routes() error {
	// Traverse reachable registration functions only. Expand literal ranges
	// and local registration functions, including optional capabilities.
	visited := map[*ast.FuncDecl]bool{}
	var inspect func(ast.Node)
	var failure error
	inspect = func(node ast.Node) {
		if node == nil || failure != nil {
			return
		}
		if f, ok := node.(*ast.FuncDecl); ok {
			if visited[f] {
				return
			}
			visited[f] = true
		}
		values := map[types.Object][]string{}
		local := map[types.Object]*ast.FuncLit{}
		var expand func(ast.Expr) []string
		expand = func(e ast.Expr) []string {
			if v := s.String(e); v != "" {
				return []string{v}
			}
			switch x := e.(type) {
			case *ast.BinaryExpr:
				var list []string
				for _, a := range expand(x.X) {
					for _, b := range expand(x.Y) {
						list = append(list, a+b)
					}
				}
				return list
			case *ast.SelectorExpr:
				return values[s.Object(x.X)]
			}
			return values[s.Object(e)]
		}
		ast.Inspect(node, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.RangeStmt:
				if list, ok := x.X.(*ast.CompositeLit); ok {
					for _, e := range list.Elts {
						if row, ok := e.(*ast.CompositeLit); ok {
							e = row.Elts[0]
						}
						k := s.Object(x.Value)
						values[k] = append(values[k], s.String(e))
					}
				}
			case *ast.AssignStmt:
				if len(x.Lhs) == 1 && len(x.Rhs) == 1 {
					if fn, ok := x.Rhs[0].(*ast.FuncLit); ok {
						local[s.Object(x.Lhs[0])] = fn
						return false
					}
				}
			case *ast.CallExpr:
				obj := s.Object(x.Fun)
				if fn := s.Functions[obj]; fn != nil {
					inspect(fn)
				}
				if fn := local[obj]; fn != nil {
					var params []*ast.Ident
					for _, field := range fn.Type.Params.List {
						params = append(params, field.Names...)
					}
					for i, p := range params {
						if i < len(x.Args) {
							values[s.Object(p)] = expand(x.Args[i])
						}
					}
					ast.Inspect(fn.Body, func(n ast.Node) bool {
						if c, ok := n.(*ast.CallExpr); ok && s.isRoute(c) {
							for _, path := range expand(c.Args[0]) {
								s.Routes[path] = x.Args[len(x.Args)-1]
							}
						}
						return true
					})
				}
				if s.isRoute(x) {
					paths := expand(x.Args[0])
					if len(paths) == 0 {
						failure = fmt.Errorf("unresolved route at %s", s.Set.Position(x.Pos()))
					}
					for _, path := range paths {
						if path == "/" {
							continue
						}
						if prior := s.Routes[path]; prior != nil && path == "GET /api/v1/connectors" {
							continue
						}
						s.Routes[path] = x.Args[1]
					}
				}
			}
			return true
		})
	}
	for _, entry := range []string{"New", "ResetHandler"} {
		inspect(s.Functions[s.Package.Scope().Lookup(entry)])
	}
	return failure
}
func (s *Source) isRoute(c *ast.CallExpr) bool {
	f, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || f.Sel.Name != "HandleFunc" && f.Sel.Name != "Handle" || len(c.Args) != 2 {
		return false
	}
	return s.Info.TypeOf(f.X).String() == "*net/http.ServeMux"
}
func (s *Source) Paths() []string {
	var keys []string
	for key := range s.Routes {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
