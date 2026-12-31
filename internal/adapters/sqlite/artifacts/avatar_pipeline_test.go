package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	identitytools "github.com/dearsprout/sprout/internal/features/identity/tools"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	widgetdata "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const passed = `{"pass":true,"severity":0,"problem":""}`
const fix = `{"pass":false,"severity":2,"problem":"fix the pose"}`

func plan(n int) string {
	options := make([]string, n)
	for i := range n {
		options[i] = fmt.Sprintf(`{"title":"方案%d","summary":"差异%d","prompt":"PRIVATE_DESIGN_%d"}`, i+1, i+1, i+1)
	}
	return `{"species":"object","has_limbs":false,"style_locked":false,"color_locked":false,"options":[` + strings.Join(options, ",") + `],"note":""}`
}

func avatarObserver(_ context.Context, check bool, _ observation.Task) (string, error) {
	if check {
		return passed, nil
	}
	return plan(1), nil
}

type imageFunc func(context.Context, media.ImageRequest) ([]byte, error)

func (imageFunc) ImageProtocol(context.Context) string { return "bailian-token-plan-image" }
func (f imageFunc) GenerateImage(ctx context.Context, r media.ImageRequest) ([]byte, error) {
	return f(ctx, r)
}

type avatarFixture struct {
	t     *testing.T
	ctx   context.Context
	store *sqlite.Store
	w     workdata.Work
	home  string
	reg   *tools.Registry
}

func newAvatar(t *testing.T) *avatarFixture {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{Kind: "chat", SessionID: session.ID, Text: "换形象"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "avatars", time.Minute)
	sqltest.Require(t, err)
	return &avatarFixture{t: t, ctx: ctx, store: s, w: w, home: t.TempDir()}
}
func (f *avatarFixture) configure(model identitytools.AvatarModel, images imageFunc) {
	f.reg = tools.New(f.store, nil, nil, identity.NewDocuments(f.home), nil, nil, tools.WithAvatarAssets(identity.NewAssets(f.home)), tools.WithAvatarModel(model), tools.WithImageGenerator(images))
}
func call(id, name, args string) tool.Call {
	return tool.Call{ToolCall: llm.ToolCall{ID: id, Name: name, Arguments: args}}
}
func (f *avatarFixture) invoke(id, name, args string) string {
	return sqltest.Invoke(f.reg, f.ctx, f.w, call(id, name, args))
}

type result struct {
	Candidates   []data.CandidateInfo
	Status, Note string
	Failed       int `json:"failed_count"`
	Unchecked    int `json:"unchecked_count"`
}

func (f *avatarFixture) read(id, name, args string) result {
	f.t.Helper()
	raw := f.invoke(id, name, args)
	var v result
	if json.Unmarshal([]byte(raw), &v) != nil || v.Status == "" || strings.Contains(raw, "PRIVATE_DESIGN") || strings.Contains(raw, "fix the pose") {
		f.t.Fatal(raw)
	}
	return v
}
func (f *avatarFixture) selectID(id string) result {
	f.t.Helper()
	return f.read("select", "avatar.set", fmt.Sprintf(`{"candidate_id":%q}`, id))
}
func (f *avatarFixture) state() data.AvatarState {
	f.t.Helper()
	state, err := f.store.Avatar(f.ctx)
	sqltest.Require(f.t, err)
	return state
}

