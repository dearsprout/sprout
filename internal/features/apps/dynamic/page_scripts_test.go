package dynamic

import (
	"errors"
	"strings"
	"testing"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestPageScripts(t *testing.T) {
	for _, tt := range []struct{ name, page, want string }{
		{"no execution", `<script>throw new Error("no execution"); for(;;){}</script>`, ""},
		{"classic", `<script type="text/javascript">document.addEventListener("submit",async e => {await action("record_round", {});});</script>`, ""},
		{"module", `<SCRIPT TYPE="MoDuLe">export const total = await query();</SCRIPT>`, ""},
		{"module import", `<script type="module">import {a} from "./missing.js"; await a()</script>`, ""},
		{"module error", `<script type="module">import "./missing.js"; const = 0</script>`, "script #1 (module) line 1, column "},
		{"types", `<!--<script>?</script>--><script type="application/json">non-JS</script><script src="ignored.js">?</script><script type="importmap">{"imports":{}}</script>`, ""},
		{"importmap error", "<script type=importmap>{\n   !}</script>", "script #1 (importmap) line 2, column 4:"},
		{"empty importmap", "<script type=importmap></script>", "script #1 (importmap) line 1, column 1:"},
		{"classic await", "<script>await query();</script>", "script #1 (classic) line 1, column 1: SyntaxError: await"},
		{"submit handler", `<script type="application/json">{}</script><script>let ok = 1;</script><script>
$("round-form").addEventListener("submit", (e) => {
    await action("record_round", {});
});</script>`, "script #3 (classic) line 3, column 5: SyntaxError: await requires an async function"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePageScripts(t.Context(), tt.page)
			if tt.want == "" && err != nil || tt.want != "" && (!errors.Is(err, recorderr.ErrInvalid) || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("validation = %v, want %q", err, tt.want)
			}
		})
	}
}
