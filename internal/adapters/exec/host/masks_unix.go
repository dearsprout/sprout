//go:build linux || darwin

package host

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

type credentialMask struct {
	path string
	dir  bool
}

// bwrap has no filename patterns. Walk in small batches without following
// links or reading file contents. Check login roots before recursive data trees. Never
// traverse a hidden parent or rebind its contents into the namespace.
func credentialMasks(ctx context.Context, cfg Config, host bool) ([]credentialMask, error) {
	var masks []credentialMask
	hidden := map[string]bool{cfg.AssistantHome: true, cfg.Instance: true, cfg.StateDir: true}
	for _, path := range cfg.privatePaths() {
		hidden[path] = true
	}
	const maxMasks = 1024
	// The assistant home is scanned whole, installed packages included. The account
	// around it only gets the smaller budget set below.
	remaining := 200000
	var scan func(string, int, bool) error
	scan = func(root string, depth int, user bool) error {
		if depth > 48 || remaining <= 0 || len(masks) >= maxMasks {
			return errMaskLimit
		}
		f, err := os.Open(root)
		if err != nil {
			return err
		}
		defer f.Close()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			entries, err := f.ReadDir(128)
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			for _, entry := range entries {
				remaining--
				if remaining < 0 || len(masks) >= maxMasks {
					return errMaskLimit
				}
				name := entry.Name()
				path := filepath.Join(root, name)
				if entry.Type()&os.ModeSymlink != 0 || hidden[path] {
					continue
				}
				if execcontract.LoginName(name) || filepath.Base(root) == ".config" && execcontract.LoginName(".config/"+name) || execcontract.PrivateName(name) {
					if name == "cacert.pem" && filepath.Base(root) == "certifi" && (strings.Contains(path, "/site-packages/") || strings.Contains(path, "/dist-packages/")) {
						continue
					}
					hidden[path] = true
					masks = append(masks, credentialMask{path, entry.IsDir()})
				} else if depth >= 0 && entry.IsDir() {
					if err := scan(path, depth+1, user); err != nil && !(user && (os.IsPermission(err) || os.IsNotExist(err))) {
						return err
					}
				}
			}
		}
	}
	// Give wildcard login directories priority even on a large account.
	if host {
		for _, base := range []string{cfg.UserHome, filepath.Join(cfg.UserHome, ".config")} {
			info, err := os.Lstat(base)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				continue
			}
			if err := scan(base, -1, true); err != nil {
				return nil, err
			}
		}
	}
	roots := []string{cfg.AssistantHome}
	if cfg.watcherDir != "" {
		roots = append(roots, filepath.Join(cfg.watcherDir, "state"))
	}
	if host {
		roots = append(roots, cfg.UserHome)
	}
	for _, root := range roots {
		if root == cfg.UserHome {
			remaining = 20000
		}
		if err := scan(root, 0, root == cfg.UserHome); err != nil {
			if errors.Is(err, errMaskLimit) && host {
				slog.Warn("credential scan limit reached; reviewed shell has partial filename protection")
				break
			}
			return nil, err
		}
	}
	return masks, nil
}

var errMaskLimit = errors.New("密钥路径扫描超出上限，无法完整遮蔽")
