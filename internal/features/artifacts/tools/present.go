package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"unicode"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (r *Tools) RegisterPresent() {
	if r.Artifacts == nil || r.WorkspaceFiles == nil && r.Images == nil && r.Videos == nil && r.Speech == nil {
		return
	}
	entry := assistantdata.MakeEntry(artifactsdata.Present, "tools/artifact-present", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Plain, "发送文件", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Optional("path"), rttool.Optional("name"), rttool.Optional("artifact_id")}, r.present)
	entry.Allowed = func(w workdata.Work) bool {
		return w.InteractiveChat()
	}
	r.Entries.Set(artifactsdata.Present, entry)
}

func (r *Tools) present(ctx context.Context, w assistantdata.Invocation, args rttool.Arguments) (any, error) {
	if args.Has("path") == args.Has("artifact_id") || args.Has("artifact_id") && args.Has("name") {
		return nil, rttool.InputError("请提供 path 或 artifact_id，二选一。只有 path 可以搭配 name")
	}
	if args.Has("artifact_id") {
		item, err := r.Artifacts.PresentArtifact(ctx, w.Work, args.Text("artifact_id"))
		if errors.Is(err, record.ErrNotFound) {
			return nil, rttool.InputError("当前会话中找不到可发送的文件")
		}
		if err != nil {
			return nil, err
		}
		return artifactsdata.Result(item), nil
	}
	if r.WorkspaceFiles == nil {
		return nil, rttool.InputError("无法读取工作区文件")
	}
	source, err := r.WorkspaceFiles.Paths().ModelPath(args.Text("path"))
	if err != nil {
		return nil, modelFileError(err)
	}
	name := args.Text("name")
	if name == "" {
		name = path.Base(source)
	}
	if _, err := validFilePath(name); err != nil || strings.Contains(name, "/") || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, rttool.InputError("请用文件名作为显示名，不要带目录或控制字符")
	}
	file, entry, err := r.WorkspaceFiles.OpenFile(source)
	if err != nil {
		return nil, modelFileError(err)
	}
	defer file.Close()
	if entry.Size > 32<<20 {
		return nil, rttool.InputError("文件超过 32 MiB，请压缩或分段后再附上")
	}
	// Read at most one byte past the checked size, even if another writer grows the file.
	body := make([]byte, entry.Size+1)
	n, err := io.ReadFull(file, body)
	if int64(n) != entry.Size || err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, rttool.InputError("文件读取不完整，请等文件写完后重试")
	}
	body = body[:n]
	kind := presentType(body)
	digest := sha256.Sum256(body)
	key := w.EffectID()
	signature := artifactSignature(artifactsdata.Present, source, name, hex.EncodeToString(digest[:]))
	item, err := r.Artifacts.ArtifactWriteResult(ctx, w.Work, key, signature)
	if errors.Is(err, record.ErrNotFound) {
		var thumb []byte
		if kind == "image/png" || kind == "image/jpeg" {
			thumb, _ = artifacts.ImageThumbnail(body, strings.TrimPrefix(kind, "image/"))
		}
		item, err = r.Artifacts.WriteArtifact(ctx, w.Work, artifactsdata.ArtifactWrite{
			Key: key, Signature: signature, Path: path.Join("files", key, name), MediaType: kind, Content: body, Thumbnail: thumb, Exclusive: true, File: true, PresentNow: true,
		})
	}
	if err != nil {
		return nil, err
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		return nil, rttool.InputError("这个文件已删除，请重新附上")
	}
	return artifactsdata.Result(item), nil
}

// File names are display data. Unrecognized formats are still downloadable.
func presentType(body []byte) string {
	if kind, _ := media.InspectAudio(body); kind != "" {
		return kind
	}
	if media.ValidateVideo(body) == nil && media.SelfContainedVideo(body) {
		return "video/mp4"
	}
	kind, _, _ := strings.Cut(http.DetectContentType(body), ";")
	switch kind {
	case "application/zip":
		// Read only the central directory, never decompress untrusted entries.
		if z, err := zip.NewReader(bytes.NewReader(body), int64(len(body))); err == nil {
			for _, member := range z.File {
				switch member.Name {
				case "xl/workbook.xml":
					return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
				case "word/document.xml":
					return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
				case "ppt/presentation.xml":
					return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
				}
			}
		}
	case "text/plain", "text/xml":
		prefix := bytes.TrimSpace(body[:min(512, len(body))])
		if bytes.HasPrefix(prefix, []byte("<svg")) || bytes.HasPrefix(prefix, []byte("<?xml")) && bytes.Contains(prefix, []byte("<svg")) {
			return "image/svg+xml"
		}
	}
	if strings.HasPrefix(kind, "audio/") || strings.HasPrefix(kind, "video/") {
		return "application/octet-stream"
	}
	return kind
}

func presentNow(args rttool.Arguments) bool {
	return !args.Has("present_now") || args.Boolean("present_now")
}

// A committed write includes its presentation decision. Rebuild a lost
// receipt without reopening the source or generating the media again.
func (r *Tools) RecoverArtifact(ctx context.Context, w assistantdata.Invocation) (string, bool, error) {
	var args rttool.Arguments
	if json.Unmarshal([]byte(w.Call.Arguments), &args) != nil {
		return "", false, nil
	}
	var id string
	if w.Call.Name == artifactsdata.Present {
		id = args.Text("artifact_id")
	}
	item, err := r.Artifacts.ArtifactReceipt(ctx, w.Work, w.EffectID(), id)
	if errors.Is(err, record.ErrNotFound) {
		if w.Call.Name == artifactsdata.GenerateArtifactVideo {
			return r.recoverVideo(ctx, w, presentNow(args))
		}
		return "", false, nil
	}
	if err != nil || item.Status == artifactsdata.ArtifactDeleted {
		return "", false, err
	}
	var result any = artifactsdata.Result(item)
	if w.Call.Name == "app.preview" || w.Call.Name == artifactsdata.GenerateArtifactVideo || w.Call.Name == artifactsdata.GenerateArtifactImage {
		result = artifactsdata.GeneratedResult(item)
	}
	raw, err := json.Marshal(result)
	return string(raw), err == nil, err
}
