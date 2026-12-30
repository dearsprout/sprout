package http

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

// The embedded files stay fixed even when a reset rebuilds the HTTP routes.
var appStyleHandler = sync.OnceValue(func() http.HandlerFunc {
	css := sha256.Sum256([]byte(appsdata.AppCSS))
	theme := sha256.Sum256([]byte(appsdata.AppTheme))
	version := fmt.Sprintf("%x", sha256.Sum256(append(css[:], theme[:]...)))
	body, err := json.Marshal(struct {
		Version string `json:"version"`
		CSS     string `json:"css"`
		Theme   string `json:"theme"`
	}{version, appsdata.AppCSS, appsdata.AppTheme})
	if err != nil {
		panic(err)
	}
	etag := strconv.Quote(version)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, "app-style.json", time.Time{}, bytes.NewReader(body))
	}
})
