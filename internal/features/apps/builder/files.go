package builder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (x *run) dir() string { return "apps/" + x.build.ID + "/" }

func (x *run) names() []string {
	if x.build.Brief.Kind == "static" {
		return []string{"index.html"}
	}
	return []string{"index.html", "server.js", "state.json"}
}

func (x *run) seed(ctx context.Context) error {
	b := x.build
	docs := map[string]string{}
	if b.Brief.AppID != "" {
		src, base, def, err := x.store.AppBuildSource(ctx, b.Brief)
		if err != nil {
			return err
		}
		b.Base = base
		b.Defaults = def
		if b.Plan == nil && !b.Brief.UpgradeToDynamic {
			b.Plan = &appsdata.Plan{Capabilities: def.Capabilities}
		}
		docs["index.html"] = icons.ShortenIllustrations(src.HTML)
		docs["server.js"] = src.Program
		docs["state.json"] = string(src.InitialState)
		if b.Brief.UpgradeToDynamic {
			docs["server.js"] = "// Implement the dynamic queries and actions for this page.\n"
			docs["state.json"] = "{}"
		} else {
			b.StateDigest = digest(docs["state.json"])
		}
	} else {
		for _, name := range x.names() {
			data, err := fs.ReadFile(x.Assets, "templates/"+b.Brief.Kind+"-base/"+name)
			if err != nil {
				return err
			}
			docs[name] = string(data)
		}
	}
	for _, name := range x.names() {
		p := x.dir() + name
		body := docs[name]
		if _, err := x.Files.Write(files.WriteRequest{Path: p, Text: &body, CreateParent: true}); err != nil {
			// A lease may have expired during seeding. Never replace a different file.
			v, readErr := x.Files.Read(files.ReadRequest{Path: p})
			if readErr != nil || !v.EOF || v.Text == nil || *v.Text != body {
				return err
			}
		}
	}
	b.Ready = true
	return x.save(ctx, b)
}

func expandPage(kind, body string) (string, error) {
	if kind == "static" {
		return icons.ExpandIllustrations(body, appsdata.MaxStaticPage)
	}
	return icons.ExpandIllustrations(body, dynamicdata.MaxPage)
}

func (x *run) source() (dynamicdata.Source, string, error) {
	b := x.build
	src := dynamicdata.Source{Title: b.Brief.Title}
	var fingerprint strings.Builder
	for _, name := range x.names() {
		p := x.dir() + name
		v, err := x.Files.Read(files.ReadRequest{Path: p, Len: dynamicdata.MaxPage + 1})
		if err != nil {
			return src, "", err
		}
		if !v.EOF || v.Text == nil {
			return src, "", files.ErrTooLarge
		}
		info, err := x.Files.Stat(p)
		if err != nil {
			return src, "", err
		}
		fmt.Fprintf(&fingerprint, "%s:%d:%s;", name, info.ModifiedNS, digest(*v.Text))
		switch name {
		case "index.html":
			src.HTML, err = expandPage(b.Brief.Kind, *v.Text)
			if err != nil {
				return src, "", err
			}
			// Bind the actual rendered bytes too, even across a catalogue update.
			fmt.Fprintf(&fingerprint, "rendered:%s;", digest(src.HTML))
		case "server.js":
			src.Program = *v.Text
		case "state.json":
			if b.Brief.HasLiveState() && digest(*v.Text) != b.StateDigest {
				return src, "", errors.New("编辑时不能改变已发布的状态快照")
			}
			src.InitialState = []byte(*v.Text)
		}
	}
	if b.Plan != nil {
		src.Capabilities = b.Plan.Capabilities
	}
	return src, digest(fingerprint.String() + encode(b.Plan) + encode(b.Brief)), nil
}

func (x *run) resolvePath(raw string) (string, error) {
	if raw == "." || raw == "./" {
		raw = x.dir()
	}
	p, err := x.Files.Paths().ModelPath(raw)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "~") && (p == "_context" || p == "index.html" || p == "server.js" || p == "state.json" || strings.HasPrefix(p, "_context/")) {
		p = x.dir() + p
	}
	if strings.HasPrefix(p, "apps/") && p != strings.TrimSuffix(x.dir(), "/") && !strings.HasPrefix(p, x.dir()) {
		return "", fmt.Errorf("%w: 请直接使用 index.html 或 _context/ 下的相对路径，不要用应用 ID 拼接工作目录", files.ErrForbidden)
	}
	return p, nil
}

var imageReference = regexp.MustCompile(`\bartifact:[a-fA-F0-9]{32}\b`)

func referencedImage(b appsdata.Build, id string) bool {
	if b.FromIdea || !artifactsdata.ValidUploadID("upl_"+id) {
		return false
	}
	for _, text := range append([]string{b.Brief.Request, b.Brief.Materials, b.Answer}, b.ResumeMessages...) {
		if slices.Contains(imageReference.FindAllString(text, -1), "artifact:"+id) {
			return true
		}
	}
	return false
}

