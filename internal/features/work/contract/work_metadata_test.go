package contract

import (
	"encoding/json"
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

func TestWorkKindCatalog(t *testing.T) {
	seen := map[string]bool{}
	for m := range Kinds() {
		if m.Kind == "" || m.Stored == "" || seen[m.Kind] || seen[m.Stored] || MetadataForWork(m.Kind) != m || MetadataForWork(m.Stored) != m {
			t.Fatalf("invalid work kind %+v", m)
		}
		seen[m.Kind], seen[m.Stored] = true, true
	}
	if MetadataForWork("unknown").Kind != "" {
		t.Fatal("unknown work inherited a policy")
	}
	wire := MetadataForWork("feed_continuation")
	if wire.Kind != KindFeedWire || !wire.BackgroundSilent || wire.ClaimOrder != -1 {
		t.Fatal(wire)
	}
	feed, mail := MetadataForWork(KindFeed), MetadataForWork(KindMailbox)
	if feed.QuietEvents || feed.Hidden || !feed.BackgroundSilent || !mail.QuietEvents || mail.Hidden || mail.BackgroundSilent {
		t.Fatal(feed, mail)
	}
	if !MetadataForWork(KindGoalBookkeeping).BlocksSessionReview || MetadataForWork(KindOnboardingTour).BlocksProactivity {
		t.Fatal("review scopes changed")
	}
}

func TestPrivateBindingsStayOffWire(t *testing.T) {
	w := Work{Submission: Submission{ID: "id", SessionID: "s", Kind: KindChat, Text: "t", DeviceBinding: DeviceBinding{"v", "i"}, BrowserBinding: BrowserBinding{"w", "context"}}}
	w.CommandCreator = "private"
	w.WatcherEvidence = json.RawMessage(`{"private":true}`)
	w.BrowserImageModel = "private"
	for _, v := range []any{w.Submission, w} {
		b, err := json.Marshal(v)
		if err != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), "Binding") || strings.Contains(string(b), "WindowID") || strings.Contains(string(b), "CallID") || strings.Contains(string(b), "InstallationID") {
			t.Fatalf("%s %v", b, err)
		}
	}
	if b, _ := json.Marshal(w.Submission); string(b) != `{"id":"id","sessionId":"s","kind":"chat","text":"t"}` {
		t.Fatal(string(b))
	}
}

// Scan production admission literals and decisions. Role maps are separate:
// one chat kind can run under several model roles.
func TestWorkKindDecisions(t *testing.T) {
	lists := regexp.MustCompile(`(?i)\bkind\s+(?:not\s+)?in\s*\(([^)]+)\)`)
	order := regexp.MustCompile(`(?i)\bcase\s+(?:\w+\.)?kind\s+when\s+'(\w+)'`)
	checkSQL := func(file, src string) {
		if match := order.FindStringSubmatch(src); match != nil && MetadataForWork(match[1]).Kind != "" {
			t.Errorf("%s: use the catalog for work ordering", file)
		}
		for _, m := range lists.FindAllStringSubmatch(src, -1) {
			count := 0
			for _, part := range strings.Split(m[1], ",") {
				if MetadataForWork(strings.Trim(strings.TrimSpace(part), "'")).Kind != "" {
					count++
				}
			}
			if count > 1 {
				t.Errorf("%s: use catalog for %s", file, m[0])
			}
		}
	}
	literal := func(e ast.Expr) string {
		if v, ok := e.(*ast.BasicLit); ok && v.Kind == token.STRING {
			s, _ := strconv.Unquote(v.Value)
			return s
		}
		return ""
	}
	comparison := func(e ast.Expr) string {
		b, ok := e.(*ast.BinaryExpr)
		if !ok || b.Op != token.EQL && b.Op != token.NEQ {
			return ""
		}
		v, ok := b.X.(*ast.SelectorExpr)
		if !ok || v.Sel.Name != "Kind" {
			return ""
		}
		id, ok := v.X.(*ast.Ident)
		if !ok {
			return ""
		}
		if MetadataForWork(literal(b.Y)).Kind != "" {
			return id.Name
		}
		if name, ok := b.Y.(*ast.SelectorExpr); ok && (strings.HasSuffix(name.Sel.Name, "WorkKind") || strings.HasPrefix(name.Sel.Name, "Kind")) {
			return id.Name
		}
		return ""
	}
	err := filepath.WalkDir("../../..", func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(file, "_test.go") || strings.HasPrefix(d.Name(), "migrate_") {
			return nil
		}
		if filepath.Ext(file) == ".sql" {
			b, err := os.ReadFile(file)
			checkSQL(file, string(b))
			return err
		}
		if filepath.Ext(file) != ".go" {
			return nil
		}
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, file, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				checkSQL(file, literal(x))
			case *ast.SwitchStmt:
				if tag, ok := x.Tag.(*ast.SelectorExpr); ok && tag.Sel.Name == "Kind" {
					for _, clause := range x.Body.List {
						count := 0
						for _, value := range clause.(*ast.CaseClause).List {
							if MetadataForWork(literal(value)).Kind != "" {
								t.Errorf("%s: use the registered work kind constant", fs.Position(value.Pos()))
							}
							if name, ok := value.(*ast.SelectorExpr); ok && (strings.HasPrefix(name.Sel.Name, "Kind") || strings.HasSuffix(name.Sel.Name, "WorkKind")) {
								count++
							}
						}
						if count > 1 {
							t.Errorf("%s: use a kind property", fs.Position(clause.Pos()))
						}
					}
				}
			case *ast.CompositeLit:
				typ, ok := x.Type.(*ast.SelectorExpr)
				if !ok || typ.Sel.Name != "Submission" {
					break
				}
				for _, item := range x.Elts {
					kv, ok := item.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					key, ok := kv.Key.(*ast.Ident)
					if !ok || key.Name != "Kind" {
						continue
					}
					if kind := literal(kv.Value); kind != "" && MetadataForWork(kind).Kind != kind {
						t.Errorf("%s: unregistered %q", fs.Position(kv.Pos()), kind)
					} else if kind != "" {
						t.Errorf("%s: use the registered work kind constant", fs.Position(kv.Pos()))
					}
				}
			case *ast.BinaryExpr:
				if x.Op == token.EQL || x.Op == token.NEQ {
					if field, ok := x.X.(*ast.SelectorExpr); ok && field.Sel.Name == "Kind" && MetadataForWork(literal(x.Y)).Kind != "" {
						t.Errorf("%s: use the registered work kind constant", fs.Position(x.Pos()))
					}
				}
				if x.Op == token.LOR || x.Op == token.LAND {
					if id := comparison(x.X); id != "" && id == comparison(x.Y) {
						t.Errorf("%s: use a kind property", fs.Position(x.Pos()))
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
