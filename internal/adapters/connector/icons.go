package connector

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"os"
	"strings"
	"sync"
	"unicode"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

//go:embed appicons/*.png
var appIcons embed.FS

// SVG path data from Simple Icons 16.0.0. See docs/tech/extensions.md.
//
//go:embed brand_icons.json
var brandIconData []byte

var brandIconPaths = func() map[string][]string {
	var paths map[string][]string
	if err := json.Unmarshal(brandIconData, &paths); err != nil {
		panic(err)
	}
	return paths
}()

type iconAsset struct {
	data      []byte
	mediaType string
	version   string
}

type connectorIcons struct {
	light, dark  iconAsset
	png, darkPNG pngValidation
}

func newConnectorIcons(d connectorcontract.Definition) *connectorIcons {
	if data, err := appIcons.ReadFile("appicons/" + d.ID + ".png"); err == nil {
		icon := newIconAsset(data, "image/png")
		return &connectorIcons{light: icon, dark: icon}
	}
	return &connectorIcons{light: svgIcon(d, false), dark: svgIcon(d, true)}
}

func newIconAsset(data []byte, mediaType string) iconAsset {
	sum := sha256.Sum256(data)
	return iconAsset{data: data, mediaType: mediaType, version: hex.EncodeToString(sum[:6])}
}

func (r Registration) iconURLs() connectorcontract.Icon {
	light, dark := r.resolveIcons()
	path := "/api/v1/connectors/" + r.Definition.ID + "/icon"
	return connectorcontract.Icon{URL: path + "?v=" + light.version, DarkURL: path + "?appearance=dark&v=" + dark.version}
}

func (c *Catalog) Icon(id string, dark bool) ([]byte, string, error) {
	entry, err := c.find(id)
	if err != nil {
		return nil, "", err
	}
	icon, darkIcon := entry.resolveIcons()
	if dark {
		icon = darkIcon
	}
	return bytes.Clone(icon.data), icon.mediaType, nil
}

func svgIcon(d connectorcontract.Definition, dark bool) iconAsset {
	fill := "#24292f"
	if dark {
		fill = "#f0f3f6"
	}
	var svg strings.Builder
	svg.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="96" height="96" viewBox="0 0 24 24" fill="` + fill + `">`)
	if paths := brandIconPaths[d.ID]; len(paths) > 0 {
		for _, path := range paths {
			svg.WriteString(`<path d="` + html.EscapeString(path) + `"/>`)
		}
	} else {
		for _, letter := range strings.TrimSpace(d.Name) {
			svg.WriteString(`<text x="12" y="18" text-anchor="middle" font-family="sans-serif" font-size="17" font-weight="600">`)
			svg.WriteString(html.EscapeString(string(unicode.ToUpper(letter))))
			svg.WriteString(`</text>`)
			break
		}
	}
	svg.WriteString(`</svg>`)
	return newIconAsset([]byte(svg.String()), "image/svg+xml")
}

// Read each package file at most once per projection. A valid light PNG
// overrides both defaults unless the package supplies its own dark PNG.
func (r Registration) resolveIcons() (light, dark iconAsset) {
	light, dark = r.icons.light, r.icons.dark
	if r.binding != nil && r.binding.cli != nil && r.binding.cli.Icon != nil {
		icon := newIconAsset(r.binding.cli.Icon, "image/png")
		return icon, icon
	}
	if r.binding == nil || r.binding.pkg.Directory == "" {
		return light, dark
	}
	root, err := os.OpenRoot(r.binding.pkg.Directory)
	if err != nil {
		return light, dark
	}
	defer root.Close()
	if icon := r.icons.png.read(root, "icon.png"); icon.data != nil {
		light, dark = icon, icon
	}
	if icon := r.icons.darkPNG.read(root, "icon-dark.png"); icon.data != nil {
		dark = icon
	}
	return light, dark
}

// Keep just the last validation per file, including failures. File size and
// mtime alone cannot identify an in-place replacement.
type pngValidation struct {
	mu    sync.Mutex
	sum   [sha256.Size]byte
	valid bool
}

func (v *pngValidation) read(root *os.Root, name string) iconAsset {
	data := readPackagePNG(root, name)
	if data == nil {
		return iconAsset{}
	}
	sum := sha256.Sum256(data)
	v.mu.Lock()
	defer v.mu.Unlock()
	if sum != v.sum {
		v.sum, v.valid = sum, manifest.ValidPNG(data)
	}
	if !v.valid {
		return iconAsset{}
	}
	return iconAsset{data: data, mediaType: "image/png", version: hex.EncodeToString(sum[:6])}
}

func readPackagePNG(root *os.Root, name string) []byte {
	const limit = 512 << 10
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil
	}
	file, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return nil
	}
	return data
}
