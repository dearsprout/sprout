package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

const SupervisorCommand = "__exec-supervisor"

const outputLimit = 1 << 20

type Config struct {
	watcherDir    string // Set only on the private copy used for one watcher invocation.
	InstanceID    string
	UserHome      string // real home for all commands
	Instance      string // private daemon state
	CacheDir      string
	AssistantHome string // trusted absolute root for tool paths and the initial cwd
	StateDir      string // trusted absolute, private, outside AssistantHome
	Supervisor    string // actual service executable, overridden by isolated tests
	Bwrap         string // trusted absolute executable, Linux only
	MaxRunning    int
	MaxDuration   time.Duration
	CgroupRoot    string // existing delegated cgroup v2 parent; optional extra limits for Linux
	Limits        ResourceLimits
	TmpBytes      int64 // isolated tmpfs size; not a persistent workspace disk quota
}

type record struct {
	Owner         hostport.Owner          `json:"owner"`
	Fingerprint   string                  `json:"fingerprint"`
	Result        execcontract.Result     `json:"result"`
	Started       time.Time               `json:"started"`
	Output        []byte                  `json:"output"`
	StdoutBytes   []byte                  `json:"stdout_bytes"`
	StderrBytes   []byte                  `json:"stderr_bytes"`
	PollOut       int                     `json:"poll_out"`
	PollErr       int                     `json:"poll_err"`
	Background    bool                    `json:"background"`
	StopRequested bool                    `json:"stop_requested,omitempty"`
	Acknowledged  bool                    `json:"acknowledged"`
	Cleared       bool                    `json:"cleared"`
	InputClosed   bool                    `json:"input_closed"`
	SuppliedInput bool                    `json:"supplied_input"`
	PTY           bool                    `json:"pty"`
	Writes        map[string]inputReceipt `json:"writes,omitempty"`
	Polls         map[string]pollReceipt  `json:"polls,omitempty"`
	Command       *string                 `json:"command,omitempty"`
	PID           *int                    `json:"pid,omitempty"`
	OutputVersion int                     `json:"output_version,omitempty"`
	SignalNumber  *int                    `json:"signal_number,omitempty"`
	CoreDumped    *bool                   `json:"core_dumped,omitempty"`
}

type inputReceipt struct {
	Hash   string               `json:"hash"`
	Done   bool                 `json:"done"`
	Result hostport.InputResult `json:"result"`
}

type process struct {
	unattended     bool
	stdout, stderr redact.Stream
	idle           *time.Timer
	rawBytes       int
	r              record
	cmd            *exec.Cmd
	input          *os.File
	cancel         context.CancelFunc
	done           chan struct{}
	changed        chan struct{}
	inputMu        sync.Mutex
	err            error
	group          *processGroup
	drain          func() error
	waitProcess    func() error
	exit           exitObservation
}

type Manager struct {
	mu        sync.Mutex
	cfg       Config
	root      *os.Root
	lock      *os.File
	processes map[string]*process
	closed    bool
	groups    *resourcePool
}

