package tools

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type videoFixture struct {
	clips   map[string]media.Attachment
	decoded [][]float64
	failed  bool
}

func (f *videoFixture) ArtifactStream(_ context.Context, session, id string) (artifactsdata.StreamMetadata, error) {
	return artifactsdata.StreamMetadata{Artifact: f.clips[id], ETag: id}, nil
}
func (f *videoFixture) VideoContent(_ context.Context, session, id string) ([]byte, error) {
	return []byte(id), nil
}
func (f *videoFixture) decode(_ context.Context, b []byte, times []float64) ([][]byte, error) {
	f.decoded = append(f.decoded, times)
	if f.failed {
		return nil, errors.New("bad video")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 3))); err != nil {
		return nil, err
	}
	frames := make([][]byte, len(times))
	for i := range frames {
		frames[i] = buf.Bytes()
	}
	return frames, nil
}

func TestAutomaticVideoBudgetAndReuse(t *testing.T) {
	f := videoFixture{clips: map[string]media.Attachment{}}
	var refs []media.Attachment
	for _, id := range []string{"a", "b", "c"} {
		clip := media.Attachment{ID: id, Name: id + ".mp4", DurationMS: 60000, Status: artifactsdata.ArtifactReady, MediaType: artifactsdata.VideoMediaType}
		refs = append(refs, clip)
		f.clips[id] = clip
	}
	r := Tools{Store: &f, VideoFrames: &VideoFrames{Decode: f.decode}, ModelImageInput: func(m string) bool { return m == "vision" }, WorkspaceFiles: budgetFiles{}}
	work := workdata.Work{Submission: workdata.Submission{SessionID: "chat", ID: "turn", Model: "text"}}
	history := []agent.Item{agent.Text("user", "看看").WithAttachmentRefs(refs)}
	resolve := func() []agent.Item {
		t.Helper()
		items, err := r.ResolveModelImages(t.Context(), work, history)
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	if got := resolve()[0]; len(got.Images) != 0 || len(f.decoded) != 0 || !strings.Contains(got.Text(), "无法查看") || !strings.Contains(got.Text(), "artifact:a") {
		t.Fatal(got.Text())
	}
	work.Model = "vision"
	for range 2 {
		got := resolve()[0]
		if len(got.Images) != 8 || len(f.decoded) != 3 || !strings.Contains(got.Text(), "第 8 张") || !strings.Contains(got.Text(), "无声音") {
			t.Fatal(got.Text(), f.decoded)
		}
	}
	if len(f.decoded[0]) != 3 || len(f.decoded[1]) != 3 || len(f.decoded[2]) != 2 {
		t.Fatal(f.decoded)
	}
	if history[0].Text() != "看看" || len(history[0].Images) > 0 {
		t.Fatal("changed checkpoint")
	}
	history = append(history, agent.ToolResult("frame", 1, toolresult.ToolCompleted, "重读", media.ModelImage{Source: "video", Bytes: 10}))
	got := resolve()
	if len(got[0].Images) != 7 || len(got[1].Images) != 1 {
		t.Fatal("explicit read starved by automatic frames")
	}
	history = append(history, agent.Text("user", "继续"))
	got = resolve()
	if len(got[0].Images) != 0 || len(got[1].Images) != 0 || !strings.Contains(got[0].Text(), "artifact:b") {
		t.Fatal("old video included")
	}
	work.ID = "new"
	f.failed = true
	history = history[:1]
	if got := resolve()[0]; len(got.Images) != 0 || !strings.Contains(got.Text(), "取帧失败") {
		t.Fatal(got.Text())
	}
}

func TestVideoSamplingAndComments(t *testing.T) {
	for ms, want := range map[int64]int{0: 1, 400: 1, 1000: 2, 5042: 4, 100000: 8} {
		seconds := float64(ms) / 1000
		times := sampleTimes(seconds, nil, sampleCount(seconds))
		if len(times) != want || !slices.IsSorted(times) || times[0] != 0 || times[len(times)-1] > seconds {
			t.Fatal(ms, times)
		}
	}
	comments := []float64{4.125, 1.5, 4.125, .125, 4.2}
	work := workdata.Work{Submission: workdata.Submission{ReplyTo: &chatdata.ReplyInput{ReplyImage: &chatdata.ReplyImage{ArtifactID: "a", Times: comments}}}}
	refs := []media.Attachment{{ID: "a", DurationMS: 5000, Status: "ready", MediaType: "video/mp4"}, {ID: "b", DurationMS: 7000, Status: "ready", MediaType: "video/mp4"}, {ID: "c", Status: "ready", MediaType: "image/png"}}
	slots := videoSlots(work, refs, 8)
	if slots["a"] != 4 || slots["b"] != 3 {
		t.Fatal(slots)
	}
	if got := sampleTimes(60, []float64{4.125, 4.125}, 8); !slices.Equal(got, []float64{4.125}) {
		t.Fatal("added unrequested frames", got)
	}
	if got := sampleTimes(5, comments, 2); !slices.Equal(got, []float64{1.5, 4.125}) {
		t.Fatal(got)
	}
	if got := frameLabel(2, 4.125, comments); got != "第 2 张 4.125 秒（第 1 条评论）（第 3 条评论）" {
		t.Fatal(got)
	}
}

func TestMarkedVideoSendsOnlyDistinctRequestedFrames(t *testing.T) {
	clip := media.Attachment{ID: "a", Name: "movie.mp4", DurationMS: 60000, Status: artifactsdata.ArtifactReady, MediaType: artifactsdata.VideoMediaType}
	f := videoFixture{clips: map[string]media.Attachment{"a": clip}}
	r := Tools{Store: &f, VideoFrames: &VideoFrames{Decode: f.decode}, ModelImageInput: func(string) bool { return true }}
	work := workdata.Work{Submission: workdata.Submission{SessionID: "chat", ID: "turn", Model: "vision", ReplyTo: &chatdata.ReplyInput{ReplyImage: &chatdata.ReplyImage{ArtifactID: "a", Times: []float64{12.125, 3, 12.125}}}}}
	history := []agent.Item{agent.Text("user", "这三处").WithAttachmentRefs([]media.Attachment{clip})}
	got, err := r.ResolveModelImages(t.Context(), work, history)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.decoded) != 1 || !slices.Equal(f.decoded[0], []float64{3, 12.125}) || len(got[0].Images) != 2 || !strings.Contains(got[0].Text(), "第 2 张 12.125 秒（第 1 条评论）（第 3 条评论）") {
		t.Fatal(f.decoded, got[0].Text())
	}
}
