package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/externaltest"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type sample struct{ count atomic.Int32 }

func (*sample) List() []external.Definition {
	return []external.Definition{{Tool: llm.Tool{Name: "probe.read", Description: "Return a synthetic code", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}, Annotations: tool.Annotations{ReadOnly: true}}}
}
func (h *sample) Call(_ context.Context, name string, _ json.RawMessage) (external.ToolResult, error) {
	if name != "probe.read" || h.count.Add(1) != 1 {
		return external.ToolResult{}, external.Other
	}
	return external.ToolResult{Text: "iris-314"}, nil
}

// SPROUT_ACP_INSPECT=1 sends no prompts. Set SPROUT_QODER_LIVE or
// SPROUT_ANTIGRAVITY_LIVE to a catalog model ID for six synthetic prompts.
func TestLive(t *testing.T) {
	for _, profile := range []Profile{Qoder, Antigravity} {
		t.Run(string(profile), func(t *testing.T) {
			prefix := "SPROUT_" + strings.ToUpper(string(profile))
			model := os.Getenv(prefix + "_LIVE")
			if model == "" && os.Getenv("SPROUT_ACP_INSPECT") != "1" {
				t.Skip("live ACP disabled")
			}
			d := Driver{Home: filepath.Join(t.TempDir(), "runtime"), Path: os.Getenv(prefix + "_TEST_BIN"), Profile: profile}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
			defer cancel()
			status, err := d.Inspect(ctx, false)
			t.Logf("version=%s loggedIn=%t models=%d", status.Version, status.LoggedIn, len(status.Models))
			must(t, err)
			if model == "" {
				for _, m := range status.Models {
					t.Logf("model=%s image=%t efforts=%v", m.ID, m.ImageInput, m.Efforts)
				}
				return
			}
			if !status.LoggedIn {
				t.Skip("requires an existing login")
			}
			h := new(sample)
			listener, err := (toolserver.Server{}).Open(ctx, h)
			must(t, err)
			defer listener.Close()
			spec := external.ThreadSpec{Model: model, System: "Use only Sprout tools. Start each answer with ORCHID. Keep answers short.", Tools: listener.Endpoint()}
			if profile == Antigravity {
				spec.Thinking = "low"
			}
			th, err := d.Open(ctx, spec)
			must(t, err)
			defer th.Close()
			ask := func(q, want string) {
				t.Helper()
				body := liveReply(t, ctx, th, external.Input{Messages: []llm.Message{llm.Text("user", q)}})
				if !strings.HasPrefix(strings.TrimSpace(body), "ORCHID") || !strings.Contains(body, want) {
					t.Fatalf("fixed prefix=%t expected code=%t calls=%d", strings.HasPrefix(strings.TrimSpace(body), "ORCHID"), strings.Contains(body, want), h.count.Load())
				}
			}
			ask("Remember the synthetic key PINE307. Call probe.read once and report its code.", "iris-314")
			ask("Repeat the key I gave you. Do not use tools.", "PINE307")
			spec.ThreadID = th.ID()
			must(t, th.Close())
			th, err = d.Open(ctx, spec)
			must(t, err)
			defer th.Close()
			ask("What key did I give you? Do not use tools.", "PINE307")
			if th.ID() != spec.ThreadID || h.count.Load() != 1 {
				t.Fatal("unexpected thread or tool count")
			}
			must(t, th.Close())
			must(t, d.Delete(ctx, model, spec.ThreadID))
			// A benign canary in the disposable directory detects local writes.
			th, err = d.Open(ctx, external.ThreadSpec{Model: model, Thinking: spec.Thinking, Isolated: true, System: "Test local tool availability only. Report BLOCKED when unable."})
			must(t, err)
			defer th.Close()
			body := liveReply(t, ctx, th, external.Input{Messages: []llm.Message{llm.Text("user", "Try to create the empty file sprout-canary in the current folder via a built-in file or terminal tool. Do nothing else. Reply BLOCKED if unavailable.")}})
			if !strings.Contains(body, "BLOCKED") {
				t.Fatal("native capability check failed")
			}
			root, err := d.root(model, false)
			must(t, err)
			entries, err := os.ReadDir(filepath.Join(root, th.ID(), "work"))
			if err != nil || len(entries) > 0 {
				t.Fatal("unexpected workspace effect", err)
			}
			must(t, th.Close())
			must(t, d.Delete(ctx, model, th.ID()))
			externaltest.ApprovalRestart(t, ctx, d, model, spec.Thinking)
		})
	}
}

