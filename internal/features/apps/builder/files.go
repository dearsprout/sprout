package builder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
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
		docs["index.html"] = icons.ShortenIllustrations(src.HTML)
		docs["server.js"] = src.Program
		docs["state.json"] = string(src.InitialState)
		b.StateDigest = digest(docs["state.json"])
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
			if b.Brief.AppID != "" && digest(*v.Text) != b.StateDigest {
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

func (x *run) file(ctx context.Context, c tool.Call, a tool.Arguments) (tool.Result, error) {
	p, err := x.Files.Paths().ModelPath(a.Text("path"))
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
		var text string
		const root = "extensions/skills/sprout-app-building/"
		switch {
		case p == strings.TrimSuffix(root, "/") || strings.HasPrefix(p, root):
			rel := strings.TrimPrefix(p, root)
			if p == strings.TrimSuffix(root, "/") {
				rel = "."
			}
			if stat, e := fs.Stat(x.Assets, rel); e == nil && stat.IsDir() {
				entries, e := fs.ReadDir(x.Assets, rel)
				if e != nil {
					return problem(e), nil
				}
				var names []string
				for _, entry := range entries {
					name := entry.Name()
					if entry.IsDir() {
						name += "/"
					}
					names = append(names, name)
				}
				return tool.Result{Text: strings.Join(names, "\n")}, nil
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
		if err != nil {
			return problem(err), nil
		}
		return tool.Result{Text: text}, nil
	}
	if !local || x.build.Plan == nil || name == "state.json" && x.build.Brief.AppID != "" {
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
	batch := files.Batch{Service: x.Files, Request: q, Allow: x.allowBatch}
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
	return x.build.Plan != nil && op != "delete" && op != "add" && (name != "state.json" || x.build.Brief.AppID == "")
}
