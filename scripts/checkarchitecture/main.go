// Command checkarchitecture verifies execution ownership using resolved Go
// symbols. Package aliases, promoted methods and method values retain the
// identity of their declaration, unlike a text search for a call expression.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	root         = "github.com/dearsprout/sprout/"
	internal     = root + "internal/"
	runtimePath  = internal + "runtime/"
	agentPath    = runtimePath + "agent"
	builtinPath  = runtimePath + "engine/builtin"
	dispatchPath = runtimePath + "engine/dispatch"
	rolesPath    = internal + "bootstrap/roles"
)

type pkg struct {
	ImportPath, Dir, Export string
	GoFiles, CgoFiles       []string
}
type checker struct {
	fset                        *token.FileSet
	errors                      []string
	runs, constructors, entries int
}

func main() {
	log.SetFlags(0)
	cmd := exec.Command("go", "list", "-deps", "-export", "-json=ImportPath,Dir,Export,GoFiles,CgoFiles", "./...")
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	if err != nil {
		log.Fatal(err)
	}
	exports := map[string]string{}
	var pkgs []pkg
	dec := json.NewDecoder(bytes.NewReader(b))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			log.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, root) {
			pkgs = append(pkgs, p)
		}
	}
	c := checker{fset: token.NewFileSet()}
	if err := c.checkFeatureImports("internal/features"); err != nil {
		log.Fatal(err)
	}
	imp := importer.ForCompiler(c.fset, "gc", func(path string) (io.ReadCloser, error) { return os.Open(exports[path]) })
	for _, p := range pkgs {
		var files []*ast.File
		for _, name := range append(p.GoFiles, p.CgoFiles...) {
			f, err := parser.ParseFile(c.fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				log.Fatal(err)
			}
			files = append(files, f)
		}
		if err := c.check(p.ImportPath, files, imp); err != nil {
			log.Fatal(err)
		}
	}
	if c.constructors != 1 {
		c.errors = append(c.errors, fmt.Sprintf("expected one bootstrap builtin.NewRunner construction, found %d", c.constructors))
	}
	if c.runs != 1 {
		c.errors = append(c.errors, fmt.Sprintf("expected one dispatch Engine.Run call, found %d", c.runs))
	}
	if c.entries != 1 {
		c.errors = append(c.errors, fmt.Sprintf("expected one bootstrap/roles dispatch.Entry binding, found %d", c.entries))
	}
	if len(c.errors) > 0 {
		log.Fatal(strings.Join(c.errors, "\n"))
	}
	fmt.Printf("Checked %d production packages, %d dispatch Engine.Run call.\n", len(pkgs), c.runs)
}

func (c *checker) fail(n ast.Node, msg string) {
	c.errors = append(c.errors, fmt.Sprintf("%s: %s", c.fset.Position(n.Pos()), msg))
}

// Only these named declaration slots may hold function types. RunInput
// never qualifies, even through a named alias or a nested container.
var slots = map[string]string{
	"Agent.Dynamic":       runtimePath + "prompt.Dynamic",
	"Agent.Compact":       agentPath + ".Compactor",
	"Agent.Authorize":     runtimePath + "tool.Authorizer",
	"Agent.ReviewInput":   agentPath + ".InputReviewer",
	"Agent.ReviewOutput":  agentPath + ".OutputReviewer",
	"OutputSpec.Validate": agentPath + ".Validator",
	"FinalPolicy.Project": agentPath + ".Projector",
}

func identity(t types.Type) string {
	if t == nil {
		return ""
	}
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		return identity(p.Elem())
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return ""
	}
	return n.Obj().Pkg().Path() + "." + n.Obj().Name()
}

