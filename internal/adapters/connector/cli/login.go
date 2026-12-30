package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// stop is called with control held. Wait for process group teardown before
// another attempt can use the staging directory.
func (r *Runtime) stop(key string) {
	r.mu.Lock()
	s := r.signIn
	if s == nil || key != "" && (key != s.ID || s.State == "connected") {
		r.mu.Unlock()
		return
	}
	r.signIn = nil
	s.Cancel()
	r.mu.Unlock()
	<-s.Done
}

func (r *Runtime) StartSignIn(ctx context.Context) (cc.SignIn, error) {
	if r.Options.Login.Type == "secret" {
		return cc.SignIn{}, cc.ErrNotFound
	}
	s := r.begin(r.Lifetime, nil)
	if err := s.Wait(ctx); err != nil {
		return cc.SignIn{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.signIn != s || s.Err != nil || s.URL == "" || s.State == "expired" {
		return cc.SignIn{}, cc.ErrProviderUnreachable
	}
	return s.SignIn, nil
}
func (r *Runtime) SubmitSecret(ctx context.Context, in cc.CredentialInput) error {
	if r.Options.Login.Type != "secret" {
		return cc.ErrNotFound
	}
	secret := in.Fields["code"]
	if in.Variant != "" || len(in.Fields) != 1 || len(secret) > 4096 || strings.TrimSpace(secret) == "" || strings.ContainsAny(secret, "\x00\r\n") {
		return cc.ErrCredentialRejected
	}
	// The form data lives only in this request and the child's stdin pipe.
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	s := r.begin(ctx, strings.NewReader(secret+"\n"))
	<-s.Done
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.signIn != s || ctx.Err() != nil {
		return cc.ErrProviderUnreachable
	}
	if s.Err != nil {
		return s.Err
	}
	if s.State != "connected" {
		return cc.ErrCredentialRejected
	}
	return nil
}

func (r *Runtime) begin(parent context.Context, stdin io.Reader) *auth.Attempt {
	r.control.Lock()
	defer r.control.Unlock()
	r.stop("")
	ctx, s := auth.NewAttempt(parent, r.Timeout)
	r.mu.Lock()
	r.signIn = s
	r.mu.Unlock()
	go func() {
		defer close(s.Done)
		defer s.Cancel()
		stop := context.AfterFunc(r.Lifetime, s.Cancel)
		defer stop()
		err := r.login(ctx, s, stdin)
		r.mu.Lock()
		defer r.mu.Unlock()
		if s.State != "connected" {
			s.State = "expired"
			s.Err = err
		}
	}()
	return s
}

// Login never writes into a live session. A cancelled or late child cannot
// become connected simply by leaving behind a file recognizable by status.
func (r *Runtime) login(ctx context.Context, s *auth.Attempt, stdin io.Reader) error {
	root, err := r.directory()
	if err != nil {
		return cc.ErrUnavailable
	}
	defer root.Close()
	if root.RemoveAll("pending") != nil {
		return cc.ErrUnavailable
	}
	defer root.RemoveAll("pending")
	var output io.Writer = io.Discard
	capture := LoginOutput{Options: r.Options, Publish: func(link, code string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.signIn == s && ctx.Err() == nil && s.URL == "" {
			s.URL, s.Code = link, code
			s.Ready <- struct{}{}
		}
	}, Cancel: s.Cancel}
	if stdin == nil {
		output = &capture
	}
	program := r.Executable()
	exit, err := r.process(ctx, program, "pending", r.Options.Login.Argv, "", stdin, output, output)
	if err != nil || ctx.Err() != nil {
		return cc.ErrProviderUnreachable
	}
	if stdin == nil {
		capture.parse(true)
		if s.URL == "" || ctx.Err() != nil {
			return cc.ErrProviderUnreachable
		}
	}
	for {
		ok, err := r.probe(ctx, program, "pending")
		if err != nil {
			return cc.ErrProviderUnreachable
		}
		if ok {
			break
		}
		if stdin != nil {
			return cc.ErrCredentialRejected
		}
		if exit != 0 {
			return cc.ErrProviderUnreachable
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return cc.ErrProviderUnreachable
		}
	}
	if err = r.Acquire(ctx); err != nil {
		return cc.ErrProviderUnreachable
	}
	defer r.Release()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.signIn != s || ctx.Err() != nil || !r.current(program) {
		return cc.ErrProviderUnreachable
	}
	if st, e := root.Lstat("current"); e == nil && !st.IsDir() || e != nil && !errors.Is(e, fs.ErrNotExist) {
		return cc.ErrUnavailable
	}
	if _, err := r.Home("pending"); err != nil {
		return cc.ErrUnavailable
	}
	if root.RemoveAll("current") != nil || root.Rename("pending", "current") != nil {
		return cc.ErrUnavailable
	}
	r.Program = program
	r.Generation = s.ID
	r.cached = Status{Available: true, RemoteConnected: true}
	r.until = time.Now().Add(time.Minute)
	s.State = "connected"
	return nil
}

// os/exec serializes writes when both streams share the same writer.
// Wait for a delimiter so a partial hostname cannot pass the allowlist.
type LoginOutput struct {
	Options Options
	data    []byte
	Publish func(string, string)
	Cancel  func()
	sent    bool
}

var deviceCode = regexp.MustCompile(`^[A-Za-z0-9][-A-Za-z0-9]{2,31}$`)

func (w *LoginOutput) Write(p []byte) (int, error) {
	if len(w.data)+len(p) > 64<<10 {
		w.Cancel()
		return 0, cc.ErrProviderUnreachable
	}
	w.data = append(w.data, p...)
	w.parse(false)
	return len(p), nil
}
func (w *LoginOutput) parse(final bool) {
	if w.sent {
		return
	}
	capture := func(pattern *regexp.Regexp) string {
		m := pattern.FindSubmatchIndex(w.data)
		if len(m) != 4 || m[2] < 0 || m[3] == len(w.data) && !final {
			return ""
		}
		if m[3] < len(w.data) && !strings.ContainsRune(" \r\n\t\"'<>)", rune(w.data[m[3]])) {
			w.Cancel()
			return ""
		}
		return string(w.data[m[2]:m[3]])
	}
	link := capture(w.Options.urlPattern)
	if link == "" {
		return
	}
	u, err := url.Parse(link)
	if err != nil || len(link) > 2048 || u.Scheme != "https" || u.User != nil || strings.ContainsAny(link, "\\ \t\r\n") || !slices.Contains(w.Options.Login.Domains, strings.ToLower(u.Host)) {
		w.Cancel()
		return
	}
	var code string
	if w.Options.codePattern != nil {
		code = capture(w.Options.codePattern)
		if !deviceCode.MatchString(code) {
			return
		}
	}
	w.sent = true
	w.Publish(link, code)
}

func (r *Runtime) CancelSignIn(key string) (cc.SignInStatus, error) {
	r.control.Lock()
	defer r.control.Unlock()
	r.stop(key)
	return r.SignInStatus(key)
}

func (r *Runtime) SignInStatus(key string) (cc.SignInStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.signIn.Status(key)
}

func (r *Runtime) ActiveSignIn() (string, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.signIn == nil {
		return "", nil
	}
	return r.signIn.State, r.signIn.Done
}
