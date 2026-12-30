package read

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
)

func Available() error {
	if payload == "" {
		return documentcontract.ErrNotIncluded
	}
	if fmt.Sprintf("%x", sha256.Sum256([]byte(payload))) != payloadSHA256 {
		return errors.New("文档读取程序校验失败")
	}
	return nil
}

func Embedded(home string) workspacefs.DocumentReader {
	if payload == "" {
		return nil
	}
	var mu sync.Mutex
	return &Reader{slots: make(chan struct{}, 2), resolve: func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := Available(); err != nil {
			return "", err
		}
		return extract(home, payload, payloadSHA256)
	}}
}

func verified(path, digest string) bool {
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != 0700 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && hex.EncodeToString(h.Sum(nil)) == digest
}

func extract(home, data, digest string) (string, error) {
	dir := filepath.Join(home, "document-reader")
	if err := os.MkdirAll(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return "", fs.ErrPermission
	}
	const prefix = "reader-"
	path := filepath.Join(dir, prefix+digest)
	if !verified(path, digest) {
		f, err := os.CreateTemp(dir, ".reader-*")
		if err != nil {
			return "", err
		}
		defer os.Remove(f.Name())
		if _, err = f.WriteString(data); err == nil {
			err = f.Chmod(0700)
		}
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return "", err
		}
		if !verified(f.Name(), digest) {
			return "", errors.New("文档读取程序校验失败")
		}
		if err = os.Rename(f.Name(), path); err != nil {
			return "", err
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, file := range files {
		old, ok := strings.CutPrefix(file.Name(), prefix)
		if !ok || old == digest || len(old) != sha256.Size*2 || !file.Type().IsRegular() {
			continue
		}
		if _, err := hex.DecodeString(old); err == nil {
			_ = os.Remove(filepath.Join(dir, file.Name()))
		}
	}
	return path, nil
}
