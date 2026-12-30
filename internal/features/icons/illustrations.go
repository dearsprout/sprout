package icons

import (
	"archive/zip"
	_ "embed"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

//go:embed illustrations
var illustrations string

const (
	shorthand  = "sprout-icon:"
	webpPrefix = "data:image/webp;base64,"
)

var byReference, byURI = loadIllustrations()

func loadIllustrations() (map[string]string, map[string]string) {
	names := icons.Names()
	refs, uris := make(map[string]string, len(names)), make(map[string]string, len(names))
	err := readArchive(illustrations, names, ".webp", func(name string, _ *zip.File, data []byte) {
		ref := shorthand + name
		uri := webpPrefix + base64.StdEncoding.EncodeToString(data)
		if other := uris[uri]; other != "" {
			panic(fmt.Errorf("identical illustrations %q and %q", other, ref))
		}
		refs[ref], uris[uri] = uri, ref
	})
	if err != nil {
		panic(fmt.Errorf("embedded illustrations: %w", err))
	}
	return refs, uris
}

// Match whole, identically quoted values only. Leave unquoted text, template
// interpolation and larger strings alone. No HTML or JS reserialization.
var quotedRef = regexp.MustCompile(`"sprout-icon:[^"'\x60\s<>${}]*"|'sprout-icon:[^"'\x60\s<>${}]*'|\x60sprout-icon:[^"'\x60\s<>${}]*\x60`)
var quotedURI = regexp.MustCompile(`["'\x60]data:image/webp;base64,[a-zA-Z0-9+/=]+["'\x60]`)

// ExpandIllustrations charges each occurrence against the final byte limit
// before copying its URI. The source file remains untouched.
func ExpandIllustrations(page string, limit int) (string, error) {
	if !strings.Contains(page, shorthand) {
		return page, nil
	}
	var out strings.Builder
	size := len(page)
	for {
		loc := quotedRef.FindStringIndex(page)
		if loc == nil {
			break
		}
		ref := page[loc[0]+1 : loc[1]-1]
		uri, ok := byReference[ref]
		if !ok {
			return "", fmt.Errorf("%w: 未知插图名称 %q，请使用 references/app-icons.tsv 中的 name", record.ErrInvalid, strings.TrimPrefix(ref, shorthand))
		}
		size += len(uri) - len(ref)
		if size > limit {
			return "", fmt.Errorf("%w: 插图过多，展开后页面超过 %d KiB，请减少插图", record.ErrInvalid, limit>>10)
		}
		out.WriteString(page[:loc[0]+1])
		out.WriteString(uri)
		out.WriteString(page[loc[1]-1 : loc[1]])
		page = page[loc[1]:]
	}
	if out.Len() == 0 {
		return page, nil
	}
	out.WriteString(page)
	return out.String(), nil
}

// ShortenIllustrations only reverses exact URIs from the embedded catalogue.
func ShortenIllustrations(page string) string {
	if !strings.Contains(page, webpPrefix) {
		return page
	}
	return quotedURI.ReplaceAllStringFunc(page, func(value string) string {
		if value[0] == value[len(value)-1] {
			if ref := byURI[value[1:len(value)-1]]; ref != "" {
				return value[:1] + ref + value[len(value)-1:]
			}
		}
		return value
	})
}
