package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const StaticPageKind = "static_page"
const MaxStaticPage = 256 << 10

type StaticPageResource struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	SHA256    string `json:"sha256"`
	Size      int    `json:"size"`
}

type StaticPublication struct {
	AppID       string               `json:"appId"`
	Kind        string               `json:"kind"`
	Version     string               `json:"version"`
	Title       string               `json:"title"`
	Entry       string               `json:"entry"`
	Resources   []StaticPageResource `json:"resources"`
	PublishedAt time.Time            `json:"publishedAt"`
}

type StaticPage struct {
	SessionTitle string            `json:"-"` // Live display name, outside the immutable publication.
	Publication  StaticPublication `json:"publication"`
	Files        map[string][]byte `json:"files"`
}

func (p StaticPage) Verify(appID, version string) bool {
	meta := p.Publication
	if meta.AppID != appID || meta.Version != version || meta.Kind != StaticPageKind ||
		meta.Entry != "index.html" || len(meta.Resources) != 1 || len(p.Files) != 1 {
		return false
	}
	entry := meta.Resources[0]
	return entry == StaticResource("index.html", "text/html; charset=utf-8", p.Files["index.html"]) && entry.Size > 0 && entry.Size <= MaxStaticPage && StaticHTMLID(entry) == version
}

func StaticResource(name, mediaType string, body []byte) StaticPageResource {
	digest := sha256.Sum256(body)
	return StaticPageResource{Name: name, MediaType: mediaType, SHA256: hex.EncodeToString(digest[:]), Size: len(body)}
}

func StaticHTMLID(entry StaticPageResource) string {
	sum := sha256.Sum256([]byte("static-html-v1:" + entry.SHA256))
	return hex.EncodeToString(sum[:])
}