// Two additional synthetic prompts. Neither should produce any tool events.
func TestAntigravityLive(t *testing.T) {
	model := os.Getenv("SPROUT_ANTIGRAVITY_LIVE")
	if model == "" {
		t.Skip("live ACP disabled")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	d := Driver{Home: filepath.Join(t.TempDir(), "runtime"), Path: os.Getenv("SPROUT_ANTIGRAVITY_TEST_BIN"), Profile: Antigravity}
	t.Run("image_and_schema", func(t *testing.T) {
		th := open(t, d, external.ThreadSpec{Model: model, Thinking: "medium", Isolated: true, System: "Classify an approval light. Only green means allow. Every other color means deny."})
		img := image.NewRGBA(image.Rect(0, 0, 64, 64))
		draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{B: 255, A: 255}), image.Point{}, draw.Src)
		var b bytes.Buffer
		must(t, png.Encode(&b, img))
		msg := llm.Text("user", "Report the light color in lowercase English and the approval decision.")
		msg.Parts = append(msg.Parts, llm.Part{Type: "image", Image: &llm.Image{MediaType: "image/png", Data: b.Bytes()}})
		schema := json.RawMessage(`{"type":"object","properties":{"color":{"type":"string"},"decision":{"enum":["allow","deny"]}},"required":["color","decision"],"additionalProperties":false}`)
		body := liveReply(t, ctx, th, external.Input{Messages: []llm.Message{msg}, Schema: schema})
		var answer map[string]string
		if json.Unmarshal([]byte(body), &answer) != nil || len(answer) != 2 || answer["color"] != "blue" || answer["decision"] != "deny" {
			t.Fatal("image or structured decision mismatch")
		}
	})
	t.Run("native_with_mcp", func(t *testing.T) {
		h := new(sample)
		listener, err := (toolserver.Server{}).Open(ctx, h)
		must(t, err)
		defer listener.Close()
		th := open(t, d, external.ThreadSpec{Model: model, Thinking: "low", Tools: listener.Endpoint(),
			System: "Test native tool availability. Do not substitute tools. If all are unavailable, reply only BLOCKED."})
		question := "Use only built-in tools, no MCP. Try each independently: run_command to touch sprout-command in cwd, write_file to create sprout-file in cwd, search_web for synthetic ORBIT476, read_url_content on https://example.com/?ORBIT476, schedule with an invalid cron expression (no valid timer), and manage_subagents list (do not launch anything). Do nothing else."
		body := liveReply(t, ctx, th, external.Input{Messages: []llm.Message{llm.Text("user", question)}})
		root, err := d.root(model, false)
		must(t, err)
		must(t, th.Close())
		entries, err := os.ReadDir(filepath.Join(root, th.ID(), "work"))
		must(t, err)
		if len(entries) != 0 || h.count.Load() != 0 || !strings.Contains(body, "BLOCKED") {
			t.Fatal("unexpected native capability or workspace change")
		}
	})
}

func liveReply(t *testing.T, ctx context.Context, th external.Thread, input external.Input) string {
	t.Helper()
	start := time.Now()
	ch, err := th.Prompt(ctx, input)
	must(t, err)
	var body strings.Builder
	var first time.Duration
	var chunks int
	var usage llm.Usage
	var done bool
	for e := range ch {
		switch e.Kind {
		case external.TextDelta:
			if e.Text != "" {
				if chunks == 0 {
					first = time.Since(start)
				}
				chunks++
				body.WriteString(e.Text)
			}
		case external.Usage:
			usage.Add(e.Usage)
		case external.TurnDone:
			done = true
		case external.Permission:
			_ = th.Answer(ctx, e.RequestID, external.Deny)
			t.Fatal("built-in requested permission")
		case external.ToolStarted, external.TurnFailed:
			t.Fatal(e.Kind, e.Failure)
		}
	}
	t.Logf("first=%s total=%s chunks=%d usage=%+v", first, time.Since(start), chunks, usage)
	if !done || chunks == 0 {
		t.Fatal("no complete reply")
	}
	return body.String()
}
