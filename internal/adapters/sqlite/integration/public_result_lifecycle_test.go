package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	outbound "github.com/dearsprout/sprout/internal/adapters/network"
	"github.com/dearsprout/sprout/internal/adapters/publicweb"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type r21PublicBuild struct {
	s        *sqlite.Store
	ctx      context.Context
	work     workdata.Work
	packet   proactivitydata.Packet
	proposal ideasdata.Proposal
	source   proactivitydata.PublicSource
	cardID   string
	proof    map[string]any
}

func r21PublicBuildStart(t *testing.T, topic string, doc publicwebcontract.Page, observed time.Time, reader func(context.Context, string) (publicwebcontract.Page, error)) *r21PublicBuild {
	t.Helper()
	r19PrivateDatabase(t)
	if !doc.Valid() {
		t.Fatal("missing actually read and reviewed document")
	}
	source := proactivity.NewPublicSource(topic, doc, doc.Paragraphs[0].Text, observed)
	if !source.Valid(time.Now()) {
		t.Fatal("original observation expired or invalid; do not renew it in this fixture")
	}
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	s.SetPublicReader(reader)
	owner, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, owner.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	messageID := proactiveMessage(t, s, owner.ID, "请把已核对的公开原文发现和原始来源整理成本地文档，保留原文限定，不增补资料。", time.Now().Add(-20*time.Minute))
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	w, err := s.Claim(ctx, "r21-public-result", time.Minute)
	sqltest.Require(t, err)
	p, err := s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	p.Research = &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{{ID: topic, QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery(topic)), Status: "success", FinishedAt: observed, Sources: []proactivitydata.PublicSource{source}}}}
	// These neutral structural labels are controlled fixture preparation, not
	// model authorship. The only factual section is the exact Finding + source.
	proposal := ideasdata.Proposal{Key: "r21-original-finding", Detail: ideasdata.Detail{Summary: ideasdata.Summary{Category: "生活规划", Title: "原文发现", Summary: "保存已核对的原文发现与来源。", Kind: chatdata.SessionApp}, Preview: ideasdata.Preview{Title: "原文摘录", Description: "将已核对发现和原始来源保存为本地文档。"}, Items: []ideasdata.Item{{ID: "finding", Title: "发现与来源", Summary: "原文发现及其来源。", Selectable: true}}}, Sections: map[string]string{"finding": source.Notes + "\n\n" + doc.FinalURL}, EvidenceMessageIDs: []string{messageID}, EvidenceSourceIDs: []string{source.ID}}
	proposal = reviewedLegacyIdea(t, proposal)
	f := &r21PublicBuild{s, ctx, w, p, proposal, source, ideasstore.PersonalizedIdeaID(owner.ID, proposal.Key), map[string]any{"boundary": "Actual private PG Finish/card/explicit Markdown execution. Card preparation and assessment are controlled; only supplied page may come from live research. No model calls in this test.", "source": source, "controlledCardProposal": proposal}}
	return f
}

func (f *r21PublicBuild) finish(t *testing.T) error {
	t.Helper()
	f.work = claimDaily(t, f.s, f.work)
	return f.s.FinishIdeas(f.ctx, f.work, f.packet, proactivitydata.Proposal{Ideas: []ideasdata.Proposal{f.proposal}}, proactivitydata.Selection{IdeaKeys: []string{f.proposal.Key}, Reason: "Controlled card assembly of frozen original finding; not real model authorship"})
}

