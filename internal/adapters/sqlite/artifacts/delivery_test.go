package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	role "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/stickers"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestGeneratedMediaDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Text: "画鱼"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	files := sqltest.Workspace(t)
	root := files.Paths().AssistantHome
	lib, err := stickers.New(ctx, t.TempDir(), s, nil, nil)
	sqltest.Require(t, err)
	defer lib.Close()
	gen := &captureImages{data: avatarRaster(t, 7), protocol: "image_edit"}
	clip := videoFixture(t)
	video := motionProvider{run: func(_ context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
		if in.Prompt == "抢占" {
			sqltest.Require(t, os.WriteFile(filepath.Join(root, "workspace/race.mp4"), []byte("kept"), 0600))
		}
		return media.GeneratedVideo{Content: clip}, nil
	}}
	reg := tools.New(s, nil, nil, nil, nil, nil, tools.WithWorkspaceFiles(files), tools.WithImageGenerator(gen), tools.WithVideoGenerator(video), tools.WithStickers(lib), tools.WithModelImageInput(func(string) bool { return true }))
	call := func(id, name, args string) tool.Call {
		return tool.Call{ToolCall: llm.ToolCall{ID: id, Name: name, Arguments: args}, Step: 1}
	}
	generate := func(id, path string) string {
		return sqltest.Invoke(reg, ctx, w, call(id, artifacts.GenerateArtifactImage, fmt.Sprintf(`{"path":%q,"prompt":"鱼"}`, path)))
	}
	const target = "workspace/your_files/fish/one.png"
	first := generate("one", "fish/one.png")
	var item artifacts.Generated
	sqltest.Require(t, json.Unmarshal([]byte(first), &item))
	if item.Path != target || item.ID == "" || generate("one", "fish/one.png") != first || len(gen.requests) != 1 {
		t.Fatal(first)
	}
	if id, err := s.ArtifactIDByPath(ctx, sid, target); err != nil || id != item.ID {
		t.Fatal(id, err)
	}
	disk := filepath.Join(root, item.Path)
	info, err := os.Stat(disk)
	sqltest.Require(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	got := sqltest.InvokeAuthorized(reg, ctx, w, call("read", "file.read", fmt.Sprintf(`{"path":%q}`, item.Path)), permissions.Action{})
	if len(got.Images) != 1 {
		t.Fatal(got)
	}
	created := sqltest.Invoke(reg, ctx, w, call("create", "sticker.create", fmt.Sprintf(`{"source":%q,"title":"小鱼","description":"一条鱼"}`, item.Path)))
	if !strings.Contains(created, "embed_token") {
		t.Fatal(created)
	}
	second := sqltest.Invoke(reg, ctx, w, call("two", artifacts.GenerateArtifactImage, fmt.Sprintf(`{"path":"workspace/two.png","prompt":"两条鱼","reference_images":[%q]}`, item.Path)))
	if !strings.Contains(second, `"path":"workspace/two.png"`) || len(gen.requests) != 2 || len(gen.requests[1].References) != 1 {
		t.Fatal(second)
	}
	videoResult := sqltest.Invoke(reg, ctx, w, call("video", artifacts.GenerateArtifactVideo, `{"path":"v.mp4","prompt":"游动"}`))
	if b, err := os.ReadFile(filepath.Join(root, "workspace/your_files/v.mp4")); err != nil || !bytes.Equal(b, clip) || !strings.Contains(videoResult, `"path":"workspace/your_files/v.mp4"`) {
		t.Fatal(videoResult, err)
	}
	race := sqltest.Invoke(reg, ctx, w, call("race", artifacts.GenerateArtifactVideo, `{"path":"workspace/race.mp4","prompt":"抢占"}`))
	if b, _ := os.ReadFile(filepath.Join(root, "workspace/race.mp4")); string(b) != "kept" || !strings.Contains(race, "已有文件") {
		t.Fatal(race)
	}
	if all, err := s.Artifacts(ctx, sid); err != nil || len(all) != 3 {
		t.Fatal("failed delivery published", all, err)
	}
	sqltest.Require(t, os.WriteFile(disk, []byte("edit"), 0600))
	if generate("one", "fish/one.png") != first {
		t.Fatal("replay changed result")
	}
	if b, _ := os.ReadFile(disk); string(b) != "edit" {
		t.Fatal("overwrote edited copy")
	}
	sqltest.Require(t, os.Remove(disk))
	_, original, err := s.ArtifactContent(ctx, sid, item.ID, false)
	sqltest.Require(t, err)
	if !bytes.Equal(original, gen.data) {
		t.Fatal("card changed with copy")
	}
	sqltest.Require(t, os.WriteFile(filepath.Join(root, "workspace/taken.png"), []byte("kept"), 0600))
	sqltest.Require(t, os.Symlink("your_files", filepath.Join(root, "workspace/link")))
	for _, path := range []string{"workspace/taken.png", target, "workspace/link/f.png", "workspace/ARTIFACTS/f.png", "../bad.png", "dir/.sprout-x/f.png"} {
		if raw := generate("occupied", path); !strings.Contains(raw, `"error"`) || len(gen.requests) != 2 {
			t.Fatal(path, raw)
		}
	}
}

