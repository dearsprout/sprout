package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
)

func TestNightlyUserStyleAdditions(t *testing.T) {
	const style = `{"file":"USER.md","section":"## 风格偏好","line":0,"before":"","after":"插图用暖色","source":2}`
	const earlier = `{"file":"USER.md","section":"## 风格偏好","line":0,"before":"","after":"文章用短句","source":1}`
	const general = `{"file":"USER.md","line":0,"before":"","after":"近况更新","source":2}`
	const mixed = style + "," + general + "," + earlier
	const tail = "## 风格偏好\n文章用短句\n插图用暖色\n"
	const create = "## 风格偏好\n插图用暖色\n"
	exact := strings.Repeat("a", 4096-len(create)-1) + "\n"
	for _, tc := range []struct {
		name, before, changes, want string
		accepted, rejected          int
	}{
		{"create once", "原文", mixed, "原文\n近况更新\n" + tail, 3, 0},
		{"create in empty file", "", style, create, 1, 0},
		{"middle", "## 风格偏好\n视频慢切\n\n## 近况\n旧事", mixed, "## 风格偏好\n视频慢切\n文章用短句\n插图用暖色\n\n## 近况\n旧事\n近况更新\n", 3, 0},
		{"last", "近况\n## 风格偏好\n", mixed, "近况\n近况更新\n" + tail, 3, 0},
		{"last with child heading", "## 风格偏好\n### 插图\n暖色\n\n", general, "近况更新\n## 风格偏好\n### 插图\n暖色\n\n", 1, 0},
		{"bad section", "## 近况\n", strings.Replace(style, identitydata.StyleHeading, "## 近况", 1) + "," + general, "## 近况\n近况更新\n", 1, 1},
		{"blank section", "", strings.Replace(style, identitydata.StyleHeading, "", 1), "", 0, 1},
		{"null section", "", strings.Replace(style, `"## 风格偏好"`, "null", 1), "", 0, 1},
		{"bad source", "", strings.Replace(style, `"source":2`, `"source":3`, 1), "", 0, 1},
		{"duplicate", create, style, create, 0, 0},
		{"exact budget", exact, style, exact + create, 1, 0},
		{"heading exceeds budget", "a" + exact, style + "," + general, "a" + exact + "近况更新\n", 1, 1},
		{"existing section exceeds budget", exact + create, earlier, exact + create, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestFiles(t.TempDir())
			if _, err := d.SavePersonaDocument(persona.UserDocument, tc.before, "missing"); err != nil {
				t.Fatal(err)
			}
			msgs := []memorydata.MemoryMessage{{Seq: 1, Role: "user"}, {Seq: 2, Role: "user"}}
			r, err := d.Maintain(t.Context(), Nightly, time.Now(), msgs, func(context.Context, string) (string, error) {
				return fmt.Sprintf(`{"facts":[],"changes":[%s]}`, tc.changes), nil
			})
			if err != nil || r.Changes != tc.accepted || r.Rejected != tc.rejected {
				t.Fatal(r, err)
			}
			got, err := d.ReadPersonaDocument(persona.UserDocument)
			if err != nil || got.Markdown != tc.want {
				t.Fatalf("got %q, want %q, err %v", got.Markdown, tc.want, err)
			}
			if strings.Contains(identitydata.StylePreferences(got.Markdown), "近况更新") {
				t.Fatal("ordinary addition became a style preference")
			}
		})
	}
}
