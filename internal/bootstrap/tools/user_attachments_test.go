package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type uploadedImageFixture struct{ data []byte }

func (f uploadedImageFixture) ArtifactContent(_ context.Context, session, id string, _ bool) (artifactsdata.Artifact, []byte, error) {
	if session != "test-chat" {
		return artifactsdata.Artifact{}, nil, recorderr.ErrNotFound
	}
	return artifactsdata.Artifact{ID: id, Status: artifactsdata.ArtifactReady, MediaType: "image/png"}, f.data, nil
}

func TestUserAttachmentBudgetPrefersRecentMessages(t *testing.T) {
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewGray(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	history := make([]runagent.Item, 10)
	for index := range history {
		history[index] = runagent.Text("user", "question").WithAttachmentRefs([]artifactsdata.Artifact{
			{ID: recorderr.NewID(), Name: "photo.png", Status: artifactsdata.ArtifactReady, MediaType: "image/png", Size: pixels.Len()},
		})
	}
	registry := Registry{Dispatcher: dispatch.New(), store: uploadedImageFixture{pixels.Bytes()}, modelImageInput: func(id string) bool { return id == "vision" }}
	work := workdata.Work{Submission: workdata.Submission{SessionID: "test-chat", Model: "vision"}}
	resolved, err := registry.ResolveModelImages(t.Context(), work, history)
	if err != nil {
		t.Fatal(err)
	}
	for index := range resolved {
		if index < 2 {
			if len(resolved[index].Images) != 0 || !strings.Contains(resolved[index].Text(), "artifact:"+history[index].AttachmentRefs[0].ID) {
				t.Fatalf("expected older image placeholder: %+v", resolved[index])
			}
		} else if len(resolved[index].Images) != 1 {
			t.Fatalf("newer image skipped: %+v", resolved[index])
		}
		if history[index].Text() != "question" || len(history[index].Images) != 0 {
			t.Fatal("hydration mutated the checkpoint history")
		}
	}
	wire, err := json.Marshal(resolved)
	if err != nil || bytes.Contains(wire, []byte("iVBORw0")) {
		t.Fatal("image bytes found in checkpoint JSON")
	}
	work.Model = "text-only"
	resolved, err = registry.ResolveModelImages(t.Context(), work, history)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range resolved {
		if len(message.Images) != 0 || !strings.Contains(message.Text(), "[图片：") {
			t.Fatalf("text-only model received an image: %+v", message)
		}
	}
}
