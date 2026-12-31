package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	resetadapter "github.com/dearsprout/sprout/internal/adapters/reset"
	localhttps "github.com/dearsprout/sprout/internal/bootstrap/https"
	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	productreset "github.com/dearsprout/sprout/internal/features/reset"
	localnet "github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

// runtimeHost owns process resources across user-state generations. Public and
// control listeners are stable; no user runtime resource survives a reset.
type runtimeHost struct {
	op      sync.Mutex
	ctx     context.Context
	cfg     settings.Options
	log     *slog.Logger
	address string
	https   *localhttps.Server
	gate    generationGate
	cancel  context.CancelFunc
	done    chan error
	fatal   chan error
}

func (h *runtimeHost) Resume(ctx context.Context) error {
	h.op.Lock()
	defer h.op.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	generation, cancel := context.WithCancel(h.ctx)
	h.cancel = cancel
	h.done = make(chan error, 1)
	done := h.done
	ready := make(chan struct{})
	go func() {
		err := runGeneration(generation, &h.cfg, h.log, h.address, h.https, func(handler http.Handler) {
			h.gate.enable(generation, handler)
			close(ready)
		})
		done <- err
		if generation.Err() == nil {
			select {
			case h.fatal <- errors.Join(errors.New("runtime stopped"), err):
			default:
			}
		}
	}()
	select {
	case <-ready:
		return nil
	case err := <-done:
		done <- err
		cancel()
		return errors.Join(errors.New("runtime initialization failed"), err)
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (h *runtimeHost) Quiesce(ctx context.Context) error {
	h.op.Lock()
	defer h.op.Unlock()
	// Closing admission and cancellation are coordinated with request entry.
	drained := h.gate.disable()
	if h.cancel != nil {
		h.cancel()
	}
	select {
	case <-drained:
	case <-ctx.Done():
		return ctx.Err()
	}
	if h.done == nil {
		return nil
	}
	select {
	case err := <-h.done:
		// Preserve a failed join result: a retry cannot mistake it for a safe stop.
		h.done <- err
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type generationGate struct {
	mu      sync.Mutex
	handler http.Handler
	ctx     context.Context
	active  int
	drained chan struct{}
}

func (g *generationGate) enable(ctx context.Context, h http.Handler) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ctx = ctx
	g.handler = h
	g.drained = make(chan struct{})
}
func (g *generationGate) disable() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.handler != nil {
		g.handler = nil
		if g.active == 0 {
			close(g.drained)
		}
	}
	if g.drained == nil {
		g.drained = make(chan struct{})
		close(g.drained)
	}
	return g.drained
}
func (g *generationGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	h, ctx := g.handler, g.ctx
	if h == nil {
		g.mu.Unlock()
		server.RuntimeUnavailable(w)
		return
	}
	g.active++
	g.mu.Unlock()
	request, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(ctx, cancel)
	defer func() {
		stop()
		cancel()
		g.mu.Lock()
		g.active--
		if g.active == 0 && g.handler == nil {
			close(g.drained)
		}
		g.mu.Unlock()
	}()
	h.ServeHTTP(w, r.WithContext(request))
}

type resetEraser struct{ cfg settings.Options }

func (e resetEraser) Erase(ctx context.Context) error {
	files := resetadapter.Files{Home: e.cfg.Home, Workspace: e.cfg.WorkspaceDir, Instance: e.cfg.InstanceID}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := files.ValidateProtected(exe, e.cfg.Home, e.cfg.WorkspaceDir, e.cfg.DatabasePath, e.cfg.ConfigPath, e.cfg.CacheDir(), e.cfg.SkillsDir, e.cfg.BrowserPath, filepath.Join(e.cfg.Home, e.cfg.Security.Storage.LogsDir)); err != nil {
		return err
	}
	if cache := e.cfg.CacheDir(); cache != "" {
		if err := service.ValidateHome(cache); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := files.Erase(ctx); err != nil {
		return err
	}
	if cache := e.cfg.CacheDir(); cache != "" {
		root, err := os.OpenRoot(cache)
		if err == nil {
			err = root.RemoveAll("documents")
			root.Close()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	store, err := openDB(ctx, e.cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		return err
	}
	return store.ResetUserState(ctx)
}

func Run(ctx context.Context, cfg settings.Options, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := service.EnsureHome(cfg.Home); err != nil {
		return err
	}
	unlock, err := service.Lock(cfg.Home, service.DaemonLock)
	if err != nil {
		return err
	}
	defer unlock()
	journal, err := update.LoadJournal(cfg.Home)
	if err != nil {
		return err
	}
	if journal != nil {
		if journal.Phase != "starting" || journal.Update.LatestVersion != releaseinfo.BuildVersion {
			return update.Busy()
		}
	}
	if os.Getenv("SPROUT_MANAGED") != "1" {
		if owned, _ := service.UserManager(cfg.Home).Owned(); owned {
			return errors.New("此实例已托管，请使用 sprout start 启动。")
		}
	}
	if err = cfg.InitializeInstance(); err != nil {
		return err
	}
	if cfg.ConfigPath != "" && cfg.ConfigRevision == 0 {
		if err := settings.InitializeConfig(cfg.ConfigPath); err != nil {
			return err
		}
		cfg, err = settings.Load(cfg.Home, cfg.ConfigPath, cfg.Overrides)
		if err != nil {
			return err
		}
	}
	access, err := cfg.OpenExternalAccess()
	if err != nil {
		return fmt.Errorf("external access: %w", err)
	}
	// Opening the workspace here only creates the configured instance root;
	// cleanup always uses its per-instance children.
	if err := os.MkdirAll(cfg.WorkspaceDir, 0700); err != nil {
		return err
	}
	cfg.Maintenance = &update.Control{}
	if journal != nil {
		cfg.Maintenance.Staging.Store(true)
	}
	host := &runtimeHost{ctx: ctx, cfg: cfg, log: log, fatal: make(chan error, 1)}
	resets, err := productreset.New(ctx, resetadapter.Journal{Home: cfg.Home}, host, resetEraser{cfg})
	if err != nil {
		return err
	}
	if err := resets.Recover(ctx); err != nil {
		return fmt.Errorf("recover pending assistant reset: %w", err)
	}
	var lc net.ListenConfig
	public, err := lc.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer public.Close()
	host.address = public.Addr().String()
	host.https, err = localhttps.Open(cfg.Home, host.address, cfg.HTTPS)
	if err != nil {
		return err
	}
	private, err := service.ListenControl(cfg.Home)
	if err != nil {
		return err
	}
	defer private.Close()
	if err := host.Resume(ctx); err != nil {
		return err
	}
	publicServer := &http.Server{Handler: server.Protect(host.address, access, server.ResetHandler(resets, &host.gate, log, host.https)),
		DisableGeneralOptionsHandler: access != nil,
		ReadHeaderTimeout:            5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
	if cfg.Maintenance.Staging.Load() {
		next := publicServer.Handler
		publicServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.Maintenance.Staging.Load() && r.URL.Path != "/healthz" {
				server.RuntimeUnavailable(w)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	privateServer := &http.Server{Handler: controls(control.Status{DirectAuth: access != nil && access.DirectAuth, Name: "sprout", Managed: os.Getenv("SPROUT_MANAGED") == "1", PID: os.Getpid(), Ready: true, URL: "http://" + localnet.AdvertiseAddress(host.address), Version: releaseinfo.BuildInfo().Version, Commit: releaseinfo.BuildInfo().Commit, Schema: releaseinfo.BuildInfo().Schema, StartedAt: time.Now().UTC()}, cancel, host.https, cfg.Maintenance), ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10}
	servers := make(chan error, 2)
	go func() { servers <- publicServer.Serve(localhttps.SharePort(public, host.https.TLSConfig)) }()
	go func() { servers <- privateServer.Serve(private) }()
	var cause error
	select {
	case <-ctx.Done():
	case cause = <-host.fatal:
	case cause = <-servers:
	}
	cancel()
	shutdown, finish := context.WithTimeout(context.Background(), 15*time.Second)
	defer finish()
	for _, s := range []*http.Server{publicServer, privateServer} {
		if err := s.Shutdown(shutdown); err != nil {
			_ = s.Close()
			cause = errors.Join(cause, err)
		}
	}
	cause = errors.Join(cause, host.Quiesce(shutdown))
	if expectedStop(cause) {
		return nil
	}
	return cause
}
