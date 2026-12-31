package http

import (
	"bytes"
	"context"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"html/template"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"

	"github.com/dearsprout/sprout/internal/features/apps"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const staticShellStyle = "html,body{margin:0;overflow:hidden}iframe{display:block;border:0;width:100%;height:100dvh}"
const staticShellRelay = `addEventListener("message", ({source, data}) => {
  if (!data) return;
  const {type, theme, accent, top, bottom, color} = data;
  const frame = document.querySelector("iframe").contentWindow;
  if (source === frame && type === "sprout.app.background" && typeof color === "string") {
    parent.postMessage({type, color}, "*");
  }
  if (source !== parent) return;
  if (type === "sprout.app.theme" && ["dark", "light"].includes(theme)) {
    frame.postMessage({type, theme, accent}, "*");
  } else if (type === "sprout.app.insets" && Number.isFinite(top) && Number.isFinite(bottom)) {
    frame.postMessage({type, top, bottom, hasTabBar: data.hasTabBar === true}, "*");
  }
});`

var staticAppShell = template.Must(template.New("static-app-shell").Parse(`<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>` + staticShellStyle + `</style>
<body>
<iframe title="静态应用页面" sandbox="allow-scripts" referrerpolicy="no-referrer" width="100%" height="780"
  srcdoc="{{.Document}}"></iframe>
<script>` + staticShellRelay + `</script>
</body>
</html>
`))

func (a *appRoutes) registerStaticApps(mux *http.ServeMux) {
	store, ok := a.store.(interface {
		StaticPage(context.Context, string, string) (appsdata.StaticPage, error)
	})
	if !ok {
		return
	}
	const route = "/api/v1/apps/{id}/publication"
	read := func(render func(http.ResponseWriter, *http.Request, appsdata.StaticPage)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, version := r.PathValue("id"), r.PathValue("version")
			if !validID(w, id) {
				return
			}
			if version != "" && !apps.ValidStaticPageVersion(version) {
				writeError(w, http.StatusNotFound, "record not found")
				return
			}
			page, err := store.StaticPage(r.Context(), id, version)
			if err != nil {
				a.fail(w, r, err)
				return
			}
			render(w, r, page)
		}
	}
	description := read(func(w http.ResponseWriter, r *http.Request, page appsdata.StaticPage) {
		response := struct {
			appsdata.StaticPublication
			Icon *chatdata.AppIcon `json:"icon"`
		}{StaticPublication: page.Publication}
		b := appBatch{}
		b.add(page.Publication.AppID, &response.Icon)
		a.writeApps(w, r, http.StatusOK, &response, b)
	})
	preview := read(a.previewStaticApp)
	mux.HandleFunc("GET "+route, description)
	mux.HandleFunc("GET "+route+"/{version}/preview", preview)
	mux.HandleFunc("GET "+route+"/{version}/resources/{name}", read(serveStaticAppResource))
}

func (a *appRoutes) previewStaticApp(w http.ResponseWriter, r *http.Request, page appsdata.StaticPage) {
	avatar, err := a.store.Avatar(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.renderStaticApp(w, r, page, avatar.AppAccent())
}

func (a *appRoutes) renderStaticApp(w http.ResponseWriter, r *http.Request, page appsdata.StaticPage, accent string) {
	var rendered bytes.Buffer
	embedded := r.URL.Query()["embed"]
	document, policy := apps.StaticPagePreviewPolicy(page, len(embedded) == 1 && embedded[0] == "1", staticShellRelay, accent)
	err := staticAppShell.Execute(&rendered, struct{ Title, Document string }{
		Title: page.SessionTitle, Document: document,
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(rendered.Len()))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(rendered.Bytes()); err != nil && r.Context().Err() == nil {
		a.logger.WarnContext(r.Context(), "static app response stopped", telemetry.FailureAt("static_app.write", err))
	}
}

func serveStaticAppResource(w http.ResponseWriter, r *http.Request, page appsdata.StaticPage) {
	name := r.PathValue("name")
	for _, resource := range page.Publication.Resources {
		if resource.Name != name {
			continue
		}
		title := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == '/' || r == '\\' {
				return '_'
			}
			return r
		}, page.SessionTitle)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": title + path.Ext(name)}))
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Content-Length", strconv.Itoa(resource.Size))
		w.Header().Set("ETag", strconv.Quote(resource.SHA256))
		w.WriteHeader(http.StatusOK)
		// Nothing can be recovered after the downloader cancels or the response fails.
		_, _ = w.Write(page.Files[name])
		return
	}
	writeError(w, http.StatusNotFound, "record not found")
}