func TestAvatarCompileCheckOrderedSaveAndRecover(t *testing.T) {
	f := newAvatar(t)
	const request = "  画只猫，“戴眼镜”！\n\n别加帽子  "
	args := fmt.Sprintf(`{"user_request":%q,"num_options":3}`, request)
	docs := identity.NewDocuments(f.home)
	name, character, secret := "阿橘", "好奇", "PRIVATE_PROFILE"
	_, err := docs.Update(identity.Update{Name: &name, Character: &character, Description: &secret})
	sqltest.Require(t, err)
	var compiled, checked, images atomic.Int32
	barrier := make(chan struct{})
	f.configure(func(ctx context.Context, check bool, q observation.Task) (string, error) {
		input := q.Input[0].Text()
		if check {
			checked.Add(1)
			if len(q.Input[0].Images) != 1 || q.Prompt != prompts.Block("avatar/check") {
				t.Error("bad inspection")
			}
			if strings.Contains(input, "PRIVATE_DESIGN_2") || strings.Contains(input, "PRIVATE_DESIGN_1") && !strings.Contains(input, "fix the pose") {
				return fix, nil
			}
			return passed, nil
		}
		if !strings.Contains(input, "<request>"+request+"</request>") || !strings.Contains(input, name) || !strings.Contains(input, character) || strings.Contains(input, secret) || !strings.Contains(input, "<option_count>3</option_count>") || len(q.Proposals) > 0 {
			t.Errorf("compiler input %q", input)
		}
		if compiled.Add(1) == 1 {
			return plan(2), nil
		}
		if len(q.Input) != 1 || !strings.Contains(q.Input[0].Text(), "validation_error") {
			t.Error("no retry feedback")
		}
		return plan(3), nil
	}, func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
		if !strings.Contains(in.Prompt, strings.TrimSpace(prompts.Block("avatar/guardrails-main"))) || len(in.Prompt) > 8000 || in.Key == "" {
			t.Error("guardrails or key missing")
		}
		if images.Add(1) == 3 {
			close(barrier)
		}
		select {
		case <-barrier:
		case <-time.After(2 * time.Second):
			t.Error("not concurrent")
		}
		return avatarRaster(t, in.Prompt[len("PRIVATE_DESIGN_")]), nil
	})
	raw := f.invoke("create", "avatar.create", args)
	var v result
	if json.Unmarshal([]byte(raw), &v) != nil || v.Status != "awaiting_user" || v.Failed != 1 || len(v.Candidates) != 2 || v.Candidates[0].Title != "方案1" || v.Candidates[1].Title != "方案3" || strings.Contains(raw, "PRIVATE_DESIGN") {
		t.Fatal(raw)
	}
	reply, ok, err := f.reg.RecoverInterruptedEffect(f.ctx, f.w, call("create", "avatar.create", args))
	if err != nil || !ok || reply != raw || f.invoke("create", "avatar.create", args) != raw {
		t.Fatal(reply, ok, err)
	}
	if compiled.Load() != 2 || checked.Load() != 5 || images.Load() != 5 {
		t.Fatal(compiled.Load(), checked.Load(), images.Load())
	}
	items, err := f.store.Artifacts(f.ctx, f.w.SessionID)
	sqltest.Require(t, err)
	if len(items) != 2 {
		t.Fatal("discarded drafts in library")
	}
	previous, err := f.store.PreviousAvatarOptions(f.ctx, f.w.SessionID)
	sqltest.Require(t, err)
	if len(previous) != 2 || !strings.Contains(previous[0].Prompt, "fix the pose") || previous[1].Position != 2 {
		t.Fatal("bad previous options")
	}
	sqltest.Require(t, f.store.Finish(f.ctx, f.w, "选择一个", ""))
	messages, err := f.store.Messages(f.ctx, f.w.SessionID, 10)
	sqltest.Require(t, err)
	attached := messages[len(messages)-1].Attachments
	for i, a := range attached {
		if a.Choice == nil || a.Choice.Number != i+1 || a.Choice.Title != v.Candidates[i].Title {
			t.Fatalf("sparse choices: %+v", attached)
		}
	}
	if len(attached) != 2 || attached[0].Path != "avatar/"+v.Candidates[0].ID+".png" || attached[1].Path != "avatar/"+v.Candidates[1].ID+".png" {
		t.Fatal(attached)
	}
}

