package skins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dearsprout/sprout/extensions"
)

const testSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><g><path d="M4 12 L20 12"/></g></svg>`
const testManifest = `{"schema":1,"id":"paper","name":"纸间","version":"1","icons":{"tab.chat":"icons/tab.chat.svg"},"bubble":{"light":{"text":"#000000","fill":"#ffffff","gradient":{"angle":135,"stops":[{"color":"#FFFFFF","at":0},{"color":"#DDDDDD","at":1}]},"image":"bubble/light.png","insets":[1,2,3,4]},"dark":{"text":"#ffffff","fill":"#000000"}}}`

func testImage(t *testing.T, w int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, 4))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSkinIconsMatchGlyph(t *testing.T) {
	var s struct {
		Properties struct {
			Icons struct{ PropertyNames struct{ Enum []string } }
		}
	}
	if err := json.Unmarshal(extensions.SkinSchema, &s); err != nil {
		t.Fatal(err)
	}
	keys := s.Properties.Icons.PropertyNames.Enum
	slices.Sort(keys)
	if len(keys) != 136 {
		t.Fatal(len(keys))
	}
	web, err := os.ReadFile("../../../webui/src/components/ui/glyph-paths.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if !bytes.Contains(web, []byte("\n  \""+key+"\": {")) {
			t.Errorf("no Web drawing for %q", key)
		}
	}
	swift, err := os.ReadFile("../../../clients/ios/Sprout/Design/Glyph.swift")
	if err == nil {
		var client []string
		for _, m := range regexp.MustCompile(`case\s+\w+\s*=\s*"sprout\.([^"]+)"`).FindAllSubmatch(swift, -1) {
			client = append(client, string(m[1]))
		}
		slices.Sort(client)
		if !slices.Equal(client, keys) {
			t.Fatalf("Glyph.swift %q, schema %q", client, keys)
		}
	} else if !os.IsNotExist(err) { // The public repository has no iOS sources.
		t.Fatal(err)
	}
	// The design guide lists every key a skin author may draw.
	guide, err := os.ReadFile("../../../extensions/skills/sprout-skin-design/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := bytes.Cut(guide, []byte("个图标键位\n"))
	table, _, _ = bytes.Cut(table, []byte("\n## "))
	var listed []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([^`]+)` \\|").FindAllSubmatch(table, -1) {
		listed = append(listed, string(m[1]))
	}
	slices.Sort(listed)
	if !slices.Equal(listed, keys) {
		t.Fatalf("skin design guide %q, schema %q", listed, keys)
	}
}

func TestSkinTerms(t *testing.T) {
	parse := func(terms string) (*Package, error) {
		raw := []byte(`{"schema":1,"id":"test","name":"测试","version":"1","terms":` + terms + `}`)
		return Parse("test", "workspace", "digest", map[string][]byte{"manifest.json": raw})
	}
	for _, valid := range []string{
		`{}`, `{"app":"𠀀册 2甲乙","idea":"字","goal":"A1","tracking":"待办","library":"书架","feed":"动态"}`,
		`{"idea":"应用","app":"灵感"}`,
	} {
		p, err := parse(valid)
		if err != nil {
			t.Fatal(valid, err)
		}
		wire, err := json.Marshal(p.Skin)
		if err != nil || bytes.Contains(wire, []byte(`"terms"`)) != (valid != "{}") {
			t.Fatalf("unexpected terms in %s: %v", wire, err)
		}
	}
	for _, tc := range []struct{ input, key, reason string }{
		{`null`, "terms", "对象"}, {`[]`, "terms", "对象"},
		{`{"apps":"小册"}`, "apps", "未知"}, {`{"App":"小册"}`, "App", "未知"},
		{`{"goal":null}`, "goal", "字符串"}, {`{"feed":2}`, "feed", "字符串"},
		{`{"app":""}`, "app", "1 到 6"}, {`{"goal":"一二三四五六七"}`, "goal", "1 到 6"},
		{`{"idea":" 纸"}`, "idea", "首尾"}, {`{"library":"书架　"}`, "library", "首尾"},
		{`{"idea":"字\n条"}`, "idea", "只能含"}, {`{"idea":"字\t条"}`, "idea", "只能含"},
		{`{"feed":"小\u0000报"}`, "feed", "只能含"}, {`{"feed":"小\u200b报"}`, "feed", "只能含"},
		{`{"app":"小👀"}`, "app", "只能含"}, {`{"app":"小」册"}`, "app", "只能含"},
		{`{"app":"小-册"}`, "app", "只能含"}, {`{"goal":"小\u00a0组"}`, "goal", "只能含"},
		{`{"app":"日记","feed":"日记"}`, "app", "feed 的最终名称重复"},
		{`{"app":"灵感"}`, "app", "idea 的最终名称重复"},
		{`{"app":"资源"}`, "app", "library 的最终名称重复"},
		{`{"app":"事项"}`, "app", "tracking 的最终名称重复"},
		{`{"library":"应用"}`, "app", "library 的最终名称重复"},
	} {
		if _, err := parse(tc.input); err == nil || !strings.Contains(err.Error(), tc.key) || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v", tc.input, err)
		}
	}
}

