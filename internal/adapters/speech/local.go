package speech

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
)

const LocalSupported = runtime.GOOS == "darwin" && runtime.GOARCH == "arm64"

// Local is owned by the daemon generation, not by an individual settings
// snapshot. Changes are serialized separately from inference and progress.
type Local struct {
	installer
	change sync.Mutex
	root   context.Context
	close  context.CancelFunc
	cancel context.CancelFunc
	done   chan struct{}

	mu        sync.Mutex
	status    data.LocalSpeech
	activated bool
	calls     int

	slot   chan struct{}
	server *localServer
	idle   time.Duration
	timer  *time.Timer
}

func NewLocal(home string, route network.Route) *Local {
	ctx, cancel := context.WithCancel(context.Background())
	dir := filepath.Join(home, "speech", "qwen3-asr-0.6b-"+modelRevision+"-"+llamaVersion)
	l := &Local{root: ctx, close: cancel, slot: make(chan struct{}, 1), idle: 10 * time.Minute}
	l.installer = installer{dir: dir, files: assets(), client: downloadClient(route), free: freeSpace, progress: l.progress}
	l.status.Supported = LocalSupported
	for _, a := range l.files {
		l.status.TotalBytes += a.size
	}
	l.status.State = data.NotDownloaded
	if !l.status.Supported {
		l.status.State = data.Unsupported
		l.status.Reason = data.ErrLocalUnsupported.Error()
	} else {
		l.status.DownloadedBytes = l.downloaded()
		l.activated = regularSize(l.marker()) > 0
		if l.activated && l.status.DownloadedBytes == l.status.TotalBytes {
			l.status.State = data.Ready
		}
	}
	return l
}

func (l *Local) marker() string { return filepath.Join(l.dir, "ready") }
func (l *Local) progress(state string, n int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.status.State, l.status.DownloadedBytes = state, n
}

func (l *Local) Status() data.LocalSpeech {
	s, _ := l.Availability()
	_ = filepath.WalkDir(l.dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			s.DiskBytes += regularSize(path)
		}
		return nil
	})
	return s
}

// Once the first warm-up succeeds, a restart or a damaged installation must
// never silently send a recording back to the previously selected provider.
func (l *Local) Availability() (status data.LocalSpeech, allowPrevious bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status, !l.activated
}

func (l *Local) Select(selected bool) {
	l.change.Lock()
	defer l.change.Unlock()
	l.mu.Lock()
	if l.root.Err() != nil || l.status.Selected == selected || !l.status.Supported {
		l.mu.Unlock()
		return
	}
	l.status.Selected = selected
	inCall := l.calls > 0 && l.status.State == data.Ready
	if selected && !inCall {
		l.status.State = data.Verifying
	}
	l.mu.Unlock()
	if inCall {
		return
	}
	if selected {
		l.begin()
		return
	}
	l.interrupt()
	l.stopIdle()
	l.mu.Lock()
	if l.status.State != data.Ready {
		l.status.State = data.NotDownloaded
		l.status.Reason = ""
		l.status.DownloadedBytes = l.downloaded()
	}
	l.mu.Unlock()
}

func (l *Local) Retry() error {
	l.change.Lock()
	defer l.change.Unlock()
	l.mu.Lock()
	valid := l.status.Selected && l.status.State == data.Failed && l.root.Err() == nil
	l.mu.Unlock()
	if !valid {
		return data.ErrLocalInUse
	}
	l.interrupt()
	l.begin()
	return nil
}

func (l *Local) begin() {
	ctx, cancel := context.WithCancel(l.root)
	done := make(chan struct{})
	l.cancel, l.done = cancel, done
	l.mu.Lock()
	l.status.State = data.Verifying
	l.status.Reason = ""
	l.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		err := l.prepare(ctx)
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if err != nil {
			l.status.State = data.Failed
			l.status.Reason = err.Error()
			l.status.DownloadedBytes = l.downloaded()
		} else {
			l.activated = true
			l.status.State = data.Ready
		}
	}()
}

func (l *Local) prepare(ctx context.Context) error {
	if err := l.acquire(ctx); err != nil {
		return err
	}
	defer l.release()
	l.stopServer()
	if err := l.install(ctx); err != nil {
		return err
	}
	l.progress(data.Preparing, l.downloaded())
	if err := l.start(ctx); err != nil {
		return err
	}
	marker := l.marker()
	tmp := marker + ".part"
	_ = os.Remove(tmp)
	if os.WriteFile(tmp, []byte("ready\n"), 0600) != nil || os.Rename(tmp, marker) != nil {
		return errDisk
	}
	return nil
}