func TestExplicitAnimatedStickerSources(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Text: "看看表情包"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	files := sqltest.Workspace(t)
	lib, err := stickers.New(ctx, t.TempDir(), s, nil, nil)
	sqltest.Require(t, err)
	defer lib.Close()
	gen := &captureImages{data: avatarRaster(t, 7), protocol: "image_edit"}
	vision := true
	reg := tools.New(s, nil, nil, nil, nil, nil, tools.WithWorkspaceFiles(files), tools.WithStickers(lib), tools.WithImageGenerator(gen), tools.WithModelImageInput(func(string) bool { return vision }))
	invoke := func(name, args string) role.Result {
		return sqltest.InvokeAuthorized(reg, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: name, Name: name, Arguments: args}, Step: 1}, permissions.Action{})
	}
	var list struct{ Stickers []struct{ ID string } }
	sqltest.Require(t, json.Unmarshal([]byte(invoke("sticker.list", "{}").Content), &list))
	if len(list.Stickers) == 0 {
		t.Fatal("missing defaults")
	}
	id := list.Stickers[0].ID
	raw, err := lib.Content(ctx, id)
	sqltest.Require(t, err)
	if raw.MediaType != "image/gif" {
		t.Fatal(raw.MediaType)
	}
	path := "sticker:" + id
	read := fmt.Sprintf(`{"path":%q}`, path)
	img := invoke("file.read", read)
	if len(img.Images) != 1 || img.Images[0].MediaType != "image/png" || img.Images[0].Data != nil || img.Images[0].Source != "sticker" {
		t.Fatal(img)
	}
	want, err := lib.ModelImage(ctx, id)
	sqltest.Require(t, err)
	args := fmt.Sprintf(`{"path":"from.png","prompt":"临摹","reference_images":[%q]}`, path)
	if got := invoke(artifacts.GenerateArtifactImage, args); len(gen.requests) != 1 || len(gen.requests[0].References) != 1 || !bytes.Equal(gen.requests[0].References[0].Data, want.Data) {
		t.Fatal(got)
	}
	create := fmt.Sprintf(`{"source":%q}`, path)
	if got := invoke("sticker.create", create); !strings.Contains(got.Content, id) || !strings.Contains(got.Content, `"animated":true`) {
		t.Fatal(got)
	}
	vision = false
	if got := invoke("file.read", read); len(got.Images) > 0 || !strings.Contains(got.Content, "不支持图片输入") {
		t.Fatal(got)
	}
	vision = true
	sqltest.Require(t, lib.Send(ctx, w, id))
	sqltest.Require(t, lib.Remove(ctx, w, id))
	if _, err := lib.Content(ctx, id); err != nil {
		t.Fatal("lost history", err)
	}
	for name, a := range map[string]string{"file.read": read, artifacts.GenerateArtifactImage: args, "sticker.create": create} {
		if got := invoke(name, a); len(got.Images) != 0 || !strings.Contains(got.Content, "找不到这张表情包") {
			t.Fatal(name, got)
		}
	}
	snapshot, err := files.ResolveModelImage(ctx, sid, img.Images[0])
	sqltest.Require(t, err)
	if !bytes.Equal(snapshot.Data, want.Data) {
		t.Fatal("lost snapshot")
	}
}