func (f *r21PublicBuild) executeAndRead(t *testing.T) (ideasdata.ExecuteInput, ideasdata.Execution) {
	t.Helper()
	detail, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	var saved []proactivitydata.PublicSource
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT public_sources_json FROM ideas WHERE idea_id=?1`, f.cardID).Scan(common.JsonInto(&saved)))
	if len(saved) != 1 || proactivitydata.Digest(saved[0]) != proactivitydata.Digest(f.source) {
		t.Fatal("card lost immutable original evidence")
	}
	input := ideasdata.ExecuteInput{SessionID: f.work.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	execution, err := f.s.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	artifacts, err := f.s.Artifacts(f.ctx, execution.App.ID)
	sqltest.Require(t, err)
	if execution.Status != ideasdata.Completed || len(artifacts) != 1 || artifacts[0].MediaType != "text/markdown" {
		t.Fatal("missing actual Markdown artifact", execution, artifacts)
	}
	artifact, body, err := f.s.ArtifactContent(f.ctx, execution.App.ID, artifacts[0].ID, false)
	sqltest.Require(t, err)
	expected := "# 原文发现\n\n保存已核对的原文发现与来源。\n\n## 发现与来源\n\n" + f.source.Notes + "\n\n" + f.source.URL + "\n"
	if string(body) != expected || artifact.Size != len(body) {
		t.Fatal("artifact factual content differs from frozen Finding and original URL")
	}
	messages, err := f.s.Messages(f.ctx, f.work.SessionID, 100)
	sqltest.Require(t, err)
	user, assistant := false, false
	for _, m := range messages {
		if m.ID == execution.UserMessageID && m.Role == "user" {
			for _, ref := range m.Cards {
				user = user || ref.Kind == "idea" && ref.ID == f.cardID
			}
		}
		if m.DeliveryPart && m.Role == "assistant" {
			for _, ref := range m.Cards {
				assistant = assistant || ref.Kind == "app" && ref.ID == execution.App.ID
			}
		}
	}
	if !user || !assistant || len(messages) != 4 || messages[3].ID != execution.AssistantMessageID {
		t.Fatal("execution receipt message references missing or duplicated")
	}
	var completion ideasdata.IdeaCompletionReceipt
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, execution.ID).Scan(common.JsonInto(&completion)))
	if completion.AppID != execution.App.ID || !reflect.DeepEqual(completion.SelectedItemIDs, []string{"finding"}) {
		t.Fatal("completion receipt scope mismatch")
	}
	checked := false
	for _, check := range completion.Checks {
		checked = checked || check.Kind == "markdown" && check.Name == artifact.Path && check.Digest == r19SHA(body)
	}
	if !checked {
		t.Fatal("receipt did not check actual Markdown bytes")
	}
	f.proof["detail"], f.proof["execution"], f.proof["artifact"], f.proof["artifactBody"], f.proof["actualMessages"], f.proof["completionReceipt"] = detail, execution, artifact, string(body), messages, completion
	return input, execution
}

func (f *r21PublicBuild) reopenReceipt(t *testing.T, input ideasdata.ExecuteInput, execution ideasdata.Execution) {
	t.Helper()
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reads := 0
	reopened.SetPublicReader(func(context.Context, string) (publicwebcontract.Page, error) {
		reads++
		return publicwebcontract.Page{}, errors.New("successful receipt must not reread any page")
	})
	again, err := reopened.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	if !sqltest.SameCompletionExecution(execution, again) || reads != 0 {
		t.Fatal("restart receipt changed or read a source")
	}
	artifacts, err := reopened.Artifacts(f.ctx, execution.App.ID)
	sqltest.Require(t, err)
	if len(artifacts) != 1 {
		t.Fatal("restart lost artifact")
	}
	_, body, err := reopened.ArtifactContent(f.ctx, execution.App.ID, artifacts[0].ID, false)
	sqltest.Require(t, err)
	if string(body) != f.proof["artifactBody"] {
		t.Fatal("reopened artifact changed")
	}
	var count int
	sqltest.Require(t, reopened.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_completion_receipts`).Scan(&count))
	if count != 1 {
		t.Fatal("restart duplicated receipt")
	}
	f.proof["reopenedExecutionReceipt"], f.proof["reopenedArtifactSHA256"], f.proof["reopenedSourceReads"] = again, r19SHA(body), reads
}

