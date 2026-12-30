package apps_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	files "github.com/dearsprout/sprout/internal/adapters/exec/files"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/apps/builder"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestBuilderSendContinuesLatestRunAndPreservesWorkspace(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	p := buildTurn(t, s, main.ID, "继续修改")
	brief := appsdata.Brief{Kind: "static", Title: "周报", Request: "按周汇总", Materials: "初始材料"}
	id := record.NewID()
	_, err = s.SubmitAppBuild(ctx, p, id, brief, delegation.Policy{}.Prepare)
	sqltest.Require(t, err)
	child := sqltest.ClaimDelegationFixture(t, s, ctx, id)
	root := t.TempDir()
	fs, err := files.Open(root, t.TempDir(), nil)
	sqltest.Require(t, err)
	defer fs.Close()
	service := builder.Service{Files: fs, Assets: fstest.MapFS{"templates/static-base/index.html": {Data: []byte("模板")}}}
	role := &assistantdata.Role{Work: child, Store: s}
	sqltest.Require(t, service.Blueprint(ctx, role))
	path := filepath.Join(root, "apps", id, "index.html")
	sqltest.Require(t, os.WriteFile(path, []byte("本地稿"), 0600))
	b, err := s.LoadAppBuild(ctx, child)
	sqltest.Require(t, err)
	b.StylePreferences = "暖色"
	b.Plan = &appsdata.Plan{Icon: "books"}
	b.AuditFailure = &appsdata.AuditFailure{Count: 3}
	b.Rejections = 3
	b.IncompleteReviews = 3
	b.Diagnostics = json.RawMessage(`{"hint":"审查未完成"}`)
	sqltest.MarkReviewed(&b, sqltest.DynamicTaskFixture)
	sqltest.Require(t, s.SaveAppBuild(ctx, child, b))
	// 模拟旧搭建的 208 轮调用和回执，保留失败现场供 subagent.send 续做。
	var items []agent.Item
	for i := range 208 {
		key := fmt.Sprint(i)
		text := ""
		if i == 206 {
			text = "试过表格，窄屏放不下，决定换列表。"
		}
		items = append(items, agent.Assistant(text, tool.Call{ToolCall: llm.ToolCall{ID: key, Name: "file.write", Arguments: `{"content":"旧源码"}`}, Step: i + 1}), agent.ToolResult(key, i+1, "completed", "旧源码"))
	}
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, child, sqltest.RunFixture{Messages: items, Rounds: 208}))
	sqltest.Require(t, s.Finish(ctx, child, "未发布", appsdata.ReviewIncompleteReason))
	sqltest.Require(t, s.Migrate(ctx))
	_, history, _, err := s.Load(ctx, child.ID)
	sqltest.Require(t, err)
	if len(history) != 416 {
		t.Fatal(len(history))
	}
	for i := range 208 {
		if history[i*2].Calls()[0].Name != "file.write" || history[i*2+1].Text() != "旧源码" {
			t.Fatal(i)
		}
	}
	blocked, err := s.SubmitAppBuild(ctx, p, record.NewID(), brief, delegation.Policy{}.Prepare)
	sqltest.Require(t, err)
	if blocked.ID != id || blocked.Accepted || blocked.State != "failed" || !strings.Contains(blocked.Message, "force_new") {
		t.Fatal(blocked)
	}
	req := record.NewID()
	for range 2 {
		next, err := sendBuild(ctx, s, p, id, req, "从这里继续")
		sqltest.Require(t, err)
		if next.ID != req || next.TaskID() != id || next.PreviousRunID != child.ID {
			t.Fatal("错误运行链")
		}
	}
	next := sqltest.ClaimDelegationFixture(t, s, ctx, req)
	service.Assets = nil
	role = &assistantdata.Role{Work: next, Store: s}
	sqltest.Require(t, service.Blueprint(ctx, role))
	data, err := os.ReadFile(path)
	sqltest.Require(t, err)
	if string(data) != "本地稿" {
		t.Fatal("覆盖旧稿")
	}
	if len(role.Input.History) != 2 || !role.Input.History[0].Quoted || !strings.Contains(role.Input.History[0].Text(), "file.write") || !strings.Contains(role.Input.History[0].Text(), "决定换列表") || !strings.Contains(role.Input.History[0].Text(), "审查未完成") || strings.Contains(role.Input.History[0].Text(), "旧源码") || role.Input.Input[0].Text() != "从这里继续" {
		t.Fatal("续做上下文丢失")
	}
	got, err := s.LoadAppBuild(ctx, next)
	sqltest.Require(t, err)
	if got.ID != id || !got.Ready || got.Plan.Icon != "books" || got.Brief != brief || got.StylePreferences != "暖色" || got.Rejections != 0 || got.IncompleteReviews != 0 || got.AuditFailure != nil || got.ContentReview == nil || got.Reviewed() || !strings.Contains(string(got.Diagnostics), "审查未完成") {
		t.Fatal("原审查状态或计划不正确")
	}
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, next, sqltest.RunFixture{Messages: append(role.Input.History, role.Input.Input...)}))
	sqltest.ExpireDelegationLease(t, s, ctx, next.ID)
	next = sqltest.ClaimDelegationFixture(t, s, ctx, next.ID)
	if next.Resume == nil || len(next.Resume.Items) != 3 {
		t.Fatal("恢复游标")
	}
	sqltest.Require(t, s.CancelWork(ctx, next.ID))
	next2, err := sendBuild(ctx, s, p, id, record.NewID(), "再次继续")
	sqltest.Require(t, err)
	if next2.PreviousRunID != req {
		t.Fatal("未接最新一次")
	}
	replay, err := sendBuild(ctx, s, p, id, req, "从这里继续")
	sqltest.Require(t, err)
	if replay.ID != req {
		t.Fatal("重放开出额外运行")
	}
	coord := multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}
	list, err := coord.List(ctx, p)
	sqltest.Require(t, err)
	if len(list) != 1 || list[0].ID != id || list[0].State != "queued" {
		t.Fatal(list)
	}
	sqltest.Require(t, coord.Close(ctx, p, id))
	stopped, err := s.WorkByID(ctx, main.ID, next2.ID)
	sqltest.Require(t, err)
	if stopped.State != "cancelled" {
		t.Fatal(stopped.State)
	}
	brief.ForceNew = true
	separate, err := s.SubmitAppBuild(ctx, p, record.NewID(), brief, delegation.Policy{}.Prepare)
	sqltest.Require(t, err)
	if !separate.Accepted || separate.ID == id {
		t.Fatal(separate)
	}
}

