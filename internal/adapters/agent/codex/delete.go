package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

// Delete is only called for a recorded thread/start result. Let app-server
// remove the rollout and its own indexes. Never enumerate or unlink rollouts.
func (d Driver) Delete(ctx context.Context, model, id string) error {
	if model == "" || id == "" || filepath.Base(id) != id || !filepath.IsAbs(d.Home) {
		return external.Other
	}
	home := d.modelHome(model)
	for _, path := range []string{filepath.Dir(d.Home), d.Home, home} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || !info.IsDir() {
			return external.Other
		}
	}
	p, err := d.start(ctx, "", model)
	if err != nil {
		return err
	}
	defer p.Close()
	var r struct{ Thread struct{ ID, Path string } }
	err = p.call(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, &r)
	if errors.Is(err, external.ErrThreadMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Thread.ID != id || !strings.HasSuffix(filepath.Base(r.Thread.Path), "-"+id+".jsonl") {
		return external.Other
	}
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return external.Other
	}
	path, err := filepath.EvalSymlinks(r.Thread.Path)
	if err != nil {
		return external.Other
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) || (!strings.HasPrefix(rel, "sessions/") && !strings.HasPrefix(rel, "archived_sessions/")) {
		return external.Other
	}
	err = p.call(ctx, "thread/delete", object{"threadId": id}, nil)
	if errors.Is(err, external.ErrThreadMissing) {
		return nil
	}
	return err
}
