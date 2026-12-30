// Package watchers runs approved checks without a model. Only a committed
// observation can create background work.
package watchers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type active struct {
	session string
	cancel  context.CancelFunc
}
type Service struct {
	Host    data.ScriptHost
	Store   data.ScriptStore
	mu      sync.Mutex
	running map[string]active
}

func (s *Service) Stop(session, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, run := range s.running {
		if (session == "" || run.session == session) && (id == "" || key == id) {
			run.cancel()
		}
	}
}

func (s *Service) acquire(ctx context.Context, w data.Watcher) (context.Context, func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.running[w.ID]; busy || len(s.running) >= 2 {
		return ctx, nil, false
	}
	if s.running == nil {
		s.running = map[string]active{}
	}
	ctx, cancel := context.WithCancel(ctx)
	s.running[w.ID] = active{w.SessionID, cancel}
	return ctx, func() {
		cancel()
		s.mu.Lock()
		delete(s.running, w.ID)
		s.mu.Unlock()
	}, true
}

func (s *Service) Check() job.Check {
	return job.Check{Name: "watchers", Interval: time.Second, Timeout: 130 * time.Second, Run: func(ctx context.Context, now time.Time) error {
		due, err := s.Store.DueWatchers(ctx, now)
		if err != nil {
			return err
		}
		var group sync.WaitGroup
		errs := make(chan error, 2)
		for _, w := range due {
			run, release, ok := s.acquire(ctx, w)
			if !ok {
				continue
			}
			group.Go(func() {
				defer release()
				_, err := s.execute(run, w, "scheduled", 0)
				if err != nil && !errors.Is(err, record.ErrConflict) && !errors.Is(err, record.ErrNotFound) {
					errs <- err
				}
			})
		}
		group.Wait()
		close(errs)
		return <-errs
	}}
}

func (s *Service) Run(ctx context.Context, w data.Watcher, mode string, revision int64) (data.WatcherResult, error) {
	run, release, ok := s.acquire(ctx, w)
	if !ok {
		return data.WatcherResult{}, record.ErrConflict
	}
	defer release()
	return s.execute(run, w, mode, revision)
}

func Next(w data.Watcher, now time.Time) *time.Time {
	if !w.Enabled {
		return nil
	}
	at := now.Add(time.Duration(w.Interval) * time.Second)
	return &at
}

func (s *Service) execute(ctx context.Context, w data.Watcher, mode string, revision int64) (data.WatcherResult, error) {
	var r data.WatcherResult
	if w.Revision == 0 && revision <= 0 || (mode != "dry_run" && !w.Enabled) || !w.Authorized() || w.Interval < 60 || w.Timeout < 1 || w.Timeout > 120 {
		return r, record.ErrInvalid
	}
	if mode != "baseline" && mode != "dry_run" && mode != "scheduled" && mode != "manual" {
		return r, record.ErrInvalid
	}
	state, err := s.Store.WatcherInput(ctx, w, revision, mode == "dry_run")
	if err != nil {
		return r, err
	}
	r.StartedAt = time.Now()
	r.Trigger = mode
	run, cancel := context.WithTimeout(ctx, time.Duration(w.Timeout)*time.Second)
	out, err := s.Host.RunScript(run, w, state)
	if errors.Is(run.Err(), context.DeadlineExceeded) {
		err = errors.New("脚本运行超时")
	} else if out.ExitCode != nil && *out.ExitCode != 0 && (err == nil || *out.ExitCode > 0) {
		err = fmt.Errorf("脚本退出码为 %d", *out.ExitCode)
	}
	cancel()
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	r.ExitCode, r.Stderr, r.DurationMS = out.ExitCode, redact.Explicit(out.Stderr), time.Since(r.StartedAt).Milliseconds()
	if err == nil {
		r.Observation, err = decode(out.Stdout)
	}
	if err != nil {
		r.WatcherRun.Status = "failed"
		r.Error = err.Error()
		if w.Failures >= 4 {
			r.StopReason = "连续 5 次检查失败，" + r.Error
		}
	} else {
		r.WatcherRun.Status = r.Observation.Status
		r.State = out.State
	}
	switch mode {
	case "baseline":
		if err != nil {
			return r, fmt.Errorf("%w: %s %s", record.ErrInvalid, r.Error, r.Stderr)
		}
		w.NextRunAt = Next(w, time.Now())
		err = s.Store.SaveWatcher(ctx, w, &r.WatcherRun, r.State, revision)
	case "dry_run":
		if w.Revision != 0 {
			err = s.Store.FinishWatcher(ctx, w, r)
		} else if err != nil {
			return r, fmt.Errorf("%w: %s %s", record.ErrInvalid, r.Error, r.Stderr)
		}
	default:
		r.Next = *Next(w, time.Now())
		err = s.Store.FinishWatcher(ctx, w, r)
	}
	return r, err
}

func decode(raw []byte) (data.Observation, error) {
	invalid := errors.New("标准输出须为一个 JSON 对象，status 为 silent 或 wake，wake 时须提供非空 summary")
	var o data.Observation
	if len(raw) > 64<<10 || !utf8.Valid(raw) {
		return o, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return o, invalid
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return data.Observation{}, invalid
		}
		seen[name] = true
		switch name {
		case "status":
			err = d.Decode(&o.Status)
		case "summary":
			err = d.Decode(&o.Summary)
		case "data":
			err = d.Decode(&o.Data)
		default:
			return data.Observation{}, invalid
		}
		if err != nil {
			return data.Observation{}, invalid
		}
	}
	if _, err = d.Token(); err != nil || d.Decode(new(any)) != io.EOF {
		return data.Observation{}, invalid
	}
	if o.Status == "silent" && len(seen) == 1 || o.Status == "wake" && strings.TrimSpace(o.Summary) != "" {
		o.Summary = redact.Explicit(o.Summary)
		o.Data = redact.JSON(o.Data)
		return o, nil
	}
	return data.Observation{}, invalid
}
