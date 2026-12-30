package http

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
)

func (a *identityRoutes) serveAvatarPreview(w http.ResponseWriter, r *http.Request, path, etag, cache string) {
	size, err := strconv.Atoi(r.URL.Query().Get("size"))
	if err != nil || size < 32 || size > 256 {
		writeError(w, http.StatusBadRequest, "avatar size must be 32..256")
		return
	}
	file, _, err := a.avatarMedia.OpenImage(path)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, 404, "not_found")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	info, err := file.Stat()
	file.Close()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	etag = fmt.Sprintf(`%s-png-%d"`, strings.TrimSuffix(etag, `"`), size)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cache)
	// Avoid decoding on unchanged polls, including multi-tag and weak validators.
	if mediaUnchanged(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := a.avatarMedia.Preview(path, size)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	http.ServeContent(w, r, "avatar.png", info.ModTime(), bytes.NewReader(data))
}
