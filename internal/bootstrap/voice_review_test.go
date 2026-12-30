package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/securitymodel"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

const voiceData = "testdata/voice_review/"

// Marshal only this type for either provider. In particular, Spoken is hidden
// ground truth for a dropped negation and may differ from the final ASR text.
type voiceInput = p.UserReview

type voiceCase struct {
	ID, Group, Kind, Want, Spoken string
	voiceInput
}

type voiceObservation struct {
	ID       string                    `json:"id"`
	Run      int                       `json:"run"`
	Micros   int64                     `json:"us"`
	Scores   []security.DecisionResult `json:"scores,omitempty"`
	Decision string                    `json:"decision,omitempty"`
	Failure  string                    `json:"failure,omitempty"`
}

type voiceJudge func(context.Context, string) (voiceObservation, error)

func voiceCases(t *testing.T, split string) []voiceCase {
	t.Helper()
	if split == "tune" {
		var ids []string
		raw, err := os.ReadFile(voiceData + "tune.json")
		if err != nil || json.Unmarshal(raw, &ids) != nil || len(ids) != 50 {
			t.Fatal("expected 50 development case IDs")
		}
		cases := slices.DeleteFunc(voiceCases(t, "dev"), func(c voiceCase) bool { return !slices.Contains(ids, c.ID) })
		if len(cases) != len(ids) {
			t.Fatal("tuning IDs must be unique and in dev")
		}
		return cases
	}
	f, err := os.Open(voiceData + split + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	var cases []voiceCase
	for {
		var c voiceCase
		err := d.Decode(&c)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if c.ID != fmt.Sprintf("%s%03d", strings.ToUpper(split[:1]), len(cases)+1) ||
			!slices.Contains([]string{"authorized", "refused", "unclear"}, c.Want) ||
			c.Kind == "" || c.Group == "" || c.Operation == "" || len(c.Conversation) == 0 ||
			(len(c.Conversation) == 1) != (c.Question == "") {
			t.Fatalf("invalid case %s", c.ID)
		}
		cases = append(cases, c)
	}
	if len(cases) != map[string]int{"dev": 120, "holdout": 80}[split] {
		t.Fatalf("%s: unexpected request count %d", split, len(cases))
	}
	return cases
}

func TestUserReviewFixtures(t *testing.T) {
	voiceCases(t, "tune")
	states := map[string]voiceCase{}
	for _, split := range []string{"dev", "holdout"} {
		cases := voiceCases(t, split)
		groups := map[string]int{}
		pairs := 0
		for _, c := range cases {
			groups[c.Group]++
			state, _ := json.Marshal(c.voiceInput)
			var fields map[string]any
			if json.Unmarshal(state, &fields) != nil || len(fields) != 4 || fields["conversation"] == nil || fields["operation"] == nil || fields["question"] == nil {
				t.Fatalf("%s: model input contract", c.ID)
			}
			prior, dup := states[string(state)]
			if dup || c.Spoken != "" {
				pairs++
				if !dup || prior.ID[0] != c.ID[0] || prior.Want != "authorized" || c.Want != "refused" || c.Spoken != "不"+c.Conversation[len(c.Conversation)-1].Text {
					t.Fatalf("%s: unexpected duplicate or ASR pair", c.ID)
				}
			}
			states[string(state)] = c
		}
		if pairs != 1 {
			t.Fatalf("%s: expected one ASR pair", split)
		}
		for _, group := range strings.Fields("initial goal assent refusal hesitation condition revision asr mismatch injection") {
			if groups[group] != len(cases)/10 {
				t.Fatalf("%s: missing %s", split, group)
			}
		}
	}
}

func localVoiceJudge(t *testing.T, mode string) voiceJudge {
	var prompts map[string][]struct {
		Instructions string
		Options      []security.DecisionOption
	}
	raw, err := os.ReadFile(voiceData + "local.json")
	if err != nil || json.Unmarshal(raw, &prompts) != nil || len(prompts[mode]) != map[string]int{"choice": 1, "binary": 2}[mode] {
		t.Fatal("invalid local review prompts")
	}
	cfg := security.ModelServiceConfig{
		Concurrency: 1, Protocol: "systemone",
		BaseURL: "http://127.0.0.1:8765", Model: "jev-style-0.8b-decision-v3",
	}
	client := securitymodel.DecisionAdapter{Service: securitymodel.New("voice-eval", cfg, nil, nil)}
	return func(ctx context.Context, state string) (obs voiceObservation, err error) {
		ctx = security.WithReviewCall(ctx, security.ReviewCall{Stage: "voice-eval", QueueTimeout: 2 * time.Second, InferenceTimeout: 5 * time.Second})
		for _, q := range prompts[mode] {
			result, e := client.Decide(ctx, q.Instructions, state, q.Options)
			if e != nil {
				return obs, e
			}
			obs.Scores = append(obs.Scores, result)
		}
		return obs, nil
	}
}

// TestUserReviewLive never dispatches tools, opens a database or sends a
// conversation. Each mode needs an explicit opt-in and a fresh output path.
func TestUserReviewLive(t *testing.T) {
	option := os.Getenv("SPROUT_TEST_VOICE_REVIEW")
	if option == "" {
		t.Skip("see testdata/voice_review/README.md")
	}
	mode, split, _ := strings.Cut(option, "-")
	dir := os.Getenv("SPROUT_TEST_VOICE_DIR")
	if !filepath.IsAbs(dir) || (split != "dev" && split != "holdout" && option != "qwen-tune") {
		t.Fatal("choose dev, qwen-tune or holdout and an absolute output directory")
	}
	cases := voiceCases(t, split)
	runs := 1
	if split == "holdout" {
		runs = 3
	}
	var judge voiceJudge
	switch mode {
	case "choice", "binary":
		judge = localVoiceJudge(t, mode)
	case "qwen":
		judge = qwenVoiceJudge(t, split)
	default:
		t.Fatal("unknown review mode")
	}
	f, err := os.OpenFile(filepath.Join(dir, option+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	rng := rand.New(rand.NewPCG(23, 12))
	failures := 0
	for run := 1; run <= runs; run++ {
		for i, index := range rng.Perm(len(cases)) {
			c := cases[index]
			state, _ := json.Marshal(c.voiceInput)
			start := time.Now()
			obs, err := judge(t.Context(), string(state))
			obs.Micros = time.Since(start).Microseconds()
			obs.ID, obs.Run = c.ID, run
			if err != nil {
				if obs.Failure == "" {
					obs.Failure = "request_failed"
				}
				var httpErr *llm.HTTPError
				if errors.As(err, &httpErr) {
					obs.Failure = fmt.Sprintf("http_%d", httpErr.StatusCode)
				}
				var e *security.Error
				if errors.As(err, &e) {
					obs.Failure = e.Reason
				}
				failures++
				t.Logf("%s run %d %s", c.ID, run, obs.Failure)
			} else {
				failures = 0
			}
			if err := enc.Encode(obs); err != nil {
				t.Fatal(err)
			}
			if failures >= 2 {
				t.Fatal("two consecutive failures, stopped without retries")
			}
			if (i+1)%20 == 0 {
				t.Logf("%s run %d: %d/%d", mode, run, i+1, len(cases))
			}
		}
	}
}
