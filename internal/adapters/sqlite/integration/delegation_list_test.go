package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDelegationListLimitsHistoryBeforeReturningLongReports(t *testing.T) {
	s, ctx := sqltest.Database(t)
	other, room := delegationFork(t, s, ctx)
	turn := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "查资料"})
	feed := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Kind: "feed", Text: "编发"})
	caller := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "进度如何"})
	registry := toolspkg.New(s, nil, nil, nil, nil, nil)
	query := func(w workdata.Work, args string) string {
		return sqltest.Invoke(registry, ctx, w, rttool.Call{ToolCall: llm.ToolCall{ID: "lookup", Name: "subagent.list", Arguments: args}})
	}

	brief := strings.Repeat("请查阅公开资料，逐一核对并注明来源。", 300)
	summary := strings.Repeat("汉", 199) + "🌱"
	report := `{"summary":"` + summary + brief + `","urls":["https://example.org/private"],"internalKey":"hidden"}`
	base := time.Now().UTC().Add(-time.Hour)
	var ids []string
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for i := range 30 {
			parent, role, title := turn, "", fmt.Sprintf("核对资料 %d", i)
			if i >= 13 {
				parent, role, title = feed, workdata.DelegationBrowser, "资讯后台调研"
			}
			id := recorderr.NewID()
			ids = append(ids, id)
			in := workdata.Submission{ID: id, SessionID: room.ID, Kind: "subagent", Text: brief, ParentID: parent.ID, DelegationRecipientID: parent.ID, DelegationDepth: 1, DelegationRole: role, DelegationTitle: title, BackgroundSilent: i >= 14, InheritedSources: `["https://example.org/private"]`}
			var child workdata.Work
			if err := transaction.Submit(ctx, tx, in, &child); err != nil {
				return err
			}
			// The oldest task is running. Finish the others in reverse creation order.
			if i == 0 {
				if _, err := tx.ExecContext(ctx, "UPDATE work_items SET status='running',phase='execute' WHERE work_id=?", id); err != nil {
					return err
				}
				continue
			}
			result := report
			if i == 2 {
				result = "第一段第一行\r\n第一段第二行\r\n  \r\n不应出现" + brief
			}
			at := common.TimeBind(base.Add(time.Duration(60-i) * time.Second))
			if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='completed',phase='terminal',terminal_detail=?2,terminalized_at=?3,updated_at=?3,created_at=?4 WHERE work_id=?1`, id, result, at, common.TimeBind(base.Add(time.Duration(i)*time.Second))); err != nil {
				return err
			}
		}
		return nil
	}))
	raw := query(caller, "{}")
	var entries []multiagent.TaskSummary
	sqltest.Require(t, json.Unmarshal([]byte(raw), &entries))
	t.Logf("30 tasks (17 Feed), list %d characters, %d bytes", utf8.RuneCountInString(raw), len(raw))
	if len(entries) != 11 || !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > 8000 {
		t.Fatalf("unexpected entries/size: %d/%d", len(entries), len(raw))
	}
	for i, entry := range entries {
		if entry.ID != ids[i] || entry.Title != fmt.Sprintf("核对资料 %d", i) || entry.Kind != "subagent" || entry.CreatedAt.IsZero() || entry.UpdatedAt.Before(entry.CreatedAt) {
			t.Fatal(i, entry)
		}
		if i == 0 {
			if entry.State != "running" || entry.Summary != "" || entry.FinishedAt != nil {
				t.Fatal(entry)
			}
			continue
		}
		want := summary
		if i == 2 {
			want = "第一段第一行\r\n第一段第二行"
		}
		if entry.Summary != want || entry.State != "completed" || entry.FinishedAt == nil || !entry.FinishedAt.Equal(entry.UpdatedAt) {
			t.Fatal(i, entry)
		}
	}
	for _, forbidden := range []string{`"text"`, `"result"`, `"sessionId"`, "urls", "internalKey", "example.org", "资讯后台", "不应出现", "inherited", "approvalId"} {
		if strings.Contains(raw, forbidden) {
			t.Fatal("private field in list", forbidden)
		}
	}
	lookup := func(w workdata.Work, id string) string { return query(w, `{"id":"`+id+`"}`) }
	// A detail outside the ten-result window is still accessible in another turn.
	var detail multiagent.TaskDetail
	sqltest.Require(t, json.Unmarshal([]byte(lookup(caller, ids[12])), &detail))
	if detail.ID != ids[12] || detail.Text != brief || detail.Result != report {
		t.Fatal("detail lost content")
	}
	foreign := caller
	foreign.SessionID = other.ID
	missing := lookup(caller, "missing")
	if !strings.Contains(missing, "not found") || query(foreign, "{}") != "[]" {
		t.Fatal("invalid scope or missing receipt", missing)
	}
	for _, got := range []string{lookup(caller, ids[13]), lookup(caller, ids[14]), lookup(foreign, ids[1]), lookup(caller, turn.ID), lookup(caller, " ")} {
		if got != missing {
			t.Fatal("foreign or invisible work distinguishable from missing work")
		}
	}
}

func TestDelegationListOwnedChildrenAndActivity(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, room := delegationFork(t, s, ctx)
	root := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "安排任务"}).ID)
	spawn := func(parent workdata.Work, title string) workdata.Work {
		t.Helper()
		child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: room.ID, ParentID: parent.ID, Kind: "subagent", DelegationTitle: title, Text: strings.Repeat("查阅原始资料", 30)})
		sqltest.Require(t, err)
		return child
	}
	first := sqltest.ClaimDelegationFixture(t, s, ctx, spawn(root, "甲组").ID)
	second := spawn(root, "乙组")
	leaf := spawn(first, "核对报告")
	updated := spawn(root, "查阅原始资料")
	done := sqltest.ClaimDelegationFixture(t, s, ctx, spawn(root, "资料归档").ID)
	sqltest.Require(t, s.Finish(ctx, done, "存档结果", ""))
	_, err := s.Pool.ExecContext(ctx, `UPDATE work_items SET phase='waiting_delegation' WHERE work_id=?`, first.ID)
	sqltest.Require(t, err)
	// A real checkpoint and a private follow-up each advance last activity.
	cp, err := json.Marshal(sqltest.RunFixture{Version: 1, System: "test"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, first, cp))
	var checkpoint time.Time
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT updated_at FROM restart_checkpoints WHERE work_id=?", first.ID).Scan(common.TimeInto(&checkpoint)))
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET updated_at=created_at WHERE work_id=?", first.ID)
	sqltest.Require(t, err)
	_, err = sqltest.DelegationInput(s, ctx, root, updated.ID, recorderr.NewID(), "补充说明")
	sqltest.Require(t, err)
	var accepted time.Time
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT accepted_at FROM work_inputs WHERE work_id=?", updated.ID).Scan(common.TimeInto(&accepted)))
	// More than the old total limit of 30, all still active.
	for range 31 {
		spawn(root, "其他排队工作")
	}
	registry := toolspkg.New(s, nil, nil, nil, nil, nil)
	query := func(w workdata.Work, args string) string {
		return sqltest.Invoke(registry, ctx, w, rttool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "subagent.list", Arguments: args}})
	}
	list := func(w workdata.Work) map[string]multiagent.TaskSummary {
		raw := query(w, "{}")
		var entries []multiagent.TaskSummary
		sqltest.Require(t, json.Unmarshal([]byte(raw), &entries))
		byID := map[string]multiagent.TaskSummary{}
		for _, entry := range entries {
			byID[entry.ID] = entry
		}
		return byID
	}
	all := list(root)
	if !all[first.ID].UpdatedAt.Equal(checkpoint) || !all[updated.ID].UpdatedAt.Equal(accepted) {
		t.Fatal("last activity must include committed work and inputs, excluding lease heartbeats", all[first.ID], all[updated.ID])
	}
	if len(all) != 35 || all[updated.ID].Title != "查阅原始资料" || all[first.ID].State != "waiting_delegation" || all[second.ID].State != "queued" || all[leaf.ID].ID != "" || all[done.ID].Title != "资料归档" {
		t.Fatalf("visibility or status: %d %v %v %v", len(all), all[first.ID], all[second.ID], all[updated.ID])
	}
	if got := list(first); len(got) != 1 || got[leaf.ID].Title != "核对报告" || len(list(second)) != 0 {
		t.Fatal(got)
	}
	detail := `{"id":"` + leaf.ID + `"}`
	missing := query(root, `{"id":"missing"}`)
	if query(root, detail) != missing || query(second, detail) != missing || !strings.Contains(query(first, detail), leaf.Text) || !strings.Contains(query(root, `{"id":"`+done.ID+`"}`), "存档结果") {
		t.Fatal("detail scope or completed task read")
	}
	sqltest.Require(t, s.ProjectPendingActivities(ctx))
	var title string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT presentation_json->>'section_title' FROM activity_sections WHERE work_id=?`, updated.ID).Scan(&title))
	if !strings.HasPrefix(title, "子任务 ") || !strings.Contains(title, " · 查阅原始资料") {
		t.Fatal(title)
	}
}