func TestAvatarInputValidationAndPartialFailure(t *testing.T) {
	f := newAvatar(t)
	var compiled, images atomic.Int32
	f.configure(func(_ context.Context, _ bool, _ observation.Task) (string, error) {
		compiled.Add(1)
		return plan(1), nil
	}, func(context.Context, media.ImageRequest) ([]byte, error) {
		images.Add(1)
		return nil, media.ErrImageRejected
	})
	for _, args := range []string{`{}`, `{"user_request":"x","num_options":0}`, `{"user_request":"x","num_options":5}`, `{"user_request":"x","reference_images":["a","b","c"]}`, fmt.Sprintf(`{"user_request":%q}`, strings.Repeat("字", 4001))} {
		if !strings.Contains(f.invoke("invalid", "avatar.create", args), "error") {
			t.Fatal(args)
		}
	}
	if compiled.Load() != 0 || !strings.Contains(f.invoke("bad", "avatar.create", `{"user_request":"x"}`), "请重试") || compiled.Load() != 2 || images.Load() != 0 {
		t.Fatal("bad plan spent quota")
	}
	f.configure(func(_ context.Context, check bool, q observation.Task) (string, error) {
		if check {
			return "not JSON", nil
		}
		return plan(3), nil
	}, func(_ context.Context, in media.ImageRequest) ([]byte, error) {
		images.Add(1)
		switch in.Prompt[len("PRIVATE_DESIGN_")] {
		case '1':
			return nil, media.ErrImageRejected
		case '2':
			return nil, media.ErrImageQuota
		}
		return avatarRaster(t, 3), nil
	})
	v := f.read("partial", "avatar.create", `{"user_request":"x","num_options":3}`)
	if v.Failed != 2 || v.Unchecked != 1 || len(v.Candidates) != 1 || !strings.Contains(v.Note, "被拒") || !strings.Contains(v.Note, "额度不足") || images.Load() != 3 {
		t.Fatal(v)
	}
	f.configure(func(_ context.Context, check bool, q observation.Task) (string, error) {
		if !check {
			return plan(2), nil
		}
		if strings.Contains(q.Input[0].Text(), "PRIVATE_DESIGN_2") {
			return fix, nil
		}
		return `{"pass":false,"severity":3,"problem":"replace"}`, nil
	}, func(ctx context.Context, in media.ImageRequest) ([]byte, error) { return avatarRaster(t, 4), nil })
	fallback := f.read("fallback", "avatar.create", `{"user_request":"x","num_options":2}`)
	if len(fallback.Candidates) != 1 || fallback.Candidates[0].Title != "方案2" || !strings.Contains(fallback.Note, "未通过") {
		t.Fatal(fallback)
	}
}

func TestAvatarReferencesPreviousAndEdit(t *testing.T) {
	f := newAvatar(t)
	var inputs []observation.Task
	var refs [][]media.ImageReference
	f.configure(func(_ context.Context, check bool, q observation.Task) (string, error) {
		if check {
			return passed, nil
		}
		inputs = append(inputs, q)
		return plan(1), nil
	}, func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
		refs = append(refs, in.References)
		return avatarRaster(t, uint8(len(refs))), nil
	})
	factory, err := f.reg.Avatars.Current(f.ctx)
	sqltest.Require(t, err)
	a := f.read("default", "avatar.edit", `{"user_request":"改蓝"}`).Candidates[0]
	if !bytes.Equal(refs[0][0].Data, factory) {
		t.Fatal("wrong factory base")
	}
	photo := func(n uint8) string {
		result, _, err := f.store.ImportImage(f.ctx, f.w.SessionID, artifacts.ImageImport{RequestID: fmt.Sprint(n), Name: "ref.png", Content: avatarRaster(t, n)})
		sqltest.Require(t, err)
		return result.Artifact.ID
	}
	first, second := photo(8), photo(9)
	b := f.read("photo", "avatar.create", fmt.Sprintf(`{"user_request":"照这个画","num_options":1,"reference_images":[%q,%q]}`, first, second)).Candidates[0]
	msg := inputs[1].Input[0]
	if !strings.Contains(msg.Text(), "<mode>photo</mode>") || !strings.Contains(msg.Text(), "PRIVATE_DESIGN_1") || !strings.Contains(msg.Text(), "方案1") || len(msg.Images) != 3 || !bytes.Equal(msg.Images[0].Data, avatarRaster(t, 8)) || !bytes.Equal(msg.Images[1].Data, avatarRaster(t, 9)) || !bytes.Equal(refs[1][1].Data, msg.Images[1].Data) {
		t.Fatal("wrong photo or previous option order")
	}
	f.selectID(b.ID)
	f.read("edit", "avatar.edit", fmt.Sprintf(`{"user_request":"换装","candidate_id":%q,"look_image":%q}`, a.ID, second))
	f.read("current", "avatar.edit", `{"user_request":"换装"}`)
	if len(refs[2]) != 2 || !bytes.Equal(refs[2][0].Data, avatarRaster(t, 1)) || !bytes.Equal(refs[2][1].Data, avatarRaster(t, 9)) || !bytes.Equal(refs[3][0].Data, avatarRaster(t, 2)) {
		t.Fatal("wrong edit base")
	}
	id, err := f.store.ArtifactIDByPath(f.ctx, f.w.SessionID, "avatar/"+a.ID+".png")
	sqltest.Require(t, err)
	sqltest.Require(t, f.store.DeleteArtifact(f.ctx, f.w.SessionID, id))
	if !strings.Contains(f.invoke("deleted", "avatar.set", fmt.Sprintf(`{"candidate_id":%q}`, a.ID)), "已删除") {
		t.Fatal("deleted candidate was selectable")
	}
}