func TestSkinPackage(t *testing.T) {
	files := fstest.MapFS{
		"paper/manifest.json":      {Data: []byte(testManifest)},
		"paper/icons/tab.chat.svg": {Data: []byte(testSVG)},
		"paper/bubble/light.png":   {Data: testImage(t, 4)},
		"paper/other.txt":          {Data: []byte("private")},
	}
	parse := func() (*Package, error) {
		data, fingerprint, err := ReadFiles(files, "paper")
		if err != nil {
			return nil, err
		}
		return Parse("paper", "instance", fingerprint, data)
	}
	p, err := parse()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.assets) != 3 || p.Bubble.Light.Mode != "stretch" || !strings.Contains(p.Bubble.Light.Image, p.Fingerprint) {
		t.Fatal(p)
	}
	raster, err := png.Decode(bytes.NewReader(p.assets["icons/tab.chat.png"].Data))
	if err != nil {
		t.Fatal(err)
	}
	if raster.Bounds() != image.Rect(0, 0, 96, 96) {
		t.Fatal(raster.Bounds())
	}
	for _, y := range []int{0, 43, 45, 48, 51, 53, 95} {
		r, g, b, a := raster.At(48, y).RGBA()
		if r|g|b != 0 || (a != 0) != (y >= 44 && y < 52) {
			t.Fatalf("y=%d: %v", y, raster.At(48, y))
		}
	}
	files["paper/other.txt"].Data = []byte("changed")
	p2, err := parse()
	if err != nil || p2.Fingerprint == p.Fingerprint {
		t.Fatal("stale fingerprint", err)
	}
	for _, tc := range []struct{ from, to, reason string }{
		{"#DDDDDD", "#222222", "gradient.stops[1]"}, {"#ffffff", "#333333", "4.5"},
		{"bubble/light.png", "../light.png", "manifest.json"}, {"tab.chat", "bad.key", "manifest.json"},
		{"tab.chat.svg", "tab.feed.svg", "icons/tab.chat.svg"}, {"dark", "night", "manifest.json"},
		{"#000000", "red", "manifest.json"}, {`"at":0`, `"at":2`, "manifest.json"},
		{`"id":"paper"`, `"id":"other"`, "id"}, {`"schema":1`, `"schema":2`, "manifest.json"},
		{`"schema":1`, `"schema":1,"header":{}`, "manifest.json"},
	} {
		files["paper/manifest.json"].Data = []byte(strings.Replace(testManifest, tc.from, tc.to, 1))
		if _, err := parse(); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s → %s: %v", tc.from, tc.to, err)
		}
	}
	files["paper/manifest.json"].Data = []byte(testManifest)
	for key, data := range map[string][]byte{
		"icons/tab.chat.svg": make([]byte, maxSVG+1), "bubble/light.png": testImage(t, 2049),
		"bubble/other.webp": make([]byte, maxImage+1), "large": make([]byte, maxPackage),
	} {
		old := files["paper/"+key]
		files["paper/"+key] = &fstest.MapFile{Data: data}
		if _, err := parse(); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
		if old != nil {
			files["paper/"+key] = old
		} else {
			delete(files, "paper/"+key)
		}
	}
}

