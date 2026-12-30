package http

import (
	"encoding/json"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

type artifact struct {
	Body string `json:"body"`
}

type artifactMetadata struct {
	Path       string    `json:"path"`
	Size       int       `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt,omitzero"`
}

func validArtifactPath(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00\r\n\t") && len(name) <= 512
}

func (a *artifactRoutes) file(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	name := r.URL.Query().Get("path")
	if r.URL.Query().Has("path") && !validArtifactPath(name) {
		writeError(w, http.StatusBadRequest, "invalid artifact path")
		return
	}
	resources, err := a.store.Resources(r.Context(), sessionID, "file")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if name == "" {
		files := make([]artifactMetadata, 0, len(resources))
		for _, resource := range resources {
			if !validArtifactPath(resource.ID) {
				continue
			}
			var value struct {
				artifact
				ModifiedAt json.RawMessage `json:"modified_at"`
			}
			if err := json.Unmarshal(resource.Data, &value); err != nil {
				a.fail(w, r, err)
				return
			}
			file := artifactMetadata{Path: resource.ID, Size: len(value.Body)}
			var modifiedAt time.Time
			if json.Unmarshal(value.ModifiedAt, &modifiedAt) == nil {
				modifiedAt = modifiedAt.UTC()
				if modifiedAt.Year() >= 1 && modifiedAt.Year() <= 9999 {
					file.ModifiedAt = modifiedAt
				}
			}
			files = append(files, file)
		}
		writeJSON(w, http.StatusOK, files)
		return
	}
	for _, res := range resources {
		if res.ID != name {
			continue
		}
		var value artifact
		if err := json.Unmarshal(res.Data, &value); err != nil {
			a.fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
		_, _ = io.WriteString(w, value.Body)
		return
	}
	writeError(w, http.StatusNotFound, "artifact not found")
}