func TestAvatarCorrectionKeepsConstraintsAtByteLimit(t *testing.T) {
	f := newAvatar(t)
	guard := strings.TrimSpace(prompts.Block("avatar/guardrails-main"))
	n := 8000 - len(guard) - 1
	text := strings.Repeat("猫", n/3) + strings.Repeat("x", n%3)
	var calls atomic.Int32
	f.configure(func(_ context.Context, check bool, q observation.Task) (string, error) {
		if !check {
			return strings.Replace(plan(1), "PRIVATE_DESIGN_1", text, 1), nil
		}
		if calls.Load() == 1 {
			return fix, nil
		}
		return passed, nil
	}, func(_ context.Context, in media.ImageRequest) ([]byte, error) {
		if calls.Add(1) == 1 {
			if len(in.Prompt) != 8000 {
				t.Error("unexpected initial prompt length")
			}
		} else if len(in.Prompt) > 8000 || !utf8.ValidString(in.Prompt) || !strings.HasSuffix(in.Prompt, guard+"\nfix the pose") {
			t.Error("lost correction or constraints")
		}
		return avatarRaster(t, 1), nil
	})
	f.read("limit", "avatar.create", `{"user_request":"猫","num_options":1}`)
	if calls.Load() != 2 {
		t.Fatal("expected exactly one correction")
	}
}

