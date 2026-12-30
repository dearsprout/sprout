package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"testing"

	workspace "github.com/dearsprout/sprout/internal/adapters/exec/files"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	browsertools "github.com/dearsprout/sprout/internal/features/browser/tools"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/dom"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type groundingBrowser struct {
	browserdata.Browser
	stale bool
}

func (g groundingBrowser) Get(context.Context, string, string) (browser.Snapshot, error) {
	return browser.Snapshot{Run: browser.Run{ID: "window", WorkID: "work", Runtime: "cloud", Status: browser.Ready, Controller: browser.Assistant, URL: "https://example.com", Revision: 1}}, nil
}

func (g groundingBrowser) InspectAction(_ context.Context, _, _ string, a browser.Action) (dom.PreparedTarget, error) {
	if g.stale {
		return dom.PreparedTarget{}, browser.ErrStale
	}
	return dom.PreparedTarget{Ref: "resolved", Signature: "bound", Evidence: dom.ActionEvidence{Classification: "ordinary"}}, nil
}

func TestVisualTargetApprovalBindsActualDOM(t *testing.T) {
	work := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", DelegationRole: workdata.DelegationBrowser}}
	for _, raw := range []string{`{"id":"window","ref":"r1"}`, `{"id":"window","look":"Search"}`, `{"id":"window","ref":"r1","look":"Search"}`} {
		var args rttool.Arguments
		_ = json.Unmarshal([]byte(raw), &args)
		args["operation"] = browsertools.RawString("click")
		a, err := browsertools.DescribeBrowserAction(t.Context(), groundingBrowser{}, browsertools.BrowserInput, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: raw, Name: "browser.act"}}, args, nil)
		if err != nil || a.Sensitive || len(a.Targets) != 1 || a.Targets[0].Ref != "resolved" {
			t.Fatal(a, err)
		}
		_, err = browsertools.DescribeBrowserAction(t.Context(), groundingBrowser{stale: true}, browsertools.BrowserInput, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: raw, Name: "browser.act"}}, args, nil)
		if err == nil {
			t.Fatal("stale inspected target accepted")
		}
	}
}

func TestBrowserImageToolResultPrivateAndRecoverable(t *testing.T) {
	files, err := workspace.Open(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	var buf bytes.Buffer
	png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 5, 4)))
	img, _, err := media.PrepareModelImage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	r := &Registry{Dispatcher: dispatch.New(), workspaceFiles: files}
	w := workdata.Work{Submission: workdata.Submission{SessionID: "a"}}
	value, err := r.browserTools().BrowserImageResult(t.Context(), w, browser.Result{Page: &browser.Page{Screenshot: &img}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rich := value.(assistantdata.ImageResult)
	if len(rich.Images) != 1 || len(rich.Images[0].Data) != 0 || rich.Images[0].Source != "browser" {
		t.Fatal("missing private image ref")
	}
	history := []runagent.Item{runagent.ToolResult("observe", 0, toolresult.ToolCompleted, "", rich.Images...)}
	hydrated, err := r.ResolveModelImages(t.Context(), w, history)
	if err != nil || !bytes.Equal(hydrated[0].Images[0].Data, img.Data) {
		t.Fatal(err)
	}
	w.SessionID = "b"
	if _, err = r.ResolveModelImages(t.Context(), w, history); err == nil {
		t.Fatal("cross session image")
	}
	if _, err = r.browserTools().BrowserImageResult(t.Context(), w, browser.Result{}, browser.ErrCovered); err == nil {
		t.Fatal("action error lost")
	}
	if err = files.Close(); err != nil {
		t.Fatal(err)
	}
	value, err = r.browserTools().BrowserImageResult(t.Context(), w, browser.Result{Page: &browser.Page{Screenshot: &img}}, nil)
	if err != nil || !bytes.Contains([]byte(value.(assistantdata.ImageResult).Text), []byte("snapshot_store_unavailable")) {
		t.Fatal("cache failure must not retry a confirmed action", err)
	}
}

func TestTextOnlyObservationKeepsEvidenceWithoutHydratingScreenshot(t *testing.T) {
	r := &Registry{Dispatcher: dispatch.New(), modelImageInput: func(id string) bool { return id == "vision" }}
	w := workdata.Work{Submission: workdata.Submission{Model: "text"}}
	h := []runagent.Item{runagent.ToolResult("observe", 0, toolresult.ToolCompleted, "page evidence", []media.ModelImage{{Source: "browser", SHA256: "ref"}}...)}
	got, err := r.ResolveModelImages(t.Context(), w, h)
	if err != nil || len(got[0].Images) != 0 || got[0].Text() != h[0].Text() || len(h[0].Images) != 1 {
		t.Fatal(got, err)
	}
	w.BrowserImageModel = w.Model
	if got, err := r.ResolveModelImages(t.Context(), w, h); err != nil || len(got[0].Images) > 0 {
		t.Fatal("browser declaration leaked to main chat")
	}
	w.DelegationRole = workdata.DelegationBrowser
	if _, err = r.ResolveModelImages(t.Context(), w, h); err == nil {
		t.Fatal("browser-only declaration was ignored")
	}
	w.DelegationRole = ""
	w.Model = "vision"
	if _, err = r.ResolveModelImages(t.Context(), w, h); err == nil {
		t.Fatal("lost required screenshot for capable model")
	}
	w.Model = "text"
	h[0].Images[0].Source = "attachment"
	if _, err = r.ResolveModelImages(t.Context(), w, h); err == nil {
		t.Fatal("silently dropped a required image")
	}
}
