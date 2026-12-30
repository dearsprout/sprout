package chromium

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const profilePrefix = "sprout-chromium-"
const ownerSuffix = ".owner"
const ownerHeader = "sprout-browser-profile-v2\n"
const profileExitTimeout = 3 * time.Second

type profileOwner struct {
	name  string
	group int
}

// PrepareProfiles removes profiles abandoned by a previous daemon. The caller
// must hold the exclusive lock for this instance before invoking it.
func PrepareProfiles(path string) error {
	root, err := openProfileRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var pending []profileOwner
	for _, entry := range entries {
		name, found := strings.CutSuffix(entry.Name(), ownerSuffix)
		if !found || !validProfileName(name) {
			continue
		}
		if group, ok := readOwner(root, entry.Name()); ok {
			pending = append(pending, profileOwner{name: name, group: group})
		}
	}
	deadline := time.Now().Add(profileExitTimeout)
	for len(pending) > 0 {
		waiting := pending[:0]
		for _, owner := range pending {
			if processGroupAlive(owner.group) {
				waiting = append(waiting, owner)
				continue
			}
			if err := removeOwnedProfile(root, owner.name); err != nil {
				return err
			}
		}
		pending = waiting
		if len(pending) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	return nil
}

func validProfileName(name string) bool {
	suffix, found := strings.CutPrefix(name, profilePrefix)
	if !found {
		return false
	}
	value, err := strconv.ParseUint(suffix, 10, 32)
	return err == nil && strconv.FormatUint(value, 10) == suffix
}

func readOwner(root *os.Root, record string) (int, bool) {
	info, err := root.Lstat(record)
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(len(ownerHeader)+11) {
		return 0, false
	}
	data, err := root.ReadFile(record)
	if err != nil {
		return 0, false
	}
	value, found := strings.CutPrefix(string(data), ownerHeader)
	if !found {
		return 0, false
	}
	group, err := strconv.ParseUint(value, 10, 31)
	return int(group), err == nil && group != 1
}

func createProfile(path string) (string, error) {
	if path == "" {
		return os.MkdirTemp("", profilePrefix)
	}
	root, err := openProfileRoot(path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	profile, err := os.MkdirTemp(root.Name(), profilePrefix)
	if err != nil {
		return "", err
	}
	if err := writeOwner(root, filepath.Base(profile)+ownerSuffix, 0); err != nil {
		_ = root.RemoveAll(filepath.Base(profile))
		return "", err
	}
	return profile, nil
}

func setProfileGroup(profile string, group int) error {
	root, err := openProfileRoot(filepath.Dir(profile))
	if err != nil {
		return err
	}
	defer root.Close()
	record := filepath.Base(profile) + ownerSuffix
	next := record + ".next"
	if err := writeOwner(root, next, group); err != nil {
		return err
	}
	defer root.Remove(next)
	return root.Rename(next, record)
}

func writeOwner(root *os.Root, record string, group int) error {
	file, err := root.OpenFile(record, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(ownerHeader + strconv.Itoa(group))
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = root.Remove(record)
		return err
	}
	return nil
}

func removeOwnedProfile(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && !info.IsDir() {
		return nil
	}
	if err := root.RemoveAll(name); err != nil {
		return err
	}
	record := name + ownerSuffix
	if err := root.Remove(record + ".next"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.Remove(record); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func releaseProfile(profile string, group int, managed bool) {
	if !managed {
		_ = os.RemoveAll(profile)
		return
	}
	deadline := time.Now().Add(profileExitTimeout)
	for processGroupAlive(group) {
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	root, err := openProfileRoot(filepath.Dir(profile))
	if err == nil {
		defer root.Close()
		_ = removeOwnedProfile(root, filepath.Base(profile))
	}
}

func openProfileRoot(path string) (*os.Root, error) {
	if path == "" {
		return nil, errors.New("empty Chromium profile directory")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	parentPath := filepath.Dir(path)
	if parentPath == path {
		return nil, errors.New("Chromium profile directory cannot be a filesystem root")
	}
	parentInfo, err := os.Lstat(parentPath)
	if err != nil {
		return nil, err
	}
	if !parentInfo.IsDir() {
		return nil, errors.New("Chromium profile parent must be a directory")
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err := sameDirectory(parent, parentInfo); err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("Chromium profile root must be a private directory")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err := sameDirectory(root, info); err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

func sameDirectory(root *os.Root, expected fs.FileInfo) error {
	actual, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(actual, expected) {
		return errors.New("Chromium profile path changed while opening")
	}
	return nil
}
