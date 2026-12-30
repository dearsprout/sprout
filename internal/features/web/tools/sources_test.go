package tools

import (
	"context"
	"encoding/json"
	"testing"

	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func resolveReceipt(ctx context.Context, w workdata.Work, a rttool.Arguments) (string, error) {
	o, e := observations(ctx, w)
	if e != nil {
		return "", e
	}
	return o.Resolve(a.Text("url"), int(a.Integer("outlink_idx")))
}
func TestPublicReadRequiresExactSourceAndActualFetchOutlink(t *testing.T) {
	const address = "https://example.org/article?id=7"
	args := rttool.Arguments{"url": json.RawMessage(`"` + address + `"`)}
	root := workdata.Work{Submission: workdata.Submission{Text: "Read " + address}}
	if got, err := resolveReceipt(context.Background(), root, args); err != nil || got != address {
		t.Fatalf("user URL: %q %v", got, err)
	}
	child := root
	child.DelegationRecipientID = "parent"
	if _, err := resolveReceipt(context.Background(), child, args); err == nil {
		t.Fatal("brief laundering accepted")
	}
	child.InheritedSources = `["` + address + `"]`
	if _, err := resolveReceipt(context.Background(), child, args); err != nil {
		t.Fatal(err)
	}
	args["url"] = json.RawMessage(`"https://example.org/article?id=8"`)
	if _, err := resolveReceipt(context.Background(), child, args); err == nil {
		t.Fatal("invented opaque ID accepted")
	}
	args["url"] = json.RawMessage(`"` + address + `"`)
	args["outlink_idx"] = json.RawMessage(`2`)
	messages := []runagent.Item{
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "browser.open"}, Step: 3}}...),
		runagent.ToolResult("read", 3, toolresult.ToolCompleted, `{"status":"success","url":"`+address+`","links":[{"index":2,"url":"https://example.org/exact?x=2"}]}`),
	}
	ctx := assistantdata.WithTranscript(context.Background(), messages)
	if got, err := resolveReceipt(ctx, child, args); err != nil || got != "https://example.org/exact?x=2" {
		t.Fatalf("observed outlink: %q %v", got, err)
	}
	messages[0].Parts[0].ToolCall.Name = "file.write"
	if _, err := resolveReceipt(ctx, child, args); err == nil {
		t.Fatal("write receipt fabricated a page")
	}
	messages[0].Parts[0].ToolCall.Name = "browser.open"
	messages[1].ToolRound = 4
	if _, err := resolveReceipt(ctx, child, args); err == nil {
		t.Fatal("wrong-round page accepted")
	}
}