func (x *run) readReference(ctx context.Context, id string) (tool.Result, error) {
	store, ok := x.store.(interface {
		ArtifactContent(context.Context, string, string, bool) (artifactsdata.Artifact, []byte, error)
	})
	if !ok || !referencedImage(x.build, id) {
		return problem(errors.New("只能读取本次搭建明确引用的图片附件")), nil
	}
	if !x.Agent.Model.ImageInput {
		return problem(errors.New("当前搭建模型不支持图片输入，请主聊补充文字说明")), nil
	}
	item, data, err := store.ArtifactContent(ctx, x.Work.SessionID, id, false)
	if err != nil || item.Status == artifactsdata.ArtifactDeleted || !strings.HasPrefix(item.MediaType, "image/") {
		return problem(errors.New("本会话没有可用的对应图片")), nil
	}
	img, _, err := media.PrepareModelImage(data)
	if err != nil {
		return problem(err), nil
	}
	ref, err := x.Files.SaveModelImage(ctx, x.Work.SessionID, img)
	if err != nil {
		return problem(err), nil
	}
	return tool.Result{Text: "参考图片 artifact:" + id, Images: []media.ModelImage{ref}, Quoted: true}, nil
}

func (x *run) file(ctx context.Context, c tool.Call, a tool.Arguments) (tool.Result, error) {
	if keyword, ok := strings.CutPrefix(a.Text("path"), "_context/intent/"); ok {
		term := strings.TrimSpace(keyword)
		if c.Name != "file.read" || x.build.FromIdea || term == "" || len(term) > 96 || strings.ContainsAny(term, "/\r\n") {
			return problem(files.ErrForbidden), nil
		}
		matches := x.userIntent(ctx, term)
		return tool.Result{Text: encode(map[string]any{"user_matches_newest_first": matches}), Quoted: true}, nil
	}
	if id, ok := strings.CutPrefix(a.Text("path"), "artifact:"); ok && c.Name == "file.read" {
		return x.readReference(ctx, id)
	}
	p, err := x.resolvePath(a.Text("path"))
	if err != nil {
		return problem(err), nil
	}
	name, local := strings.CutPrefix(p, x.dir())
	local = local && slices.Contains(x.names(), name)
	if c.Name == "file.read" {
		offset, limit := int64(1), int64(2000)
		if a.Has("offset") {
			offset = a.Integer("offset")
		}
		if a.Has("limit") {
			limit = a.Integer("limit")
		}
		text, err := x.readFile(ctx, p, local, offset, limit)
		if errors.Is(err, fs.ErrNotExist) {
			return tool.Result{Text: "文件或目录不存在：" + a.Text("path")}, nil
		}
		if err != nil {
			return problem(err), nil
		}
		return tool.Result{Text: text}, nil
	}
	if !local || x.build.Plan == nil || name == "state.json" && x.build.Brief.HasLiveState() {
		return problem(files.ErrForbidden), nil
	}
	mode := a.Text("mode")
	if c.Name == "file.edit" {
		mode = "edit"
	} else if mode == "" {
		mode = "overwrite"
	} else if mode != "overwrite" && mode != "append" {
		return problem(files.ErrInvalid), nil
	}
	b := x.build
	b.InvalidateAudit()
	if err := x.save(ctx, b); err != nil {
		return tool.Result{}, err
	}
	request := files.ModelFileRequest{Path: p, SessionID: x.Work.SessionID, OperationID: (assistantdata.Invocation{Work: x.Work, Call: c}).EffectID(), StartLine: a.Integer("start_line"), EndLine: a.Integer("end_line"), ReplaceAll: a.Boolean("replace_all"), Mode: mode, Content: a.Text("content"), OldText: a.Text("old_text"), NewText: a.Text("new_text")}
	text, err := x.Files.ModifyForModel(ctx, request)
	if errors.Is(err, files.ErrTextNotFound) {
		return problem(errors.New("old_text 未匹配。用 file.read 核对当前行，保留缩进和换行，缩小至唯一匹配片段后再编辑。")), nil
	}
	if err != nil {
		return problem(err), nil
	}
	if request.OperationID != b.LastEditID {
		b.LastEditID = request.OperationID
		b.EditsSinceAudit++
	}
	if b.EditsSinceAudit%3 == 0 {
		text += fmt.Sprintf("\n已连续修改 %d 次，尚未检查。请先调用 app_builder.audit 检查当前文件。", b.EditsSinceAudit)
	}
	b.Diagnostics = []byte(`{"phase":"验证"}`)
	return tool.Result{Text: text}, x.save(ctx, b)
}

