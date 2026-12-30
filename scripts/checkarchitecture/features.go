package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Count importing domains, not files or subpackages. Read inactive platform
// files as well, so a host-specific build cannot hide a shared implementation.
func (c *checker) checkFeatureImports(dir string) error {
	consumers := map[string]map[string]bool{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(dir, filepath.Dir(path))
		if err != nil {
			return err
		}
		src := filepath.ToSlash(rel)
		f, err := parser.ParseFile(c.fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if src == "prompts/blocks" && !assetDeclarations(f) {
			c.fail(f.Name, "prompt assets must contain only embedded files")
		}
		for _, im := range f.Imports {
			dep, err := strconv.Unquote(im.Path.Value)
			if err != nil {
				return err
			}
			dst, ok := strings.CutPrefix(dep, internal+"features/")
			if !ok || layer(src) == layer(dst) || contract("features/"+dst) {
				continue
			}
			if consumers[dst] == nil {
				consumers[dst] = map[string]bool{}
			}
			consumers[dst][layer(src)] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	var violations []string
	for dst, users := range consumers {
		if len(users) < 3 {
			continue
		}
		var names []string
		for name := range users {
			names = append(names, name)
		}
		slices.Sort(names)
		violations = append(violations, fmt.Sprintf("features/%s: implementation imported by %d other domains (%s); expose a contract", dst, len(names), strings.Join(names, ", ")))
	}
	slices.Sort(violations)
	c.errors = append(c.errors, violations...)
	return nil
}

func assetDeclarations(f *ast.File) bool {
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok {
			return false
		}
		for _, spec := range g.Specs {
			switch s := spec.(type) {
			case *ast.ImportSpec:
				if s.Path.Value != "\"embed\"" || s.Name != nil {
					return false
				}
			case *ast.ValueSpec:
				if g.Tok != token.VAR || len(s.Values) != 0 || s.Type == nil || types.ExprString(s.Type) != "embed.FS" {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}
