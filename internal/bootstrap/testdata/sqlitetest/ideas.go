package sqlitetest

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/features/apps"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TypedIdeaFixture(t *testing.T, kind string) ideasdata.Proposal {
	t.Helper()
	p := PersonalizedFixture()
	p.Key = kind
	p.Sections = nil
	p.Detail.Title = "我的本地工具"
	p.Detail.Items = p.Detail.Items[:1]
	p.Build = &ideasdata.BuildSpec{Version: 1, Kind: kind}
	switch kind {
	case ideas.StaticBuild:
		p.Detail.Items = append(p.Detail.Items, ideasdata.Item{ID: "checklist", Title: "卡片二", Summary: "第二张本地卡片", Selectable: true})
		p.Build.Materials = map[string]string{"compare": "未选中的卡片 排除这项", "checklist": "选择的卡片 保留这项"}
	case ideas.DynamicBuild:
		p.Build.Materials = map[string]string{"compare": "记录待办条目，支持新增、查看和标记完成。"}
	}
	return p
}

func PersonalizedFixture() ideasdata.Proposal {
	return ideasdata.Proposal{Key: "weekend-comparison", Detail: ideasdata.Detail{
		Summary: ideasdata.Summary{Category: "生活规划", Title: "周末方案对比", Summary: "根据对话准备的安排草稿。", Kind: chatdata.SessionApp},
		Preview: ideasdata.Preview{Title: "打开可编辑文档", Description: "已准备方案对比和待确认清单。"},
		Items:   []ideasdata.Item{{ID: "compare", Title: "方案对比", Summary: "比较两种安排。", Selectable: true}, {ID: "checklist", Title: "待确认清单", Summary: "需要自己确认的事项。", Selectable: true}},
	}, Sections: map[string]string{"compare": "| 方案 | 特点 |\n| --- | --- |\n| 公园 | 户外 |", "checklist": "- [ ] 查看天气\n- [ ] 确认时间"}, EvidenceMessageIDs: []string{"source-message"}}
}

func CompletionIdeaFixture(t *testing.T, kind string) (*sqlite.Store, string, string, ideasdata.ExecuteInput) {
	t.Helper()
	s, ctx := Database(t)
	owner, err := s.EnsurePrimarySession(ctx)
	Require(t, err)
	proposal := PersonalizedFixture()
	if kind != "markdown" {
		proposal = TypedIdeaFixture(t, kind)
	}
	Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, owner.ID, []ideasdata.Proposal{proposal}, time.Now())
	}))
	input := ideasdata.ExecuteInput{SessionID: owner.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	if kind == "markdown" || kind == ideas.StaticBuild {
		input.Mode = ideasdata.SelectedItems
		input.ItemIDs = []string{"checklist"}
	}
	return s, owner.ID, ideasstore.PersonalizedIdeaID(owner.ID, proposal.Key), input
}

func SameCompletionExecution(a, b ideasdata.Execution) bool {
	first, e1 := json.Marshal(a)
	second, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && bytes.Equal(first, second)
}

// TryPublishIdea substitutes only the reviewed output of the private builder.
func TryPublishIdea(t *testing.T, s *sqlite.Store, ctx context.Context, child workdata.Work) (appsdata.Build, error) {
	t.Helper()
	b, err := s.LoadAppBuild(ctx, child)
	Require(t, err)
	if !b.FromIdea || b.Brief.Materials == "" {
		t.Fatal("missing idea materials")
	}
	b.Ready = true
	b.Plan = &appsdata.Plan{Icon: "open_book"}
	src := dynamicdata.Source{Title: b.Brief.Title}
	var page appsdata.StaticPage
	if b.Brief.Kind == "static" {
		src.HTML = `<!doctype html><html lang="zh-CN"><head></head><body><main class="sp-page">` + html.EscapeString(b.Brief.Materials) + `</main></body></html>`
		page, err = apps.BuildStaticHTML(ctx, b.ID, src.Title, src.HTML)
		Require(t, err)
	} else {
		template := "progress"
		if strings.Contains(b.Brief.Materials, "templates/reading/") {
			template = "reading"
		}
		read := func(file string) string {
			data, err := os.ReadFile(filepath.Join(BundledSkillsDir(t), "sprout-app-building/templates", template, file))
			Require(t, err)
			return string(data)
		}
		src.HTML, src.Program = read("index.html"), read("server.js")
		if template == "reading" {
			src.InitialState = json.RawMessage(read("state.json"))
		}
	}
	MarkReviewed(&b, src)
	Require(t, s.SaveAppBuild(ctx, child, b))
	return s.PublishAppBuild(ctx, child, b, src, page)
}

func ReadIdeaFixture(s *sqlite.Store, ctx context.Context, ideaID, sessionID, id string) (ideasdata.Execution, error) {
	item, err := transaction.ScanIdeaExecution(s.Pool.QueryRowContext(ctx, transaction.IdeaExecutionSelect+` WHERE x.idea_id=? AND x.session_id=? AND x.execution_id=?`, ideaID, sessionID, id))
	return item, transaction.Missing(err)
}

func CompleteIdeaBuild(t *testing.T, s *sqlite.Store, ctx context.Context, e ideasdata.Execution) ideasdata.Execution {
	t.Helper()
	if e.Status != ideasdata.Building {
		return e
	}
	child, err := s.Claim(ctx, "idea-builder", time.Minute)
	Require(t, err)
	b, err := TryPublishIdea(t, s, ctx, child)
	Require(t, err)
	if b.ID != e.ID {
		t.Fatal("wrong execution")
	}
	FinishBuild(t, s, ctx, child, b)
	out, err := ReadIdeaFixture(s, ctx, e.IdeaID, e.SessionID, e.ID)
	Require(t, err)
	if out.Status != ideasdata.Completed || out.App.ID != b.Published {
		t.Fatal("publication and execution diverged")
	}
	return out
}