func TestAvatarHistoryScopedToSessionSelectionScopedToInstance(t *testing.T) {
	f := newAvatar(t)
	f.configure(func(_ context.Context, check bool, _ observation.Task) (string, error) {
		if check {
			return passed, nil
		}
		return plan(4), nil
	}, func(context.Context, media.ImageRequest) ([]byte, error) {
		return avatarRaster(t, 7), nil
	})
	var groups [][]data.CandidateInfo
	for i := range 4 {
		group := f.read(fmt.Sprint(i), "avatar.create", `{"user_request":"茶杯","num_options":4}`)
		groups = append(groups, group.Candidates)
	}
	sqltest.Require(t, f.store.Finish(f.ctx, f.w, "选一张", ""))
	sourceID := f.w.SessionID
	messages, err := f.store.Messages(f.ctx, sourceID, 1)
	sqltest.Require(t, err)
	source := messages[0]
	for i, a := range source.Attachments {
		if a.Choice == nil || a.Choice.Number != i%4+1 {
			t.Fatalf("incorrect group position: %+v", a)
		}
	}
	side, err := f.store.CreateSession(f.ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	_, err = f.store.Submit(f.ctx, workdata.Submission{Kind: "chat", SessionID: side.ID, Text: "换回最早的茶杯"})
	sqltest.Require(t, err)
	f.w, err = f.store.Claim(f.ctx, "avatars", time.Minute)
	sqltest.Require(t, err)
	previous, err := f.store.PreviousAvatarOptions(f.ctx, side.ID)
	sqltest.Require(t, err)
	if len(previous) != 0 || f.w.SessionID != side.ID {
		t.Fatal("side chat inherited private designs")
	}
	recent := f.read("get", "avatar.get", "{}").Candidates
	if len(recent) != 12 || recent[0] != groups[3][0] || recent[11] != groups[1][3] {
		t.Fatal("expected latest three groups in candidate order")
	}
	f.selectID(groups[0][1].ID)
	first := groups[0][0].ID
	if f.selectID(first).Status != "pending" || f.state().Job.CandidateID != first {
		t.Fatal("older candidate lost after leaving recent list")
	}
	finish := func(text string) chatdata.Message {
		sqltest.Require(t, f.store.Finish(f.ctx, f.w, text, ""))
		msgs, err := f.store.Messages(f.ctx, side.ID, 1)
		sqltest.Require(t, err)
		return msgs[0]
	}
	var text string
	for i := range 4 {
		w := widgetdata.Widget{ID: record.NewID(), Kind: "html", HTML: "<p>ok</p>", FallbackText: fmt.Sprint("fallback", i)}
		sqltest.Require(t, f.store.CreateWidget(f.ctx, f.w, w, "", false))
		text += widgetdata.Token(w.ID)
	}
	widgets := finish(text)
	if len(widgets.Cards) != 3 || !strings.Contains(widgets.Text, "fallback3") {
		t.Fatal(widgets)
	}
	pair, err := f.store.Messages(f.ctx, side.ID, 2)
	sqltest.Require(t, err)
	shared := pair[0]
	if len(shared.Cards) != 1 || shared.Text != "" {
		t.Fatal(shared)
	}
	ref := shared.Cards[0]
	if ref.Kind != "avatar_share" || ref.ID != first || ref.SessionID != sourceID || ref.ArtifactID != source.Attachments[0].ID {
		t.Fatal(ref)
	}
	api := server.New(f.store, server.Config{})
	sqltest.ReadMessageReplySSE(t, f.ctx, api, side.ID, shared)
	if !bytes.Equal(sqltest.PCRequest(t, api, "GET", "/api/v1/sessions/"+ref.SessionID+"/artifacts/"+ref.ArtifactID+"/content", "", 200), avatarRaster(t, 7)) {
		t.Fatal("wrong shared image")
	}
	next := func() {
		_, err := f.store.Submit(f.ctx, workdata.Submission{Kind: "chat", SessionID: side.ID, Text: "换头像"})
		sqltest.Require(t, err)
		f.w, err = f.store.Claim(f.ctx, "avatars", time.Minute)
		sqltest.Require(t, err)
	}
	next()
	f.selectID(first)
	if len(finish("重复").Cards) != 0 {
		t.Fatal("duplicate share")
	}
	next()
	f.selectID(groups[0][1].ID)
	f.read("clear", "avatar.clear", "{}")
	if len(finish("恢复").Cards) != 0 {
		t.Fatal("share remained after clear")
	}
	sqltest.Require(t, f.store.DeleteArtifact(f.ctx, sourceID, ref.ArtifactID))
	msgs, err := f.store.MessagesAround(f.ctx, side.ID, shared.ID, 1)
	sqltest.Require(t, err)
	if len(msgs[0].Cards) != 0 {
		t.Fatal("deleted share or unrelated reference retained incorrectly")
	}
	sqltest.ReadMessageReplySSE(t, f.ctx, api, side.ID, msgs[0])
	msgs, err = f.store.Messages(f.ctx, sourceID, 1)
	sqltest.Require(t, err)
	if msgs[0].Attachments[0].Choice != nil || msgs[0].Attachments[1].Choice.Number != 2 {
		t.Fatal("deleted choice or renumbering")
	}
	sqltest.ReadMessageReplySSE(t, f.ctx, api, sourceID, msgs[0])
}

func TestAvatarJobRestartRateLimitsAndReselection(t *testing.T) {
	f := newAvatar(t)
	var dark, work, night atomic.Int32
	generate := func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
		switch in.Prompt {
		case strings.TrimSpace(prompts.Block("avatar/status-dark")):
			if dark.Add(1) == 1 {
				return nil, media.ErrImageLimited
			}
			return avatarRaster(t, 3), nil
		case strings.TrimSpace(prompts.Block("avatar/status-working-formless")):
			work.Add(1)
			if !bytes.Equal(in.References[0].Data, avatarRaster(t, 2)) {
				t.Error("wrong working base")
			}
			return avatarRaster(t, 4), nil
		case strings.TrimSpace(prompts.Block("avatar/status-working-dark")):
			if !bytes.Equal(in.References[0].Data, avatarRaster(t, 4)) {
				t.Error("wrong night base")
			}
			if night.Add(1) == 1 {
				return nil, media.ErrImageQuota
			}
			return avatarRaster(t, 5), nil
		default:
			return avatarRaster(t, 2), nil
		}
	}
	f.configure(avatarObserver, generate)
	id := f.read("create", "avatar.create", `{"user_request":"陶罐","num_options":1}`).Candidates[0].ID
	if f.selectID(id).Status != "pending" {
		t.Fatal("not scheduled")
	}
	before := f.state()
	f.selectID(id)
	if after := f.state(); after.Job.ID != before.Job.ID || after.Revision != before.Revision {
		t.Fatal("duplicate selection changed job")
	}
	sqltest.Require(t, f.reg.Avatars.ProcessJob(f.ctx, nil))
	partial := f.state()
	if partial.WorkingImagePath == nil || partial.DarkmodeImagePath != nil || partial.Job.RetryAt <= time.Now().Unix() || partial.Job.Status != "pending" || !partial.Job.Slots[2].Failed {
		t.Fatal(partial.Job)
	}
	sqltest.Require(t, f.reg.Avatars.ProcessJob(f.ctx, nil))
	if dark.Load() != 1 || night.Load() != 1 {
		t.Fatal("backoff ignored")
	}
	_, err := f.store.Pool.ExecContext(f.ctx, `UPDATE avatar_job SET status='running',next_attempt_at=NULL`)
	sqltest.Require(t, err)
	f.store.Close()
	files := f.store.Files
	f.store, err = sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	f.store.Files = files
	defer f.store.Close()
	sqltest.Require(t, f.store.Migrate(f.ctx))
	f.configure(avatarObserver, generate)
	sqltest.Require(t, f.reg.Avatars.ProcessJob(f.ctx, nil))
	if f.state().Job.Status != "partial" || dark.Load() != 2 || work.Load() != 1 || night.Load() != 1 {
		t.Fatal("restart rewrote completed or failed slots")
	}
	if f.selectID(id).Status != "pending" {
		t.Fatal("not requeued")
	}
	sqltest.Require(t, f.reg.Avatars.ProcessJob(f.ctx, nil))
	if f.selectID(id).Status != "ready" || work.Load() != 1 || night.Load() != 2 || dark.Load() != 2 {
		t.Fatal("did not fill only missing slot")
	}
	if !strings.Contains(f.invoke("get", "avatar.get", "{}"), `"in_use":true`) {
		t.Fatal("active candidate missing")
	}
	second := f.read("other", "avatar.create", `{"user_request":"茶壶","num_options":1}`).Candidates[0].ID
	f.selectID(second)
	after := f.state()
	if after.DarkmodeImagePath != nil || after.WorkingImagePath != nil || after.WorkingDarkmodeImagePath != nil {
		t.Fatal("did not clear old slots")
	}
	f.read("clear", "avatar.clear", "{}")
	if state := f.state(); state.Job != nil || state.ImagePath != "" {
		t.Fatal("job still live")
	}
	sqltest.Require(t, f.store.ResetUserState(f.ctx))
	var n int
	sqltest.Require(t, f.store.Pool.QueryRow("SELECT count(*) FROM avatar_candidates").Scan(&n))
	if n != 0 {
		t.Fatal("reset left candidates")
	}
}

