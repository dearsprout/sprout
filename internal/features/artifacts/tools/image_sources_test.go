package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/features/artifacts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestImageReferenceResizingAndLimits(t *testing.T) {
	raster := func(w, h int) []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	original := raster(2050, 1025)
	ref, err := artifacts.PrepareReference(original)
	if err != nil {
		t.Fatal(err)
	}
	size, kind, err := image.DecodeConfig(bytes.NewReader(ref.Data))
	if err != nil || kind != "png" || size.Width != 2048 || size.Height != 1024 || ref.OriginalSHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
		t.Fatal(size, kind, err)
	}
	if _, err := artifacts.PrepareReference(raster(1, 10)); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, original[:40], raster(11, 1), raster(8001, 801), make([]byte, 10_000_001)} {
		if _, err := artifacts.PrepareReference(data); err == nil {
			t.Fatal("invalid reference accepted")
		}
	}
}

func TestImageBatchSize(t *testing.T) {
	calls := make([]llm.ToolCall, 5)
	for i := range calls {
		calls[i].Arguments = fmt.Sprintf(`{"path":"%d.png"}`, i)
	}
	if imageBatchSize(calls) != 4 {
		t.Fatal("missing concurrency limit")
	}
	calls[2].Arguments = `{"path":"2.png","reference_images":["0.png"]}`
	if imageBatchSize(calls) != 2 {
		t.Fatal("dependency crossed a batch")
	}
	calls[2].Arguments = `{"path":"2.png","reference_images":["workspace/your_files/0.png"]}`
	if imageBatchSize(calls) != 2 {
		t.Fatal("canonical reference crossed a batch")
	}
	calls[1].Arguments = `{"path":"workspace/your_files/0.png"}`
	if imageBatchSize(calls) != 1 {
		t.Fatal("canonical output crossed a batch")
	}
	calls[1] = calls[0]
	if imageBatchSize(calls) != 1 {
		t.Fatal("overlapping outputs")
	}
}

type budgetFiles struct{ workspacefs.Service }

func (budgetFiles) ResolveModelImage(_ context.Context, _ string, ref media.ModelImage) (media.ModelImage, error) {
	if ref.SHA256 == "old" {
		return ref, fmt.Errorf("discarded snapshot read")
	}
	return ref, nil
}

func TestModelImageBudgetKeepsRecentReads(t *testing.T) {
	r := Tools{WorkspaceFiles: budgetFiles{}}
	for _, tc := range []struct{ count, size int }{{8, 1}, {2, 12 << 20}} {
		history := []agent.Item{agent.ToolResult("old", 1, toolresult.ToolCompleted, "artifact:old", media.ModelImage{Bytes: 1, SHA256: "old"})}
		for i := range tc.count {
			history = append(history, agent.ToolResult(fmt.Sprint(i), 1, toolresult.ToolCompleted, "recent", media.ModelImage{Bytes: tc.size}))
		}
		got, err := r.ResolveModelImages(t.Context(), workdata.Work{}, history)
		if err != nil {
			t.Fatal(err)
		}
		if len(got[0].Images) != 0 || !strings.Contains(got[0].Text(), "artifact:old") || !strings.Contains(got[0].Text(), "省略") || len(history[0].Images) != 1 || history[0].Text() != "artifact:old" {
			t.Fatal("lost hint or changed checkpoint")
		}
		for _, item := range got[1:] {
			if len(item.Images) != 1 {
				t.Fatal("missing recent read")
			}
		}
	}
}
