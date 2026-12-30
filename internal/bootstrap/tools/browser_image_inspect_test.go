package tools

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	workspace "github.com/dearsprout/sprout/internal/adapters/exec/files"
	browsertools "github.com/dearsprout/sprout/internal/features/browser/tools"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestSavedBrowserInspectionCropAndIsolation(t *testing.T) {
	files, err := workspace.Open(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	source := image.NewRGBA(image.Rect(0, 0, 100, 80))
	source.Set(25, 20, color.RGBA{R: 255, A: 255})
	var data bytes.Buffer
	if err = png.Encode(&data, source); err != nil {
		t.Fatal(err)
	}
	img, _, err := media.PrepareModelImage(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img.Source = "browser"
	ref, err := files.SaveModelImage(t.Context(), "session", img)
	if err != nil {
		t.Fatal(err)
	}
	r := New(nil, nil, nil, nil, nil, nil)
	r.workspaceFiles = files
	w := assistantdata.Invocation{Work: workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session"}}, Call: rttool.Call{ToolCall: llm.ToolCall{ID: "inspect"}, Step: 2}}
	ctx := assistantdata.WithTranscript(t.Context(), []runagent.Item{runagent.ToolResult("", 0, toolresult.ToolCompleted, `{"result_id":"r1"}`, []media.ModelImage{ref}...)})
	raw := `{"source":{"screenshot":"i` + ref.SHA256 + `"},"crop":{"x":20,"y":10,"width":40,"height":30},"scale":2,"annotations":[{"points":[[25,20],[25,20],[200,200]]}]}`
	result, err := r.browserTools().InspectBrowserImage(ctx, w, rttool.Arguments{"image": json.RawMessage(raw)})
	if err != nil {
		t.Fatal(err)
	}
	out := result.(assistantdata.ImageResult)
	var receipt struct {
		Width, Height int
		Annotations   struct{ Points, Duplicates, Outside int }
	}
	if err = json.Unmarshal([]byte(out.Text), &receipt); err != nil {
		t.Fatal(err)
	}
	if len(out.Images) != 2 || receipt.Width != 80 || receipt.Height != 60 || receipt.Annotations.Points != 3 || receipt.Annotations.Duplicates != 1 || receipt.Annotations.Outside != 1 {
		t.Fatal(out.Text)
	}
	w.SessionID = "other"
	if _, err = r.browserTools().InspectBrowserImage(ctx, w, rttool.Arguments{"image": json.RawMessage(raw)}); err == nil {
		t.Fatal("cross-session image access")
	}
	for _, raw := range []string{`{"scale":0}`, `{"crop":{"width":4,"height":4}}`, `{"source":{"screenshot":"i1"},"annotations":[{"points":[[1]]}]}`, `{"source":{"receipt":"r","program":1,"frame":0}}`, `{"annotations":[{"points":[[1,2]]}]}`} {
		if _, err = browsertools.DecodeImageInspection(json.RawMessage(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}
