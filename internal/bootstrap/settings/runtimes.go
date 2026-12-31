package settings

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/acp"
	"github.com/dearsprout/sprout/internal/adapters/agent/codex"
	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	material "github.com/dearsprout/sprout/internal/security/material"
	review "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func (m *ModelRoutes) Driver(name string) external.ManagedDriver {
	return newDriver(m.Config.Home, "runtimes", name, m.Config.Runtimes[name])
}

func newDriver(root, folder, name string, r config.Runtime) external.ManagedDriver {
	home := filepath.Join(root, folder, name)
	if r.Type == "codex" {
		return codex.Driver{Home: home, Path: r.Path}
	}
	return acp.Driver{Profile: acp.Profile(r.Type), Home: home, Path: r.Path}
}

func generateRuntimeImage(ctx context.Context, driver external.ImageDriver, in media.ImageRequest) ([]byte, error) {
	if in.Format != "png" && in.Format != "jpeg" || len(in.References) > 3 {
		return nil, &media.RuntimeImageError{Kind: "invalid"}
	}
	req := external.ImageRequest{Prompt: in.Prompt, MaxBytes: media.MaxGeneratedImageBytes}
	for _, ref := range in.References {
		req.References = append(req.References, llm.Image{MediaType: ref.MediaType, Data: ref.Data})
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	raw, err := driver.GenerateImage(ctx, req)
	if err == nil {
		body, err := inference.ConvertGenerated(raw, in.Format)
		if err != nil {
			return nil, &media.RuntimeImageError{Kind: "invalid"}
		}
		return body, nil
	}
	failure := &media.RuntimeImageError{Kind: "failed"}
	switch {
	case errors.Is(err, context.Canceled):
		failure.Kind = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		failure.Kind = "timeout"
	case errors.Is(err, external.NotInstalled):
		failure.Kind = "not_installed"
	case errors.Is(err, external.NotLoggedIn):
		failure.Kind = "not_logged_in"
	case errors.Is(err, external.ImageUnsupported):
		failure.Kind = "unsupported"
	case errors.Is(err, external.ImageProbeFailed):
		failure.Kind = "probe_failed"
	case errors.Is(err, external.ImageMissing):
		failure.Kind = "no_image"
	case errors.Is(err, external.ImageFileUnavailable):
		failure.Kind = "file_id"
	case errors.Is(err, external.ImageInvalid):
		failure.Kind = "invalid"
	case errors.Is(err, external.Quota):
		failure.Kind = "quota"
		var limit *external.Limit
		if errors.As(err, &limit) {
			failure.Reset = limit.QuotaReset()
		}
	}
	return nil, failure
}

func (m *ModelRoutes) Discover(ctx context.Context) error {
	return m.inspectRoles(ctx, nil, nil, nil)
}

func (m *ModelRoutes) AcceptsImages(ref string) bool {
	// Admission sees the unqualified model name. Prefer the main role on
	// collisions. During execution the bound definition has the exact grant.
	for _, name := range []string{"main", "background", "summary"} {
		r := m.Config.ResolveRole(name)
		if r.External() {
			if r.Model == ref {
				return m.vision[r.Runtime][ref]
			}
			continue
		}
		v := m.Config.BuiltinRole(name)
		if v.Model != "" && (ref == v.Model || ref == v.Provider+"/"+v.Model) {
			if r.Model == "" {
				return m.Config.AcceptsModelImages(ref)
			}
			spec, _ := m.Config.textSpec(m.Config.ModelProviders[v.Provider], v.Model)
			return slices.Contains(spec.Inputs, "image")
		}
	}
	return m.Config.AcceptsModelImages(ref)
}

func (m *ModelRoutes) RoleID(name string) string {
	r := m.Config.ResolveRole(name)
	if r.External() {
		return r.Model
	}
	if r.Model != "" {
		return m.Config.BuiltinRole(name).Model
	}
	return m.Config.Models.TextRoles()[name].Model
}

func (m *ModelRoutes) bindRoles() {
	m.runtimeSettings()
	m.Settings.TextRoutes = []string{}
	for _, name := range []string{"main", "background", "summary"} {
		if id := m.RoleID(name); id != "" && !slices.Contains(m.Settings.TextRoutes, id) {
			m.Settings.TextRoutes = append(m.Settings.TextRoutes, id)
		}
	}
}

// Keep account IDs distinct from arbitrary runtime names. Only instances
// using the same CLI login share a pause.
func RuntimeKey(name string) string { return "@runtime:" + name }

func (m *ModelRoutes) AvailabilityConfig() modelsettings.Configuration {
	c := m.Settings
	c.Accounts = slices.Clone(c.Accounts)
	groups := map[string][]string{}
	for name, r := range m.Config.Runtimes {
		id := "@" + r.Type
		groups[id] = append(groups[id], RuntimeKey(name))
	}
	for id, names := range groups {
		c.Accounts = append(c.Accounts, modelsettings.Account{ID: id, ProviderIDs: append(names, id)})
	}
	return c
}

type ReviewDriverKey struct{}

func (s LiveModels) Entry(builtin agent.Engine, store *sqlite.Store, tools *tool.Executor, inbox agent.Inbox, guard material.GuardedModel, log *slog.Logger) agent.Entry {
	local := roles.Entry(builtin, roles.Engines{Runs: store})
	return func(ctx context.Context, a *agent.Agent, in agent.RunInput, sink agent.EventSink) (agent.RunResult, error) {
		routes, _ := ctx.Value(MediaRoutesKey{}).(*ModelRoutes)
		if routes == nil {
			routes = s.Catalogs.Load().Routes
		}
		if len(routes.Config.Runtimes) == 0 {
			return local(ctx, a, in, sink)
		}
		engines := map[string]agent.Engine{}
		drivers := map[string]external.Driver{}
		resume := promptdata.Resolve(ctx, "approval/resume")
		for name := range routes.Config.Runtimes {
			drivers[name] = routes.Driver(name)
			engines[name] = external.NewRunner(external.Deps{
				Name: name, Driver: drivers[name], Start: routes.Quota[RuntimeKey(name)].Start,
				Server: toolserver.Server{}, Tools: tools, Log: store, Logger: log, Inbox: inbox,
				Prepare: guard.Prepare, ApprovalResume: resume,
			})
		}
		ctx = context.WithValue(ctx, ReviewDriverKey{}, drivers)
		return roles.Entry(builtin, roles.Engines{Runs: store, External: engines})(ctx, a, in, sink)
	}
}

type approvalGenerator struct{}

func (approvalGenerator) Complete(ctx context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
	cp := agent.Current(ctx).Cursor
	drivers, _ := ctx.Value(ReviewDriverKey{}).(map[string]external.Driver)
	d := drivers[cp.Runtime]
	if d == nil || cp.Runtime == "" || cp.Model == "" || len(q.Tools) > 0 {
		return llm.Response{}, external.Other
	}
	spec := external.ThreadSpec{Model: cp.Model, Thinking: "low", System: q.System, Isolated: true}
	// ACP fixed-effort models may not offer low.
	if _, ok := d.(acp.Driver); ok {
		spec.Thinking = ""
	}
	log := telemetry.Logger(ctx).With("role", review.CurrentReviewCall(ctx).Stage, "runtime", cp.Runtime)
	thread, err := external.OpenThread(ctx, d, spec, log)
	if err != nil {
		return llm.Response{}, err
	}
	defer thread.Close()
	schema := json.RawMessage(`{"type":"object","properties":{"decision":{"type":"string","enum":["allow","deny","ask_user"]}},"required":["decision"],"additionalProperties":false}`)
	events, err := thread.Prompt(ctx, external.Input{Messages: q.Messages, Schema: schema})
	if err != nil {
		return llm.Response{}, err
	}
	var result llm.Response
	result.Model = cp.Model
	result.StopReason = "end_turn"
	var delta string
	for {
		select {
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		case e, ok := <-events:
			if !ok {
				return llm.Response{}, external.Interrupted
			}
			switch e.Kind {
			case external.Usage:
				result.Usage.Add(e.Usage)
			case external.TextDelta:
				if len(delta)+len(e.Text) > 4096 {
					return llm.Response{}, external.Other
				}
				delta += e.Text
			case external.ReasoningDone:
				continue
			case external.MessageDone:
				if result.Message.Role != "" || len(e.Text) > 4096 {
					return llm.Response{}, external.Other
				}
				if e.Text != "" {
					delta = e.Text
				}
				result.Message = llm.Text("assistant", delta)
			case external.TurnDone:
				if result.Message.Role == "" {
					return llm.Response{}, errors.New("missing approval decision")
				}
				return result, nil
			case external.Permission:
				_ = thread.Answer(ctx, e.RequestID, external.Deny)
				return llm.Response{}, external.Other
			default:
				return llm.Response{}, external.Other
			}
		}
	}
}

func routeApprovals(local, remote permissions.ApprovalReviewers) permissions.ApprovalReviewers {
	choose := func(ctx context.Context) permissions.ApprovalReviewers {
		if name := agent.Current(ctx).Cursor.Runtime; name != "" && name != "builtin" {
			return remote
		}
		return local
	}
	return permissions.ApprovalReviewers{Voice: local.Voice,
		User: func(ctx context.Context, q permissions.UserReview) (permissions.Result, error) {
			return choose(ctx).User(ctx, q)
		},
		Website: func(ctx context.Context, q permissions.WebsiteReview) (permissions.Result, error) {
			return choose(ctx).Website(ctx, q)
		},
	}
}

func (s LiveModels) ThreadCleanup(store *sqlite.Store) job.Check {
	return job.Check{Name: "external-threads", Interval: time.Minute, Timeout: 45 * time.Second, Run: func(ctx context.Context, now time.Time) error {
		routes := s.Catalogs.Load().Routes
		if len(routes.Config.Runtimes) == 0 {
			return nil
		}
		rows, err := store.RetiredThreads(ctx, now.Add(-24*time.Hour))
		if err != nil {
			return err
		}
		var failures error
		for _, row := range rows {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, ok := routes.Config.Runtimes[row.Runtime]; !ok {
				continue
			}
			err := routes.Driver(row.Runtime).Delete(ctx, row.Model, row.ID)
			if err == nil {
				err = store.ForgetThread(ctx, row.Runtime, row.Model, row.ID)
			}
			failures = errors.Join(failures, err)
		}
		return failures
	}}
}
