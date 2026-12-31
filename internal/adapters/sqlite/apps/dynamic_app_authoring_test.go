package apps_test

import (
	"encoding/json"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/apps/dynamic"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestBuildResumesPlanAndPublishesToInitiatingChat(t *testing.T) {
	store, ctx := sqltest.Database(t)
	main, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	claim := func() workdata.Work {
		w, e := store.Claim(ctx, "builder", time.Minute)
		sqltest.Require(t, e)
		return w
	}
	brief := appsdata.Brief{Kind: "dynamic", Title: "进度", Request: "建一个进度应用"}
	submit := func(id string) (workdata.Work, appsdata.Build) {
		if id == "first" {
			_, err := store.Submit(ctx, workdata.Submission{SessionID: main.ID, Kind: "chat", Text: brief.Request})
			sqltest.Require(t, err)
		} else {
			history, err := store.Messages(ctx, main.ID, 10)
			sqltest.Require(t, err)
			last := history[len(history)-1]
			for range 2 {
				selected, err := store.ChooseQuickReply(ctx, main.ID, last.ID, last.QuickReplies.Options[0].ID, "", workdata.ModelRequest{Candidates: []string{"test"}})
				sqltest.Require(t, err)
				target, err := store.QuickReplyBuild(ctx, selected)
				sqltest.Require(t, err)
				if target != "first" || selected.Text != "阅读" {
					t.Fatal(target, selected.Text)
				}
			}
		}
		parent := claim()
		if id == "first" {
			receipt, err := store.SubmitAppBuild(ctx, parent, id, brief, delegation.Policy{}.Prepare)
			sqltest.Require(t, err)
			if receipt.ID != id || !receipt.Accepted {
				t.Fatal(receipt)
			}
		} else {
			resumed, err := sendBuild(ctx, store, parent, "first", id, "阅读")
			sqltest.Require(t, err)
			if resumed.TaskID() != "first" {
				t.Fatal(resumed)
			}
		}
		sqltest.Require(t, store.Finish(ctx, parent, "已接收", ""))
		child := claim()
		b, err := store.LoadAppBuild(ctx, child)
		sqltest.Require(t, err)
		return child, b
	}
	child, b := submit("first")
	b.Plan = &appsdata.Plan{Icon: "books", Data: map[string]string{"source": "user"}}
	b.Ready = true
	b.Question = &appsdata.Exit{Status: "needs_user_input", Question: "记录哪一项？", Options: []string{"阅读", "跑步"}}
	sqltest.Require(t, store.SaveAppBuild(ctx, child, b))
	raw, _ := json.Marshal(b.Question)
	sqltest.Require(t, store.Finish(ctx, child, string(raw), ""))
	sqltest.Require(t, store.FinishWithQuickReplies(ctx, claim(), b.Question.Question, []chatdata.QuickReplyOption{{ID: "one", Text: "阅读"}, {ID: "two", Text: "跑步"}}))
	_, err = store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "阅读进度"})
	sqltest.Require(t, err)
	brief.Request = "阅读"
	child, b = submit("second")
	if b.Plan == nil || b.Plan.Data["source"] != "user" || b.Answer != "阅读" || !b.Ready || b.Question == nil {
		t.Fatalf("lost plan: %+v", b)
	}
	source := sqltest.DynamicTaskFixture
	source.Title = brief.Title
	b.AuditDigest = "digest-only"
	sqltest.Require(t, store.SaveAppBuild(ctx, child, b))
	if _, err := store.PublishAppBuild(ctx, child, b, source, appsdata.StaticPage{}); err == nil {
		t.Fatal("digest alone allowed publication")
	}
	sqltest.MarkReviewed(&b, source)
	if _, err := store.PublishAppBuild(ctx, child, b, source, appsdata.StaticPage{}); err == nil {
		t.Fatal("unpersisted reviews allowed publication")
	}
	sqltest.Require(t, store.SaveAppBuild(ctx, child, b))
	b, err = store.PublishAppBuild(ctx, child, b, source, appsdata.StaticPage{})
	sqltest.Require(t, err)
	pub, err := store.DynamicPublication(ctx, b.Published)
	sqltest.Require(t, err)
	if len(pub.Capabilities) != 1 || pub.Version != b.Version {
		t.Fatal("lost task binding")
	}
	sqltest.Require(t, dynamic.ValidatePageScripts(ctx, source.HTML))
	sqltest.Require(t, store.Finish(ctx, child, `{"status":"success","summary":"进度应用已创建"}`, ""))
	sqltest.Require(t, store.Finish(ctx, claim(), "进度应用已创建", ""))
	history, err := store.Messages(ctx, main.ID, 20)
	sqltest.Require(t, err)
	if len(history) < 2 {
		t.Fatal("missing delivery")
	}
	last, answer := history[len(history)-2], history[len(history)-1]
	if last.ID == answer.ID || !last.DeliveryPart || !answer.DeliveryPart || last.Text != "" || answer.Text != "进度应用已创建" || len(answer.Cards) != 0 {
		t.Fatal("combined delivery")
	}
	_, err = store.SetMessageReaction(ctx, main.ID, last.ID, "👍")
	sqltest.Require(t, err)
	pair, err := store.Messages(ctx, main.ID, 2)
	sqltest.Require(t, err)
	if len(pair[0].Reactions) != 1 || len(pair[1].Reactions) != 0 {
		t.Fatal("reaction leaked")
	}
	sqltest.Require(t, store.DeleteMessage(ctx, main.ID, last.ID))
	remaining, err := store.Messages(ctx, main.ID, 1)
	sqltest.Require(t, err)
	if len(remaining) != 1 || remaining[0].ID != answer.ID {
		t.Fatal("answer removed")
	}
	sqltest.Require(t, store.DeleteMessage(ctx, main.ID, answer.ID))
	_, err = store.DynamicPublication(ctx, b.Published)
	sqltest.Require(t, err)
	if len(last.Cards) != 1 || last.Cards[0].ID != b.Published {
		t.Fatalf("missing card %+v", last)
	}
}