func r21SyntheticDocument(t *testing.T) publicwebcontract.Page {
	t.Helper()
	page := r20Page(t, "This controlled original observation reports three rings, with a small sample.")
	return page
}

func TestR21PublicResultControlledLifecycle(t *testing.T) {
	doc := r21SyntheticDocument(t)
	mode := "unchanged"
	reads := 0
	reader := func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		reads++
		if url != doc.URL {
			t.Fatal("unexpected source")
		}
		if err := ctx.Err(); err != nil {
			return publicwebcontract.Page{}, err
		}
		if mode == "unavailable" {
			return publicwebcontract.Page{}, errors.New("controlled unavailable original")
		}
		if mode == "changed" {
			return r20Page(t, "The original observation has been retracted."), nil
		}
		return doc, nil
	}
	f := r21PublicBuildStart(t, "science", doc, time.Now().UTC(), reader)
	sqltest.Require(t, f.finish(t))
	input, execution := f.executeAndRead(t)
	if reads < 3 {
		t.Fatal("publication/detail/activation did not actually reread")
	}
	for _, scenario := range []string{"changed", "unavailable"} {
		mode = scenario
		next := input
		next.RequestID = recorderr.NewID()
		_, err := f.s.ExecuteIdea(f.ctx, f.cardID, next)
		if !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal("invalid original activated", scenario, err)
		}
		before := reads
		again, err := f.s.ExecuteIdea(f.ctx, f.cardID, input)
		sqltest.Require(t, err)
		if !sqltest.SameCompletionExecution(execution, again) || reads != before {
			t.Fatal("successful receipt reread failed source")
		}
	}
	f.reopenReceipt(t, input, execution)
	f.proof["sourceReadCount"] = reads
	r21Write(t, os.Getenv("SPROUT_R21_PUBLIC_RESULT_OUTPUT"), "controlled-result.json", f.proof)
}

