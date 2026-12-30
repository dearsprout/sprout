package assistant

import (
	"context"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/extensions"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/skins"
	skindata "github.com/dearsprout/sprout/internal/features/skins/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type termStore struct{ state skindata.State }

func (s *termStore) SkinState(context.Context) (skindata.State, error) { return s.state, nil }
func (s *termStore) CommitSkin(_ context.Context, state skindata.State, _ string, _ *workdata.Work, _ *skindata.Card) error {
	state.Revision++
	s.state = state
	return nil
}

func TestSkinTermsInForegroundModelRequests(t *testing.T) {
	ctx := t.Context()
	builtin, err := fs.Sub(extensions.Skins, "skins")
	if err != nil {
		t.Fatal(err)
	}
	db := &termStore{}
	db.state.Defaults()
	service, err := skins.New(ctx, db, skins.Sources{
		Scan: func(parse skins.ParsePackage, _ func(string, string, error)) map[string]*skins.Package {
			paper, err := parse(builtin, "paper", "builtin")
			if err != nil {
				t.Fatal(err)
			}
			return map[string]*skins.Package{"paper": paper}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	selectSkin := func(id string) {
		t.Helper()
		if _, err := service.Select(ctx, &db.state.Revision, &id, nil); err != nil {
			t.Fatal(err)
		}
	}
	run := func(w workdata.Work) llm.Request {
		t.Helper()
		store := &workStore{}
		m := replies(llm.Assistant("完成"))
		reg := toolspkg.New(store, nil, nil, nil, nil, nil, toolspkg.WithSkins(service))
		r := fixtureRuntime(store, m, nil, nil, reg, testAuthorizer(store))
		traceExecute(t, r, w, m, 1)
		return m.Requests[0]
	}
	const want = "当前皮肤替换了这些功能的名称：应用叫「小册」，灵感叫「便签」，目标叫「计划」，资源叫「书架」。用户说的新名称就是对应功能，回复时使用新名称，工具和参数不变。"
	w := traceWork("chat")
	classic := run(w)
	selectSkin("paper")
	typed := run(w)
	w.VoiceCallID = "call"
	for _, req := range []llm.Request{typed, run(w)} {
		last := len(req.Messages) - 1
		if !slices.Contains(req.CacheBreakpoints, last-1) || strings.Count(req.Messages[last].Text(), want) != 1 ||
			req.System != classic.System || !reflect.DeepEqual(req.Tools, classic.Tools) || !reflect.DeepEqual(req.Messages[:last], classic.Messages[:last]) {
			t.Fatal("expected only the live tail to carry the four renamed features")
		}
	}
	w = traceWork("chat")
	w.Scheduled = true
	background := run(w)
	selectSkin("classic")
	for _, req := range []llm.Request{classic, background, run(traceWork("chat"))} {
		for _, message := range req.Messages {
			if strings.Contains(message.Text(), "当前皮肤替换") {
				t.Fatal("unexpected skin guidance")
			}
		}
	}
}
