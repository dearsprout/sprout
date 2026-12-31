package sqlitetest

import (
	"context"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/features/apps"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

// MarkReviewed supplies the builder decisions for storage-only tests.
func MarkReviewed(b *appsdata.Build, src dynamicdata.Source) {
	b.AuditDigest = "reviewed fixture"
	pass := appsdata.ReviewResult{Status: appsdata.ReviewPassed}
	key := appsdata.ReviewSourceDigest(src)
	b.ContentReview = &appsdata.ReviewRecord{ReviewResult: pass, InputDigest: "content", SourceDigest: key}
	b.SecurityReview = &appsdata.ReviewRecord{ReviewResult: pass, InputDigest: "security", SourceDigest: key}
}

// BeginEdit runs the same admission, lease and snapshot path as an edit.
func BeginEdit(t *testing.T, s *sqlite.Store, ctx context.Context, parent workdata.Work, brief appsdata.Brief) (workdata.Work, appsdata.Build, dynamicdata.Source) {
	t.Helper()
	id := record.NewID()
	receipt, err := s.SubmitAppBuild(ctx, parent, id, brief, delegation.Policy{}.Prepare)
	Require(t, err)
	replay, found, err := s.AppBuildReceipt(ctx, parent, id)
	Require(t, err)
	if !found || replay != receipt {
		t.Fatal("missing admission receipt")
	}
	Require(t, s.Finish(ctx, parent, "已开始", ""))
	child, err := s.Claim(ctx, "test-app-builder", time.Minute)
	Require(t, err)
	if child.ID != id {
		t.Fatal("unexpected builder work", child.ID)
	}
	b, err := s.LoadAppBuild(ctx, child)
	Require(t, err)
	src, base, def, err := s.AppBuildSource(ctx, brief)
	Require(t, err)
	src.Title = brief.Title
	src.Capabilities = def.Capabilities
	b.Base = base
	b.Ready = true
	b.Plan = &appsdata.Plan{Capabilities: def.Capabilities}
	MarkReviewed(&b, src)
	Require(t, s.SaveAppBuild(ctx, child, b))
	return child, b, src
}

func FinishBuild(t *testing.T, s *sqlite.Store, ctx context.Context, child workdata.Work, b appsdata.Build) {
	t.Helper()
	Require(t, s.Finish(ctx, child, `{"status":"success","summary":"已更新"}`, ""))
	delivery, err := s.Claim(ctx, "builder-delivery", time.Minute)
	Require(t, err)
	if !delivery.DelegationContinuation {
		t.Fatal("missing delivery")
	}
	Require(t, s.Finish(ctx, delivery, "已更新", ""))
	messages, err := s.Messages(ctx, child.SessionID, 10)
	Require(t, err)
	if len(messages) < 2 || messages[len(messages)-1].Text != "已更新" || len(messages[len(messages)-1].Cards) != 0 {
		t.Fatal("missing standalone answer")
	}
	last := messages[len(messages)-2]
	if len(last.Cards) != 1 || last.Cards[0].ID != b.Published {
		t.Fatal("unexpected card", last.Cards)
	}
}

// PublishHTML seeds an existing app with a real single-file publication.
func PublishHTML(ctx context.Context, s *sqlite.Store, id, title, body string) (appsdata.StaticPublication, error) {
	page, err := apps.BuildStaticHTML(ctx, id, title, `<!doctype html><html lang="zh-CN"><head></head><body><main class="sp-page">`+body+`</main></body></html>`)
	var out appsdata.StaticPublication
	if err != nil {
		return out, err
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		var err error
		out, err = transaction.PublishStaticPage(ctx, tx, page, time.Now())
		return err
	})
	return out, err
}