// Open exclusively owns this private state directory. Incomplete operations
// become outcome_unknown after restart; stored OS pids are never used to kill
// or attach to a process that may now belong to someone else.
func Open(ctx context.Context, cfg Config) (*Manager, error) {
	if !filepath.IsAbs(cfg.AssistantHome) || cfg.AssistantHome == "/" || !filepath.IsAbs(cfg.StateDir) {
		return nil, execcontract.ErrInvalid
	}
	var err error
	for _, path := range []string{cfg.AssistantHome, cfg.StateDir} {
		if err = os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
		resolved, e := filepath.EvalSymlinks(path)
		if e != nil || resolved != filepath.Clean(path) {
			return nil, execcontract.ErrInvalid
		}
	}
	if inside(cfg.AssistantHome, cfg.StateDir) || inside(cfg.StateDir, cfg.AssistantHome) {
		return nil, execcontract.ErrInvalid
	}
	if err = preparePlatformConfig(&cfg); err != nil {
		return nil, err
	}
	// Use the actual filesystem names in the sandbox, not symlink aliases.
	if cfg.Instance != "" {
		for _, path := range []*string{&cfg.Instance, &cfg.UserHome, &cfg.CacheDir} {
			if *path == "" && path == &cfg.CacheDir {
				continue
			}
			if !filepath.IsAbs(*path) || filepath.Clean(*path) == "/" {
				return nil, execcontract.ErrInvalid
			}
			resolved, e := filepath.EvalSymlinks(*path)
			if e != nil {
				if path == &cfg.CacheDir && os.IsNotExist(e) {
					continue
				}
				return nil, e
			}
			if resolved == "/" {
				return nil, execcontract.ErrInvalid
			}
			*path = resolved
		}
		if rel, err := filepath.Rel(cfg.UserHome, cfg.AssistantHome); err == nil {
			parent := ""
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				if execcontract.LoginName(part) || execcontract.LoginName(filepath.Join(parent, part)) {
					return nil, execcontract.ErrInvalid
				}
				parent = part
			}
		}
		if inside(cfg.AssistantHome, cfg.Instance) || inside(cfg.AssistantHome, cfg.Supervisor) {
			return nil, execcontract.ErrInvalid
		}
		// Only the instance may contain the home. Binding the entire home
		// must never re-expose a cache or credential location.
		for _, protected := range cfg.privatePaths() {
			if inside(protected, cfg.AssistantHome) || inside(cfg.AssistantHome, protected) {
				return nil, execcontract.ErrInvalid
			}
		}
		for _, name := range []string{"workspace", "memory", "apps", "transcripts", "tmp"} {
			dir := filepath.Join(cfg.AssistantHome, name)
			if err := os.MkdirAll(dir, 0700); err != nil {
				return nil, err
			}
			if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
				return nil, execcontract.ErrInvalid
			}
		}
	}
	if cfg.MaxRunning == 0 {
		cfg.MaxRunning = 2
	}
	if cfg.MaxRunning < 1 || cfg.MaxRunning > 8 {
		return nil, execcontract.ErrInvalid
	}
	if cfg.MaxDuration == 0 {
		cfg.MaxDuration = 5 * time.Minute
	}
	if cfg.MaxDuration < time.Millisecond || cfg.MaxDuration > time.Hour {
		return nil, execcontract.ErrInvalid
	}
	if cfg.TmpBytes == 0 {
		cfg.TmpBytes = 64 << 20
	}
	if cfg.TmpBytes < 1<<20 || cfg.TmpBytes > 1<<30 {
		return nil, execcontract.ErrInvalid
	}
	if err = probe(ctx, cfg); err != nil {
		return nil, err
	}
	if err = os.Chmod(cfg.StateDir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	m := &Manager{cfg: cfg, root: root, processes: map[string]*process{}}
	m.lock, err = lockState(root)
	if err != nil {
		root.Close()
		return nil, err
	}
	if err = m.restore(); err != nil {
		m.Close()
		return nil, err
	}
	m.groups, err = openResources(cfg, m.processes)
	if err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

// A program installed directly in the user home or a system bin directory
// must not mask the assistant home or the shell itself.
func (cfg Config) sharedProgramDir() bool {
	dir := filepath.Dir(cfg.Supervisor)
	return filepath.IsAbs(dir) && (inside(dir, cfg.AssistantHome) || inside(dir, "/usr/bin") || inside(dir, "/bin"))
}

func (cfg Config) privatePaths() []string {
	var paths []string
	if filepath.IsAbs(cfg.CacheDir) {
		paths = append(paths, cfg.CacheDir)
	}
	if dir := filepath.Dir(cfg.Supervisor); filepath.IsAbs(dir) && !cfg.sharedProgramDir() {
		paths = append(paths, dir)
	}
	for _, name := range execcontract.LoginPaths() {
		paths = append(paths, filepath.Join(cfg.UserHome, name))
	}
	for _, name := range []string{".config/git/credentials", ".azure", ".pypirc", ".mozilla", ".config/google-chrome", ".config/chromium", ".config/BraveSoftware", ".config/microsoft-edge", ".local/share/keyrings", "Library/Keychains", "Library/Safari", "Library/Group Containers/group.com.apple.Safari", "Library/Containers/com.apple.Safari", "Library/Cookies", "Library/WebKit", "Library/Application Support/Google/Chrome", "Library/Application Support/Google/Chrome Beta", "Library/Application Support/Google/Chrome Canary", "Library/Application Support/Firefox", "Library/Application Support/Chromium", "Library/Application Support/Microsoft Edge", "Library/Application Support/BraveSoftware", "Library/Application Support/Arc", "Library/Application Support/company.thebrowser.Browser"} {
		paths = append(paths, filepath.Join(cfg.UserHome, name))
	}
	return paths
}

func inside(parent, child string) bool {
	r, e := filepath.Rel(parent, child)
	return e == nil && r != ".." && !strings.HasPrefix(r, ".."+string(os.PathSeparator))
}
func fingerprint(v any) string {
	b, _ := json.Marshal(v)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
func sameAgent(a, b hostport.Owner) bool { return a.SessionID == b.SessionID && a.AgentID == b.AgentID }

func (m *Manager) restore() error {
	f, err := m.root.Open(".")
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "watcher-") {
			if err := m.root.RemoveAll(e.Name()); err != nil {
				return err
			}
			continue
		}
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if len(m.processes) >= 4096 {
			return fmt.Errorf("process history exceeds limit")
		}
		f, err := safeRead(m.root, e.Name())
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(f, 8<<20))
		f.Close()
		if err != nil {
			return err
		}
		var r record
		if len(b) >= 8<<20 || json.Unmarshal(b, &r) != nil || hostport.ProcessID(r.Owner)+".json" != e.Name() || r.Result.SessionID != hostport.ProcessID(r.Owner) {
			return fmt.Errorf("invalid process state")
		}
		if r.OutputVersion != 1 || r.Result.Status != "running" && r.Result.Status != "completed" && r.Result.Status != "failed" {
			return fmt.Errorf("invalid process status")
		}
		if len(r.Output) > outputLimit || len(r.StdoutBytes)+len(r.StderrBytes) > outputLimit || r.PollOut < 0 || r.PollOut > len(r.StdoutBytes) || r.PollErr < 0 || r.PollErr > len(r.StderrBytes) {
			return fmt.Errorf("invalid process output state")
		}
		if err := validatePollReceipts(&r); err != nil {
			return fmt.Errorf("invalid process poll receipts: %w", err)
		}
		p := &process{r: r, done: make(chan struct{}), changed: make(chan struct{})}
		if r.Result.Status == "running" {
			p.r.Result.Status = "failed"
			p.r.Result.FailureKind = "outcome_unknown"
			p.r.InputClosed = true
			// Even a foreground call may have lost its reply when the host died.
			// Surface its interrupted outcome through the runtime outbox as well.
			p.r.Background = true
			if err = m.save(p); err != nil {
				return err
			}
		}
		close(p.done)
		m.processes[p.r.Result.SessionID] = p
	}
	return nil
}

// A failed directory sync after rename is an uncertain durability result, not
// proof that the previous record is still authoritative.
type publishedStateError struct{ error }

func (e *publishedStateError) Unwrap() error { return e.error }

// save is called while holding the manager mutex (or during construction).
func (m *Manager) save(p *process) error {
	b, err := json.Marshal(p.r)
	if err != nil {
		return err
	}
	name := p.r.Result.SessionID + ".json"
	temp := name + ".new"
	// O_EXCL forbids following an attacker-created temporary link. Private
	// orphan temporary files from a crash can be unlinked safely under Root.
	_ = m.root.Remove(temp)
	f, err := m.root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = m.root.Rename(temp, name)
	}
	if err == nil {
		if syncErr := syncRoot(m.root); syncErr != nil {
			err = &publishedStateError{syncErr}
		}
	}
	if err != nil {
		_ = m.root.Remove(temp)
	}
	return err
}