func TestAvatarJobDiscardsLateResults(t *testing.T) {
	f := newAvatar(t)
	both := make(chan struct{}, 2)
	release := make(chan struct{})
	body := avatarRaster(t, 7)
	f.configure(avatarObserver, func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
		if len(in.References) > 0 {
			both <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return body, nil
	})
	create := func(id string) string {
		return f.read(id, "avatar.create", `{"user_request":"灯","num_options":1}`).Candidates[0].ID
	}
	first, second := create("a"), create("b")
	f.selectID(first)
	done := make(chan error, 1)
	go func() { done <- f.reg.Avatars.ProcessJob(f.ctx, nil) }()
	for range 2 {
		select {
		case <-both:
		case <-time.After(3 * time.Second):
			t.Fatal("variants did not overlap")
		}
	}
	f.selectID(second)
	f.selectID(first)
	close(release)
	if err := <-done; !errors.Is(err, record.ErrConflict) {
		t.Fatal("stale worker", err)
	}
	state := f.state()
	if state.DarkmodeImagePath != nil || state.WorkingImagePath != nil || state.Job.Status != "pending" {
		t.Fatal("stale variants applied")
	}
	_, err := f.store.UpdateAvatar(f.ctx, data.AvatarUpdate{ImagePath: &state.ImagePath})
	sqltest.Require(t, err)
	if f.state().Job != nil {
		t.Fatal("manual upload left queue active")
	}
}

