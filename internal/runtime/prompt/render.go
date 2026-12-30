package prompt

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"
)

type Block struct{ ID, Source, Body, Digest string }
type RenderInput struct {
	Tools             map[string]bool
	Variables         map[string]string
	Principal, Origin string
}
type Dynamic func(context.Context, RenderInput) (string, error)

var variable = regexp.MustCompile(`\{\{([a-zA-Z_][a-zA-Z_0-9.]*)\}\}`)
var idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$`)

func Parse(src fs.FS) (blocks []Block, err error) {
	err = fs.WalkDir(src, ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("invalid link %q", name)
		}
		if e.IsDir() || !strings.HasSuffix(name, ".md") {
			return nil
		}
		id := strings.TrimSuffix(name, ".md")
		body, err := fs.ReadFile(src, name)
		if err != nil {
			return err
		}
		s := string(body)
		if !idPattern.MatchString(id) || !utf8.Valid(body) || len(body) > 256<<10 || strings.TrimSpace(s) == "" || strings.Contains(variable.ReplaceAllString(s, ""), "{{") {
			return fmt.Errorf("invalid prompt %q", id)
		}
		if _, err = FilterTools(s, nil); err != nil {
			return err
		}
		blocks = append(blocks, Block{ID: id, Body: s, Digest: fmt.Sprintf("%x", sha256.Sum256(body))})
		return nil
	})
	return
}
func Render(blocks []Block, in RenderInput) (string, error) {
	var parts []string
	for _, b := range blocks {
		s, err := FilterTools(b.Body, in.Tools)
		if err != nil {
			return "", err
		}
		s = variable.ReplaceAllStringFunc(s, func(token string) string {
			key := token[2 : len(token)-2]
			v, ok := in.Variables[key]
			if !ok {
				err = fmt.Errorf("missing variable %q", key)
			}
			return v
		})
		if err != nil {
			return "", err
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n\n"), nil
}
