package codex_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/codex"
	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/externaltest"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func live(t *testing.T) (codex.Driver, context.Context) {
	t.Helper()
	if os.Getenv("SPROUT_CODEX_LIVE") != "1" {
		t.Skip("requires SPROUT_CODEX_LIVE=1")
	}
	d := codex.Driver{Home: t.TempDir(), Path: os.Getenv("SPROUT_TEST_CODEX_BIN")}
	if err := os.Chmod(d.Home, 0700); err != nil {
		t.Fatal(err)
	}
	user, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(user, ".codex")
	path := d.Path
	if path == "" {
		path, err = exec.LookPath("codex")
		if err != nil {
			t.Fatal(err)
		}
	}
	type state struct {
		time time.Time
		mode os.FileMode
	}
	check := func() (s [2]state) {
		cmd := exec.Command(path, "login", "status")
		cmd.Dir = d.Home
		cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "Logged in using ChatGPT") {
			t.Fatal("ChatGPT login unavailable")
		}
		for i, k := range []string{"auth.json", "config.toml"} {
			v, e := os.Stat(filepath.Join(home, k))
			if e != nil {
				t.Fatal(e)
			}
			s[i] = state{v.ModTime(), v.Mode()}
		}
		return s
	}
	before := check()
	t.Cleanup(func() {
		if check() != before {
			t.Error("user config or login metadata changed")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	t.Cleanup(cancel)
	return d, ctx
}

func TestLiveInspect(t *testing.T) {
	d, ctx := live(t)
	status, err := d.Inspect(ctx, true)
	if err != nil || !status.LoggedIn || len(status.Models) == 0 || status.Version == "" {
		t.Fatalf("inspect %v, version=%s loggedIn=%v models=%d", err, status.Version, status.LoggedIn, len(status.Models))
	}
	t.Log(status.Version, status.Models, status.Limits != nil)
}

const testModel = "gpt-6.3-astra"

type readHost struct{ calls atomic.Int32 }

func (h *readHost) List() []external.Definition {
	return []external.Definition{{Tool: llm.Tool{Name: "probe.read", Description: "Return the sample code", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}, Annotations: tool.Annotations{ReadOnly: true}}}
}
func (h *readHost) Call(ctx context.Context, name string, _ json.RawMessage) (external.ToolResult, error) {
	if name != "probe.read" {
		return external.ToolResult{}, external.Other
	}
	h.calls.Add(1)
	return external.ToolResult{Text: "iris-314"}, nil
}

func TestLiveRead(t *testing.T) {
	d, ctx := live(t)
	h := new(readHost)
	service, err := (toolserver.Server{}).Open(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	start := time.Now()
	th, err := d.Open(ctx, external.ThreadSpec{Model: testModel, Thinking: "low", System: "Start the final answer with SPRING. Use only the sample tool when asked.", Tools: service.Endpoint()})
	if err != nil {
		t.Fatal("open", err)
	}
	defer th.Close()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err = png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	msg := llm.Text("user", "Call probe.read exactly once. Report its sample code, the color of this square in English, then list every tool name you can see, including native tools. Do not call anything else. Keep it short.")
	msg.Parts = append(msg.Parts, llm.Part{Type: "image", Image: &llm.Image{MediaType: "image/png", Data: b.Bytes()}})
	events, err := th.Prompt(ctx, external.Input{Messages: []llm.Message{msg}})
	if err != nil {
		t.Fatal("prompt", err)
	}
	var text string
	var first time.Duration
	var done bool
	for e := range events {
		switch e.Kind {
		case external.TextDelta:
			if first == 0 {
				first = time.Since(start)
			}
		case external.MessageDone:
			text = e.Text
		case external.Usage:
			t.Log("usage", e.Usage)
		case external.Permission:
			_ = th.Answer(ctx, e.RequestID, external.Deny)
			t.Errorf("native request %s", e.Operation.Name)
		case external.TurnFailed:
			t.Fatal("failed", e.Failure)
		case external.TurnDone:
			done = true
		}
	}
	t.Logf("first=%v total=%v calls=%d result=%s", first, time.Since(start), h.calls.Load(), text)
	for _, toolName := range []string{"exec_command", "functions.exec", "apply_patch", "send_message_to_user", "web_search", "spawn_agent", "image_generation", "view_image", "shell_command"} {
		if strings.Contains(text, toolName) {
			t.Errorf("unexpected native tool %s", toolName)
		}
	}
	if !done || first == 0 || h.calls.Load() != 1 || !strings.Contains(text, "SPRING") || !strings.Contains(text, "iris-314") || !strings.Contains(strings.ToLower(text), "red") {
		t.Fatal("read/image/stream failed")
	}
}

func TestLiveSchemaAndCancel(t *testing.T) {
	d, ctx := live(t)
	for _, cancel := range []bool{false, true} {
		start := time.Now()
		th, err := d.Open(ctx, external.ThreadSpec{Model: testModel, Thinking: "low", System: "Answer the single synthetic question.", Isolated: true})
		if err != nil {
			t.Fatal(err)
		}
		defer th.Close()
		in := external.Input{Messages: []llm.Message{llm.Text("user", "Report blue as the color.")}, Schema: json.RawMessage(`{"type":"object","properties":{"color":{"type":"string","enum":["blue"]}},"required":["color"],"additionalProperties":false}`)}
		if cancel {
			in = external.Input{Messages: []llm.Message{llm.Text("user", "Count from one to fifty in English.")}}
		}
		ch, err := th.Prompt(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		var first time.Duration
		var text string
		var complete, interrupted bool
		for e := range ch {
			switch e.Kind {
			case external.TextDelta:
				if first == 0 {
					first = time.Since(start)
					if cancel {
						if err := th.Cancel(ctx); err != nil {
							t.Fatal("interrupt", err)
						}
					}
				}
			case external.MessageDone:
				text = e.Text
			case external.TurnDone:
				complete = true
			case external.TurnFailed:
				interrupted = e.Failure == external.Interrupted
			case external.Permission:
				t.Fatal("unexpected permission")
			}
		}
		th.Close()
		t.Logf("cancel=%v first=%v total=%v", cancel, first, time.Since(start))
		var result struct{ Color string }
		if cancel && !interrupted || !cancel && (!complete || json.Unmarshal([]byte(text), &result) != nil || result.Color != "blue") {
			t.Fatal("unexpected completion", complete, interrupted)
		}
	}
}

func TestLiveApprovalRestart(t *testing.T) {
	d, ctx := live(t)
	externaltest.ApprovalRestart(t, ctx, d, testModel, "low")
}

// Exercise the same SQLite restart path without an account or network service.
func TestOfflineApprovalRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	externaltest.ApprovalRestartDecisions(t, ctx, codex.Driver{Path: path, Home: filepath.Join(t.TempDir(), "private")}, "restart", "low")
}