func (l *Local) interrupt() {
	if l.cancel != nil {
		l.cancel()
		<-l.done
		l.cancel = nil
	}
}

func (l *Local) Remove() error {
	l.change.Lock()
	defer l.change.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.status.Supported {
		return data.ErrLocalUnsupported
	}
	if l.status.Selected || l.calls > 0 {
		return data.ErrLocalInUse
	}
	select {
	case l.slot <- struct{}{}:
		defer func() { <-l.slot }()
	default:
		return data.ErrLocalInUse
	}
	l.stopServer()
	if st, err := os.Lstat(filepath.Dir(l.dir)); err == nil && !st.IsDir() {
		return errDisk
	}
	if os.RemoveAll(l.dir) != nil {
		return errDisk
	}
	l.status.State, l.status.DownloadedBytes, l.status.Reason = data.NotDownloaded, 0, ""
	l.activated = false
	return nil
}

func (l *Local) Close() {
	l.change.Lock()
	defer l.change.Unlock()
	l.close()
	l.interrupt()
	l.slot <- struct{}{}
	l.stopServer()
	<-l.slot
}

func (l *Local) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.root.Done():
		return l.root.Err()
	case l.slot <- struct{}{}:
		if l.timer != nil {
			l.timer.Stop()
			l.timer = nil
		}
		return nil
	}
}
func (l *Local) release() {
	l.mu.Lock()
	selected := l.status.Selected || l.calls > 0
	l.mu.Unlock()
	if !selected || l.root.Err() != nil {
		l.stopServer()
	}
	if l.server != nil {
		var timer *time.Timer
		timer = time.AfterFunc(l.idle, func() {
			l.slot <- struct{}{}
			if l.timer == timer {
				l.stopServer()
			}
			<-l.slot
		})
		l.timer = timer
	}
	<-l.slot
}
func (l *Local) stopIdle() {
	select {
	case l.slot <- struct{}{}:
		l.stopServer()
		<-l.slot
	default: // an accepted request still owns the server
	}
}
func (l *Local) stopServer() {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.server != nil {
		l.server.close()
		l.server = nil
	}
}
func (l *Local) start(ctx context.Context) error {
	if l.server != nil {
		select {
		case <-l.server.done:
			l.server = nil
		default:
			return nil
		}
	}
	p, err := startServer(ctx, l.dir)
	if err == nil {
		l.server = p
	}
	return err
}

// HoldCall keeps an active call's pinned echo transcriber usable after a
// settings change. Idle eviction still applies between utterances.
func (l *Local) HoldCall() func() {
	l.mu.Lock()
	l.calls++
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.calls--
		l.mu.Unlock()
	}
}

// LocalASR binds the vocabulary for one settings generation.
type LocalASR struct {
	Local *Local
	Name  func() string
	Words []string
}

func (a LocalASR) Model() string                                          { return data.LocalModel }
func (a LocalASR) Streaming() bool                                        { return false }
func (a LocalASR) Open(context.Context, bool) (contract.ASRStream, error) { return nil, errASR }
func (a LocalASR) Transcribe(ctx context.Context, pcm []byte) (string, error) {
	if len(pcm) < 3200 || len(pcm)%2 != 0 || len(pcm) > contract.MaxInput {
		return "", errASR
	}
	l := a.Local
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(l.root, cancel)
	defer stop()
	if err := l.acquire(ctx); err != nil {
		return "", err
	}
	defer l.release()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	l.mu.Lock()
	ready := l.status.State == data.Ready && (l.status.Selected || l.calls > 0)
	l.mu.Unlock()
	if !ready {
		return "", errASR
	}
	if err := l.start(ctx); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		l.mu.Lock()
		l.status.State, l.status.Reason = data.Failed, errStart.Error()
		l.mu.Unlock()
		return "", err
	}
	var name string
	if a.Name != nil {
		name = a.Name()
	}
	words := data.Vocabulary(append([]string{"Sprout", name}, a.Words...), 34)
	text, err := l.server.transcribe(ctx, pcm, strings.Join(words, " "))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		l.stopServer()
	}
	return text, err
}
