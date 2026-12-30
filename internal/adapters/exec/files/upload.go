package files

import (
	"encoding/json"
	"errors"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/google/uuid"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

func uploadKey(pipeline, id string) (string, error) {
	if pipeline != "workspace" || len(id) == 0 || len(id) > 200 || strings.ContainsAny(id, "\x00\r\n") {
		return "", workspacefs.ErrInvalid
	}
	return digest([]byte(pipeline+"\x00"+id)) + ".json", nil
}

func (s *Service) readRecord(key string) (workspacefs.UploadRecord, error) {
	var record workspacefs.UploadRecord
	f, err := s.private.OpenFile(key, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return record, err
	}
	defer f.Close()
	if _, err = safeRegular(f); err != nil {
		return record, err
	}
	err = json.NewDecoder(io.LimitReader(f, 4096)).Decode(&record)
	return record, err
}

func (s *Service) saveRecord(key string, record workspacefs.UploadRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tmp := "upload-" + uuid.NewString()
	f, err := s.private.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer s.private.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return s.private.Rename(tmp, key)
}

func (s *Service) reconcile(record workspacefs.UploadRecord) (workspacefs.UploadRecord, error) {
	if record.Status == "deleted" || record.Status == "changed" || record.Status == "moved" {
		return record, nil
	}
	p, err := s.validate(record.Path, false)
	if err != nil {
		return record, err
	}
	f, err := s.root.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		if record.Status == "completed" {
			record.Status = "deleted"
		}
		return record, nil
	}
	if err != nil {
		return record, err
	}
	defer f.Close()
	info, err := safeRegular(f)
	if err != nil {
		return record, err
	}
	if info.Size() != int64(record.Size) {
		record.Status = "changed"
		return record, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, workspacefs.MaxFileBytes+1))
	if err != nil {
		return record, err
	}
	if digest(data) == record.SHA256 {
		record.Status = "completed"
	} else {
		record.Status = "changed"
	}
	return record, nil
}

func (s *Service) Upload(pipeline, id, destination string, data []byte) (workspacefs.UploadRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, err := uploadKey(pipeline, id)
	if err != nil {
		return workspacefs.UploadRecord{}, false, err
	}
	p, err := s.validate(destination, true)
	if err != nil {
		return workspacefs.UploadRecord{}, false, err
	}
	if !strings.HasPrefix(p, "workspace/user/") {
		return workspacefs.UploadRecord{}, false, workspacefs.ErrForbidden
	}
	if len(data) > workspacefs.MaxFileBytes {
		return workspacefs.UploadRecord{}, false, workspacefs.ErrTooLarge
	}
	record := workspacefs.UploadRecord{Pipeline: pipeline, LocalIdentifier: id, Path: p, SHA256: digest(data), Size: len(data), Status: "pending"}
	old, err := s.readRecord(key)
	if err == nil {
		if old.Path != p || old.SHA256 != record.SHA256 || old.Size != record.Size {
			return workspacefs.UploadRecord{}, false, workspacefs.ErrConflict
		}
		old, err = s.reconcile(old)
		if err != nil {
			return old, true, err
		}
		if old.Status != "pending" {
			return old, true, s.saveRecord(key, old)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return workspacefs.UploadRecord{}, false, err
	} else {
		if _, err = s.root.Lstat(p); err == nil {
			return workspacefs.UploadRecord{}, false, workspacefs.ErrConflict
		} else if !errors.Is(err, fs.ErrNotExist) {
			return workspacefs.UploadRecord{}, false, err
		}
	}
	if err = s.saveRecord(key, record); err != nil {
		return record, false, err
	}
	if err = s.writeLocked(p, data, false, false, true); err != nil {
		return record, false, err
	}
	record.Status = "completed"
	if err = s.saveRecord(key, record); err != nil {
		return record, false, err
	}
	s.changedLocked(p, "created")
	return record, false, nil
}

// invalidateUploads permanently detaches upload identities before destructive
// operations. On an I/O failure they remain detached conservatively; no retry
// is allowed to resurrect or claim a replacement file with the same path.
func (s *Service) invalidateUploads(p, status string) error {
	dir, err := s.private.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	pending := map[string]workspacefs.UploadRecord{}
	for {
		names, err := dir.Readdirnames(128)
		if err != nil && err != io.EOF {
			return err
		}
		for _, name := range names {
			if len(name) != 69 || !strings.HasSuffix(name, ".json") {
				continue
			}
			record, e := s.readRecord(name)
			if e != nil {
				return e
			}
			if record.Status != "pending" && record.Status != "completed" {
				continue
			}
			if record.Path == p || strings.HasPrefix(record.Path, p+"/") {
				if len(pending) >= workspacefs.MaxEntries {
					return workspacefs.ErrTooLarge
				}
				record.Status = status
				pending[name] = record
			}
		}
		if err == io.EOF {
			break
		}
	}
	// Finish enumeration before atomically replacing directory entries.
	for name, record := range pending {
		if err = s.saveRecord(name, record); err != nil {
			return err
		}
	}
	return nil
}
