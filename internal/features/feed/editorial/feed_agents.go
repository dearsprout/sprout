package editorial

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"time"

	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	harness "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const FeedStageBudget = 3 * time.Minute

type RecordsKey struct{}
type feedSeatKey struct{}
type feedSeat struct{ ID, Role string }

func withFeedSeat(ctx context.Context, id, role string) context.Context {
	return context.WithValue(ctx, feedSeatKey{}, feedSeat{id, role})
}

func (r *Service) runFeedAgent(ctx context.Context, d agent.Definition) (json.RawMessage, error) {
	id := "feed"
	if d.Role == "taste_editor" || d.Role == "topic_planner" {
		id = "feed_planning"
	}
	template := r.Named(ctx, id)
	if template.ID == "" {
		template = r.Definition(ctx, workdata.Work{Submission: workdata.Submission{Model: d.Model}})
	} else {
		d.Model = template.Model.Ref
		d.Thinking = template.Model.Thinking
		if template.Model.Timeout > 0 {
			d.Timeout = min(d.Timeout, template.Model.Timeout)
		}
	}
	d.RecoveryPolicy = feedRecoveryPolicy()
	d.MaxCompletionErrors = 2
	if d.Role == "taste_editor" {
		d.MaxAttempts = 2
		d.RecoveryPolicy = harness.RetryPolicy{}
		if runtime := template.Model.Runtime; runtime != "" && runtime != "builtin" {
			// External turns have their own limit, independent of the built-in model.
			d.Timeout = min(FeedStageBudget, 90*time.Second)
		} else {
			d.Timeout = min(d.Timeout, 30*time.Second)
		}
	}
	d.RecoveryInstructions = map[harness.RetryClass]string{
		harness.RetryOutputLimit:  r.RecoveryNotice(ctx, harness.RetryOutputLimit),
		harness.RetryThinkingOnly: r.RecoveryNotice(ctx, harness.RetryThinkingOnly),
	}
	switch {
	case d.ID == "research":
		d.SubmissionTurn = 5
		block := "feed/notes-delivery"
		if d.FilePath != "" {
			block = "feed/report-delivery"
		}
		d.FinalInstruction = promptdata.Resolve(ctx, block)
	case d.FilePath != "":
		d.SubmissionTurn = 2
		block := "feed/file-submit"
		if d.ID == "draft" || d.ID == "select" {
			block = "feed/initial-submit"
		}
		d.FinalInstruction = promptdata.Resolve(ctx, block) + "\n" + FeedEncode(map[string]string{"path": d.FilePath})
	default:
		d.FinalInstruction = promptdata.Resolve(ctx, "feed/final-inference")
	}
	d.DeliveryNotice = promptdata.Resolve(ctx, "feed/delivery-notice")
	records := WorkRecords(ctx)
	w := records.work
	runner := agent.Production{Entry: r.Entry, Template: template, Records: records, StageTimeout: FeedStageBudget, Observe: feedStepObserver(ctx, d.Model, d.Role)}
	if w.ID != "" {
		runner.Lease = job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}
		runner.Log = r.Log
	} else {
		ctx = runagent.WithMemoryLog(ctx, &records.local)
		runner.Log = &records.local
	}
	if seat, ok := ctx.Value(feedSeatKey{}).(feedSeat); ok {
		key := "input/" + seat.ID + "/" + d.ID
		frozen, err := records.Load(ctx, key)
		if err != nil {
			return nil, agentPersistenceError{err}
		}
		if len(frozen) > 0 {
			d.Input = frozen
		} else if err = records.Save(ctx, key, d.Input); err != nil {
			return nil, err
		}
		return (agent.Session{ID: seat.ID, Role: seat.Role, Production: runner}).Run(ctx, d)
	}
	return runner.Run(ctx, d)
}

// RecordStore fences a single role or file by the parent work lease.
type RecordStore interface {
	LoadFeedRecord(context.Context, workdata.Work, string) (json.RawMessage, error)
	SaveFeedRecord(context.Context, workdata.Work, string, json.RawMessage) error
}

type Records struct {
	local runagent.MemoryLog
	repo  RecordStore
	work  workdata.Work
	mu    sync.Mutex
	err   error
}

func NewRecords(repo RecordStore, work workdata.Work) *Records {
	return &Records{repo: repo, work: work}
}

func (j *Records) Load(ctx context.Context, id string) (json.RawMessage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return nil, j.err
	}
	return j.repo.LoadFeedRecord(ctx, j.work, id)
}

type agentPersistenceError struct{ error }

func (e agentPersistenceError) Unwrap() error { return e.error }

func (j *Records) Save(ctx context.Context, id string, raw json.RawMessage) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.err == nil {
		if err := j.repo.SaveFeedRecord(ctx, j.work, id, raw); err != nil {
			j.err = agentPersistenceError{err}
		}
	}
	return j.err
}

func (r *Service) withFeedAgents(ctx context.Context, work workdata.Work) context.Context {
	return context.WithValue(ctx, RecordsKey{}, NewRecords(r.Store, work))
}

// Stateless observations outside an admitted editorial job have no work
// lease. Keep their intermediate results local to this one invocation.
type observationRecords map[string]json.RawMessage

func (m observationRecords) LoadFeedRecord(ctx context.Context, _ workdata.Work, key string) (json.RawMessage, error) {
	return append(json.RawMessage(nil), m[key]...), ctx.Err()
}

func (m observationRecords) SaveFeedRecord(ctx context.Context, _ workdata.Work, key string, raw json.RawMessage) error {
	m[key] = append(json.RawMessage(nil), raw...)
	return nil
}

func WorkRecords(ctx context.Context) *Records {
	if j, ok := ctx.Value(RecordsKey{}).(*Records); ok {
		return j
	}
	return NewRecords(observationRecords{}, workdata.Work{})
}

func (r *Service) generateRoleJSON(ctx context.Context, role, model, system string, input, output any, validate ...func() error) error {
	target := reflect.ValueOf(output)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return recorderr.ErrInvalid
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	definition := agent.Definition{ID: role + "/" + proactivitydata.Digest([]any{model, system, input}), Role: role, Model: model, System: system, Input: body, MaxAttempts: 3, MaxCalls: 0, Timeout: FeedStageBudget,
		Validate: func(reply runagent.Item) (json.RawMessage, error) {
			if len(reply.Calls()) != 0 || len(reply.Text()) > 96000 {
				return nil, recorderr.ErrInvalid
			}
			value := strings.TrimSpace(reply.Text())
			if strings.HasPrefix(value, "```json\n") && strings.HasSuffix(value, "```") {
				value = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "```json\n"), "```"))
			}
			target.Elem().SetZero()
			if err := json.Unmarshal([]byte(value), output); err != nil {
				return nil, err
			}
			for _, check := range validate {
				if err := check(); err != nil {
					return nil, err
				}
			}
			return json.RawMessage(value), nil
		}}
	result, err := r.runFeedAgent(ctx, definition)
	if err != nil {
		return err
	}
	return json.Unmarshal(result, output)
}

// Feed uses a single recovery per failure class within the
// role's total attempt ceiling. This is Sprout policy, not an original default.
func feedRecoveryPolicy() harness.RetryPolicy {
	return harness.RetryPolicy{harness.RetryProvider: 1, harness.RetryProtocol: 1,
		harness.RetryOutputLimit: 1, harness.RetryThinkingOnly: 1}
}
