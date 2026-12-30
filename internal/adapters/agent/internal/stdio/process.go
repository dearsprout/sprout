// Package stdio owns the lifetime and pipes of one external process group.
package stdio

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/shared/procgroup"
)

func Executable(path, name, bundle string) (string, error) {
	paths := []string{path}
	if path == "" {
		home, _ := os.UserHomeDir()
		paths = []string{"/opt/homebrew/bin/" + name, "/usr/local/bin/" + name, "/usr/bin/" + name, filepath.Join(home, ".local/bin", name), bundle}
		bins, _ := filepath.Glob(filepath.Join(home, ".nvm/versions/node/*/bin", name))
		slices.Reverse(bins)
		paths = append(paths, bins...)
		if p, err := exec.LookPath(name); err == nil {
			paths = append(paths, p)
		}
	}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && filepath.IsAbs(p) && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return p, nil
		}
	}
	return "", external.NotInstalled
}

func Command(path, home, cwd string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Dir = cwd
	procgroup.Isolate(cmd)
	cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Dir(path) + ":/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "NO_PROXY=localhost,127.0.0.1,::1", "LANG=en_US.UTF-8"}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "TMPDIR", "SSL_CERT_FILE"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	return cmd
}

type Process struct {
	Dir string
	pid int

	input  io.WriteCloser
	Output io.ReadCloser
	Done   chan struct{}
	exited chan struct{}
	stop   sync.Once
	write  chan struct{}
}

func Start(ctx context.Context, cmd *exec.Cmd) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, external.Interrupted
	}
	// Own the read end. Wait can reap a crashed parent even if a descendant
	// holds stdout, without racing a final response already in the pipe.
	out, write, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, external.Interrupted
	}
	cmd.Stdout = write
	err = cmd.Start()
	write.Close()
	if err != nil {
		out.Close()
		stdin.Close()
		return nil, external.NotInstalled
	}
	p := &Process{Dir: cmd.Dir, pid: cmd.Process.Pid, input: stdin, Output: out, Done: make(chan struct{}), exited: make(chan struct{}), write: make(chan struct{}, 1)}
	go func() { _ = cmd.Wait(); p.Kill(); close(p.exited) }()

	go func() {
		select {
		case <-ctx.Done():
			p.Kill()
		case <-p.Done:
		}
	}()
	return p, nil
}
func (p *Process) Kill() {
	p.stop.Do(func() {
		close(p.Done)
		procgroup.Kill(p.pid)
		_ = p.input.Close()
		_ = p.Output.Close()
	})
}
func (p *Process) Close() error {
	// EOF lets app-server flush an interrupted turn to its rollout. A blocked
	// writer or stuck child cannot keep the process group alive indefinitely.
	select {
	case p.write <- struct{}{}:
		_ = p.input.Close()
		<-p.write
		select {
		case <-p.exited:
			return nil
		case <-time.After(2 * time.Second):
		}
	default:
	}
	p.Kill()
	<-p.exited
	return nil
}

func (p *Process) Send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return external.Other
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.Done:
		return external.Interrupted
	case p.write <- struct{}{}:
	}
	result := make(chan error, 1)
	go func() { _, e := p.input.Write(append(b, '\n')); <-p.write; result <- e }()
	select {
	case err := <-result:
		if err != nil {
			return external.Interrupted
		}
		return nil
	case <-p.Done:
		return external.Interrupted
	case <-ctx.Done():
		p.Kill()
		return ctx.Err()
	}
}
