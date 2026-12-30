package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

type fixtures map[string]*types.Package

func (f fixtures) Import(path string) (*types.Package, error) { return f[path], nil }

func TestStructuralBoundaries(t *testing.T) {
	fs := token.NewFileSet()
	deps := fixtures{}
	add := func(name, src string) {
		path := runtimePath + name
		f, err := parser.ParseFile(fs, name+".go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		p, err := (&types.Config{Importer: deps}).Check(path, fs, []*ast.File{f}, nil)
		if err != nil {
			t.Fatal(err)
		}
		deps[path] = p
	}
	add("agent", "package agent; type RunInput struct{};type Engine interface{Run(RunInput)}")
	add("engine/dispatch", "package dispatch; func Entry(){}")
	add("engine/builtin", `package builtin; import a "`+agentPath+`";type Runner struct{};func(*Runner)Run(a.RunInput){}; func NewRunner()*Runner{return &Runner{}}`)
	add("llm", "package llm;type Request struct{};type Provider interface{ Complete(Request); Stream(Request) }")
	add("tool", "package tool;type Action struct{};type Result struct{};type Handler func(Action)Result;type Executor struct{};func(Executor)Batch(){}")
	for _, tc := range []struct{ name, path, body, want string }{
		{"nonstruct input", agentPath, "type RunInput func()", "data struct"},
		{"renamed request", internal + "features/x", `import remote "` + runtimePath + `llm";type request = remote.Request;var _=request{}`, "request assembly"},
		{"dispatch", dispatchPath, `import a "` + agentPath + `";func Entry(e a.Engine){e.Run(a.RunInput{})}`, ""},
		{"wrong dispatch function", dispatchPath, `import a "` + agentPath + `";func bypass(e a.Engine){e.Run(a.RunInput{})}`, "Engine.Run"},
		{"bootstrap bypass", rolesPath, `import a "` + agentPath + `";func Entry(e a.Engine){e.Run(a.RunInput{})}`, "Engine.Run"},
		{"role entry", rolesPath, `import d "` + dispatchPath + `";func Entry(){d.Entry()}`, ""},
		{"bypass roles", internal + "bootstrap", `import d "` + dispatchPath + `";func Entry(){d.Entry()}`, "bootstrap/roles.Entry"},
		{"direct runner", internal + "bootstrap", `import a "` + agentPath + `";import b "` + builtinPath + `";func Entry(r *b.Runner){r.Run(a.RunInput{})}`, "Engine.Run"},
		{"constructor outside bootstrap", internal + "bootstrap/roles", `import b "` + builtinPath + `";var _=b.NewRunner()`, "construction belongs"},
		{"nested callable", agentPath, "type fn func();type hidden struct{do []fn};type RunInput struct{ inner map[string]*hidden }", "RunInput.inner"},
		{"renamed callback", agentPath, "type callback = func();type Control struct{ fn callback }", "Control.fn"},
		{"opaque input", agentPath, "type RunInput struct{ Metadata any }", "RunInput.Metadata"},
		{"forbidden type", internal + "features/x", "type Binding = int", "retired execution"},
		{"borrow method", internal + "features/x", `import a "` + agentPath + `";type E struct{a.Engine};func f(e E){_=e.Run}`, "Engine.Run"},
		{"provider alias", internal + "features/x", `import remote "` + runtimePath + `llm";type local=remote.Provider;func f(p local){_=p.Stream}`, "provider method"},
		{"tool handler", internal + "features/x", `import t "` + runtimePath + `tool";func f(x t.Handler){fn:=x;fn(t.Action{})}`, "handler invocation"},
		{"executor alias", internal + "features/x", `import other "` + runtimePath + `tool";func f(e other.Executor){e.Batch()}`, "execution belongs"},
		{"unrelated methods", internal + "features/x", "type Worker struct{}; func(Worker)Run(){};func(Worker)Complete(){};func f(w Worker){w.Run();w.Complete()}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parser.ParseFile(fs, "fixture.go", "package fixture;"+tc.body, 0)
			if err != nil {
				t.Fatal(err)
			}
			c := checker{fset: fs}
			if err = c.check(tc.path, []*ast.File{f}, deps); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(c.errors) != 0 || !strings.Contains(strings.Join(c.errors, "\n"), tc.want) {
				t.Fatalf("got %v, expected %q", c.errors, tc.want)
			}
		})
	}
}
