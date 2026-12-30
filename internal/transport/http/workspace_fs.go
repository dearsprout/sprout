package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	workspacefs "github.com/dearsprout/sprout/internal/features/workspace/api"
)

func (a *workspaceRoutes) registerWorkspaceFS(mux *http.ServeMux) {
	if a.workspaceFS == nil {
		return
	}
	for _, op := range []string{"list", "stat", "read", "write", "rename", "delete", "export", "events"} {
		mux.HandleFunc("POST /api/v1/fs/"+op, a.fsOperation(op))
	}
	mux.HandleFunc("POST /api/v1/fs/upload", a.fsUpload)
	mux.HandleFunc("GET /api/v1/fs/raw/{path...}", a.fsRaw)
	mux.HandleFunc("GET /api/v1/fs/thumbnail/{path...}", a.fsThumbnail)
	mux.HandleFunc("GET /api/v1/fs/events", a.fsEvents)
	mux.HandleFunc("GET /api/v1/fs/capabilities", func(w http.ResponseWriter, r *http.Request) {
		formats := []string{"png", "jpeg", "gif", "webp"}
		if v, ok := a.workspaceFS.(interface{ VideoThumbnails() bool }); ok && v.VideoThumbnails() {
			formats = append(formats, "mp4")
		}
		writeJSON(w, 200, map[string]any{"workspaceFiles": true, "protocol": "sprout.fs.v1", "scope": "instance", "maxFileBytes": workspacefs.MaxFileBytes, "maxReadBytes": workspacefs.MaxReadBytes, "maxBatch": workspacefs.MaxBatch, "uploadPipeline": "workspace", "thumbnailFormats": formats, "pdf": pdfAvailable(a.artifactPDF), "events": "sse", "replay": "bounded_epoch", "personaVersionRequired": true})
	})
}
func fsError(w http.ResponseWriter, err error) {
	code := workspacefs.Code(err)
	status := 500
	switch code {
	case "invalid_params":
		status = 400
	case "forbidden":
		status = 403
	case "not_found":
		status = 404
	case "already_exists":
		status = 409
	case "too_large":
		status = 413
	case "unsupported_format":
		status = 415
	case "unavailable":
		status = 503
	}
	var max *http.MaxBytesError
	if errors.As(err, &max) {
		status = 413
		code = "too_large"
	}
	writeError(w, status, code)
}
func fsDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		fsError(w, workspacefs.ErrInvalid)
		return false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 46<<20))
	if err != nil {
		fsError(w, err)
		return false
	}
	if !utf8.Valid(data) || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		fsError(w, workspacefs.ErrInvalid)
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err = dec.Decode(v); err != nil {
		fsError(w, workspacefs.ErrInvalid)
		return false
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		fsError(w, workspacefs.ErrInvalid)
		return false
	}
	return true
}
func (a *workspaceRoutes) fsSlot(w http.ResponseWriter) bool {
	select {
	case a.fsSlots <- struct{}{}:
		return true
	default:
		w.Header().Set("Retry-After", "2")
		writeError(w, 503, "busy")
		return false
	}
}
func (a *workspaceRoutes) fsOperation(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.fsSlot(w) {
			return
		}
		defer func() { <-a.fsSlots }()
		svc := a.workspaceFS
		var result any
		var err error
		switch op {
		case "list":
			var q struct {
				Path string `json:"path"`
				Name *struct {
					Contains string `json:"contains"`
				} `json:"name"`
				Extensions  []string `json:"extensions"`
				Directories []string `json:"directories"`
				Limit       int      `json:"limit"`
				Cursor      string   `json:"cursor,omitempty"`
				SinceMS     int64    `json:"sinceMs"`
			}
			if !fsDecode(w, r, &q) {
				return
			}
			var offset int
			if q.Cursor != "" && (!parseCursor(q.Cursor, &offset) || offset <= 0) {
				writeError(w, 400, "invalid_cursor")
				return
			}
			query := workspacefs.Query{Path: q.Path, Directories: q.Directories, Extensions: q.Extensions, Limit: q.Limit, Offset: offset, SinceMS: q.SinceMS}
			if q.Name != nil {
				if strings.TrimSpace(q.Name.Contains) == "" {
					fsError(w, workspacefs.ErrInvalid)
					return
				}
				query.Contains = q.Name.Contains
			}
			page, e := svc.List(r.Context(), query)
			err = e
			entries := make([]FileEntry, len(page.Entries))
			for i, v := range page.Entries {
				entries[i] = FileEntry(v)
			}
			var next string
			if page.HasMore {
				next = pageCursor(offset + len(entries))
			}
			result = FilePage{page.Path, entries, next}
		case "stat":
			var q struct {
				Path string `json:"path"`
			}
			if !fsDecode(w, r, &q) {
				return
			}
			item, e := svc.Stat(q.Path)
			err = e
			result = FileEntry(item)
		case "read":
			var q workspacefs.ReadRequest
			if !fsDecode(w, r, &q) {
				return
			}
			item, e := svc.Read(q)
			err = e
			result = FileReadResult(item)
		case "write":
			var q FileWriteRequest
			if !fsDecode(w, r, &q) {
				return
			}
			item, e := svc.Write(workspacefs.WriteRequest(q))
			err = e
			result = FileWriteResult(item)
		case "delete":
			var q struct {
				Path      string `json:"path"`
				Recursive bool   `json:"recursive"`
			}
			if !fsDecode(w, r, &q) {
				return
			}
			err = svc.Delete(q.Path, q.Recursive)
			result = map[string]any{"path": q.Path, "deleted": err == nil}
		case "rename":
			var q struct {
				Source       string `json:"source"`
				Destination  string `json:"destination"`
				CreateParent bool   `json:"createParent"`
				Overwrite    bool   `json:"overwrite"`
			}
			if !fsDecode(w, r, &q) {
				return
			}
			err = svc.Rename(q.Source, q.Destination, q.CreateParent, q.Overwrite)
			result = map[string]string{"source": q.Source, "destination": q.Destination}
		case "events":
			var q workspacefs.SubscribeRequest
			if !fsDecode(w, r, &q) {
				return
			}
			result, err = svc.Subscribe(q)
		case "export":
			var q struct {
				Path   string `json:"path"`
				Format string `json:"format"`
			}
			if !fsDecode(w, r, &q) {
				return
			}
			if q.Format != "pdf" {
				fsError(w, workspacefs.ErrUnsupported)
				return
			}
			if !pdfAvailable(a.artifactPDF) {
				writeError(w, 503, "unavailable")
				return
			}
			source, e := svc.Read(workspacefs.ReadRequest{Path: q.Path, Len: workspacefs.MaxReadBytes})
			if e != nil {
				fsError(w, e)
				return
			}
			if !source.EOF {
				fsError(w, workspacefs.ErrTooLarge)
				return
			}
			if source.Text == nil {
				fsError(w, workspacefs.ErrUnsupported)
				return
			}
			mt := "text/plain"
			switch strings.ToLower(path.Ext(q.Path)) {
			case ".md", ".markdown":
				mt = "text/markdown"
			case ".txt":
			default:
				fsError(w, workspacefs.ErrUnsupported)
				return
			}
			data, e := a.artifactPDF.Export(r.Context(), mt, []byte(*source.Text))
			if e != nil {
				a.failArtifactPDF(w, r, e)
				return
			}
			sendPersonaDocument(w, strings.TrimSuffix(path.Base(q.Path), path.Ext(q.Path))+".pdf", "application/pdf", data)
			return
		}
		if err != nil {
			fsError(w, err)
			return
		}
		writeJSON(w, 200, result)
	}
}
