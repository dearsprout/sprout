package apps

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/apps/dynamic"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	record "github.com/dearsprout/sprout/internal/shared/record"
	"golang.org/x/net/html"
)

var staticPrefix = regexp.MustCompile(`^<!doctype html>\s*<html lang="[A-Za-z0-9-]{1,35}">\s*<head>`)

func BuildStaticHTML(ctx context.Context, id, title, body string) (appsdata.StaticPage, error) {
	body, err := icons.ExpandIllustrations(body, appsdata.MaxStaticPage)
	if err != nil {
		return appsdata.StaticPage{}, err
	}
	if !appsdata.ValidID(id) || !appsdata.ValidText(title, 100) || len(body) > appsdata.MaxStaticPage || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || !staticPrefix.MatchString(body) {
		return appsdata.StaticPage{}, fmt.Errorf("%w: expected <!doctype html><html lang=\"zh-CN\"><head>", record.ErrInvalid)
	}
	if err := dynamic.ValidatePageScripts(ctx, body); err != nil {
		return appsdata.StaticPage{}, err
	}
	if _, err := staticHashes(body); err != nil {
		return appsdata.StaticPage{}, err
	}
	entry := appsdata.StaticResource("index.html", "text/html; charset=utf-8", []byte(body))
	return appsdata.StaticPage{Publication: appsdata.StaticPublication{AppID: id, Kind: appsdata.StaticPageKind, Version: appsdata.StaticHTMLID(entry), Title: title, Entry: entry.Name, Resources: []appsdata.StaticPageResource{entry}}, Files: map[string][]byte{entry.Name: []byte(body)}}, nil
}
func hashSource(body string) string {
	sum := sha256.Sum256([]byte(body))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// Pin scripts to exactly the reviewed inline bytes. The outer CSP is
// inherited by the opaque srcdoc; external resources remain blocked.
func staticHashes(body string) (string, error) {
	var hashes []string
	z := html.NewTokenizer(strings.NewReader(body))
	for {
		typ := z.Next()
		if typ == html.ErrorToken {
			if z.Err() != io.EOF {
				return "", z.Err()
			}
			break
		}
		if typ != html.StartTagToken && typ != html.SelfClosingTagToken {
			continue
		}
		tag := z.Token()
		if tag.Data != "script" {
			continue
		}
		for _, a := range tag.Attr {
			if a.Key == "src" || a.Key == "href" || a.Key == "xlink:href" || a.Key == "type" && (strings.EqualFold(strings.TrimSpace(a.Val), "module") || strings.EqualFold(strings.TrimSpace(a.Val), "importmap")) {
				return "", errors.New("static pages require inline classic scripts")
			}
		}
		if z.Next() == html.TextToken {
			hashes = append(hashes, hashSource(string(z.Text())))
		}
		if len(hashes) > 32 {
			return "", errors.New("too many inline scripts")
		}
	}
	return strings.Join(hashes, " "), nil
}
