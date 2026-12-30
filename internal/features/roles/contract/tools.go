package contract

import (
	"context"
	"encoding/hex"
	"fmt"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type Invocation struct {
	workdata.Work
	Call          rttool.Call
	Authorization permissions.Action
}

func (i Invocation) EffectID() string {
	hash := workdata.ToolExecutionDigest(i.ID, i.Call.ID, i.Call.Step)
	return hex.EncodeToString(hash[:16])
}

type Handler func(context.Context, Invocation, rttool.Arguments) (any, error)

type approvalDescription func(context.Context, workdata.Work, rttool.Call, rttool.Arguments) (permissions.Action, error)

// Entry describes a domain tool. Optional validation runs before approval
// and again before dispatch, including during recovery.
type Entry struct {
	UIOnly bool
	Quoted bool // Deliver results as untrusted data in every runtime.
	tooldata.Policy
	Validate      func([]rttool.Field, rttool.Call) (rttool.Arguments, error)
	BatchSize     func([]llm.ToolCall) int
	ArgumentLimit int

	PromptID       string
	PromptSuffixID string
	Guidance       func(context.Context, workdata.Work) string
	Spec           llm.Tool
	Fields         []rttool.Field
	Handle         Handler
	Approval       approvalDescription
	Resolve        func(rttool.Arguments) (Entry, rttool.Arguments, error)
	Bind           func(context.Context, workdata.Work, rttool.Arguments) (rttool.Arguments, error)
	Allowed        func(workdata.Work) bool
	Discoverable   func(context.Context) bool // Live catalog visibility, independent of dispatch authorization.
}

// Registration is the write surface available to domain constructors.
type Registration struct {
	Entries   *rttool.Index[Entry]
	Available func(Entry, workdata.Work) bool
}

func (e Entry) Description(ctx context.Context) string {
	body := promptdata.Resolve(ctx, e.PromptID)
	if e.PromptSuffixID != "" {
		body += "\n\n" + promptdata.Resolve(ctx, e.PromptSuffixID)
	}
	return body
}

func (e Entry) Namespace() string { return e.Policy.Namespace(e.Spec.Name) }

func (r *Registration) Add(name, promptID string, policy tooldata.Policy, fields []rttool.Field, handle Handler) {
	r.Entries.Set(name, MakeEntry(name, promptID, policy, fields, handle))
}
func MakeEntry(name, promptID string, policy tooldata.Policy, fields []rttool.Field, handle Handler) Entry {
	if promptID == "" || !policy.Valid(name) {
		panic("incomplete tool declaration: " + name)
	}
	return Entry{PromptID: promptID, Policy: policy, Spec: rttool.Specification(name, fields), Fields: fields, Handle: handle}
}

type Result struct {
	Content string
	Outcome toolresult.Outcome
	Images  []media.ModelImage
}

type ImageResult struct {
	Outcome toolresult.Outcome
	Text    string
	Images  []media.ModelImage
}

// TextResult preserves a host tool's text receipt without JSON string quoting.
type TextResult string

func (r *Registration) RegisterScreenOnly(e Entry) {
	e.UIOnly = true
	r.Entries.Set(e.Spec.Name, e)
}

func InstanceCard(work workdata.Work, c rttool.Call, title, description string, grant *permissions.Preapproval) permissions.Action {
	a := permissions.Action{Name: c.Name, Category: permissions.Instance, Origin: "local", ScopeID: c.Name, ScreenOnly: true, Sensitive: true, CardTitle: title, Summary: description, Preapproval: grant}
	a.Digest = a.InstanceDigest(work.SessionID, work.ID, fmt.Sprintf("%d:%s", c.Step, c.ID), c.Arguments)
	return a
}
