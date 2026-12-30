package editorial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Feed artifacts are private job files, not user workspace files. Their logical
// paths and revisions live in the owning work's lease-fenced journal, so a model
// cannot select another writer's file or escape to the host filesystem.

type feedArtifact struct {
	Path     string                         `json:"path"`
	Revision int                            `json:"revision"`
	Content  json.RawMessage                `json:"content"`
	Receipts map[string]feedArtifactReceipt `json:"receipts"`
}
type feedArtifactReceipt struct {
	Digest string          `json:"digest"`
	Result json.RawMessage `json:"result"`
}
type FeedFile struct {
	journal         agent.Records
	key, Path, kind string

	editable        map[int]bool
	ValidateContent func(json.RawMessage) error
}

func NewFeedFile(ctx context.Context, namespace, kind string) *FeedFile {
	id := proactivitydata.Digest(namespace)
	return &FeedFile{journal: WorkRecords(ctx), key: "files/" + id + "/" + kind, Path: "/feed/" + namespace + "/" + kind + ".json", kind: kind}
}
func (f *FeedFile) Load(ctx context.Context) (feedArtifact, error) {
	a := feedArtifact{Path: f.Path, Receipts: map[string]feedArtifactReceipt{}}
	raw, err := f.journal.Load(ctx, f.key)
	if err != nil {
		return a, err
	}
	if len(raw) > 0 && (json.Unmarshal(raw, &a) != nil || a.Path != f.Path || a.Revision < 1 || !json.Valid(a.Content) || a.Receipts == nil) {
		return a, recorderr.ErrInvalid
	}
	return a, nil
}
func feedObject(properties map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}
func FeedEncode(v any) string { b, _ := json.Marshal(v); return string(b) }
func feedToolError(code string, a feedArtifact) string {
	return FeedEncode(map[string]any{"error": code, "revision": a.Revision, "current": json.RawMessage(a.Content)})
}
func FeedDecode(raw string, out any) error {
	d := json.NewDecoder(bytes.NewBufferString(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return recorderr.ErrInvalid
	}
	return nil
}
func (f *FeedFile) Tools(ctx context.Context, stage string) []agent.Tool {
	if stage == "repair" {
		return []agent.Tool{f.repairTool(ctx)}
	}
	stringType := map[string]any{"type": "string"}
	var tools []agent.Tool
	// Taste receives the current copy inline. Reading it again would spend
	// its only edit turn.
	if stage != "taste" {
		tools = append(tools, agent.Tool{Schema: llm.Tool{Name: "feed.read_file", Description: promptdata.Resolve(ctx, "tools/feed-read-file"), Parameters: llm.Schema(feedObject(map[string]any{"path": map[string]any{"type": "string", "enum": []string{f.Path}}}, "path"))}, ReplaySafe: true, Run: func(ctx context.Context, c rttool.Call) (string, error) {
			var args struct {
				Path string `json:"path"`
			}
			a, err := f.Load(ctx)
			if err != nil {
				return "", err
			}
			if FeedDecode(c.Arguments, &args) != nil || args.Path != f.Path {
				return feedToolError("path_not_assigned", a), nil
			}
			return FeedEncode(map[string]any{"content": a.Content, "revision": a.Revision, "path": a.Path}), nil
		}})
	}
	if stage == "draft" || stage == "select" || stage == "report" {
		tools = append(tools, agent.Tool{Schema: llm.Tool{Name: "feed.write_file", Description: promptdata.Resolve(ctx, "tools/feed-write-file"), Parameters: llm.Schema(feedObject(map[string]any{"path": map[string]any{"type": "string", "enum": []string{f.Path}}, "content": stringType}, "path", "content"))}, ReplaySafe: true, Run: func(ctx context.Context, c rttool.Call) (string, error) {
			return f.mutate(ctx, c, func(a feedArtifact) (json.RawMessage, string) {
				var args struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				}
				if FeedDecode(c.Arguments, &args) != nil || args.Path != f.Path {
					return nil, "path_not_assigned"
				}
				if a.Revision != 0 {
					return nil, "initial_write_only"
				}
				return []byte(args.Content), ""
			})
		}})
	}
	if f.kind == "report" || f.kind == "draft" && stage != "draft" {
		name, description, index := "feed.update_draft", "tools/feed-update-draft", "post_index"
		if f.kind == "report" {
			name, description, index = "feed.update_report", "tools/feed-update-report", "finding_index"
		}
		properties := map[string]any{index: map[string]any{"type": "integer", "minimum": 0}, "revision": map[string]any{"type": "integer", "minimum": 1}, "changes": map[string]any{"type": "object"}}
		var required []string
		if f.kind == "report" {
			properties["revision"] = map[string]any{"type": "integer", "minimum": 0}
			properties["remove_fields"] = map[string]any{"type": "array", "items": stringType}
			properties["remove_finding"] = map[string]any{"type": "boolean"}
			required = []string{index}
		} else if stage == "taste" {
			properties["changes"] = copyChangesSchema()
			required = []string{"changes"}
		}
		tools = append(tools, agent.Tool{Schema: llm.Tool{Name: name, Description: promptdata.Resolve(ctx, description), Parameters: llm.Schema(feedObject(properties, required...))}, ReplaySafe: true, Run: func(ctx context.Context, c rttool.Call) (string, error) {
			return f.mutate(ctx, c, func(a feedArtifact) (json.RawMessage, string) { return f.update(a, c.Arguments, stage) })
		}})
	}
	return tools
}
func (f *FeedFile) mutate(ctx context.Context, call rttool.Call, change func(feedArtifact) (json.RawMessage, string)) (string, error) {
	a, err := f.Load(ctx)
	if err != nil {
		return "", err
	}
	digest := proactivitydata.Digest([]string{call.Name, call.Arguments})
	if receipt, ok := a.Receipts[call.ID]; ok {
		if receipt.Digest != digest {
			return feedToolError("call_id_conflict", a), nil
		}
		return string(receipt.Result), nil
	}
	content, code := change(a)
	if code != "" {
		return feedToolError(code, a), nil
	}
	if err := f.validate(content); err != nil {
		var feedback agent.CompletionFeedback
		if errors.As(err, &feedback) {
			return FeedEncode(map[string]any{"error": "invalid_document", "validation": feedback.CompletionFeedback(), "revision": a.Revision}), nil
		}
		return feedToolError("invalid_document", a), nil
	}
	var before, after any
	_ = json.Unmarshal(a.Content, &before)
	_ = json.Unmarshal(content, &after)
	changed := proactivitydata.Digest(before) != proactivitydata.Digest(after)
	if changed {
		a.Revision++
		a.Content = append(json.RawMessage(nil), content...)
	}
	receipt := map[string]any{"changed": changed, "revision": a.Revision, "path": a.Path, "current": a.Content}
	result := FeedEncode(receipt)
	a.Receipts[call.ID] = feedArtifactReceipt{digest, json.RawMessage(result)}
	raw, _ := json.Marshal(a)
	if err := f.journal.Save(ctx, f.key, raw); err != nil {
		return "", err
	}
	return result, nil
}
func (f *FeedFile) validate(content []byte) error {
	limit := 96 << 10
	if f.editable != nil {
		limit *= 7 // The editor inherits up to seven validated writer files.
	}
	if len(content) == 0 || f.kind != "report" && len(content) > limit || !json.Valid(content) {
		return recorderr.ErrInvalid
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(content, &object) != nil || object == nil {
		return recorderr.ErrInvalid
	}
	key, max := "posts", 7
	if f.editable != nil {
		max = 49
	}
	if f.kind == "report" {
		key, max = "findings", 4
	}
	if f.kind == "selection" {
		key, max = "selected", 7
	}
	var values []json.RawMessage
	if json.Unmarshal(object[key], &values) != nil || values == nil || len(values) > max {
		return recorderr.ErrInvalid
	}
	if f.kind == "report" {
		if err := validateReport(content); err != nil {
			return err
		}
	}
	if f.ValidateContent != nil {
		return f.ValidateContent(content)
	}
	return nil
}

// Failed mutations never replace Content. Recheck the stored version under
// this stage's structural and edit restrictions before carrying it forward.
func (f *FeedFile) latest(ctx context.Context) (json.RawMessage, error) {
	a, err := f.Load(ctx)
	if err != nil {
		return nil, agentPersistenceError{err}
	}
	if a.Revision == 0 {
		return nil, nil
	}
	if err := f.validate(a.Content); err != nil {
		return nil, err
	}
	return a.Content, nil
}
func (f *FeedFile) update(a feedArtifact, raw, stage string) (json.RawMessage, string) {
	var args struct {
		PostIndex    *int                       `json:"post_index"`
		FindingIndex *int                       `json:"finding_index"`
		Expected     *int                       `json:"revision"`
		Changes      map[string]json.RawMessage `json:"changes"`
		RemoveFields []string                   `json:"remove_fields"`
		Remove       bool                       `json:"remove_finding"`
	}
	if FeedDecode(raw, &args) != nil || a.Revision == 0 && f.kind != "report" {
		return nil, "invalid_arguments"
	}
	if args.Expected != nil && *args.Expected != a.Revision {
		return nil, "revision_conflict"
	}
	key, index := "posts", 0
	if args.PostIndex != nil {
		index = *args.PostIndex
	}
	if f.kind == "report" && (args.FindingIndex == nil || args.PostIndex != nil) || f.kind != "report" && args.FindingIndex != nil {
		return nil, "invalid_arguments"
	}
	allowed := []string{}
	if f.kind == "report" {
		key, index = "findings", *args.FindingIndex
	} else {
		switch stage {
		case "media":
			allowed = []string{"media"}
		case "sources":
			allowed = []string{"body_md", "sources", "time_sensitivity", "act_by"}
		case "taste":
			allowed = slices.Sorted(maps.Keys(new(FeedUnit).copyFields()))
		}
	}
	if f.kind != "report" && (args.Remove || len(args.RemoveFields) > 0) {
		return nil, "field_not_allowed"
	}
	var root map[string]json.RawMessage
	if f.kind == "report" && (a.Revision == 0) {
		if index != 0 || args.Remove || len(args.RemoveFields) > 0 {
			return nil, "empty_report"
		}
		root = map[string]json.RawMessage{"findings": json.RawMessage("[{}]")}
	} else {
		_ = json.Unmarshal(a.Content, &root)
	}
	var values []map[string]json.RawMessage
	if json.Unmarshal(root[key], &values) != nil || index < 0 {
		return nil, "index_out_of_range"
	}
	if f.kind == "report" && index == len(values) && !args.Remove {
		values = append(values, map[string]json.RawMessage{})
	}
	if index >= len(values) {
		return nil, "index_out_of_range"
	}
	if args.Remove {
		if len(values) < 2 || len(args.Changes) > 0 || len(args.RemoveFields) > 0 {
			return nil, "cannot_remove_finding"
		}
		values = slices.Delete(values, index, index+1)
	} else {
		if len(args.Changes) == 0 && len(args.RemoveFields) == 0 {
			return nil, "no_changes"
		}
		changes := maps.Clone(values[index])
		for field, value := range args.Changes {
			if f.kind != "report" && !slices.Contains(allowed, field) {
				return nil, "field_not_allowed"
			}
			changes[field] = value
		}
		for _, field := range args.RemoveFields {
			if field == "synthesis" || field == "sources" {
				return nil, "field_not_allowed"
			}
			if _, both := args.Changes[field]; both {
				return nil, "conflicting_field_change"
			}
			delete(changes, field)
		}
		values[index] = changes
	}
	root[key], _ = json.Marshal(values)
	out, _ := json.Marshal(root)
	return out, ""
}
func feedFinishTool(ctx context.Context) agent.Tool {
	return agent.Tool{Schema: llm.Tool{Name: "feed.finish_step", Description: promptdata.Resolve(ctx, "tools/feed-finish-step"), Parameters: llm.Schema(feedObject(map[string]any{"path": map[string]any{"type": "string"}, "output": map[string]any{"type": "object"}}))}, ReplaySafe: true}
}
func (f *FeedFile) Completion(ctx context.Context, message runagent.Item) (json.RawMessage, error) {
	if len(message.Calls()) != 1 || message.Calls()[0].Name != "feed.finish_step" {
		return nil, recorderr.ErrInvalid
	}
	var args struct {
		Path   string          `json:"path"`
		Output json.RawMessage `json:"output"`
	}
	if FeedDecode(message.Calls()[0].Arguments, &args) != nil || args.Path != f.Path || len(args.Output) > 0 {
		return nil, fieldError("path")
	}
	a, err := f.Load(ctx)
	if err != nil {
		return nil, err
	}
	if a.Revision == 0 {
		return nil, fmt.Errorf("%w: assigned file is empty", recorderr.ErrInvalid)
	}
	return a.Content, nil
}

// The structured form of finish_step writes the assigned document with the
// same schema and idempotent receipt as the file tools.
func (f *FeedFile) submitInitial(ctx context.Context, v runagent.Item) (json.RawMessage, error) {
	raw, err := output(v)
	if err != nil {
		return f.Completion(ctx, v)
	}
	if (f.kind == "report" || f.kind == "draft") && emptyCode(raw) != "" {
		return raw, nil
	}
	result, err := f.mutate(ctx, v.Calls()[0], func(a feedArtifact) (json.RawMessage, string) {
		if a.Revision != 0 {
			return nil, "initial_write_only"
		}
		return raw, ""
	})
	if err != nil {
		return nil, err
	}
	var receipt struct {
		Error      string                 `json:"error"`
		Current    json.RawMessage        `json:"current"`
		Validation struct{ Field string } `json:"validation"`
	}
	if json.Unmarshal([]byte(result), &receipt) != nil || receipt.Error != "" || len(receipt.Current) == 0 {
		if receipt.Validation.Field != "" {
			return nil, fieldError("output." + receipt.Validation.Field)
		}
		if receipt.Error == "initial_write_only" {
			return nil, fieldError("path")
		}
		return nil, fieldError("output." + map[string]string{"report": "findings", "draft": "posts", "selection": "selected"}[f.kind])
	}
	return receipt.Current, nil
}

func (f *FeedFile) finishTool(ctx context.Context) agent.Tool {
	t := feedFinishTool(ctx)
	t.Schema.Description = promptdata.Resolve(ctx, "feed/file-submit")
	t.Schema.Parameters = llm.Schema(feedObject(map[string]any{"path": map[string]any{"type": "string", "enum": []string{f.Path}}}, "path"))
	return t
}
