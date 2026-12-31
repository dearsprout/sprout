package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type savedFile struct {
	Path   string
	Exists bool
}

// prepared: no original changed. migrating/starting: every backup is durable.
// committed and restored are cleanup-only, even if power fails during cleanup.
type updateJournal struct {
	Phase  string
	Binary string
	Files  []savedFile
	PID    int
	Update Record
}

func journalPath(home string) string { return filepath.Join(home, "update-journal.json") }
func (j *updateJournal) dir(home string) string {
	return filepath.Join(home, ".update-"+j.Update.OperationID)
}
func (j *updateJournal) old() string   { return j.Binary + ".previous-" + j.Update.OperationID }
func (j *updateJournal) stage() string { return j.Binary + ".next-" + j.Update.OperationID }
func (j *updateJournal) mark(home, phase string) error {
	copy := *j
	copy.Phase = phase
	if err := saveJSON(journalPath(home), copy); err != nil {
		return err
	}
	j.Phase = phase
	return nil
}
func LoadJournal(home string) (*updateJournal, error) {
	b, err := os.ReadFile(journalPath(home))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var j updateJournal
	if json.Unmarshal(b, &j) != nil || j.Update.OperationID == "" || filepath.Base(j.Update.OperationID) != j.Update.OperationID || !filepath.IsAbs(j.Binary) || j.PID <= 0 {
		return nil, errors.New("升级恢复记录损坏，已暂停启动。")
	}
	return &j, nil
}
func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
func removeFile(path string) error {
	if err := os.Remove(path); !os.IsNotExist(err) {
		return err
	}
	return nil
}

func copyPrivate(from, to string, mode os.FileMode) error {
	st, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("expected regular update file")
	}
	if err = cloneFile(from, to); err == nil {
		f, err := os.Open(to)
		if err != nil {
			return err
		}
		return errors.Join(f.Chmod(mode), f.Sync(), f.Close())
	} else if errors.Is(err, syscall.ENOSPC) {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(dst, src)
	if n != st.Size() && err == nil {
		err = io.ErrUnexpectedEOF
	}
	return errors.Join(err, dst.Chmod(mode), dst.Sync(), dst.Close())
}
func (j *updateJournal) backup(cfg Options, changed bool) error {
	home := cfg.Home
	dir := j.dir(home)
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := os.Link(j.Binary, j.old()); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(j.Binary)); err != nil {
		return err
	}
	paths := []string{cfg.ConfigPath}
	if changed {
		paths = append(paths, cfg.DatabasePath, cfg.DatabasePath+"-wal", cfg.DatabasePath+"-journal")
	}
	for i, p := range paths {
		_, err := os.Lstat(p)
		j.Files = append(j.Files, savedFile{p, err == nil})
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err = copyPrivate(p, filepath.Join(dir, fmt.Sprint(i)), 0600); err != nil {
			return err
		}
	}
	// Leave space to publish the recovery record even if migration fills the volume.
	if err := os.WriteFile(filepath.Join(dir, "reserve"), make([]byte, 256<<10), 0600); err != nil {
		return err
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	return j.mark(home, "migrating")
}

// Link via a temporary name. Keep the snapshot intact until *all* files
// have been restored, including across repeated interruptions and ENOSPC.
func restoreFile(from, to string) error {
	tmp := to + ".restore-" + record.NewID()
	if err := os.Link(from, tmp); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return err
		}
		if err = copyPrivate(from, tmp, 0600); err != nil {
			return err
		}
	}
	defer os.Remove(tmp)
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}
func (j *updateJournal) restore(home string) error {
	// Release incomplete copies before writing the rollback record on a full disk.
	if j.Phase == "prepared" {
		_ = os.RemoveAll(j.dir(home))
	}
	_ = removeFile(j.stage())
	_ = removeFile(filepath.Join(j.dir(home), "reserve"))
	switch j.Phase {
	case "migrating", "starting":
		if len(j.Files) > 1 {
			if err := removeFile(j.Files[1].Path + "-shm"); err != nil {
				return err
			}
		}
		for i, item := range j.Files {
			if item.Exists {
				if err := restoreFile(filepath.Join(j.dir(home), fmt.Sprint(i)), item.Path); err != nil {
					return err
				}
			} else if err := removeFile(item.Path); err != nil {
				return err
			}
		}
		if err := restoreFile(j.old(), j.Binary); err != nil {
			return err
		}
	case "prepared", "restored":
	default:
		return errors.New("无法识别升级阶段，已暂停启动。")
	}
	return j.mark(home, "restored")
}
func (j *updateJournal) complete(home string, cause error) error {
	s := j.Update
	s.finish(cause)
	if err := s.Save(home); err != nil {
		return err
	}
	if err := errors.Join(removeFile(j.stage()), removeFile(j.old()), os.RemoveAll(j.dir(home))); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(j.Binary)); err != nil {
		return err
	}
	if err := removeFile(journalPath(home)); err != nil {
		return err
	}
	return syncDir(home)
}

// Run before decoding YAML: after a failed migration the old parser may no
// longer accept the file on disk. Never continue in the replaced executable.
func RecoverBeforeLoad(ctx context.Context, home, command string) error {
	home, err := config.DataHome(home)
	if err != nil {
		return err
	}
	j, err := LoadJournal(home)
	if err != nil || j == nil {
		return err
	}
	if err = service.ValidateHome(home); err != nil {
		return err
	}
	unlock, err := service.Lock(home, updateLock)
	if errors.Is(err, service.ErrBusy) && j.Phase == "committed" {
		wait, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		unlock, err = service.WaitLock(wait, home, updateLock)
	}
	if errors.Is(err, service.ErrBusy) {
		if command == "run" && j.Phase == "starting" && j.Update.LatestVersion == releaseinfo.BuildVersion || command == "migrate" && j.Phase == "migrating" && os.Getenv("SPROUT_MIGRATION_ID") == j.Update.OperationID {
			return nil
		}
		return busyAt(home)
	}
	if err != nil {
		return err
	}
	defer unlock()
	if command != "start" && command != "run" && command != "restart" && command != "ui" {
		return errors.New("上次升级中断，请运行 sprout start 恢复。")
	}
	j, err = LoadJournal(home)
	if err != nil || j == nil {
		return err
	}
	if j.Phase == "committed" {
		return j.complete(home, nil)
	}
	if j.Phase != "prepared" {
		wait, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		release, err := service.WaitLock(wait, home, service.DaemonLock)
		if err != nil {
			return err
		}
		defer release()
	}
	if err = j.restore(home); err != nil {
		return err
	}
	if err = j.complete(home, updateInterrupted()); err != nil {
		return err
	}
	return syscall.Exec(j.Binary, os.Args, os.Environ())
}