func TestSkinSVGAllowlist(t *testing.T) {
	for _, body := range []string{
		`<script>alert(1)</script>`, `<image href="https://invalid.invalid"/>`, `<use href="#x"/>`,
		`<style>svg{fill:red}</style>`, `<path style="fill:none"/>`, `<g onload="x"/>`, `<g fill="#000"/>`,
		`<path stroke="url(#x)"/>`, `<rect width="1" width="2"/>`, `<x:g xmlns:x="x"/>`, `<g xlink:href="data:x"/>`,
		`<g opacity="NaN"/>`, `<circle r="1e99"/>`, `<foreignObject/>`, `<svg/>`, `<path d="M 1 1 L"/>`,
	} {
		if _, err := render([]byte(fmt.Sprintf(`<svg viewBox="0 0 24 24">%s</svg>`, body))); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
	for _, svg := range []string{`<svg/>`, `<svg viewBox="0 0 1 2"/>`, `<svg viewBox="0 0 0 0"/>`, `<!DOCTYPE svg>` + testSVG, `<?xml-stylesheet href="x"?>` + testSVG, testSVG + testSVG} {
		if _, err := render([]byte(svg)); err == nil {
			t.Errorf("accepted %s", svg)
		}
	}
}

func TestDraftIconErrors(t *testing.T) {
	const details = `{"schema":1,"id":"tea","name":"茶","version":"1"`
	const mappings = `,"icons":{"gear":"icons/gear.svg","alarm":"icons/alarm.svg","bad.key":"?","bell":"wrong","gear":"icons/gear.svg"}}`
	files := map[string][]byte{
		"manifest.json":        []byte(details + mappings),
		"icons/gear.svg":       []byte(testSVG),
		"icons/arrow.down.svg": []byte(testSVG),
		"icons.json":           []byte(`{"gear":"x","arrow.down":"x","lock":true,"house":"<svg/>","ho\u0075se":"x","send":"<svg viewBox='0 0 1 1'><script/></svg>","mic":"` + strings.Repeat("x", maxSVG+1) + `","../foo":"x"}`),
	}
	_, err := parseDraft("tea", files)
	if err == nil {
		t.Fatal("accepted invalid icons")
	}
	for _, want := range []string{"gear", "重复", "arrow.down", "bad.key", "未知", "bell", "路径", "alarm", "缺少", "lock", "字符串", "house", "viewBox", "send", "script", "mic", "32 KiB", "../foo", "12 处错误"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s in %v", want, err)
		}
	}
	for _, icons := range []string{"null", "[]", "{}{}", `{"gear":`, `{"gear":null}`, `{"gear":""}`} {
		if _, err := parseDraft("tea", map[string][]byte{"manifest.json": []byte(details + "}"), "icons.json": []byte(icons)}); err == nil {
			t.Error(icons)
		}
	}
	many := map[string]string{}
	for i := range 2000 {
		many[fmt.Sprintf("bad.%d", i)] = "x"
	}
	raw, _ := json.Marshal(many)
	_, err = parseDraft("tea", map[string][]byte{"manifest.json": []byte(details + "}"), "icons.json": raw})
	if err == nil || len(err.Error()) > 9500 || !strings.Contains(err.Error(), "2000 处错误，仅列出前") {
		t.Fatal("error count or budget", err)
	}
}

func TestDraftIconPackageLimit(t *testing.T) {
	manifest := []byte(`{"schema":1,"id":"tea","name":"茶","version":"1"}`)
	icons := []byte(fmt.Sprintf(`{"tab.chat":%q}`, testSVG))
	files := map[string][]byte{"manifest.json": manifest, "icons.json": icons, "other": make([]byte, maxPackage-len(manifest)-len(icons))}
	if _, err := parseDraft("tea", files); err == nil || !strings.Contains(err.Error(), "4 MiB") {
		t.Fatal("expanded package limit", err)
	}
}

func TestDraftMixedIcons(t *testing.T) {
	other := strings.Replace(testSVG, "M4 12", "M4 2", 1)
	icons, _ := json.Marshal(map[string]string{"tab.feed": testSVG + "\n", "alarm": other, "check": other})
	files := map[string][]byte{"manifest.json": []byte(testManifest), "icons.json": icons, "icons/tab.chat.svg": []byte(testSVG), "bubble/light.png": testImage(t, 4)}
	p, err := parseDraft("paper", files)
	if err != nil {
		t.Fatal(err)
	}
	groups, _ := json.Marshal(p.duplicateIcons())
	if string(groups) != `[["alarm","check"],["tab.chat","tab.feed"]]` || len(p.Icons) != 4 {
		t.Fatal(string(groups), p.Icons)
	}
}
