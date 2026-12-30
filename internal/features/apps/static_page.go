package apps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func ValidStaticPageVersion(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(value) == value
}

// StaticPagePreviewPolicy wraps the verified bytes without modifying the publication.
func StaticPagePreviewPolicy(page appsdata.StaticPage, embedded bool, shellRelay, accent string) (string, string) {
	document := string(page.Files[page.Publication.Entry])
	hashes, err := staticHashes(document)
	if err != nil {
		hashes = ""
	}
	staticTheme := appsdata.AppTheme
	if accent != "" {
		color, _ := json.Marshal(accent)
		staticTheme = "document.currentScript.dataset.accent=" + string(color) + ";" + staticTheme
	}
	policy := "default-src 'none'; connect-src 'none'; base-uri 'none'; form-action 'none'; img-src data:; style-src 'unsafe-inline'; script-src " + hashSource(staticTheme) + " " + hashes
	inner := `<meta http-equiv="Content-Security-Policy" content="` + policy + `; frame-src 'none'">` + appsdata.StyleTag() + `<script>` + staticTheme + `</script>`
	document = strings.Replace(document, "<head>", "<head>"+inner, 1)
	ancestors := "'none'"
	if embedded {
		ancestors = "'self'"
	}
	return document, policy + " " + hashSource(shellRelay) + "; frame-src 'self' about:; frame-ancestors " + ancestors
}
