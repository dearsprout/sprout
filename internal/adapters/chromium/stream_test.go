package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestScreencastKeepsCDPSessionOwnership(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	e := &engine{slot: make(chan struct{}, 1), closed: make(chan struct{})}
	e.documents = newDocumentGuard(&e.pipe)
	e.documents.setSession("first")
	peer, replies := startTestProtocol(t, &e.pipe, e.handleCDPFrame)

	reply := func(cmd command, result any) {
		sendCDPFrame(t, replies, map[string]any{"id": cmd.ID, "result": result})
	}
	start := func(session string) (context.CancelFunc, <-chan error, <-chan browsercontract.LiveFrame) {
		t.Helper()
		streamCtx, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		done := make(chan error, 1)
		frames := make(chan browsercontract.LiveFrame, 4)
		go func() {
			done <- e.StreamFrames(streamCtx, func(f browsercontract.LiveFrame) { frames <- f })
		}()
		tree := receiveCDPCommand(t, peer)
		if tree.Method != "Page.getFrameTree" || tree.Session != session {
			t.Fatalf("frame tree command: %+v", tree)
		}
		reply(tree, map[string]any{"frameTree": map[string]any{"frame": frameInfo{ID: session, URL: "about:blank"}}})
		return stop, done, frames
	}
	wantCommand := func(cmd command, method, session string) {
		t.Helper()
		if cmd.ID == 0 || cmd.Method != method || cmd.Session != session {
			t.Fatalf("command = %+v, want %s on %s", cmd, method, session)
		}
	}
	jpegData := func(fill color.Color) []byte {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, browsercontract.DefaultViewportWidth, browsercontract.DefaultViewportHeight))
		img.Set(0, 0, fill)
		var body bytes.Buffer
		if err := jpeg.Encode(&body, img, nil); err != nil {
			t.Fatal(err)
		}
		return body.Bytes()
	}
	stale, fresh := jpegData(color.Black), jpegData(color.White)
	emit := func(session string, castID int, captureTime time.Time, body []byte) {
		t.Helper()
		sendCDPFrame(t, replies, map[string]any{
			"method": "Page.screencastFrame", "sessionId": session, "params": map[string]any{
				"sessionId": castID, "data": base64.StdEncoding.EncodeToString(body),
				"metadata": map[string]float64{"timestamp": float64(captureTime.UnixNano()) / float64(time.Second)},
			},
		})
		ack := receiveCDPCommand(t, peer)
		wantCommand(ack, "Page.screencastFrameAck", session)
		params, ok := ack.Params.(map[string]any)
		if !ok || params["sessionId"] != float64(castID) {
			t.Fatalf("ACK params: %v", ack.Params)
		}
		reply(ack, nil)
	}
	wantFrame := func(frames <-chan browsercontract.LiveFrame, body []byte) {
		t.Helper()
		select {
		case actual := <-frames:
			if !bytes.Equal(actual.JPEG, body) {
				t.Fatal("the viewer received a frame from a different capture")
			}
		case <-ctx.Done():
			t.Fatal("the viewer did not receive its frame")
		}
	}
	wantStop := func(done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("screencast finished with %v", err)
			}
		case <-ctx.Done():
			t.Fatal("screencast did not finish")
		}
	}

	_, firstDone, firstFrames := start("first")
	firstStart := receiveCDPCommand(t, peer)
	wantCommand(firstStart, "Page.startScreencast", "first")
	reply(firstStart, nil)
	emit("first", 1, time.Now(), stale)
	wantFrame(firstFrames, stale)

	release, err := e.enter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.documents.setSession("second")
	release()
	stopSecond, secondDone, secondFrames := start("second")
	firstStop, secondStart := receiveCDPCommand(t, peer), receiveCDPCommand(t, peer)
	if firstStop.Method == "Page.startScreencast" {
		firstStop, secondStart = secondStart, firstStop
	}
	wantCommand(firstStop, "Page.stopScreencast", "first")
	wantCommand(secondStart, "Page.startScreencast", "second")
	reply(secondStart, nil)

	emit("first", 1, time.Now(), stale)
	emit("second", 1, time.Now(), fresh)
	wantFrame(secondFrames, fresh)
	reply(firstStop, nil)
	wantStop(firstDone)
	emit("second", 1, time.Now(), fresh)
	wantFrame(secondFrames, fresh)
	if len(firstFrames) != 0 {
		t.Fatal("the retired viewer received another frame")
	}

	oldCaptureTime := time.Now()
	stopSecond()
	secondStop := receiveCDPCommand(t, peer)
	wantCommand(secondStop, "Page.stopScreencast", "second")
	_, duplicateDone, _ := start("second")
	if err := <-duplicateDone; !errors.Is(err, browsercontract.ErrBusy) {
		t.Fatalf("start while the same session is stopping: %v", err)
	}
	reply(secondStop, nil)
	wantStop(secondDone)
	stopRestart, restartedDone, restartedFrames := start("second")
	restart := receiveCDPCommand(t, peer)
	wantCommand(restart, "Page.startScreencast", "second")
	reply(restart, nil)
	// An old image can finish encoding with the second CDP cast ID.
	emit("second", 2, oldCaptureTime, stale)
	emit("second", 2, time.Now(), fresh)
	wantFrame(restartedFrames, fresh)
	stopRestart()
	restartStop := receiveCDPCommand(t, peer)
	wantCommand(restartStop, "Page.stopScreencast", "second")
	reply(restartStop, nil)
	wantStop(restartedDone)
}

