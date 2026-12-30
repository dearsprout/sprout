package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func r16ProviderJSONEqual(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// This test makes no provider calls. It imports an immutable, successful real
// agent report, seeds only its synthetic owner/messages, and executes the
// selected proposal through private builder admission.
func TestProviderOutputBuilderAdmission(t *testing.T) {
	if os.Getenv("SPROUT_R16_PROVIDER_BUILD") != "1" {
		t.Skip("explicit private-DB evidence import only")
	}
	if os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") != "" {
		t.Fatal("database replay does not require or accept provider credentials")
	}
	path := os.Getenv("SPROUT_R16_PROVIDER_REPORT")
	if !filepath.IsAbs(path) || !strings.Contains(path, "/build/qa/round-16/provider/") {
		t.Fatal("explicit private R16 provider report required")
	}
	raw, err := os.ReadFile(path)
	sqltest.Require(t, err)
	hash := sha256.Sum256(raw)
	digest := hex.EncodeToString(hash[:])
	if digest != os.Getenv("SPROUT_R16_PROVIDER_SHA256") {
		t.Fatal("provider report bytes do not match frozen SHA256")
	}
	var report struct {
		Passed       bool                      `json:"passed"`
		Model        string                    `json:"model"`
		Packet       proactivitydata.Packet    `json:"packet"`
		Proposal     proactivitydata.Proposal  `json:"proposal"`
		Selection    proactivitydata.Selection `json:"selection"`
		ActualStages map[string]int            `json:"actualStages"`
	}
	sqltest.Require(t, json.Unmarshal(raw, &report))
	if !report.Passed || report.Model != "gpt-6-astra" || report.ActualStages["proactive_prepare"] != 1 || report.ActualStages["idea_content_review"] < 1 || report.ActualStages["proactive_select"] != 1 || len(report.Proposal.Ideas) != 1 || len(report.Selection.IdeaKeys) != 1 || report.Selection.IdeaKeys[0] != report.Proposal.Ideas[0].Key {
		t.Fatal("report lacks genuine positive prepare/review/select coverage")
	}
	sqltest.Require(t, report.Packet.Validate(report.Proposal))
	p := report.Proposal.Ideas[0]
	if p.Build == nil || p.Build.Kind != ideas.DynamicBuild {
		t.Fatal("actual model dynamic_page required")
	}
	sqltest.Require(t, ideas.CheckReview(t.Context(), p))
	s, ctx := sqltest.Database(t)
	proof := map[string]any{"providerReportSHA256": digest, "database": os.Getenv("SPROUT_TEST_DATABASE_PATH"), "port": 16431, "syntheticOnly": true, "proposalDigest": ideas.ProposalDigest(p), "boundary": "The original model proposal and actual assessment are imported unchanged. Synthetic owner/messages are seeded explicitly; this is not a claim of a production user observation. Checks admission and the material handoff only. No model, network, production instance, or background worker runs here."}
	defer func() {
		proof["passed"] = !t.Failed()
		body, err := json.MarshalIndent(proof, "", "  ")
		if err != nil {
			t.Error(err)
			return
		}
		f, err := os.OpenFile(filepath.Join(filepath.Dir(path), "dynamic_database.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Error("refuse overwrite of DB evidence:", err)
			return
		}
		defer f.Close()
		if _, err = f.Write(body); err != nil {
			t.Error(err)
		}
	}()
	checkIdeaBuilderAdmission(t, s, ctx, report.Packet, p, proof)
}

func checkIdeaBuilderAdmission(t *testing.T, s *sqlite.Store, ctx context.Context, packet proactivitydata.Packet, p ideasdata.Proposal, proof map[string]any) {
	t.Helper()
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for _, m := range packet.Messages {
			if err := transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", m.Text, m.Role, nil, m.ID, m.At); err != nil {
				return err
			}
		}
		current, err := ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if err != nil {
			return err
		}
		return ideasstore.ApplyProactiveIdeasWithConnectors(ctx, tx, primary.ID, []ideasdata.Proposal{p}, time.Now(), current)
	}))
	id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
	var storedBuild *ideasdata.BuildSpec
	var storedReview *ideasdata.Assessment
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT build_spec_json,authoring_review_json FROM ideas WHERE idea_id=?1`, id).Scan(common.JsonInto(&storedBuild), common.JsonInto(&storedReview)))
	storedJSON, _ := json.Marshal(storedBuild)
	originalJSON, _ := json.Marshal(p.Build)
	if !r16ProviderJSONEqual(storedJSON, originalJSON) || !reflect.DeepEqual(storedReview, p.Review) {
		t.Fatal("stored proposal altered model build or independent assessment")
	}
	storedProposal := p
	storedProposal.Build, storedProposal.Review = storedBuild, storedReview
	storedContract, contractErr := ideas.CompileReview(ctx, storedProposal)
	sqltest.Require(t, contractErr)
	if storedContract.Digest != p.Review.Digest {
		t.Fatalf("JSONB round-trip changed review digest: original=%s stored=%s", p.Review.Digest, storedContract.Digest)
	}
	for _, binding := range p.Review.Bindings {
		for _, target := range storedContract.Items {
			if binding.ItemID == target.ItemID && binding.TargetDigest != target.Digest {
				t.Fatalf("JSONB round-trip changed review target digest for %s", binding.ItemID)
			}
		}
	}
	input := ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	execution, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if execution.Status != ideasdata.Building || execution.App.ID != "" {
		t.Fatal("expected admission without early publication")
	}
	child, err := s.Claim(ctx, "idea-harness", time.Minute)
	sqltest.Require(t, err)
	b, err := s.LoadAppBuild(ctx, child)
	sqltest.Require(t, err)
	if b.ID != execution.ID || !b.FromIdea || b.Brief.Kind != "dynamic" || b.Brief.Title != p.Detail.Title || child.DelegationTitle != b.Brief.Title {
		t.Fatal("wrong builder brief")
	}
	for _, item := range p.Detail.Items {
		if !strings.Contains(b.Brief.Materials, p.Build.Materials[item.ID]) || !strings.Contains(b.Brief.Request, item.Summary) {
			t.Fatal("proposal lost selected material")
		}
	}
	proof["execution"], proof["brief"] = execution, b.Brief
}

func TestReviewedIdeaBuilderAdmission(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p := sqltest.TypedIdeaFixture(t, ideas.DynamicBuild)
	p.Build.Materials["compare"] = "本地计数器，支持加一和清零，持久保存当前值。"
	c, err := ideas.CompileReview(ctx, p)
	sqltest.Require(t, err)
	a := ideasdata.Assessment{Key: c.Key, Digest: c.Digest, Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "Synthetic harness control only"}
	for _, item := range c.Items {
		quote := item.Content
		if len(quote) > 1000 {
			quote = quote[:100]
		}
		a.Bindings = append(a.Bindings, ideasdata.ReviewBinding{ItemID: item.ItemID, TargetDigest: item.Digest, Fulfilled: true, Quote: quote})
	}
	p.Review = &a
	packet := proactivitydata.Packet{SessionID: "synthetic-r16-build-selftest", ObservedAt: time.Now(), Messages: []proactivitydata.Message{{ID: "synthetic-r16-user-control", Role: "user", Text: "我想要可反复使用的计数器。", At: time.Now().Add(-time.Minute)}}}
	p.EvidenceMessageIDs = []string{"synthetic-r16-user-control"}
	sqltest.Require(t, packet.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{p}}))
	checkIdeaBuilderAdmission(t, s, ctx, packet, p, map[string]any{})
}
