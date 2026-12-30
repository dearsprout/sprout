package common_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestVisibilityBoundary(t *testing.T) {
	// Limit exceptions to individual table references and fail on stale entries.
	allowed := map[string]int{
		"sqlite/common/migrate_59.sql sessions":             1, // copy all source rows
		"sqlite/common/migrate_59.sql work_items":           1,
		"sqlite/common/migrate_59.go work_items":            2, // one-to-one checks
		"sqlite/common/visibility.sql work_items":           1, // owner view
		"sqlite/work/work_inputs.go work_items":             1, // reserved IDs survive deletion
		"sqlite/work/delegation_input.go work_items":        1,
		"sqlite/transaction/work.go work_items":             1, // sequence across all accepted requests
		"sqlite/chat/session_delete.go work_items":          2, // cancel and purge
		"sqlite/work/work_lease.go work_items":              1, // instance shutdown
		"sqlite/work/run_retention.go work_items":           9, // retention includes withdrawn owners
		"sqlite/process/process_tool_replies.go work_items": 1, // process custody
		"sqlite/process/process_receipts.go work_items":     2,
		"sqlite/common/visibility.sql sessions":             2, // active view and reserved ID
		"sqlite/common/visibility.sql messages":             1, // owner projection for active and redacted history
		"sqlite/common/visibility.sql goals":                2, // active view and resurrection guard
		"sqlite/common/visibility.sql feed_posts":           1, // active view
		"sqlite/chat/message_actions.go messages":           1, // repeat deletion
		"sqlite/transaction/session_delete.go sessions":     1, // repeat deletion
		"sqlite/goals/goal_tree.go goals":                   1, // deleted revision
		"sqlite/goals/posting.go goals":                     1, // delayed writes
		"sqlite/feed/feed_management.go feed_posts":         1, // repeat deletion
	}
	read := regexp.MustCompile(`(?i)(\bdelete\s+)?(?:\bfrom|\bjoin)\s+(?:main\.)?["\[]?(sessions|messages|goals|feed_posts|work_items)\b`)
	comma := regexp.MustCompile(`(?i)\bfrom\s+[\w.]+(?:\s+(?:as\s+)?\w+)?\s*,\s*["\[]?(sessions|messages|goals|feed_posts|work_items)\b`)
	root := "../.."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		check := func(s string) {
			s = strings.ReplaceAll(s, string(rune(96)), "")
			for _, m := range read.FindAllStringSubmatch(s, -1) {
				if m[1] == "" {
					allowed[filepath.ToSlash(rel)+" "+strings.ToLower(m[2])]--
				}
			}
			if m := comma.FindString(s); m != "" {
				t.Errorf("%s: %s", rel, m)
			}
		}
		switch filepath.Ext(path) {
		case ".sql":
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			check(string(b))
		case ".go":
			if strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
					v, _ := strconv.Unquote(l.Value)
					check(v)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range allowed {
		if v != 0 {
			t.Errorf("direct read exception balance %s = %d, use an active view", k, v)
		}
	}
}
