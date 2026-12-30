package skins

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

type SaveResult struct {
	Installed      string     `json:"installed"`
	DuplicateIcons [][]string `json:"duplicate_icons,omitempty"`
}

// Bound the error response independently of the number and size of invalid
// keys. Count every problem even after the display budget is exhausted.
type iconErrors struct {
	count int
	lines []string
	size  int
}

func (e *iconErrors) add(key, format string, args ...any) {
	e.count++
	if e.size >= 8192 {
		return
	}
	line := fmt.Sprintf("%.96q  %.240s", key, fmt.Sprintf(format, args...))
	e.lines = append(e.lines, line)
	e.size += len(line) + 1
}

func (e *iconErrors) err() error {
	if e.count == 0 {
		return nil
	}
	suffix := ""
	if e.count > len(e.lines) {
		suffix = fmt.Sprintf("，仅列出前 %d 处", len(e.lines))
	}
	return fmt.Errorf("图标校验共发现 %d 处错误%s\n%s", e.count, suffix, strings.Join(e.lines, "\n"))
}

// Visit members in source order. Unmarshalling into a map first would silently
// replace repeated icon keys, including keys written with JSON escapes.
func objectMembers(raw []byte, visit func(string, json.RawMessage)) error {
	if !utf8.Valid(raw) {
		return errors.New("需要有效的 UTF-8 文本")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errors.New("需要 JSON 对象")
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		var value json.RawMessage
		if err = d.Decode(&value); err != nil {
			return err
		}
		visit(key.(string), value)
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw[d.InputOffset():])) != 0 {
		return errors.New("对象后有多余内容")
	}
	return nil
}

// Expand only the captured draft. The package reader and clients continue
// to consume the same manifest and individual SVG assets.
func parseDraft(id string, files map[string][]byte) (*Package, error) {
	rules, err := schema()
	if err != nil {
		return nil, err
	}
	known := rules.Schema().Properties["icons"].PropertyNames.Enum
	issues := &iconErrors{}
	if _, ok := files["manifest.json"]; !ok {
		return nil, errors.New("缺少 manifest.json")
	}
	manifest := map[string]json.RawMessage{}
	err = objectMembers(files["manifest.json"], func(key string, value json.RawMessage) {
		if _, exists := manifest[key]; exists && key == "icons" {
			issues.add(key, "manifest.json 重复字段")
		}
		manifest[key] = value
	})
	if err != nil {
		return nil, fmt.Errorf("manifest.json 格式错误: %w", err)
	}
	paths := map[string]string{}
	seen := map[string]string{}
	for _, source := range []string{"manifest.json", "icons.json"} {
		inline := source == "icons.json"
		raw, ok := manifest["icons"]
		if inline {
			raw, ok = files[source]
		}
		if !ok {
			continue
		}
		err := objectMembers(raw, func(key string, value json.RawMessage) {
			if prior, dup := seen[key]; dup {
				if prior == source {
					issues.add(key, "%s 中的键重复", source)
				} else {
					issues.add(key, "%s 和 %s 重复提供", prior, source)
				}
				return
			}
			seen[key] = source
			if !slices.Contains(known, any(key)) {
				issues.add(key, "%s 未知图标键", source)
				return
			}
			file := "icons/" + key + ".svg"
			var text *string
			if json.Unmarshal(value, &text) != nil || text == nil {
				issues.add(key, "%s 的值必须是字符串", source)
				return
			}
			if inline {
				if _, exists := files[file]; exists {
					issues.add(key, "icons.json 与 %s 重复提供", file)
					return
				}
				files[file] = []byte(*text)
			} else if *text != file {
				issues.add(key, "manifest.json 路径应为 %s", file)
				return
			}
			paths[key] = file
		})
		if err != nil {
			return nil, fmt.Errorf("%s 图标格式错误: %w", source, err)
		}
	}
	_, inline := files["icons.json"]
	if inline || issues.count > 0 {
		delete(files, "icons.json")
		manifest["icons"], err = json.Marshal(paths)
		if err != nil {
			return nil, err
		}
		files["manifest.json"], err = json.Marshal(manifest)
		if err != nil {
			return nil, err
		}
		total := 0
		for _, data := range files {
			total += len(data)
		}
		if total > maxPackage {
			return nil, errors.New("展开图标后的皮肤包超过 4 MiB")
		}
	}
	return parse(id, "instance", fingerprint(files), files, issues)
}

// Compare the rendered templates so formatting and comments in the source
// cannot hide identical artwork. The groups are advisory, including synonyms.
func (p *Package) duplicateIcons() [][]string {
	byImage := map[[sha256.Size]byte][]string{}
	for _, key := range slices.Sorted(maps.Keys(p.Icons)) {
		hash := sha256.Sum256(p.assets["icons/"+key+".png"].Data)
		byImage[hash] = append(byImage[hash], key)
	}
	var groups [][]string
	for _, keys := range byImage {
		if len(keys) > 1 {
			groups = append(groups, keys)
		}
	}
	slices.SortFunc(groups, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	return groups
}
