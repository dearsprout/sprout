package widgets_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	skillfiles "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// Exercise discovery, versioned reads and creation with default instance permissions.
func TestBundledCardTemplates(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	_, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Text: "画图"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "cards", time.Minute)
	sqltest.Require(t, err)
	items, err := registry.ManagedSkills(skillfiles.Reader{}, sqltest.BundledSkillsDir(t), "")
	sqltest.Require(t, err)
	r := tools.New(s, skill.NewCatalog(items, s), nil, nil, nil, nil)
	call := func(name string, args map[string]string, result any) {
		t.Helper()
		input, err := json.Marshal(args)
		sqltest.Require(t, err)
		reply := sqltest.Invoke(r, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: record.NewID(), Name: name, Arguments: string(input)}})
		sqltest.Require(t, json.Unmarshal([]byte(reply), result))
	}
	var guide struct {
		Version   string
		Resources []string
	}
	call("skill.open", map[string]string{"id": "sprout-widget-design"}, &guide)
	read := func(path string) string {
		t.Helper()
		var out struct{ Body, Version string }
		call("skill.read", map[string]string{"id": "sprout-widget-design", "path": path}, &out)
		if out.Body == "" || out.Version != guide.Version || !slices.Contains(guide.Resources, path) {
			t.Fatalf("unavailable or unversioned card resource %s", path)
		}
		return out.Body
	}
	var catalog []struct {
		ID, Scene, Shape, Path string
		Parts                  []string
	}
	read("references/parts.md")
	sqltest.Require(t, json.Unmarshal([]byte(read("references/catalog.json")), &catalog))
	seen := map[string]bool{}
	for _, item := range catalog {
		if item.ID == "" || seen[item.ID] || item.Scene == "" || item.Shape == "" || item.Path != "templates/"+item.ID+".html" || len(item.Parts) == 0 {
			t.Fatalf("invalid catalog entry %+v", item)
		}
		seen[item.ID] = true
		fragment := read(item.Path)
		if !strings.HasPrefix(fragment, `<article class="sc-card"`) || strings.Contains(fragment, "<script") || strings.Contains(fragment, "<style") {
			t.Fatalf("%s needs the shared stylesheet and a script-free fragment", item.ID)
		}
		for _, class := range item.Parts {
			if !strings.Contains(fragment, class) {
				t.Errorf("%s missing %s", item.ID, class)
			}
		}
		var out struct {
			ID string `json:"widget_id"`
		}
		call(data.CreateHTML, map[string]string{"html": fragment, "fallback_text": item.Scene}, &out)
		got, err := s.Widget(ctx, sid, out.ID)
		sqltest.Require(t, err)
		if got.HTML != fragment {
			t.Errorf("%s changed on creation", item.ID)
		}
	}
	if len(seen) < 49 {
		t.Fatal("incomplete card library")
	}
	for _, path := range guide.Resources {
		if strings.HasSuffix(path, ".html") && !seen[strings.TrimSuffix(strings.TrimPrefix(path, "templates/"), ".html")] {
			t.Errorf("uncatalogued template %s", path)
		}
	}
}