func TestSendRejectsPublishedBuildAndStaleEdit(t *testing.T) {
	for _, published := range []bool{true, false} {
		s, ctx := sqltest.Database(t)
		main, err := s.EnsurePrimarySession(ctx)
		sqltest.Require(t, err)
		room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "记分"})
		sqltest.Require(t, err)
		_, err = sqltest.SeedDynamicPage(ctx, s, room.ID, sqltest.DynamicTaskFixture)
		sqltest.Require(t, err)
		p := buildTurn(t, s, main.ID, "编辑")
		child, b, source := sqltest.BeginEdit(t, s, ctx, p, appsdata.Brief{Kind: "dynamic", AppID: room.ID, Title: "新名", Request: "编辑"})
		next := buildTurn(t, s, main.ID, "继续")
		want := "已发布"
		if published {
			_, err = s.PublishAppBuild(ctx, child, b, source, appsdata.StaticPage{})
			sqltest.Require(t, err)
			sqltest.Require(t, s.Finish(ctx, child, "成功", ""))
		} else {
			want = "已换版"
			sqltest.Require(t, s.CancelWork(ctx, child.ID))
			source.Title = "已更新"
			_, err = sqltest.SeedDynamicPage(ctx, s, room.ID, source)
			sqltest.Require(t, err)
		}
		if _, err := sendBuild(ctx, s, next, child.ID, record.NewID(), "继续"); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
}
