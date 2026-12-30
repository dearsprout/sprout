package artifacts_test

import (
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"strings"
	"testing"
	"time"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestVideoReadSnapshotsAndStatus(t *testing.T) {
	if !video.Available {
		t.Skip("native decoder unavailable")
	}
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "video"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "video"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "video", time.Minute)
	sqltest.Require(t, err)
	done := s.AnalyzingVideo(work)
	status, err := s.AssistantStatus(ctx, session.ID)
	sqltest.Require(t, err)
	done()
	idle, err := s.AssistantStatus(ctx, session.ID)
	sqltest.Require(t, err)
	if status.ActivityDescription != "分析视频" || idle.ActivityDescription == "分析视频" || idle.Revision == status.Revision {
		t.Fatal("status not scoped to decoding")
	}
	item, err := s.WriteArtifact(ctx, work, artifactsdata.ArtifactWrite{Key: "video", Signature: common.SHA256Hex([]byte("clip")), Path: "movie.mp4", MediaType: artifactsdata.VideoMediaType, Content: videoFixture(t)})
	sqltest.Require(t, err)
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), nil)
	sqltest.Require(t, err)
	defer files.Close()
	reg := tools.New(s, nil, nil, nil, nil, nil, tools.WithWorkspaceFiles(files), tools.WithModelImageInput(func(model string) bool { return model == "vision" }))
	work.Model = "vision"
	read := func(params string, want int) {
		t.Helper()
		call := tool.Call{ToolCall: llm.ToolCall{ID: "video", Name: "file.read", Arguments: fmt.Sprintf(`{"path":"artifact:%s"%s}`, item.ID, params)}}
		got := sqltest.InvokeAuthorized(reg, ctx, work, call, permissions.Action{})
		if (got.Outcome == toolresult.ToolCompleted) != (want > 0) || len(got.Images) != want {
			t.Fatal(params, got.Outcome, got.Content, len(got.Images))
		}
		if want == 0 {
			return
		}
		if got.Images[0].Data != nil || got.Images[0].Source != "video" || !strings.Contains(got.Content, "无声音") {
			t.Fatal("expected private snapshot refs", got.Content)
		}
		history := []agent.Item{agent.Text("user", "看看"), agent.ToolResult(call.ID, 1, got.Outcome, got.Content, got.Images...)}
		resolved, err := reg.ResolveModelImages(ctx, work, history)
		sqltest.Require(t, err)
		if len(resolved[1].Images) != want || len(resolved[1].Images[0].Data) == 0 {
			t.Fatal("could not restore video frames")
		}
	}
	read("", 1)
	read(`,"times":[0.3,0.125,0.3]`, 2)
	read(`,"range":[0.1,0.4]`, 2)
	for _, params := range []string{`,"times":[0.41]`, `,"times":[]`, `,"times":[null]`, `,"range":[0.4,0.1]`, `,"times":[0],"range":[0,0.3]`, `,"times":[0,0,0,0,0,0,0,0,0]`, `,"offset":2`} {
		read(params, 0)
	}
	work.Model = "text"
	read("", 0)
	work.Model = "vision"
	work.SessionID = "foreign"
	read("", 0)
	work.SessionID = session.ID
	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, item.ID))
	read("", 0)
}