func invalid(t types.Type, slot string, data bool, seen map[types.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	next := func(elem types.Type) bool { return invalid(elem, slot, data, seen) }
	switch u := t.Underlying().(type) {
	case *types.Signature:
		return data || slots[slot] == "" || slots[slot] != identity(t)
	case *types.Chan, *types.Interface:
		return data
	case *types.Pointer:
		return next(u.Elem())
	case *types.Slice:
		return next(u.Elem())
	case *types.Array:
		return next(u.Elem())
	case *types.Map:
		return next(u.Key()) || next(u.Elem())
	case *types.Struct:
		// External services (a model client, registry or hook) own their internals.
		// A RunInput must be composed entirely of data even across packages.
		name := identity(t)
		switch name {
		case runtimePath + "llm.Client", runtimePath + "tool.Registry", runtimePath + "tool.Executor", runtimePath + "hook.Hook":
			return data
		}
		if name == "time.Time" {
			return false
		}
		for i := 0; i < u.NumFields(); i++ {
			f := u.Field(i)
			if invalid(f.Type(), strings.TrimPrefix(name, agentPath+".")+"."+f.Name(), data, seen) {
				return true
			}
		}
	}
	return false
}
func has(tuple *types.Tuple, want string) bool {
	for i := 0; i < tuple.Len(); i++ {
		if identity(tuple.At(i).Type()) == want {
			return true
		}
	}
	return false
}

func (c *checker) check(path string, files []*ast.File, imp types.Importer) error {
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Types: map[ast.Expr]types.TypeAndValue{}}
	cfg := types.Config{Importer: imp, FakeImportC: true}
	_, err := cfg.Check(path, c.fset, files, info)
	if err != nil {
		return err
	}
	feature := strings.HasPrefix(path, internal+"features/")
	for _, f := range files {
		c.boundaries(path, f, info)
		if f.Name.Name == "turn" {
			c.fail(f.Name, "retired package turn")
		}
		var owner *ast.FuncDecl
		inEntry := func(n ast.Node) bool {
			return owner != nil && owner.Name.Name == "Entry" && owner.Recv == nil && n.End() <= owner.End()
		}
		direct := map[ast.Expr]bool{}
		ast.Inspect(f, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.FuncDecl:
				owner = n
			case *ast.TypeSpec:
				if !n.Name.IsExported() {
					break
				}
				name := n.Name.Name
				if name == "Binding" || name == "Stages" || name == "Drive" {
					c.fail(n, "retired execution type "+name)
				}
				if under(path, agentPath) || under(path, builtinPath) {
					t := info.Defs[n.Name].Type()
					st, ok := t.Underlying().(*types.Struct)
					if name == "RunInput" && !ok {
						c.fail(n, "RunInput must be a data struct")
					}
					if ok {
						for i := 0; i < st.NumFields(); i++ {
							field := st.Field(i)
							slot := name + "." + field.Name()
							if invalid(field.Type(), slot, name == "RunInput", map[types.Type]bool{}) {
								c.fail(n, "executable field outside declaration whitelist: "+slot)
							}
						}
					}
				}
			case *ast.CompositeLit:
				if feature && identity(info.TypeOf(n)) == runtimePath+"llm.Request" {
					c.fail(n, "provider request assembly belongs to Runner")
				}
			case *ast.CallExpr:
				direct[n.Fun] = true
				if !feature {
					break
				}
				t := info.TypeOf(n.Fun)
				if t == nil {
					break
				}
				sig, ok := t.Underlying().(*types.Signature)
				if !ok {
					break
				}
				if has(sig.Params(), runtimePath+"llm.Request") && has(sig.Results(), runtimePath+"llm.Response") {
					c.fail(n, "direct provider invocation in feature")
				}
				if identity(t) == runtimePath+"tool.Handler" || has(sig.Params(), runtimePath+"tool.Action") && has(sig.Results(), runtimePath+"tool.Result") {
					c.fail(n, "direct tool handler invocation")
				}
			case *ast.Ident:
				fn, ok := info.Uses[n].(*types.Func)
				if !ok || fn.Pkg() == nil {
					break
				}
				if fn.Pkg().Path() == builtinPath && fn.Name() == "NewRunner" {
					c.constructors++
					if path != internal+"bootstrap" {
						c.fail(n, "runner construction belongs to bootstrap")
					}
				}
				if fn.Pkg().Path() == dispatchPath && fn.Name() == "Entry" {
					c.entries++
					if path != rolesPath || !inEntry(n) {
						c.fail(n, "dispatch.Entry must be bound by bootstrap/roles.Entry")
					}
				}
			case *ast.SelectorExpr:
				sel := info.Selections[n]
				if sel == nil {
					break
				}
				fn, ok := sel.Obj().(*types.Func)
				if !ok {
					break
				}
				sig := fn.Type().(*types.Signature)
				recv := identity(sig.Recv().Type())
				switch fn.Name() {
				case "Run":
					if recv == builtinPath+".Runner" || recv == agentPath+".Engine" || has(sig.Params(), agentPath+".RunInput") {
						if path != dispatchPath || recv != agentPath+".Engine" || !inEntry(n) || !direct[n] {
							c.fail(n, "only dispatch.Entry may call agent.Engine.Run directly")
						}
						c.runs++
					}
				case "Complete", "Stream":
					if feature && (has(sig.Params(), runtimePath+"llm.Request") || strings.HasPrefix(recv, runtimePath+"llm.")) {
						c.fail(n, "direct provider method in feature")
					}
				case "Batch", "Execute":
					if feature && (recv == runtimePath+"tool.Executor" || has(sig.Params(), runtimePath+"tool.Chain")) {
						c.fail(n, "tool execution belongs to Runner")
					}
				}
			}
			return true
		})
	}
	return nil
}