func TestR21PublicResultRejectsInvalidOriginalBeforePublish(t *testing.T) {
	for _, mode := range []string{"changed", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			doc := r21SyntheticDocument(t)
			f := r21PublicBuildStart(t, "science", doc, time.Now().UTC(), func(context.Context, string) (publicwebcontract.Page, error) {
				if mode == "unavailable" {
					return publicwebcontract.Page{}, errors.New("controlled unavailable original")
				}
				return r20Page(t, "The original no longer supports the finding."), nil
			})
			sqltest.Require(t, f.finish(t))
			var n int
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM ideas)+(SELECT count(*) FROM artifacts)+(SELECT count(*) FROM idea_executions)`).Scan(&n))
			if n != 0 {
				t.Fatal("invalid source leaked downstream outputs")
			}
		})
	}
}

// Only this explicitly root-approved entry uses external public HTTP. It never
// obtains model credentials, invokes inference or chooses a different source.
func TestR21LivePublicResultOnce(t *testing.T) {
	approval := os.Getenv("SPROUT_R21_PUBLIC_RESULT_APPROVED")
	if approval == "" {
		t.Skip("root-only frozen original and source approval; no network")
	}
	manifest, digest := r21Manifest(t)
	if approval != digest {
		t.Fatal("source changed since freeze")
	}
	r19PrivateDatabase(t)
	file := os.Getenv("SPROUT_R21_PUBLIC_RESULT")
	wantSHA := os.Getenv("SPROUT_R21_PUBLIC_RESULT_SHA256")
	sourceID := os.Getenv("SPROUT_R21_PUBLIC_SOURCE_ID")
	dir := os.Getenv("SPROUT_R21_PUBLIC_RESULT_OUTPUT")
	if !filepath.IsAbs(file) || !filepath.IsAbs(dir) || wantSHA == "" || sourceID == "" {
		t.Fatal("frozen result path/hash/source ID/private output required")
	}
	raw, err := os.ReadFile(file)
	sqltest.Require(t, err)
	if r19SHA(raw) != wantSHA {
		t.Fatal("original result changed")
	}
	var captured struct {
		Research                *proactivitydata.Research `json:"research"`
		SourceDigest            string                    `json:"sourceDigest"`
		OriginalsCurrent        bool                      `json:"originalsCurrent"`
		RuntimeFailed           bool                      `json:"runtimeFailed"`
		RestoreFailed           bool                      `json:"restoreFailed"`
		RestoreRepeatedProvider bool                      `json:"restoreRepeatedProvider"`
		SourceUnchanged         bool                      `json:"sourceUnchanged"`
	}
	sqltest.Require(t, json.Unmarshal(raw, &captured))
	if captured.Research == nil || captured.Research.Version != proactivitydata.ResearchVersion || !captured.Research.Valid() || captured.SourceDigest != digest || !captured.SourceUnchanged || !captured.OriginalsCurrent || captured.RuntimeFailed || captured.RestoreFailed || captured.RestoreRepeatedProvider {
		t.Fatal("captured original research was not verified; do not replace or reroll")
	}
	var selected *proactivitydata.PublicSource
	for _, topic := range captured.Research.Topics {
		for _, source := range topic.Sources {
			if source.ID == sourceID {
				copy := source
				selected = &copy
			}
		}
	}
	if selected == nil || selected.QueryVersion != proactivitydata.ResearchVersion || selected.Page == nil || !selected.Valid(time.Now()) {
		t.Fatal("selected original is absent/invalid/expired")
	}
	// Allocate the one-attempt marker BEFORE enabling the actual public reader.
	r21Write(t, dir, "public-result-attempt.json", map[string]any{"sourceDigest": digest, "researchResultSHA256": wantSHA, "selectedSourceID": sourceID, "modelCallsAllowed": 0, "resolver": "cloudflare"})
	route, err := outbound.New(outbound.Config{DNS: "cloudflare"})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := publicweb.NewReader(route, nil)
	sqltest.Require(t, err)
	reads := 0
	var observations []map[string]any
	scopedReader := func(ctx context.Context, url string) (publicwebcontract.Page, error) {
		reads++
		if url != selected.Page.URL {
			return publicwebcontract.Page{}, errors.New("non-selected public source refused")
		}
		page, err := reader(ctx, url)
		observation := map[string]any{"page": page, "failed": err != nil}
		if err != nil {
			observation["error"] = err.Error()
		}
		observations = append(observations, observation)
		return page, err
	}
	f := r21PublicBuildStart(t, selected.TopicID, *selected.Page, selected.RetrievedAt, scopedReader)
	if f.source.ID != selected.ID {
		t.Fatal("frozen source identity was rewritten")
	}
	f.proof["boundary"] = "Real provider-extracted/reviewed original finding from frozen R21 result; actual public page rechecks and private PG downstream artifact. Card preparation/assessment controlled; no further model calls."
	f.proof["sourceDigest"], f.proof["sourceFiles"], f.proof["researchResultSHA256"] = digest, manifest, wantSHA
	t.Cleanup(func() {
		f.proof["failed"], f.proof["publicPageReads"], f.proof["modelCalls"] = t.Failed(), reads, 0
		f.proof["pageObservations"] = observations
		r21Write(t, dir, "public-result.json", f.proof)
	})
	sqltest.Require(t, f.finish(t))
	input, execution := f.executeAndRead(t)
	f.reopenReceipt(t, input, execution)
	afterRaw, err := os.ReadFile(file)
	sqltest.Require(t, err)
	_, after := r21Manifest(t)
	f.proof["sourceUnchanged"], f.proof["researchResultUnchanged"] = after == digest, r19SHA(afterRaw) == wantSHA
	if after != digest || r19SHA(afterRaw) != wantSHA {
		t.Fatal("source or original research changed during downstream observation")
	}
}
