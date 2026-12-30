package external

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
)

func (x *run) openThread(ctx context.Context, spec ThreadSpec) (Thread, error) {
	log := cmp.Or(x.Logger, slog.Default()).With(
		"work_id", cmp.Or(x.in.Lease.JobID, x.in.RunID), "role", x.a.ID, "runtime", x.Name)
	return OpenThread(ctx, x.Driver, spec, log)
}

// OpenThread retries only the handshake. It never advances the journal,
// replays a receipt, submits input or charges a model attempt.
func OpenThread(ctx context.Context, driver Driver, spec ThreadSpec, logger *slog.Logger) (Thread, error) {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		stage := "launch"
		spec.stage = &stage
		start := time.Now()
		thread, err := driver.Open(ctx, spec)
		if err == nil && (thread == nil || thread.ID() == "" || spec.ThreadID != "" && thread.ID() != spec.ThreadID) {
			err = agent.ErrContract
		}
		if cause := ctx.Err(); cause != nil {
			err = cause
		}
		if err == nil {
			return thread, nil
		}
		var closeErr error
		if thread != nil {
			closeErr = thread.Close()
		}
		kind, transient := openFailure(ctx, err)
		log := logger.With(
			"stage", stage, "error_kind", kind, "duration_ms", time.Since(start).Milliseconds())
		log.WarnContext(ctx, "external thread open failed", "attempt", attempt)
		if closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		if attempt != 1 || !transient {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		log.InfoContext(ctx, "retrying external thread open", "attempt", attempt+1)
	}
}

// Only known labels may reach the daemon log. A driver RPC can time out
// independently of the caller's deadline, which always takes precedence.
func openFailure(ctx context.Context, err error) (string, bool) {
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return "deadline_exceeded", false
	case errors.Is(err, context.Canceled):
		return "cancelled", false
	case errors.Is(err, ErrThreadMissing):
		return "thread_missing", false
	case errors.Is(err, agent.ErrContract):
		return "contract", false
	}
	for _, f := range []Failure{NotInstalled, NotLoggedIn, Quota, ImageUnsupported, ContextLimit, Interrupted} {
		if errors.Is(err, f) {
			return string(f), f.Temporary()
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", true
	}
	return string(Other), false
}
