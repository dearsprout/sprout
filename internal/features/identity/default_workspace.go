package identity

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"

	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
)

// SyncDefaultMedia owns only the manifest filenames in the reserved builtin directory.
// The name is stable across releases; the digest tracks changes to the embedded bytes.
func SyncDefaultMedia(ws files.Service) (map[string]string, error) {
	paths := map[string]string{}
	if ws == nil {
		return paths, nil
	}
	var failures []error
	for _, item := range Defaults().Assets {
		src := "assets/avatar/reference/" + item.File
		if _, seen := paths[src]; seen {
			continue
		}
		dst := "workspace/avatars/builtin/" + item.File
		paths[src] = ""
		if err := syncDefaultFile(ws, dst, item); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", item.File, err))
			continue
		}
		paths[src] = dst
	}
	return paths, errors.Join(failures...)
}

func syncDefaultFile(ws files.Service, dst string, item DefaultAsset) error {
	f, _, err := ws.OpenFile(dst)
	if err == nil {
		h := sha256.New()
		_, err = io.Copy(h, io.LimitReader(f, files.MaxFileBytes+1))
		f.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) == item.SHA256 {
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := defaultMedia.ReadFile("defaults/" + item.File)
	if err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	_, err = ws.Write(files.WriteRequest{Path: dst, DataBase64: &encoded, Overwrite: true, CreateParent: true})
	return err
}
