// Package publicweb reads bounded, unauthenticated public documents. It does not
// execute scripts, follow page instructions, submit forms or bypass access gates.
package publicweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const Version = 1
const MaxResponseBytes = 1 << 20
const MaxBodyBytes = 64 << 10
const MaxParagraphs = 128

// Publication records a metadata, labelled header or URL date hint. Evidence
// identifies its origin. A publication date does not date an event.
type Publication struct {
	Value    string `json:"value"`
	Evidence string `json:"evidence"`
}
type Region string

const (
	Boilerplate Region = "boilerplate"
	Main        Region = "main"
	Article     Region = "article"
)

type Paragraph struct {
	Region Region `json:"region,omitempty"`
	Index  int    `json:"index"`
	Text   string `json:"text"`
}
type Link struct {
	Region Region `json:"region,omitempty"`
	Index  int    `json:"index"`
	URL    string `json:"url"`
	Text   string `json:"text"`
}

type Page struct {
	Version             int          `json:"version"`
	URL                 string       `json:"url"`
	FinalURL            string       `json:"finalUrl,omitempty"`
	Redirects           []string     `json:"redirects,omitempty"`
	RetrievedAt         time.Time    `json:"retrievedAt"`
	Status              string       `json:"status"` // success, blocked, unavailable, unsupported, limited, empty
	HTTPStatus          int          `json:"httpStatus,omitempty"`
	Reason              string       `json:"reason,omitempty"`
	Complete            bool         `json:"complete"` // Supported HTTP entity and extraction complete; not a promise that the publisher disclosed its entire article.
	Truncated           bool         `json:"truncated,omitempty"`
	Title               string       `json:"title,omitempty"`
	ExtraImages         []string     `json:"extraImages,omitempty"`
	Cover               string       `json:"cover,omitempty"`
	MediaType           string       `json:"mediaType,omitempty"`
	Publication         *Publication `json:"publication,omitempty"`
	PublicationConflict bool         `json:"publicationConflict,omitempty"`
	Paragraphs          []Paragraph  `json:"paragraphs,omitempty"`
	Links               []Link       `json:"links,omitempty"`
	LinksTruncated      bool         `json:"linksTruncated,omitempty"`
	LinksOmitted        int          `json:"linksOmitted,omitempty"`
	ResponseBytes       int          `json:"responseBytes,omitempty"`
	ResponseDigest      string       `json:"responseDigest,omitempty"` // Full decoded entity only, never a truncated prefix.
	Digest              string       `json:"digest"`                   // Integrity of this recorded observation, not an authenticity signature.
}

func Digest(value []byte) string { sum := sha256.Sum256(value); return hex.EncodeToString(sum[:]) }
func (p *Page) Seal()            { p.Digest = ""; raw, _ := json.Marshal(p); p.Digest = Digest(raw) }

// FailureReceipt keeps transport diagnostics without any unreviewed content,
// including links and redirect targets supplied by the remote server.
func (p Page) FailureReceipt(address string) Page {
	receipt := Page{
		Version: Version, URL: address, RetrievedAt: p.RetrievedAt,
		Status: p.Status, Reason: p.Reason, HTTPStatus: p.HTTPStatus,
		ResponseBytes: p.ResponseBytes, Truncated: p.Truncated,
	}
	if receipt.Status == "" || receipt.Status == "success" {
		receipt.Status = "unavailable"
	}
	receipt.Seal()
	return receipt
}

// HasEvidenceText excludes truncated menus and fragments without enough
// context for a quote. The extractor never splits an individual paragraph.
func (p Page) HasEvidenceText() bool {
	count := 0
	for _, part := range p.Paragraphs {
		if utf8.RuneCountInString(strings.TrimSpace(part.Text)) >= 10 {
			count++
			if count == 2 {
				return true
			}
		}
	}
	return false
}

// Valid requires a complete response. A bounded text extraction can support
// a located quote, never a claim about the omitted portion of the document.
func (p Page) Valid() bool {
	if p.Version != Version || p.Status != "success" || p.Reason != "" || p.Complete == p.Truncated || p.Truncated && !p.HasEvidenceText() || p.RetrievedAt.IsZero() || !AllowedURL(p.URL) || !AllowedURL(p.FinalURL) || len(p.Title) > 1024 || len(p.Paragraphs) == 0 || len(p.Paragraphs) > MaxParagraphs || p.ResponseBytes < 1 || p.ResponseBytes > MaxResponseBytes || len(p.ResponseDigest) != 64 {
		return false
	}
	if len(p.Redirects) > MaxRedirects {
		return false
	}
	for _, hop := range p.Redirects {
		if !AllowedURL(hop) {
			return false
		}
	}
	if len(p.ExtraImages) > 7 || len(p.ExtraImages) > 0 && p.Cover == "" {
		return false
	}
	for _, img := range p.ExtraImages {
		if !SafeImageURL(img) {
			return false
		}
	}
	if p.Cover != "" && (p.MediaType != "text/html" || !SafeImageURL(p.Cover)) {
		return false
	}
	if p.MediaType != "text/html" && p.MediaType != "text/plain" {
		return false
	}
	if _, err := hex.DecodeString(p.ResponseDigest); err != nil {
		return false
	}
	total := 0
	for i, part := range p.Paragraphs {
		if part.Index != i+1 || part.Text == "" || !utf8.ValidString(part.Text) {
			return false
		}
		total += len(part.Text)
	}
	if total > MaxBodyBytes {
		return false
	}
	if p.Publication != nil && (!ValidDate(p.Publication.Value) || p.Publication.Evidence == "" || len(p.Publication.Evidence) > 2048) {
		return false
	}
	if len(p.Links) > 64 || p.LinksOmitted < 0 {
		return false
	}
	seenLinks := map[string]bool{}
	for i, link := range p.Links {
		if link.Index != i+1 || !AllowedURL(link.URL) || link.Text == "" || len(link.Text) > 512 || !utf8.ValidString(link.Text) || seenLinks[link.URL] {
			return false
		}
		seenLinks[link.URL] = true
	}
	original := p.Digest
	p.Seal()
	return original == p.Digest
}
func ValidDate(value string) bool {
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if _, err := time.Parse(layout, value); err == nil {
			return true
		}
	}
	return false
}
