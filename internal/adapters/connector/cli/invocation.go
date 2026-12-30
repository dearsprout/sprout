package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

const cliOutputLimit = 1 << 20
const cliInlineLimit = 32 << 10

type cliOutput struct {
	mu             sync.Mutex
	stdout, stderr bytes.Buffer
	cancel         context.CancelFunc
	overflow       bool
}
type cliStream struct {
	output *cliOutput
	buf    *bytes.Buffer
}

func (w cliStream) Write(p []byte) (int, error) {
	o := w.output
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stdout.Len()+o.stderr.Len()+len(p) > cliOutputLimit {
		o.overflow = true
		o.cancel()
		return 0, cc.ErrResponseWithheld
	}
	return w.buf.Write(p)
}

// Invoke requires the command gate acquired before the final approval check.
func (r *Runtime) Invoke(ctx context.Context, program, method string, argv []string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	stop := context.AfterFunc(r.Lifetime, cancel)
	defer stop()
	output := cliOutput{cancel: cancel}
	code, err := r.process(ctx, program, "current", argv, r.Assistant, nil, cliStream{&output, &output.stdout}, cliStream{&output, &output.stderr})
	fail := func(e error) (json.RawMessage, error) {
		if !strings.HasSuffix(method, ".read") {
			if errors.Is(e, cc.ErrResponseWithheld) {
				return nil, errors.Join(cc.ErrInvocationUnknown, e)
			}
			return nil, cc.ErrInvocationUnknown
		}
		return nil, e
	}
	if output.overflow {
		return fail(cc.ErrResponseWithheld)
	}
	if err != nil || ctx.Err() != nil {
		return fail(cc.ErrProviderUnreachable)
	}
	if code != 0 {
		r.until = time.Time{}
		if status := r.StatusLocked(ctx, true); status.RemoteNeedsReauth {
			return nil, cc.ErrConnect
		}
	}
	stdout, stderr := output.stdout.Bytes(), output.stderr.Bytes()
	if guard.InspectCLI(stdout) != nil || guard.InspectCLI(stderr) != nil {
		return fail(cc.ErrResponseWithheld)
	}
	result := map[string]any{"exitCode": code}
	for name, data := range map[string][]byte{"stdout": stdout, "stderr": stderr} {
		switch {
		case len(data) > cliInlineLimit:
			file, err := r.spill(data)
			if err != nil {
				return fail(cc.ErrUnavailable)
			}
			result[name] = file
		case json.Valid(data):
			result[name] = json.RawMessage(data)
		default:
			result[name] = string(data)
		}
	}
	return json.Marshal(result)
}

func (r *Runtime) spill(data []byte) (any, error) {
	root, err := os.OpenRoot(r.Assistant)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err = root.Mkdir("tmp", 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	st, err := root.Lstat("tmp")
	if err != nil || !st.IsDir() {
		return nil, cc.ErrUnavailable
	}
	dir, err := root.OpenRoot("tmp")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := "connector-" + auth.NewID() + ".txt"
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		_ = dir.Remove(name)
		return nil, cc.ErrUnavailable
	}
	head := data[:2048]
	for !utf8.Valid(head) {
		head = head[:len(head)-1]
	}
	return map[string]any{"path": filepath.Join(r.Assistant, "tmp", name), "size": len(data), "head": string(head)}, nil
}
