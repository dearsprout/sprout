package chromium

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

// ClearCookies discards inactive managed profiles, including all of their site storage.
func (l *Launcher) ClearCookies(ctx context.Context) error {
	if l.config.ProfileDir == "" {
		return browsercontract.ErrUnavailable
	}
	if !l.profileMu.TryLock() {
		return browsercontract.ErrBusy
	}
	defer l.profileMu.Unlock()

	root, err := openProfileRoot(l.config.ProfileDir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var inactive []string
	for _, entry := range entries {
		name, found := strings.CutSuffix(entry.Name(), ownerSuffix)
		if !found || !validProfileName(name) {
			continue
		}
		group, owned := readOwner(root, entry.Name())
		if !owned {
			// A terminated engine may have removed the owner since enumeration.
			if _, err := root.Lstat(entry.Name()); errors.Is(err, os.ErrNotExist) {
				continue
			}
			return errors.New("invalid Chromium profile owner record")
		}
		if processGroupAlive(group) {
			return browsercontract.ErrBusy
		}
		inactive = append(inactive, name)
	}
	for _, name := range inactive {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := removeOwnedProfile(root, name); err != nil {
			return err
		}
	}
	return nil
}