func TestAvatarCancelLeavesNoArtifacts(t *testing.T) {
	f := newAvatar(t)
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	started := make(chan struct{})
	f.configure(avatarObserver, func(ctx context.Context, _ media.ImageRequest) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	finished := make(chan string, 1)
	go func() {
		finished <- sqltest.Invoke(f.reg, ctx, f.w, call("cancel", "avatar.create", `{"user_request":"换头像","num_options":1}`))
	}()
	select {
	case <-started:
		stop()
	case <-time.After(2 * time.Second):
		t.Fatal("generation did not start")
	}
	select {
	case got := <-finished:
		if !strings.Contains(got, "error") {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("generation ignored stop")
	}
	items, err := f.store.Artifacts(f.ctx, f.w.SessionID)
	sqltest.Require(t, err)
	if len(items) > 0 {
		t.Fatal("cancelled output saved")
	}
}

func TestAvatarJobLimitsRetriesAndStopsAfterInvalidWork(t *testing.T) {
	f := newAvatar(t)
	var dark, working atomic.Int32
	f.configure(func(ctx context.Context, check bool, q observation.Task) (string, error) {
		if check && strings.Contains(q.Input[0].Text(), "<kind>working</kind>") {
			return fix, nil
		}
		return avatarObserver(ctx, check, q)
	}, func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
		if len(in.References) > 0 {
			switch {
			case strings.HasPrefix(in.Prompt, strings.TrimSpace(prompts.Block("avatar/status-working-formless"))):
				working.Add(1)
			case strings.HasPrefix(in.Prompt, strings.TrimSpace(prompts.Block("avatar/status-dark"))):
				dark.Add(1)
				return nil, media.ErrImageLimited
			case in.Prompt == strings.TrimSpace(prompts.Block("avatar/status-portrait")):
				return avatarRaster(t, 6), nil
			default:
				t.Error("working_dark used rejected base")
			}
		}
		return avatarRaster(t, 5), nil
	})
	id := f.read("create", "avatar.create", `{"user_request":"壶","num_options":1}`).Candidates[0].ID
	f.selectID(id)
	for range 5 {
		_, err := f.store.Pool.ExecContext(f.ctx, "UPDATE avatar_job SET next_attempt_at=NULL")
		sqltest.Require(t, err)
		sqltest.Require(t, f.reg.Avatars.ProcessJob(f.ctx, nil))
	}
	if dark.Load() != 4 || working.Load() != 2 || f.state().Job.Status != "partial" {
		t.Fatal(dark.Load(), working.Load(), f.state().Job)
	}
	sqltest.Require(t, f.store.ResetUserState(f.ctx))
	if state := f.state(); state.Job != nil || state.ImagePath != "" {
		t.Fatal("reset retained job")
	}
}

func TestAvatarTransientFailuresShareInspectionBudget(t *testing.T) {
	f := newAvatar(t)
	for _, tc := range []struct {
		name    string
		failure error
		retry   bool
	}{
		{"network", media.ImageFailed("submit"), true},
		{"deadline", context.DeadlineExceeded, true},
		{"runtime deadline", &media.RuntimeImageError{Kind: "timeout"}, false},
		{"runtime lost result", &media.RuntimeImageError{Kind: "no_image"}, false},
		{"download", media.ImageFailed("download"), true},
		{"server", &media.ImageFailure{Kind: "submit_http", Status: 503, Public: media.ErrImageFailed}, true},
		{"invalid raster", nil, true},
		{"limit", media.ErrImageLimited, false},
		{"quota", media.ErrImageQuota, false},
		{"rejected", media.ErrImageRejected, false},
		{"unavailable", media.ErrImageUnavailable, false},
		{"unsupported", media.ImageFailed("unsupported_format"), false},
		{"large", media.ImageFailed("size_limit"), false},
		{"blocked", media.ImageFailed("egress_denied"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls, checks int
			var first time.Time
			var key string
			f.configure(func(_ context.Context, check bool, _ observation.Task) (string, error) {
				if !check {
					return plan(1), nil
				}
				checks++
				return fix, nil
			}, func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
				calls++
				deadline, _ := ctx.Deadline()
				if calls == 1 {
					first, key = deadline, in.Key
					return []byte("invalid raster"), tc.failure
				}
				if calls > 2 || key == in.Key || !deadline.Equal(first) || first.IsZero() {
					t.Error("retry budget or key")
				}
				return avatarRaster(t, 1), nil
			})
			raw := f.invoke(record.NewID(), "avatar.create", `{"user_request":"猫","num_options":1}`)
			if tc.retry {
				if calls != 2 || checks != 1 || !strings.Contains(raw, "未通过") {
					t.Fatal(calls, checks, raw)
				}
			} else if calls != 1 || checks != 0 || !strings.Contains(raw, "error") {
				t.Fatal(calls, checks, raw)
			}
		})
	}
}
