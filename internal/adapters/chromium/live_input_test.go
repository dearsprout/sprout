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
	"strings"
	"testing"
	"time"
)

func TestChromiumLiveInput(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>Live input</title>
			<body style="margin:0; min-height:1800px">
			<input id="notes" style="position:absolute;left:10px;top:10px;width:300px;height:30px"
				onkeydown="if(event.key==='Enter') setTimeout(()=>document.title='Entered',50)">
			<input id="secret" type="password" value="fixture-secret" style="position:absolute;left:10px;top:50px;width:200px;height:30px">
			<label style="position:absolute;left:10px;top:95px">一次性验证码 <input id="challenge" value="fixture-otp"></label>
			<p id="public-text" style="position:absolute;left:10px;top:135px;margin:0;font:18px monospace">alpha <b>beta</b> gamma</p>
			<p id="private-text" data-sensitive style="position:absolute;left:10px;top:165px;margin:0">hidden-purpose fixture</p>
			<iframe sandbox style="position:absolute;left:10px;top:195px;width:200px;height:80px"
				srcdoc="&lt;input value='fixture-frame'&gt;"></iframe>
			</body>`)
	}))
	defer site.Close()
	launcher := New(Config{Executable: executable})
	launcher.testHosts = map[string]string{"live-input.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	b, err := launcher.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	e := b.(*engine)
	const url = "http://live-input.test/"
	if _, err := e.Navigate(ctx, url); err != nil {
		t.Fatal(err)
	}
	frames := make(chan browsercontract.LiveFrame, 8)
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	finished := make(chan error, 1)
	go func() {
		finished <- e.StreamFrames(streamCtx, func(frame browsercontract.LiveFrame) {
			select {
			case frames <- frame:
			default:
			}
		})
	}()
	var frame browsercontract.LiveFrame
	for frame.Anchor == "" {
		select {
		case frame = <-frames:
		case err := <-finished:
			t.Fatalf("stream stopped: %v", err)
		case <-ctx.Done():
			t.Fatal("no interactive frame arrived")
		}
	}
	apply := func(input browsercontract.LiveInput, want error) browsercontract.LiveInputResult {
		t.Helper()
		result, err := e.ApplyLiveInput(ctx, frame, input)
		if !errors.Is(err, want) {
			t.Fatalf("%s = %v, want %v", input.Kind, err, want)
		}
		return result
	}
	read := func(script string, result any) {
		t.Helper()
		f, err := e.topFrame(ctx)
		if err == nil {
			err = e.evaluateLiveDocument(ctx, f, script, result)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var value string
	apply(browsercontract.LiveInput{Kind: "clipboard_paste", Text: "没有焦点"}, browsercontract.ErrBlocked)
	if copy := apply(browsercontract.LiveInput{Kind: "clipboard_copy"}, nil); copy.ClipboardText != nil {
		t.Fatalf("empty selection returned text: %+v", copy)
	}
	apply(browsercontract.LiveInput{Kind: "key", Key: "Ctrl+L"}, browsercontract.ErrInvalid)
	apply(browsercontract.LiveInput{Kind: "pointer_click", X: 35, Y: 62}, browsercontract.ErrBlocked)
	clicked := apply(browsercontract.LiveInput{Kind: "pointer_click", X: 35, Y: 21}, nil)
	if clicked.Page.Title != "Live input" || clicked.Page.URL != url || len(clicked.Page.Elements) != 0 {
		t.Fatalf("live input metadata = %+v", clicked.Page)
	}
	apply(browsercontract.LiveInput{Kind: "insert_text", Text: "你好"}, nil)
	apply(browsercontract.LiveInput{Kind: "key", Key: "Backspace"}, nil)
	apply(browsercontract.LiveInput{Kind: "clipboard_paste", Text: " Sprout"}, nil)
	read(`document.querySelector("#notes").value`, &value)
	if value != "你 Sprout" {
		t.Fatalf("committed input = %q", value)
	}
	entered := apply(browsercontract.LiveInput{Kind: "key", Key: "Enter"}, nil)
	if entered.Page.Title != "Entered" || entered.Page.Text != "" || len(entered.Page.Elements) != 0 {
		t.Fatalf("live Enter metadata = %+v", entered.Page)
	}
	var selected bool
	read(`(() => {document.querySelector("#notes").setSelectionRange(0, 1); return true})()`, &selected)
	copy := apply(browsercontract.LiveInput{Kind: "clipboard_copy"}, nil)
	if copy.ClipboardText == nil || *copy.ClipboardText != "你" || copy.Page.URL != "" {
		t.Fatalf("input selection = %+v", copy)
	}
	for _, id := range []string{"secret", "challenge"} {
		read(`(() => {const field = document.getElementById("`+id+`"); field.focus(); field.select(); return true})()`, &selected)
		apply(browsercontract.LiveInput{Kind: "clipboard_copy"}, browsercontract.ErrBlocked)
		apply(browsercontract.LiveInput{Kind: "clipboard_paste", Text: "should not be written"}, browsercontract.ErrBlocked)
	}
	apply(browsercontract.LiveInput{Kind: "pointer_drag", X: 11, Y: 144, ToX: 114, ToY: 144}, nil)
	copy = apply(browsercontract.LiveInput{Kind: "clipboard_copy"}, nil)
	if copy.ClipboardText == nil || *copy.ClipboardText != "alpha beta" {
		read(`document.getSelection().toString()`, &value)
		t.Fatalf("drag selection = %q, copy = %+v", value, copy)
	}
	read(`(() => { const range = document.createRange(); range.selectNodeContents(document.querySelector("#private-text"));
		window.getSelection().removeAllRanges(); window.getSelection().addRange(range); return true })()`, &selected)
	apply(browsercontract.LiveInput{Kind: "clipboard_copy"}, browsercontract.ErrBlocked)
	read(`(() => {document.querySelector("iframe").focus(); return true})()`, &selected)
	apply(browsercontract.LiveInput{Kind: "clipboard_copy"}, browsercontract.ErrBlocked)
	apply(browsercontract.LiveInput{Kind: "clipboard_paste", Text: "should not be written"}, browsercontract.ErrBlocked)
	apply(browsercontract.LiveInput{Kind: "scroll", X: 600, Y: 400, DeltaY: 400}, nil)
	for scroll := 0; scroll == 0; {
		read(`Math.round(scrollY)`, &scroll)
		if err := pause(ctx, 15*time.Millisecond); err != nil {
			t.Fatalf("scroll did not reach the live document: %v", err)
		}
	}
	apply(browsercontract.LiveInput{Kind: "pointer_click", X: 35, Y: 21}, browsercontract.ErrStale)
	if _, err := e.Navigate(ctx, url+"next"); err != nil {
		t.Fatal(err)
	}
	apply(browsercontract.LiveInput{Kind: "pointer_click", X: 35, Y: 21}, browsercontract.ErrStale)
	stop()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("stream stop = %v", err)
	}
}
