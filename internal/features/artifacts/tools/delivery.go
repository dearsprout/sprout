package tools

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"unicode"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func deliveryPath(name string) (string, error) {
	if _, err := validFilePath(name); err != nil || strings.ContainsFunc(name, unicode.IsControl) {
		return "", tool.InputError("请使用工作区内的相对文件路径")
	}
	if root, _, _ := strings.Cut(name, "/"); !strings.EqualFold(root, "workspace") {
		name = "workspace/your_files/" + name
	}
	p, err := workspacefs.Normalize(name)
	if err != nil || len(p) > 512 || workspacefs.Immutable(p) || strings.HasPrefix(strings.ToLower(p), "workspace/artifacts/") {
		return "", tool.InputError("请使用工作区内可写的文件路径")
	}
	return p, nil
}

const pathTaken = tool.InputError("该路径已有文件，请读取已有文件或换新路径重试")

// Only new effects check for conflicts. Replaying a receipt must never
// overwrite a user's edits or restore a copy they deliberately removed.
func (r *Tools) checkDelivery(ctx context.Context, session, filename string) error {
	if r.WorkspaceFiles == nil {
		return tool.InputError("工作区文件服务不可用")
	}
	if _, err := r.WorkspaceFiles.Stat(filename); err == nil {
		return pathTaken
	} else if !errors.Is(err, fs.ErrNotExist) {
		return modelFileError(err)
	}
	if _, err := r.Artifacts.ArtifactIDByPath(ctx, session, filename); err == nil {
		return pathTaken
	} else if !errors.Is(err, record.ErrNotFound) {
		return err
	}
	return nil
}

// Publish the independent copy exclusively before committing a successful
// receipt or chat card. A concurrent creator keeps their file.
func (r *Tools) deliver(ctx context.Context, work workdata.Work, in artifactsdata.ArtifactWrite) (artifactsdata.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return artifactsdata.Artifact{}, err
	}
	if err := r.WorkspaceFiles.CreateFile(in.Path, in.Content); err != nil {
		if errors.Is(err, fs.ErrExist) || errors.Is(err, workspacefs.ErrConflict) {
			return artifactsdata.Artifact{}, pathTaken
		}
		return artifactsdata.Artifact{}, modelFileError(err)
	}
	return r.Artifacts.WriteArtifact(ctx, work, in)
}
