package assistant

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestIndependentModelReadRuntimeCheckpointResume(t *testing.T) {
	root, private := t.TempDir(), t.TempDir()
	files, err := fileexec.Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	var imageBytes bytes.Buffer
	if err = png.Encode(&imageBytes, image.NewNRGBA(image.Rect(0, 0, 6, 4))); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "synthetic.png"), imageBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if !bytes.Contains(body, []byte(base64.StdEncoding.EncodeToString(imageBytes.Bytes()))) || !bytes.Contains(body, []byte(`"type":"image_url"`)) {
			t.Error("provider request had metadata but not real image bytes")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Synthetic response."}}]}`)
	}))
	defer server.Close()
	store := &workStore{}
	runtime := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(files))
	work := workdata.Work{Submission: workdata.Submission{ID: "independent-image-work", SessionID: "independent-image-session", Kind: "chat"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"synthetic.png"}`, ID: "read-image", Name: "file.read"}, Step: 1}
	cp := runFixture{Version: 1, System: "synthetic image fixture", Rounds: 1, Pending: []rttool.Call{call}, Messages: []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)}}
	if err = runtime.executeTool(t.Context(), work, &cp); err != nil {
		t.Fatal(err)
	}
	last := store.last.Messages[len(store.last.Messages)-1]
	if len(last.Images) != 1 || last.ToolOutcome != toolresult.ToolCompleted || len(last.Images[0].Data) != 0 {
		t.Fatalf("lost image ref: %+v", last)
	}
	raw, err := json.Marshal(store.last)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(imageBytes.Bytes()))) {
		t.Fatal("base64 persisted in checkpoint")
	}
	if err = files.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(root, "synthetic.png")); err != nil {
		t.Fatal(err)
	}
	files, err = fileexec.Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	cp, err = decodeTurnFixture(raw)
	if err != nil {
		t.Fatal(err)
	}
	runtime = newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(files))
	if _, err = runtime.modelRound(t.Context(), work, &cp); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || cp.Final != "Synthetic response." {
		t.Fatal(calls, cp.Final)
	}
	for _, message := range cp.Messages {
		for _, img := range message.Images {
			if len(img.Data) != 0 {
				t.Fatal("hydration mutated checkpoint")
			}
		}
	}
	// A different conversation cannot reach the provider with the saved reference.
	cp, err = decodeTurnFixture(raw)
	if err != nil {
		t.Fatal(err)
	}
	work.SessionID = "other-conversation"
	store.failure = ""
	_, err = runtime.modelRound(t.Context(), work, &cp)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !strings.Contains(store.failure, "image") {
		t.Fatal("cross-session resume did not fail before HTTP", calls, store.failure)
	}
}

func TestBrowserScreenshotReplacesPreviousViewPreservesFileImages(t *testing.T) {
	cp := runFixture{Version: 1, System: "fixture", Rounds: 1, Messages: []runagent.Item{runagent.ToolResult("", 0, "", "", []media.ModelImage{{SHA256: "file", Bytes: 1}}...)}}
	for i := 0; i < 20; i++ {
		call := rttool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: "browser.observe"}}
		cp.Messages = append(cp.Messages, runagent.ToolResult(call.ID, 1, toolresult.ToolCompleted, "page", media.ModelImage{Source: "browser", SHA256: fmt.Sprint(i), Bytes: 1}))
	}
	cp.Messages = dispatch.CurrentImages(cp.Messages)
	count := 0
	for _, m := range cp.Messages {
		count += len(m.Images)
	}
	if count != 2 || cp.Messages[0].Images[0].SHA256 != "file" || len(cp.Messages[len(cp.Messages)-1].Images) != 1 {
		t.Fatal("image context accumulated or file image removed")
	}
}
