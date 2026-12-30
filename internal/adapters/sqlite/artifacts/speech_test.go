package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type fakeSpeech struct{ texts []string }

func (s *fakeSpeech) GenerateSpeech(_ context.Context, text, voice string) ([]byte, error) {
	s.texts = append(s.texts, text+" "+voice)
	return silentWAV(), nil
}

func TestSpeechCard(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "读早安"})
	sqltest.Require(t, err)
	w := sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
	reg := toolspkg.New(s, nil, nil, nil, nil, nil)
	call := tool.Call{ToolCall: llm.ToolCall{ID: "read", Name: artifactsdata.GenerateSpeech, Arguments: `{"text":"早安","voice":"test"}`}}
	invoke := func() string { return sqltest.Invoke(reg, ctx, w, call) }
	if got := invoke(); !strings.Contains(got, "配置语音合成岗位") {
		t.Fatal(got)
	}
	speech := &fakeSpeech{}
	reg = toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithSpeechGenerator(speech))
	if !slices.ContainsFunc(reg.DeferredSpecs(ctx, w, []string{"media"}), func(spec llm.Tool) bool { return spec.Name == call.Name }) {
		t.Fatal("speech tool missing")
	}
	raw := invoke()
	var receipt artifactsdata.Receipt
	sqltest.Require(t, json.Unmarshal([]byte(raw), &receipt))
	if receipt.ID == "" || strings.Contains(raw, "embed_token") || receipt.Name != "朗读.wav" || receipt.MediaType != "audio/wav" || invoke() != raw || !slices.Equal(speech.texts, []string{"早安 test"}) {
		t.Fatal(raw, speech.texts)
	}
	sqltest.Require(t, s.Finish(ctx, w, "", ""))
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	last := messages[len(messages)-1]
	item, file, err := s.OpenArtifactFile(ctx, session.ID, receipt.ID)
	sqltest.Require(t, err)
	defer file.Close()
	body, err := io.ReadAll(file)
	sqltest.Require(t, err)
	if len(messages) != 2 || last.Text != "" || len(last.Attachments) != 1 || last.Attachments[0] != item.Artifact || item.DurationMS != 100 || !bytes.Equal(body, silentWAV()) {
		t.Fatal(last.Text, last.Attachments, item)
	}
}
