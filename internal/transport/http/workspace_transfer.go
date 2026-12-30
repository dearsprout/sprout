package http

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	workspacefs "github.com/dearsprout/sprout/internal/features/workspace/api"
)

func (a *workspaceRoutes) fsRaw(w http.ResponseWriter, r *http.Request) {
	p, err := workspacefs.Normalize(r.PathValue("path"))
	if err != nil {
		fsError(w, err)
		return
	}
	f, e, err := a.workspaceFS.OpenFile(p)
	if errors.Is(err, workspacefs.ErrUnsupported) {
		data, err := a.workspaceFS.Read(workspacefs.ReadRequest{Path: p})
		if err != nil {
			fsError(w, err)
			return
		}
		fsDownloadHeaders(w, p, "text/markdown; charset=utf-8")
		http.ServeContent(w, r, path.Base(p), time.Time{}, strings.NewReader(*data.Text))
		return
	}
	if err != nil {
		fsError(w, err)
		return
	}
	defer f.Close()
	mt := mime.TypeByExtension(path.Ext(p))
	if mt == "" {
		mt = "application/octet-stream"
	}
	fsDownloadHeaders(w, p, mt)
	http.ServeContent(w, r, path.Base(p), time.UnixMilli(e.ModifiedMS), f)
}
func fsDownloadHeaders(w http.ResponseWriter, p, mt string) {
	w.Header().Set("Content-Type", mt)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "private, no-store")
}
func (a *workspaceRoutes) fsThumbnail(w http.ResponseWriter, r *http.Request) {
	if !a.fsSlot(w) {
		return
	}
	defer func() { <-a.fsSlots }()
	f, e, err := a.workspaceFS.OpenFile(r.PathValue("path"))
	if err != nil {
		fsError(w, err)
		return
	}
	defer f.Close()
	thumb, err := a.workspaceFS.Thumbnail(r.Context(), f)
	if err != nil {
		fsError(w, err)
		return
	}
	fsDownloadHeaders(w, path.Base(e.Path)+".png", "image/png")
	http.ServeContent(w, r, "thumbnail.png", time.UnixMilli(e.ModifiedMS), bytes.NewReader(thumb))
}
func (a *workspaceRoutes) fsUpload(w http.ResponseWriter, r *http.Request) {
	if !a.fsSlot(w) {
		return
	}
	defer func() { <-a.fsSlots }()
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(90 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, workspacefs.MaxFileBytes+(64<<10))
	mr, err := r.MultipartReader()
	if err != nil {
		fsError(w, workspacefs.ErrInvalid)
		return
	}
	fields := map[string]string{}
	var data []byte
	var filename string
	hasFile := false
	for {
		part, e := mr.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			var limit *http.MaxBytesError
			if errors.As(e, &limit) {
				fsError(w, e)
			} else {
				fsError(w, workspacefs.ErrInvalid)
			}
			return
		}
		name := part.FormName()
		if name == "file" {
			if hasFile {
				part.Close()
				fsError(w, workspacefs.ErrInvalid)
				return
			}
			hasFile = true
			filename = part.FileName()
			data, err = io.ReadAll(io.LimitReader(part, workspacefs.MaxFileBytes+1))
			if len(data) > workspacefs.MaxFileBytes {
				err = workspacefs.ErrTooLarge
			}
		} else {
			if name != "path" && name != "pipeline" && name != "localIdentifier" {
				part.Close()
				fsError(w, workspacefs.ErrInvalid)
				return
			}
			if _, ok := fields[name]; ok {
				part.Close()
				fsError(w, workspacefs.ErrInvalid)
				return
			}
			var b []byte
			b, err = io.ReadAll(io.LimitReader(part, 2049))
			if len(b) > 2048 || !utf8.Valid(b) {
				err = workspacefs.ErrInvalid
			}
			fields[name] = string(b)
		}
		part.Close()
		if err != nil {
			fsError(w, err)
			return
		}
	}
	if !hasFile || !utf8.ValidString(filename) {
		fsError(w, workspacefs.ErrInvalid)
		return
	}
	destination := fields["path"]
	if destination == "" {
		if filename == "" || filename == "." || filename == ".." {
			fsError(w, workspacefs.ErrInvalid)
			return
		}
		destination = "workspace/user/" + filename
	}
	record, replay, err := a.workspaceFS.Upload(fields["pipeline"], fields["localIdentifier"], destination, data)
	if err != nil {
		fsError(w, err)
		return
	}
	status := 201
	if replay {
		status = 200
	}
	writeJSON(w, status, FileUploadRecord(record))
}
