package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"strings"
	"unicode"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/features/work/resources"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type WorkspaceFile struct {
	Path string `json:"path"`
	Body string `json:"body"`
}

// ArtifactStore defines storage needed by the artifacts tool handlers.
type ArtifactStore interface {
	PresentArtifact(context.Context, workdata.Work, string) (artifactsdata.Artifact, error)
	ArtifactReceipt(context.Context, workdata.Work, string, string) (artifactsdata.Artifact, error)
	ArtifactIDByPath(context.Context, string, string) (string, error)
	WriteArtifact(context.Context, workdata.Work, artifactsdata.ArtifactWrite) (artifactsdata.Artifact, error)
	ArtifactWriteResult(context.Context, workdata.Work, string, string) (artifactsdata.Artifact, error)
}

func artifactSignature(parts ...string) string {
	var key strings.Builder
	for _, part := range parts {
		key.WriteString(part)
		key.WriteByte(0)
	}
	hash := sha256.Sum256([]byte(key.String()))
	return hex.EncodeToString(hash[:])
}

func (r *Tools) writeWorkspaceFile(ctx context.Context, w assistantdata.Invocation, name, filename, body, old string, exclusive bool) (any, error) {
	mediaType := "text/plain"
	switch strings.ToLower(path.Ext(filename)) {
	case ".md", ".markdown":
		mediaType = "text/markdown"
	}
	if strings.ContainsRune(body, 0) || strings.ContainsRune(old, 0) {
		return nil, rttool.InputError("workspace text cannot contain NUL")
	}
	if strings.ContainsFunc(filename, unicode.IsControl) {
		return nil, rttool.InputError("use a relative workspace file path")
	}
	if exclusive {
		name += ":no_overwrite"
	}
	item, err := r.Artifacts.WriteArtifact(ctx, w.Work, artifactsdata.ArtifactWrite{
		Key: w.EffectID(), Signature: artifactSignature(name, filename, body, old),
		Path: filename, MediaType: mediaType, Content: []byte(body), Replace: old,
		Exclusive: exclusive,
	})
	if err != nil {
		return nil, err
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		return nil, rttool.InputError("the file produced by this action was deleted")
	}
	if exclusive {
		return map[string]string{"path": filename, "artifact_id": item.ID}, nil
	}
	return map[string]string{"path": filename}, nil
}

func filePath(a rttool.Arguments) (string, error) {
	return validFilePath(a.Text("path"))
}

func validFilePath(path string) (string, error) {
	if len(path) > 512 || !fs.ValidPath(path) || path == "." || path == "~" || strings.HasPrefix(path, "~/") ||
		strings.ContainsAny(path, "\\:\x00\r\n\t") {
		return "", rttool.InputError("use a relative workspace file path")
	}
	return path, nil
}

func (r *Tools) RegisterFiles() {
	r.Add("artifact.read", "tools/artifact-read", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Read, "读取", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("path")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		path, err := filePath(a)
		if err != nil {
			return nil, err
		}
		return resources.ResourceGet[WorkspaceFile](ctx, r.Resources, w.SessionID, "file", path)
	})
	r.Add("artifact.write", "tools/artifact-write", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Write, "写入", tooldata.Generic, "creating_file")), []rttool.Field{rttool.Required("path"), rttool.RequiredLiteral("content"), {Name: "no_overwrite", Kind: "boolean"}}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		path, err := filePath(a)
		if err != nil {
			return nil, err
		}
		return r.writeWorkspaceFile(ctx, w, "artifact.write", path, a.Text("content"), "", a.Boolean("no_overwrite"))
	})
	r.Add("artifact.edit", "tools/artifact-edit", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Edit, "修改", tooldata.Generic, "editing_file")), []rttool.Field{rttool.Required("path"), rttool.Required("old_text"), rttool.RequiredLiteral("new_text")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		path, err := filePath(a)
		if err != nil {
			return nil, err
		}
		return r.writeWorkspaceFile(ctx, w, "artifact.edit", path, a.Text("new_text"), a.Text("old_text"), false)
	})
	r.Add("artifact.list", "tools/artifact-list", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看文件列表", tooldata.Generic, tooldata.NoActivity)), nil, func(ctx context.Context, w assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		files, err := resources.ResourceList[WorkspaceFile](ctx, r.Resources, w.SessionID, "file")
		if err != nil {
			return nil, err
		}
		output := make([]map[string]any, 0, min(len(files), 100))
		for _, file := range files[:min(len(files), 100)] {
			output = append(output, map[string]any{"path": file.Path, "characters": len([]rune(file.Body))})
		}
		return output, nil
	})
}
