package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func (r *Tools) RegisterModelFiles() {
	if r.WorkspaceFiles == nil {
		return
	}
	read := assistantdata.MakeEntry("file.read", "tools/file-read", tooldata.Use(tooldata.Parallel, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Read, "读取", "正在读取文件", tooldata.NoActivity)), []rttool.Field{
		rttool.Required("path"), {Name: "offset", Kind: "integer"}, {Name: "limit", Kind: "integer"},
		{Name: "times", Kind: "number_array"}, {Name: "range", Kind: "number_array"},
	}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		offset, limit := int64(1), int64(2000)
		if a.Has("offset") {
			offset = a.Integer("offset")
		}
		if a.Has("limit") {
			limit = a.Integer("limit")
		}
		filename := a.Text("path")
		if id, ok := strings.CutPrefix(filename, "artifact:"); ok {
			result, err := r.readMessageArtifact(ctx, w.Work, id, offset, limit, a)
			return assistantdata.ImageResult{Text: result.Text, Images: result.Images}, modelFileError(err)
		}
		if a.Has("times") || a.Has("range") {
			return nil, rttool.InputError("时间参数仅用于会话视频")
		}
		if id, ok := strings.CutPrefix(filename, "sticker:"); ok {
			if offset != 1 || limit < 1 || limit > 10000 {
				return nil, modelFileError(workspacefs.ErrInvalid)
			}
			if !w.AcceptsImages(r.ModelImageInput) {
				return nil, rttool.InputError("当前模型不支持图片输入")
			}
			img, err := r.stickerPreview(ctx, id)
			if err != nil {
				return nil, err
			}
			ref, err := r.WorkspaceFiles.SaveModelImage(ctx, w.SessionID, img)
			if err != nil {
				return nil, modelFileError(err)
			}
			return assistantdata.ImageResult{Text: fmt.Sprintf("表情包静态图 %s（%d × %d）", filename, ref.Width, ref.Height), Images: []media.ModelImage{ref}}, nil
		}
		result, err := r.WorkspaceFiles.ReadContentForModel(ctx, w.SessionID, filename, offset, limit)
		if errors.Is(err, fs.ErrNotExist) {
			return assistantdata.TextResult("文件或目录不存在：" + filename), nil
		}
		return assistantdata.ImageResult{Text: result.Text, Images: result.Images}, modelFileError(err)
	})
	read.PromptSuffixID = "file/read-no-documents"
	if r.WorkspaceFiles.HasDocumentReader() {
		read.PromptSuffixID = "file/read-documents"
	}
	r.Entries.Set("file.read", read)
	content := rttool.RequiredLiteral("content")
	content.MaxBytes = workspacefs.MaxModelWriteBytes
	write := assistantdata.MakeEntry("file.write", "tools/file-write", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Write, "写入", "正在写入文件", tooldata.NoActivity)), []rttool.Field{rttool.Required("path"), content, rttool.Optional("mode")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		result, err := r.modifyFile(ctx, w, a)
		return assistantdata.TextResult(result), modelFileError(err)
	})
	// Leave room for JSON escaping, including embedded SVG and JSON strings.
	write.ArgumentLimit = 1 << 20
	r.Entries.Set("file.write", write)
	for _, spec := range []struct{ name, id, key string }{{"tool.exec", "tools/tool-exec", "code"}, {"file.apply_patch", "tools/file-apply-patch", "patch"}} {
		r.Add(spec.name, spec.id, tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Edit, "批量操作", "正在处理文件", tooldata.NoActivity)), []rttool.Field{rttool.RequiredLiteral(spec.key)}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			b := workspacefs.Batch{Service: r.WorkspaceFiles, Request: ModelFileRequest(w, a), Allow: func(p, op string) bool {
				return strings.HasPrefix(p, "workspace/") && (op != "delete" || w.InteractiveChat())
			}}
			result, err := b.Run(ctx)
			if err != nil {
				return nil, rttool.InputError(err.Error())
			}
			return assistantdata.TextResult(result), nil
		})
	}
	r.Add("file.edit", "tools/file-edit", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Edit, "修改", "正在修改文件", tooldata.NoActivity)), []rttool.Field{rttool.Required("path"), {Name: "old_text", Kind: "string", Literal: true, Required: true, Alias: "old_string"}, {Name: "new_text", Kind: "string", Literal: true, Required: true, Alias: "new_string"}, {Name: "start_line", Kind: "integer", Positive: true}, {Name: "end_line", Kind: "integer", Positive: true}, {Name: "replace_all", Kind: "boolean"}}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		result, err := r.modifyFile(ctx, w, a)
		return assistantdata.TextResult(result), modelFileError(err)
	})
}

