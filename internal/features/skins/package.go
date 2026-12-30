// Package skins validates skin packages and publishes immutable client views.
package skins

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"maps"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/dearsprout/sprout/extensions"
	"github.com/google/jsonschema-go/jsonschema"
	"golang.org/x/image/webp"
)

const (
	maxPackage      = 4 << 20
	maxImage        = 512 << 10
	maxSVG          = 32 << 10
	rendererVersion = "oksvg-black-96-v1"
)

type Stop struct {
	Color string  `json:"color"`
	At    float64 `json:"at"`
}
type Gradient struct {
	Angle float64 `json:"angle"`
	Stops []Stop  `json:"stops"`
}
type Paint struct {
	Text     string    `json:"text"`
	Fill     string    `json:"fill"`
	Gradient *Gradient `json:"gradient,omitempty"`
	Image    string    `json:"image,omitempty"`
	Mode     string    `json:"mode,omitempty"`
	Insets   []float64 `json:"insets,omitempty"`
}
type Bubble struct {
	Light Paint `json:"light"`
	Dark  Paint `json:"dark"`
}
type Details struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description,omitempty"`
	Terms       map[string]string `json:"terms,omitempty"`
	Bubble      *Bubble           `json:"bubble,omitempty"`
}
type Icon struct {
	SVG string `json:"svg"`
	PNG string `json:"png"`
}
type Skin struct {
	Details
	Source      string          `json:"source"`
	Fingerprint string          `json:"fingerprint"`
	Icons       map[string]Icon `json:"icons,omitempty"`
}
type Asset struct {
	Type string
	Data []byte
}
type Package struct {
	Skin
	assets map[string]Asset
}

var schema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var s jsonschema.Schema
	if err := json.Unmarshal(extensions.SkinSchema, &s); err != nil {
		return nil, err
	}
	return s.Resolve(nil)
})
var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var errSkinID = errors.New("皮肤 id 须为 1 到 128 个字母、数字、下划线或连字符，以字母或数字开头")

// ReadFiles hashes a bounded snapshot, including unreferenced files. Installation
// writes exactly these bytes and never reopens a draft after validation.
func ReadFiles(root fs.FS, id string) (map[string][]byte, string, error) {
	if !validID.MatchString(id) {
		return nil, "", errSkinID
	}
	files := map[string][]byte{}
	remaining := int64(maxPackage)
	err := fs.WalkDir(root, id, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("无法读取 %s，请检查目录、文件权限和符号链接", name)
		}
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || e.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s 路径无效或含符号链接", name)
		}
		if e.IsDir() {
			return nil
		}
		if !e.Type().IsRegular() || name == id {
			return fmt.Errorf("%s 必须是普通文件，皮肤根目录必须是文件夹", name)
		}
		key := strings.TrimPrefix(name, id+"/")
		f, err := root.Open(name)
		if err != nil {
			return fmt.Errorf("无法打开 %s，请检查权限和符号链接", key)
		}
		defer f.Close()
		limit := remaining
		// Check SVG size with the other icon errors, within the total package budget.
		if ext := path.Ext(key); ext == ".webp" || ext == ".png" {
			limit = min(limit, maxImage)
		}
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return fmt.Errorf("无法读取 %s", key)
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			return fmt.Errorf("皮肤包超过 4 MiB")
		}
		if len(data) > int(limit) {
			return fmt.Errorf("%s 超过 %d KiB", key, limit>>10)
		}
		files[key] = data
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return files, fingerprint(files), nil
}