func TestChromiumLiveScreencast(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><title>Live fixture</title>
			<body style="margin:0;height:2400px;background:linear-gradient(red,blue)">
			<div id="box" style="width:100px;height:100px;background:green;position:fixed"></div>`)
	}))
	defer site.Close()
	launcher := New(Config{Executable: executable})
	launcher.testHosts = map[string]string{"screencast.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	e, err := launcher.launch(ctx, newProxyScope())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const address = "http://screencast.test/"
	if _, err := e.Navigate(ctx, address); err != nil {
		t.Fatal(err)
	}
	frames := make(chan browsercontract.LiveFrame, 1)
	start := func() (context.CancelFunc, <-chan error) {
		streamContext, stop := context.WithCancel(ctx)
		finished := make(chan error, 1)
		go func() {
			finished <- e.StreamFrames(streamContext, func(frame browsercontract.LiveFrame) {
				select {
				case <-frames:
				default:
				}
				frames <- frame
			})
		}()
		return stop, finished
	}
	validate := func(frame browsercontract.LiveFrame) error {
		release, err := e.enter(ctx)
		if err != nil {
			return err
		}
		defer release()
		_, err = e.validateLiveFrame(ctx, frame)
		return err
	}
	readFrame := func(finished <-chan error, match func(browsercontract.LiveFrame) bool) browsercontract.LiveFrame {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case frame := <-frames:
				config, err := jpeg.DecodeConfig(bytes.NewReader(frame.JPEG))
				if err != nil || config.Width != frame.Width || config.Height != frame.Height ||
					frame.Width != browsercontract.DefaultViewportWidth || frame.Height != browsercontract.DefaultViewportHeight {
					t.Fatalf("invalid JPEG frame %dx%d: %v", frame.Width, frame.Height, err)
				}
				if match(frame) {
					return frame
				}
			case err := <-finished:
				t.Fatalf("stream stopped before a frame arrived: %v", err)
			case <-timer.C:
				t.Fatal("no matching screencast frame")
			}
		}
	}
	modifyPage := func(script string) {
		t.Helper()
		release, err := e.enter(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if err := e.pageCommand(ctx, "Runtime.evaluate", map[string]any{"expression": script}, nil); err != nil {
			t.Fatal(err)
		}
	}
	valid := func(frame browsercontract.LiveFrame) bool { return validate(frame) == nil }
	stop, finished := start()
	defer stop()
	first := readFrame(finished, valid)
	modifyPage(`window.frameTimer = setInterval(() => {
		const style = document.querySelector('#box').style;
		style.background = style.background === 'green' ? 'yellow' : 'green';
	}, 70)`)
	// Chrome sends only a small number of frames without ACKs.
	for last, count := first, 0; count < 5; count++ {
		last = readFrame(finished, func(frame browsercontract.LiveFrame) bool {
			return !bytes.Equal(frame.JPEG, last.JPEG)
		})
	}
	modifyPage(`history.pushState({}, '', '#new'); history.replaceState({}, '', '/')`)
	if err := validate(first); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("frame preceding same-document changes: %v", err)
	}
	modifyPage(`scrollTo(0, 450)`)
	scrolled := readFrame(finished, valid)
	modifyPage(`scrollTo(0, 0); clearInterval(window.frameTimer)`)
	if err := validate(scrolled); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("frame preceding scroll: %v", err)
	}
	if page, err := e.Navigate(ctx, address+"second"); err != nil || page.Title != "Live fixture" {
		t.Fatalf("navigate while streaming: %s, %v", page.Title, err)
	}
	if err := validate(first); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("frame from prior root document: %v", err)
	}
	readFrame(finished, valid)
	awaitStop := func(finished <-chan error, want error) {
		t.Helper()
		select {
		case err := <-finished:
			if !errors.Is(err, want) {
				t.Fatalf("stream termination = %v, want %v", err, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("screencast did not terminate")
		}
	}
	stop()
	awaitStop(finished, context.Canceled)
	if page, err := e.Inspect(ctx); err != nil || page.Title != "Live fixture" {
		t.Fatalf("inspect after stopping stream: %s, %v", page.Title, err)
	}
	stopAgain, restarted := start()
	defer stopAgain()
	readFrame(restarted, valid)
	e.Close()
	awaitStop(restarted, browsercontract.ErrUnavailable)
}
