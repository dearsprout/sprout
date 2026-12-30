package integration_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestDelegationResumeConcurrentSendAndAuthorization(t *testing.T) {
	for _, state := range []string{"completed", "failed", "cancelled", "builder"} {
		t.Run(state, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			main, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			parent := func(text string) workdata.Work {
				w := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: main.ID, Text: text})
				return sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
			}
			old := parent("原始请求 https://example.org/old")
			coord := multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}
			id := record.NewID()
			if state == "builder" {
				_, err = s.SubmitAppBuild(ctx, old, id, appsdata.Brief{Title: "日历", Kind: "static", Request: "做日历"}, delegation.Policy{}.Prepare)
			} else {
				_, err = coord.Spawn(ctx, old, workdata.Submission{ID: id, ParentID: old.ID, Kind: "subagent", SessionID: main.ID, Text: "日历任务", DelegationTitle: "日历"})
			}
			sqltest.Require(t, err)
			child := sqltest.ClaimDelegationFixture(t, s, ctx, id)
			sqltest.Require(t, s.Finish(ctx, old, "开始", ""))
			current := parent("本轮请求 https://example.org/new")
			sqltest.Require(t, sqltest.RecordTrace(s, ctx, child, sqltest.RunFixture{Messages: []agent.Item{agent.Text("user", child.Text), agent.Assistant("选择周视图，月视图太挤")}, Rounds: 1}))
			switch state {
			case "cancelled", "builder":
				sqltest.Require(t, s.CancelWork(ctx, id))
			case "completed":
				sqltest.Require(t, s.Finish(ctx, child, "做完日历", ""))
			case "failed":
				sqltest.Require(t, s.Finish(ctx, child, "", "interrupted"))
			}
			// A later conversation may resume this task by its original ID.
			_, err = s.PruneRunItems(ctx, time.Now().Add(31*24*time.Hour))
			sqltest.Require(t, err)
			var wg sync.WaitGroup
			var replies [2]workdata.Work
			var errs [2]error
			ids := [2]string{record.NewID(), record.NewID()}
			for i := range 2 {
				wg.Go(func() { replies[i], errs[i] = coord.Send(ctx, current, id, ids[i], "接着做") })
			}
			wg.Wait()
			for i, r := range replies {
				sqltest.Require(t, errs[i])
				if r.TaskID() != id || r.ID != replies[0].ID || r.PreviousRunID != id || r.DelegationRecipientID != current.ID || r.ParentID != current.ID {
					t.Fatal("并发续做分叉或串投")
				}
				replay, found, err := coord.Recover(ctx, current, ids[i], id, "", "接着做", true)
				sqltest.Require(t, err)
				if !found || replay.ID != r.ID || multiagent.Receipt(replay, ids[i]) != multiagent.Receipt(r, ids[i]) {
					t.Fatal("回执重放改变")
				}
			}
			next := sqltest.ClaimDelegationFixture(t, s, ctx, replies[0].ID)
			if strings.Contains(next.InheritedSources, "/old") || !strings.Contains(next.InheritedSources, "/new") || strings.Contains(next.InheritedContext, "/old") {
				t.Fatal("继承了旧授权上下文")
			}
			memory, err := workdata.ResumeContext(ctx, s, next, nil)
			sqltest.Require(t, err)
			if !memory.Quoted || !strings.Contains(memory.Text(), "月视图太挤") {
				t.Fatal(memory.Text())
			}
			inputs, err := s.WorkInputs(ctx, next, 0)
			sqltest.Require(t, err)
			if len(inputs) != 1 || inputs[0].Text != "接着做" {
				t.Fatal(inputs)
			}
			list, err := coord.List(ctx, current)
			sqltest.Require(t, err)
			if len(list) != 1 || list[0].ID != id || list[0].State != "running" {
				t.Fatal(list)
			}
			sqltest.Require(t, sqltest.RecordTrace(s, ctx, next, sqltest.RunFixture{WorkInputSeq: inputs[0].Sequence, Messages: []agent.Item{memory, agent.Text("user", "接着做")}}))
			sqltest.Require(t, s.Finish(ctx, current, "已恢复", ""))
			sqltest.Require(t, s.Finish(ctx, next, "已经完成", ""))
			delivery := sqltest.AssertDelegationCount(t, s, ctx, current.ID, 1)
			results, err := s.DelegatedResults(ctx, delivery)
			sqltest.Require(t, err)
			if len(results) != 1 || results[0].ID != next.ID || results[0].TaskID() != id {
				t.Fatal("投递了旧结果")
			}
		})
	}
}
