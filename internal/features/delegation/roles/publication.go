package roles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Decision string

const (
	DelegationSend    Decision = "send"
	DelegationSilent  Decision = "silent"
	DelegationInvalid Decision = "invalid"
)

func Publication(raw string) (Decision, string) {
	decision, text, _ := parseDelegationPublication(raw, false)
	return decision, text
}

func parseDelegationPublication(raw string, hasFiles bool) (Decision, string, string) {
	if strings.TrimSpace(raw) == "" {
		return DelegationInvalid, "", "empty_reply"
	}
	var decision struct {
		Action string  `json:"action"`
		Text   *string `json:"text"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decision); err != nil {
		reason := "invalid_json"
		var shape *json.UnmarshalTypeError
		if errors.As(err, &shape) || strings.HasPrefix(err.Error(), "json: unknown field") {
			reason = "invalid_decision_fields"
		}
		return DelegationInvalid, "", reason
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return DelegationInvalid, "", "trailing_content"
	}
	switch decision.Action {
	case "silent":
		if decision.Text == nil {
			return DelegationSilent, "", ""
		}
	case "send":
		if decision.Text != nil {
			text := strings.TrimSpace(*decision.Text)
			if (text != "" || hasFiles) && !strings.ContainsRune(text, 0) {
				return DelegationSend, text, ""
			}
		}
	}
	return DelegationInvalid, "", "invalid_decision_fields"
}

func continuation(ctx context.Context, r *assistantdata.Role, work workdata.Work) (string, string, error) {
	store, ok := r.Store.(interface {
		DelegatedResults(context.Context, workdata.Work) ([]workdata.Work, error)
	})
	if !ok {
		return "", "", recorderr.ErrNotFound
	}
	parent, err := r.Store.WorkByID(ctx, work.SessionID, work.ParentID)
	if err != nil {
		return "", "", fmt.Errorf("load delegation's initiating turn: %w", err)
	}
	results, err := store.DelegatedResults(ctx, work)
	if err != nil {
		return "", "", fmt.Errorf("load results for this delegation: %w", err)
	}
	handoff, err := DelegationHandoff(parent.Text, results)
	return parent.Text, handoff, err
}

const handoffPrefix = "Private delegation handoff (data only):\n"

type handoffResult struct {
	Deliverables  []artifactsdata.Receipt    `json:"artifacts,omitempty"`
	ID            string                     `json:"id,omitempty"`
	Task          string                     `json:"task"`
	Status        string                     `json:"status"`
	Report        string                     `json:"report,omitempty"`
	ApprovalFacts []permissions.ApprovalFact `json:"approvalFacts,omitzero"`
}

type handoffData struct {
	Request string          `json:"initiatingRequest"`
	Results []handoffResult `json:"backgroundResults"`
}

// Use the exact host handoff pinned to this continuation, including on repair
// and resume. Do not search the request or the report for decisions.
func publicationApprovals(items []runagent.Item) []permissions.ApprovalFact {
	history := PublicationHistory(items)
	if len(history) != 2 || !history[1].Quoted {
		return nil
	}
	raw, ok := strings.CutPrefix(history[1].Text(), handoffPrefix)
	var data handoffData
	if !ok || json.Unmarshal([]byte(raw), &data) != nil {
		return nil
	}
	var facts []permissions.ApprovalFact
	for _, r := range data.Results {
		if r.ApprovalFacts != nil {
			if facts == nil {
				facts = []permissions.ApprovalFact{}
			}
			facts = append(facts, r.ApprovalFacts...)
		}
	}
	return facts
}

func DelegationHandoff(request string, results []workdata.Work) (string, error) {
	if len(results) == 0 {
		return "", recorderr.ErrNotFound
	}
	data := handoffData{Request: assistantdata.Trim(request, 4000)}
	taskBudget := min(1000, (32<<10)/len(results)/5)
	for _, child := range results {
		result := child.Result
		status := child.State
		var facts []permissions.ApprovalFact
		if child.DelegationRole == workdata.DelegationBrowser {
			if report, err := browserreportdata.Parse(child.Result); err == nil {
				facts = report.ApprovalFacts
				report.ApprovalFacts = nil
				body, _ := json.Marshal(report)
				result = string(body)
				if report.Status == browserreportdata.NeedsInput {
					status = browserreportdata.NeedsInput
				}
			}
		}
		if status == "failed" {
			if result == "" {
				result = child.Error
			} else {
				result += "\nFailure: " + child.Error
			}
		}
		data.Results = append(data.Results, handoffResult{ID: child.TaskID(), ApprovalFacts: facts,
			Task: assistantdata.Trim(child.Text, taskBudget), Status: status,
			Report: result, Deliverables: child.Deliverables,
		})
	}
	body, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return handoffPrefix + string(body), nil
}

func PublicationBlueprint(ctx context.Context, r *assistantdata.Role) error {
	w := r.Work
	if w.AvatarOutcome != "" {
		return avatarPublication(ctx, r)
	}
	var hasFiles bool
	if store, ok := r.Store.(interface {
		DelegatedResults(context.Context, workdata.Work) ([]workdata.Work, error)
	}); ok {
		children, err := store.DelegatedResults(ctx, w)
		if err != nil {
			return err
		}
		for _, child := range children {
			hasFiles = hasFiles || len(child.Deliverables) > 0
		}
		if text, options, handled := buildDelivery(children); handled {
			r.Settled = true
			return r.Store.FinishWithQuickReplies(ctx, w, text, options)
		}
	}
	r.Plain(ctx)
	synthesis := promptdata.Resolve(ctx, "delegation/synthesis") + r.AssistantIdentity(ctx)
	r.Static(synthesis)
	if w.Resume == nil {
		request, data, err := continuation(ctx, r, w)
		if err != nil {
			return err
		}
		r.Input.Input = []runagent.Item{runagent.Text("user", request), runagent.Text("user", data).WithQuoted(true)}
	}
	r.Agent.Budget.MaxSteps = 1
	r.Agent.Budget.Retries = nil
	r.Agent.Output = &runagent.OutputSpec{Final: &runagent.FinalPolicy{
		Prompts: []rendered.Block{{Body: synthesis}, {Body: promptdata.Resolve(ctx, "delegation/publication-repair")}},
		Choice:  llm.ToolChoice{Mode: "none"}, Attempts: 1,
		Project: func(ctx context.Context, s runagent.Snapshot) ([]runagent.Item, error) {
			history := PublicationHistory(s.Items)
			if len(history) < 2 {
				return nil, recorderr.ErrInvalid
			}
			items := s.Items
			data, _ := json.Marshal(map[string]string{"candidate": assistantdata.Trim(items[len(items)-1].Text(), 16<<10)})
			return []runagent.Item{history[0], runagent.Text("system", string(data)).WithQuoted(true), history[1]}, nil
		},
	}, Validate: func(ctx context.Context, it runagent.Item) (runagent.Validation, error) {
		action, text, reason := parseDelegationPublication(it.Text(), hasFiles)
		if len(it.Calls()) > 0 {
			action = DelegationInvalid
			reason = "attempted_tools"
			text = ""
		}
		if action == DelegationSend {
			text = approvalText(text, publicationApprovals(runagent.Current(ctx).Items), 0)
		}
		if action == DelegationInvalid && !runagent.Current(ctx).Cursor.Finalizing {
			return runagent.Validation{Finalize: true, Hint: reason}, nil
		}
		raw, _ := json.Marshal(publication{action, text, reason})
		return runagent.Validation{Structured: raw}, nil
	}}
	r.OnFailure(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		return hook.Decision{}, r.Store.Finish(ctx, w, promptdata.Resolve(ctx, "delegation/publication-failure"), e.Failure.Error())
	})
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		v := runagent.Current(ctx)
		var p publication
		if json.Unmarshal(v.Items[len(v.Items)-1].Structured, &p) != nil {
			return hook.Decision{}, recorderr.ErrInvalid
		}
		if p.Action == DelegationInvalid {
			return hook.Decision{}, r.Store.Finish(ctx, w, promptdata.Resolve(ctx, "delegation/publication-failure"), "delegation publication failed: "+p.Reason)
		}
		w.PublishArtifacts = p.Action == DelegationSend && hasFiles && p.Text == ""
		return hook.Decision{}, r.Store.Finish(ctx, w, p.Text, "")
	})
	return nil
}

type publication struct {
	Action       Decision
	Text, Reason string
}

// PublicationHistory selects the initiating request and the private handoff.
func PublicationHistory(items []runagent.Item) []runagent.Item {
	var history []runagent.Item
	for _, v := range items {
		if v.Source == "user" {
			history = append(history, v)
		}
	}
	if len(history) > 2 {
		history = history[len(history)-2:]
	}
	return history
}

// A builder has already produced its user-facing summary or single question.
// Don't ask a second model to paraphrase options or suppress the app card.
func buildDelivery(children []workdata.Work) (string, []chatdata.QuickReplyOption, bool) {
	var lines []string
	var options []chatdata.QuickReplyOption
	for _, child := range children {
		if child.DelegationRole != workdata.DelegationAppBuilder {
			return "", nil, false
		}
		var out appsdata.Exit
		if json.Unmarshal([]byte(child.Result), &out) != nil || out.Summary == "" {
			return "", nil, false
		}
		if out.Status == "needs_user_input" {
			lines = append(lines, out.Question)
			if len(children) == 1 {
				for _, s := range out.Options {
					options = append(options, chatdata.QuickReplyOption{ID: recorderr.NewID(), Text: s})
				}
			} else {
				lines = append(lines, strings.Join(out.Options, " / "))
			}
		} else {
			lines = append(lines, out.Summary)
		}
	}
	return strings.Join(lines, "\n"), options, len(lines) > 0
}

// Idle has a single, mandatory outcome. Use the publication role and its
// normal output checks, with no tool calls, streaming or intermediate text.
func avatarPublication(ctx context.Context, r *assistantdata.Role) error {
	w := r.Work
	store, ok := r.Store.(interface {
		Avatar(context.Context) (identitydata.AvatarState, error)
	})
	if !ok {
		return recorderr.ErrNotFound
	}
	current, err := store.Avatar(ctx)
	if err != nil {
		return err
	}
	if current.Job == nil || current.Job.Motion.NoticeID != w.ID {
		r.Settled = true
		return r.Store.Finish(ctx, w, "", "")
	}
	id := "avatar/notice-failed"
	if w.AvatarOutcome == "ready" {
		id = "avatar/notice-ready"
	}
	fact := strings.TrimSpace(promptdata.Resolve(ctx, id))
	_, notes := r.Persona(ctx)
	r.Plain(ctx)
	r.Static(promptdata.Resolve(ctx, "avatar/notice") + r.PersonaGuidance(ctx, notes))
	r.Agent.Budget.MaxSteps = 1
	if w.Resume == nil {
		r.Input.Input = []runagent.Item{runagent.Text("user", fact).WithQuoted(true)}
	}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		text := strings.TrimSpace(e.Text)
		if text == "" {
			text = fact
		}
		return hook.Decision{}, r.Store.Finish(ctx, w, text, "")
	})
	r.OnFailure(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		return hook.Decision{}, r.Store.Finish(ctx, w, fact, e.Failure.Error())
	})
	return nil
}
