package telemetry_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestFailureUsesOnlyKnownCauses(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	err := &agent.PersistenceError{Cause: fmt.Errorf("private: %w", errors.Join(agent.ErrInput, job.ErrLease, record.ErrConflict, errors.New("private")))}
	log.Warn("retry", telemetry.Failure(err))
	if got := buf.String(); !strings.Contains(got, "causes=input_pending,lease_lost,conflict,*errors.errorString") || strings.Contains(got, "private") {
		t.Fatal(got)
	}
}

func TestFailureWithJoinedErrorsAndPrivateWrappers(t *testing.T) {
	var buf bytes.Buffer
	err := errors.Join(&url.Error{Op: "secret", URL: "https://example.invalid?key=private", Err: &os.PathError{Op: "secret", Path: "private", Err: errors.New("message body")}}, context.Canceled, context.DeadlineExceeded, &llm.HTTPError{StatusCode: 429, RequestID: "private", ResponseSummary: "secret"})
	slog.New(slog.NewTextHandler(&buf, nil)).Warn("failed", telemetry.FailureAt("test.request", telemetry.At("read.rows", err)))
	got := buf.String()
	for _, want := range []string{"step=test.request", "operation=read.rows", "*url.Error,*fs.PathError,*errors.errorString", "cancelled,timeout,http_429", "http_status=429"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	for _, private := range []string{"private", "secret", "https", "message body"} {
		if strings.Contains(got, private) {
			t.Fatal(got)
		}
	}
}

func TestPathFailureUsesSystemCodeOnly(t *testing.T) {
	var buf bytes.Buffer
	err := &os.PathError{Op: "secret", Path: "private", Err: syscall.EACCES}
	slog.New(slog.NewTextHandler(&buf, nil)).Warn("failed", telemetry.FailureAt("registry.load", err))
	got := buf.String()
	if !strings.Contains(got, "causes=permission_denied") || strings.Contains(got, "secret") || strings.Contains(got, "private") {
		t.Fatal(got)
	}
}
