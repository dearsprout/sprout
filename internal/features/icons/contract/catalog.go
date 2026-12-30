// Package contract defines the shared icon names and keyword matching rules.
package contract

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dearsprout/sprout/extensions"
)

type entry struct {
	name     string
	keywords []string
}

// Catalogue order breaks keyword ties. PNGs are checked against these names
// by the serving package, so consumers of names need no image data.
var catalog, byName = loadCatalog()

func loadCatalog() ([]entry, map[string]bool) {
	data, err := extensions.Skills.ReadFile("skills/sprout-app-building/references/app-icons.tsv")
	if err != nil {
		panic(err)
	}
	var list []entry
	index := make(map[string]bool)
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || fields[0] == "" || fields[1] == "" || fields[2] != fields[0]+".png" || index[fields[0]] {
			panic(fmt.Errorf("invalid icon catalogue row %q", line))
		}
		name := fields[0]
		keywords := strings.Fields(strings.ToLower(fields[1]))
		list = append(list, entry{name, append(keywords, strings.ReplaceAll(name, "_", " "))})
		index[name] = true
	}
	if len(list) == 0 {
		panic("empty icon catalogue")
	}
	return list, index
}

func Valid(name string) bool { return byName[name] }

func Names() []string {
	names := make([]string, len(catalog))
	for i, item := range catalog {
		names[i] = item.name
	}
	return names
}

// Match returns the longest keyword match and whether it is specific.
func Match(text string) (string, bool) {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return "", false
	}
	best, score, position := "", 0, 0
	for _, item := range catalog {
		for _, word := range item.keywords {
			at := strings.Index(text, word)
			if at < 0 {
				continue
			}
			// Avoid matching AI in "mail" or "app" in "happy".
			if word[0] < '\x80' && (at > 0 && asciiWord(text[at-1]) || at+len(word) < len(text) && asciiWord(text[at+len(word)])) {
				continue
			}
			n := utf8.RuneCountInString(word)
			switch word {
			case "计划", "清单", "记录", "管理", "跟踪", "追踪", "任务", "进度", "日常", "列表", "项目", "整理":
				n = 1
			}
			if n > score || n == score && at < position {
				best, score, position = item.name, n, at
			}
		}
	}
	return best, score > 1
}

func asciiWord(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' }

// MatchFields prefers a specific title or summary over a generic keyword.
func MatchFields(title, text string) (string, bool) {
	name, specific := Match(title)
	if specific {
		return name, true
	}
	if other, ok := Match(text); ok || name == "" {
		return other, ok
	}
	return name, false
}