func (r *Tools) modifyFile(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (string, error) {
	q := ModelFileRequest(w, a)
	p, err := r.WorkspaceFiles.Paths().ModelPath(q.Path)
	if err != nil {
		return "", err
	}
	if workspacefs.MemoryPath(p) || (workspacefs.PersonaID(p) != "" && !w.InteractiveChat()) {
		return "", workspacefs.ErrForbidden
	}
	return r.WorkspaceFiles.ModifyForModel(ctx, q)
}

func ModelFileRequest(w assistantdata.Invocation, a rttool.Arguments) workspacefs.ModelFileRequest {
	if w.Call.Name == "tool.exec" || w.Call.Name == "file.apply_patch" {
		key := "patch"
		if w.Call.Name == "tool.exec" {
			key = "code"
		}
		return workspacefs.ModelFileRequest{SessionID: w.SessionID, OperationID: w.EffectID(), Mode: w.Call.Name, Path: "workspace", Content: a.Text(key)}
	}
	mode := a.Text("mode")
	if mode == "" {
		mode = "overwrite"
	}
	if w.Call.Name == "file.edit" {
		mode = "edit"
	}
	return workspacefs.ModelFileRequest{SessionID: w.SessionID, OperationID: w.EffectID(), Path: a.Text("path"), StartLine: a.Integer("start_line"), EndLine: a.Integer("end_line"), ReplaceAll: a.Boolean("replace_all"), Mode: mode, Content: a.Text("content"), OldText: a.Text("old_text"), NewText: a.Text("new_text")}
}

func modelFileError(err error) error {
	if err == nil {
		return nil
	}
	if strings.HasPrefix(err.Error(), "ambiguous_match:") {
		return rttool.InputError(err.Error())
	}
	var pe *workspacefs.PathError
	if errors.As(err, &pe) {
		return rttool.InputError(pe.Error())
	}
	var conversion *documentcontract.Error
	if errors.As(err, &conversion) {
		return rttool.InputError(conversion.Error())
	}
	switch {
	case errors.Is(err, documentcontract.ErrNotIncluded):
		return rttool.InputError(documentcontract.ErrNotIncluded.Error())
	case errors.Is(err, documentcontract.ErrUnavailable):
		return rttool.InputError("document decoder is unavailable; check the embedded reader with sprout doctor")
	case errors.Is(err, workspacefs.ErrOutcomeUnknown):
		return err
	case errors.Is(err, workspacefs.ErrReadRequired):
		return rttool.InputError("read the current file before overwriting its existing contents")
	case errors.Is(err, workspacefs.ErrTextNotFound):
		return rttool.InputError("old_text was not found in the file")
	case errors.Is(err, fs.ErrNotExist):
		return rttool.InputError("file or directory does not exist")
	case errors.Is(err, workspacefs.ErrInvalid):
		return rttool.InputError("invalid file arguments or path; use positive line offsets")
	case errors.Is(err, workspacefs.ErrForbidden):
		return rttool.InputError("file path or type is not accessible in this workspace")
	case errors.Is(err, workspacefs.ErrTooLarge):
		return rttool.InputError("file, line or listing exceeds the supported limit")
	case errors.Is(err, workspacefs.ErrUnsupported):
		return rttool.InputError("this format requires an image or document reader that is not available")
	case errors.Is(err, workspacefs.ErrConflict):
		return rttool.InputError("file action identity conflicts with an earlier request")
	default:
		return err
	}
}

func (r *Tools) RecoverModelFile(work workdata.Work, call rttool.Call) (string, bool, error) {
	if r.WorkspaceFiles == nil {
		return "", false, nil
	}
	e, ok := r.Entries.Lookup(call.Name)
	if !ok || !r.Available(e, work) {
		return "", false, nil
	}
	limit := e.ArgumentLimit
	if limit == 0 {
		limit = rttool.MaxToolArguments
	}
	a, err := rttool.DecodeArguments(call.Arguments, limit)
	if err == nil {
		a, err = rttool.ValidateArguments(e.Fields, a)
	}
	if err != nil {
		return "", false, nil
	}
	text, found, err := r.WorkspaceFiles.ModelFileReceipt(ModelFileRequest(assistantdata.Invocation{Work: work, Call: call}, a))
	if errors.Is(err, workspacefs.ErrOutcomeUnknown) || errors.Is(err, workspacefs.ErrConflict) {
		return "", false, nil
	}
	return text, found, err
}
