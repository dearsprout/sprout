package securitymodel

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	security "github.com/dearsprout/sprout/internal/security/review"
)

type auditWriter struct {
	mu        sync.Mutex
	dir, day  string
	file      *os.File
	retention int
	closed    bool
}

func Audit(home string, storage security.StorageConfig, cfg security.AuditConfig) (*slog.Logger, func(), error) {
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(strings.ToUpper(cfg.Level)))
	if !cfg.Enabled {
		return slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: level})), func() {}, nil
	}
	dir, err := privateDir(home, storage.LogsDir)
	if err != nil {
		return nil, nil, err
	}
	w := &auditWriter{dir: dir, retention: cfg.RetentionDays}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})), func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.closed = true
		if w.file != nil {
			w.file.Close()
		}
	}, nil
}
func (w *auditWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	day := time.Now().UTC().Format("2006-01-02")
	if w.day != day {
		if w.file != nil {
			w.file.Close()
		}
		path := filepath.Join(w.dir, "audit-"+day+".jsonl")
		if info, e := os.Lstat(path); e == nil && !info.Mode().IsRegular() {
			return 0, os.ErrPermission
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return 0, err
		}
		w.file = f
		w.day = day
		entries, _ := os.ReadDir(w.dir)
		cutoff := time.Now().UTC().AddDate(0, 0, -w.retention).Format("2006-01-02")
		for _, e := range entries {
			n := e.Name()
			if len(n) == 22 && strings.HasPrefix(n, "audit-") && strings.HasSuffix(n, ".jsonl") && n[6:16] < cutoff && e.Type().IsRegular() {
				_ = os.Remove(filepath.Join(w.dir, n))
			}
		}
	}
	return w.file.Write(p)
}

func privateDir(home, relative string) (string, error) {
	// Check every existing component; storage configuration cannot escape HOME via
	// a symlink. Other users cannot swap components in these owner-private dirs.
	root, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	current := root
	for _, part := range strings.Split(filepath.Clean(relative), string(filepath.Separator)) {
		if part == ".." || part == "" || part == "." {
			return "", errors.New("invalid private storage path")
		}
		current = filepath.Join(current, part)
		if err = os.Mkdir(current, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		info, e := os.Lstat(current)
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("unsafe audit storage directory")
		}
		if e = os.Chmod(current, 0700); e != nil {
			return "", e
		}
	}
	return current, nil
}