func (x *run) batchFiles(ctx context.Context, c tool.Call, a tool.Arguments) (tool.Result, error) {
	key := "patch"
	if c.Name == "tool.exec" {
		key = "code"
	}
	q := files.ModelFileRequest{SessionID: x.Work.SessionID, OperationID: (assistantdata.Invocation{Work: x.Work, Call: c}).EffectID(), Path: "workspace", Mode: c.Name, Content: a.Text(key)}
	batch := files.Batch{Service: x.Files, Request: q, Allow: x.allowBatch, Resolve: x.resolvePath, ReadExtra: x.readExtra}
	result, err := batch.Run(ctx)
	if err != nil {
		return problem(err), nil
	}
	// Replayed receipts must distinguish reads from writes too. Publication
	// independently checks the current source digest and timestamps.
	var receipt struct {
		Operations []string `json:"operations"`
	}
	if json.Unmarshal([]byte(result), &receipt) == nil && !slices.ContainsFunc(receipt.Operations, func(op string) bool { return !strings.HasPrefix(op, "read ") }) {
		return tool.Result{Text: result}, nil
	}
	b := x.build
	b.InvalidateAudit()
	if b.LastEditID != q.OperationID {
		b.LastEditID = q.OperationID
		b.EditsSinceAudit++
	}
	b.Diagnostics = []byte(`{"phase":"验证"}`)
	return tool.Result{Text: result}, x.save(ctx, b)
}

func (x *run) allowBatch(p, op string) bool {
	name, ok := strings.CutPrefix(p, x.dir())
	if !ok || !slices.Contains(x.names(), name) {
		return false
	}
	if op == "read" {
		return true
	}
	return x.build.Plan != nil && op != "delete" && op != "add" && (name != "state.json" || !x.build.Brief.HasLiveState())
}

// Static drafts never expose dynamic files, even if a stale copy exists.
func (x *run) absentSource(p string) bool {
	return x.build.Brief.Kind == "static" && (p == x.dir()+"server.js" || p == x.dir()+"state.json")
}

func (x *run) readFile(ctx context.Context, p string, local bool, offset, limit int64) (string, error) {
	var err error
	var text string
	const root = "extensions/skills/sprout-app-building/"
	switch {
	case x.absentSource(p):
		return "", fs.ErrNotExist
	case p == x.dir()+"_context":
		names := []string{"design.md", "plan.json", "sourcing.md"}
		if x.build.Brief.AppID != "" {
			names = append(names, "existing.json")
		}
		if x.build.Brief.Kind == "dynamic" {
			names = append(names, "dynamic.md")
		}
		text, err = files.ModelLines([]byte(strings.Join(names, "\n")), offset, limit)
	case p == x.dir()+"_context/plan.json":
		text, err = files.ModelLines([]byte(encode(x.build.Plan)), offset, limit)
	case p == x.dir()+"_context/existing.json" && x.build.Brief.AppID != "":
		text, err = files.ModelLines([]byte(encode(x.build.Defaults)), offset, limit)
	case p == x.dir()+"_context/design.md":
		ref := promptdata.Resolve(ctx, "app-builder/house-style") + "\n\n" + promptdata.Resolve(ctx, "app-builder/color-rules")
		text, err = files.ModelLines([]byte(ref), offset, limit)
	case p == x.dir()+"_context/sourcing.md":
		text, err = files.ModelLines([]byte(promptdata.Resolve(ctx, "app-builder/sourcing")), offset, limit)
	case p == x.dir()+"_context/dynamic.md" && x.build.Brief.Kind == "dynamic":
		text, err = files.ModelLines([]byte(promptdata.Resolve(ctx, "app-builder/dynamic-authoring")), offset, limit)
	case p == strings.TrimSuffix(root, "/") || strings.HasPrefix(p, root):
		rel := strings.TrimPrefix(p, root)
		if p == strings.TrimSuffix(root, "/") {
			rel = "."
		}
		if stat, e := fs.Stat(x.Assets, rel); e == nil && stat.IsDir() {
			entries, e := fs.ReadDir(x.Assets, rel)
			if e != nil {
				return "", e
			}
			var names []string
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() {
					name += "/"
				}
				names = append(names, name)
			}
			return strings.Join(names, "\n"), nil
		}
		var data []byte
		data, err = fs.ReadFile(x.Assets, rel)
		if err == nil {
			text, err = files.ModelLines(data, offset, limit)
		}
	case local || p == strings.TrimSuffix(x.dir(), "/") || (!x.build.FromIdea && strings.HasPrefix(p, "workspace/") && strings.Contains(x.build.Brief.Materials+"\n"+x.build.Answer, p)):
		text, err = x.Files.ReadForModel(ctx, x.Work.SessionID, p, offset, limit)
	default:
		err = files.ErrForbidden
	}
	return text, err
}

func (x *run) readExtra(ctx context.Context, p string) (string, error) {
	if !x.absentSource(p) && p != strings.TrimSuffix(x.dir(), "/") && p != x.dir()+"_context" && !strings.HasPrefix(p, x.dir()+"_context/") {
		return "", files.ErrForbidden
	}
	return x.readFile(ctx, p, false, 1, 2000)
}