// Order by path component, like fs.WalkDir, including after draft expansion.
func fingerprint(files map[string][]byte) string {
	h := sha256.New()
	fmt.Fprintln(h, rendererVersion)
	keys := slices.SortedFunc(maps.Keys(files), func(a, b string) int {
		return strings.Compare(strings.ReplaceAll(a, "/", "\x00"), strings.ReplaceAll(b, "/", "\x00"))
	})
	for _, key := range keys {
		data := files[key]
		fmt.Fprintf(h, "%d:%s%d:", len(key), key, len(data))
		h.Write(data)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func Parse(id, source, digest string, files map[string][]byte) (*Package, error) {
	return parse(id, source, digest, files, &iconErrors{})
}

func parse(id, source, digest string, files map[string][]byte, issues *iconErrors) (*Package, error) {
	var manifest struct {
		Details
		Icons map[string]string `json:"icons"`
	}
	data, ok := files["manifest.json"]
	if !ok {
		return nil, fmt.Errorf("缺少 manifest.json")
	}
	rules, err := schema()
	if err != nil {
		return nil, err
	}
	var doc any
	if err = json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("manifest.json 格式错误: %w", err)
	}
	if obj, ok := doc.(map[string]any); ok {
		if raw, present := obj["terms"]; present {
			if err := checkTerms(raw); err != nil {
				return nil, fmt.Errorf("manifest.json 的 %w", err)
			}
		}
	}
	if err = rules.Validate(doc); err != nil {
		return nil, fmt.Errorf("manifest.json 不符合 schema.json: %w", err)
	}
	// Decode exactly the object validated above. Decoding the original bytes
	// into a struct could merge extra fields from repeated JSON members.
	checked, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(checked, &manifest); err != nil {
		return nil, err
	}
	if id != manifest.ID || strings.TrimSpace(manifest.Name) == "" || strings.TrimSpace(manifest.Version) == "" {
		return nil, fmt.Errorf("manifest.json 的 id 必须与目录 %s 相同，name 和 version 不能为空", id)
	}
	p := &Package{Skin: Skin{Details: manifest.Details, Source: source, Fingerprint: digest, Icons: map[string]Icon{}}, assets: map[string]Asset{}}
	prefix := "/api/v1/skins/" + id + "/" + digest + "/"
	if p.Bubble != nil {
		for mode, paint := range map[string]*Paint{"light": &p.Bubble.Light, "dark": &p.Bubble.Dark} {
			if err := checkPaint(paint); err != nil {
				return nil, fmt.Errorf("bubble.%s: %w", mode, err)
			}
			if file := paint.Image; file != "" {
				if !fs.ValidPath(file) || path.Dir(file) != "bubble" || strings.ContainsAny(file, "\\\x00") {
					return nil, fmt.Errorf("bubble.%s.image 路径无效", mode)
				}
				if _, ok := p.assets[file]; !ok {
					asset, err := bubbleImage(file, files[file])
					if err != nil {
						return nil, fmt.Errorf("%s: %w", file, err)
					}
					p.assets[file] = asset
				}
				paint.Image = prefix + "bubble/" + url.PathEscape(path.Base(file))
				if paint.Mode == "" {
					paint.Mode = "stretch"
				}
			}
		}
	}
	checkedIcons := make(map[string]bool, len(manifest.Icons))
	for _, key := range slices.Sorted(maps.Keys(manifest.Icons)) {
		file := manifest.Icons[key]
		if file != "icons/"+key+".svg" {
			issues.add(key, "路径应为 icons/%s.svg", key)
			continue
		}
		checkedIcons[file] = true
		svg := files[file]
		if len(svg) == 0 {
			issues.add(key, "缺少图标 %s 或文件为空", file)
			continue
		}
		template, err := render(svg)
		if err != nil {
			issues.add(key, "%s", err)
			continue
		}
		target := strings.TrimSuffix(file, ".svg") + ".png"
		p.assets[file] = Asset{"image/svg+xml", svg}
		p.assets[target] = Asset{"image/png", template}
		p.Icons[key] = Icon{prefix + file, prefix + target}
	}
	// Unreferenced artwork is private but must still be safe to install.
	for file, raw := range files {
		if _, public := p.assets[file]; public || checkedIcons[file] {
			continue
		}
		switch path.Ext(file) {
		case ".svg":
			if _, _, err := checkedSVG(raw); err != nil {
				issues.add(file, "%s", err)
			}
		case ".png", ".webp":
			if _, err := bubbleImage(file, raw); err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
		}
	}
	if err := issues.err(); err != nil {
		return nil, err
	}
	return p, nil
}

func bubbleImage(file string, data []byte) (Asset, error) {
	config, decode, mime := png.DecodeConfig, png.Decode, "image/png"
	if path.Ext(file) == ".webp" {
		config, decode, mime = webp.DecodeConfig, webp.Decode, "image/webp"
	}
	c, err := config(bytes.NewReader(data))
	if err != nil || c.Width <= 0 || c.Height <= 0 || c.Width > 2048 || c.Height > 2048 {
		return Asset{}, fmt.Errorf("请使用有效的 PNG 或 WebP，边长不超过 2048 像素")
	}
	if _, err = decode(bytes.NewReader(data)); err != nil {
		return Asset{}, fmt.Errorf("图片数据损坏")
	}
	return Asset{mime, data}, nil
}

func checkPaint(p *Paint) error {
	check := func(field, color string) error {
		a, b := luminance(p.Text), luminance(color)
		ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05)
		if ratio < 4.5 {
			return fmt.Errorf("文字 %s 与 %s %s 的对比度 %.3f 低于 4.5", p.Text, field, color, ratio)
		}
		return nil
	}
	if err := check("fill", p.Fill); err != nil {
		return err
	}
	if g := p.Gradient; g != nil {
		for i, stop := range g.Stops {
			if i > 0 && stop.At < g.Stops[i-1].At {
				return fmt.Errorf("gradient.stops 请按 at 从小到大排列")
			}
			if err := check(fmt.Sprintf("gradient.stops[%d]", i), stop.Color); err != nil {
				return err
			}
		}
	}
	return nil
}

func luminance(s string) float64 {
	channel := func(i int) float64 {
		n, _ := strconv.ParseUint(s[i:i+2], 16, 8)
		c := float64(n) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(1) + 0.7152*channel(3) + 0.0722*channel(5)
}
