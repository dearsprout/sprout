package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestChromiumBoundFocus(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><title>Focused input</title>
		<style>
		body {margin:0}
		input, textarea, label, .clip {position:absolute;box-sizing:border-box}
		#normal {left:10.5px;top:10.5px;width:200px;height:32px}
		#second {left:10px;top:55px;width:200px;height:32px}
		label {left:215px;top:15px;width:55px;height:20px}
		#secret, #readonly, #disabled {top:110px;width:85px;height:32px}
		#secret {left:10px}
		#readonly {left:105px}
		#disabled {left:200px}
		.clip {left:10px;top:160px;width:120px;height:36px;overflow:auto}
		.clip input {left:0;top:16px;width:185px;height:40px}
		</style>
		<input id="normal" inputmode="search" enterkeyhint="search"><label for="normal">Search</label>
		<textarea id="second"></textarea>
		<input id="secret" type="password"><input id="readonly" readonly><input id="disabled" disabled>
		<div class="clip"><input id="clipped"></div>
		<script>
		const normal = document.querySelector("#normal"), second = document.querySelector("#second");
		normal.addEventListener("beforeinput", event => {
			if (event.data === "change field") second.focus();
		});
		normal.addEventListener("input", () => document.body.dataset.changed = "true");
		</script>`)
	}))
	defer site.Close()
	launcher := New(Config{Executable: executable})
	launcher.testHosts = map[string]string{"focused-input.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	opened, err := launcher.Launch(ctx)
	liveCheck(t, err)
	e := opened.(*engine)
	defer e.Close()
	_, err = e.Navigate(ctx, "http://focused-input.test/")
	liveCheck(t, err)

	frames := make(chan browsercontract.LiveFrame, 1)
	finished := make(chan error, 1)
	streamCtx, stop := context.WithCancel(ctx)
	go func() {
		finished <- e.StreamFrames(streamCtx, func(frame browsercontract.LiveFrame) {
			if frame.Anchor == "" {
				return
			}
			select {
			case frames <- frame:
			default:
			}
		})
	}()
	defer func() {
		stop()
		<-finished
	}()
	var frame browsercontract.LiveFrame
	select {
	case frame = <-frames:
	case <-ctx.Done():
		t.Fatal("no interactive frame")
	}
	view, err := e.InspectLiveFocus(ctx, frame, "")
	liveCheck(t, err)
	hits := func(x, y int) bool {
		return slices.ContainsFunc(view.Editables, func(r browsercontract.EditableRect) bool {
			return x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height
		})
	}
	for _, point := range [][2]int{{11, 11}, {210, 42}, {230, 20}, {15, 75}, {25, 178}} {
		if !hits(point[0], point[1]) {
			t.Errorf("missing editable hint at %v: %+v", point, view)
		}
	}
	for _, point := range [][2]int{{10, 11}, {211, 42}, {22, 120}, {120, 120}, {215, 120}, {140, 180}, {25, 198}} {
		if hits(point[0], point[1]) {
			t.Errorf("unexpected editable hint at %v: %+v", point, view)
		}
	}
	apply := func(input browsercontract.LiveInput, want error) browsercontract.LiveInputResult {
		t.Helper()
		input.FocusedInput = true
		result, err := e.ApplyLiveInput(ctx, frame, input)
		if !errors.Is(err, want) {
			t.Fatalf("%s/%s: %v, want %v", input.Kind, input.Key, err, want)
		}
		return result
	}
	click := func(x, y int) *browsercontract.LiveFocus {
		return apply(browsercontract.LiveInput{Kind: "pointer_click", X: x, Y: y}, nil).Focus
	}
	focus := click(230, 20)
	if focus == nil || focus.InputMode != "search" || focus.EnterKeyHint != "search" {
		t.Fatalf("label click focus = %+v", focus)
	}
	apply(browsercontract.LiveInput{Kind: "insert_text", FocusID: focus.ID, Text: "你好👩‍💻"}, nil)
	apply(browsercontract.LiveInput{Kind: "key", Key: "Backspace", FocusID: focus.ID}, nil)
	apply(browsercontract.LiveInput{Kind: "insert_text", FocusID: focus.ID, Text: "change field"}, browsercontract.ErrStaleFocus)
	view, err = e.InspectLiveFocus(ctx, frame, focus.ID)
	liveCheck(t, err)
	if view.Active {
		t.Fatal("old token was active after focus moved")
	}
	apply(browsercontract.LiveInput{Kind: "clipboard_paste", FocusID: focus.ID, Text: "wrong field"}, browsercontract.ErrStaleFocus)
	second := click(15, 75)
	if second == nil || second.ID == focus.ID {
		t.Fatalf("textarea focus = %+v", second)
	}
	apply(browsercontract.LiveInput{Kind: "insert_text", FocusID: second.ID, Text: "第二行"}, nil)
	apply(browsercontract.LiveInput{Kind: "key", Key: "Enter", FocusID: second.ID}, nil)
	var fields []string
	doc, err := e.topFrame(ctx)
	liveCheck(t, err)
	liveCheck(t, e.evaluateLiveDocument(ctx, doc,
		`[document.querySelector("#normal").value, document.querySelector("#second").value, document.body.dataset.changed]`, &fields))
	if !slices.Equal(fields, []string{"你好", "第二行\n", "true"}) {
		t.Fatalf("fixture fields = %q", fields)
	}
	if focus := click(400, 210); focus != nil {
		t.Fatalf("blank click minted focus: %+v", focus)
	}
}
