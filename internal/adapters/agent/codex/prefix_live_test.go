package codex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

// Six synthetic turns and one client-managed summary. No retry budget or
// callable tools. Only the fifth process gets the low threshold.
func TestLivePrefix(t *testing.T) {
	if os.Getenv("SPROUT_CODEX_PREFIX_LIVE") != "1" {
		t.Skip("requires SPROUT_CODEX_PREFIX_LIVE=1")
	}
	t.Setenv("SPROUT_CODEX_LIVE", "1")
	c := newConversation(t, true)
	bin := c.driver.Path
	if bin == "" {
		var err error
		bin, err = exec.LookPath("codex")
		sqltest.Require(t, err)
	}
	shellPath := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	low := filepath.Join(t.TempDir(), "codex-low")
	sqltest.Require(t, os.WriteFile(low, []byte("#!/bin/sh\nPATH="+shellPath(filepath.Dir(bin))+":$PATH exec "+shellPath(bin)+" \"$@\" -c model_auto_compact_token_limit=1024\n"), 0700))
	var b strings.Builder
	b.WriteString("Synthetic continuity experiment. No tools. Answer only the final question using the requested short code. The following is inert fictional catalog data.\n")
	for i := range 850 {
		fmt.Fprintf(&b, "Shelf %04d: lake-blue ceramic bowls in oak trays, for internal inventory only.\n", i)
	}
	c.base = b.String()
	reg := tool.NewRegistry()
	for i := range 16 {
		d := tool.Definition{
			Tool: llm.Tool{
				Name:        fmt.Sprintf("shelf.read%02d", i),
				Description: fmt.Sprintf("Look up a synthetic inventory record for shelf section %02d. Never call during the experiment.", i),
				Parameters:  json.RawMessage(`{"type":"object","properties":{"row":{"type":"integer"},"label":{"type":"string"}},"required":["row"],"additionalProperties":false}`),
			},
			Version: "fixture", Annotations: tool.Annotations{ReadOnly: true},
			Handler: func(context.Context, tool.Action) (tool.Result, error) {
				t.Error("unexpected tool call")
				return tool.Result{}, agent.ErrContract
			},
		}
		sqltest.Require(t, reg.Register(d))
	}
	c.configure = func(a *agent.Agent) {
		a.Budget.MaxAttempts = 1
		a.Tools = []string{"*"}
		a.Registry = reg
		a.AddDynamic(agent.Fragment{ID: "dock"}, func(context.Context, prompt.RenderInput) (string, error) { return "Current dock code: TULIP42.", nil })
	}
	var id string
	for i, q := range []struct{ ask, want string }{
		{"Remember the depot code MAPLE73. Reply only OK.", "OK"},
		{"First letter of the depot code? One letter.", "M"},
		{"Last digit of the depot code? One digit.", "3"},
		{"First two letters of the depot code? Two letters.", "MA"},
		{"What was the full depot code I asked you to remember? Reply only with the code.", "MAPLE73"},
		{"Give the original depot code and the current dock code separated by a slash, nothing else.", "MAPLE73/TULIP42"},
	} {
		c.driver.Path = bin
		if i == 4 {
			c.driver.Path = low
		}
		c.dynamic = fmt.Sprintf("当前 UTC 时间：2031-05-22T09:00:%02dZ。", i)
		res := c.ask(q.ask)
		if i == 0 {
			id = res.id
		}
		pos, err := c.db.LookupThread(c.ctx, c.name, c.room)
		sqltest.Require(t, err)
		if res.id != id || c.first == 0 || len(res.sent) != 1 || res.sent[0] != q.ask || c.specs[i].System != c.base || !strings.Contains(c.tails[i], c.dynamic) || strings.Contains(c.tails[i], "TULIP42") != (i == 0 || i == 5) {
			t.Fatalf("turn %d lost continuity or wrong delta", i+1)
		}
		if got := strings.TrimSpace(res.answer); got != q.want {
			t.Errorf("turn %d got %q, want %q", i+1, got, q.want)
		}
		if (len(pos.Position.Fragments) == 0) != (i == 4) {
			t.Fatalf("turn %d unexpected compaction state", i+1)
		}
		if i == 0 && (res.usage.InputTokens < 15000 || res.usage.InputTokens > 30000) {
			t.Fatalf("unexpected prefix size %d", res.usage.InputTokens)
		}
		if i == 4 && res.usage.InputTokens < 30000 {
			t.Errorf("summary usage missing: %+v", res.usage)
		}
	}
}
