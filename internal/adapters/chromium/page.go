package chromium

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"strconv"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

const maxInputBytes = 16 << 10
const maxPNGBytes = 4 << 20

type frameInfo struct {
	ID       string `json:"id"`
	Loader   string `json:"loaderId"`
	URL      string `json:"url"`
	Fragment string `json:"urlFragment"`
}

func (e *engine) topFrame(ctx context.Context) (frameInfo, error) {
	var result struct {
		Tree struct {
			Frame frameInfo `json:"frame"`
		} `json:"frameTree"`
	}
	err := e.pageCommand(ctx, "Page.getFrameTree", nil, &result)
	return result.Tree.Frame, err
}

func (e *engine) CurrentURL(ctx context.Context) (string, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	frame, err := e.topFrame(ctx)
	if err != nil {
		return "", err
	}
	if frame.ID == "" || frame.URL == "" {
		return "", browsercontract.ErrUnavailable
	}
	if frame.URL == "chrome-error://chromewebdata/" && e.documents.origin != "" {
		return "", e.checkOrigin(frame.URL)
	}
	return frame.URL + frame.Fragment, nil
}

func (e *engine) Navigate(ctx context.Context, raw string) (browsercontract.Page, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	defer release()
	return e.navigate(ctx, raw)
}

func (e *engine) navigate(ctx context.Context, raw string) (browsercontract.Page, error) {
	if err := e.releaseMouse(ctx); err != nil {
		return browsercontract.Page{}, err
	}
	if err := e.documents.navigationRetryError(raw); err != nil {
		return browsercontract.Page{}, err
	}
	raw = e.documents.navigationTarget(raw)
	if err := e.checkOrigin(raw); err != nil {
		return browsercontract.Page{}, err
	}
	if err := e.network.validateURL(ctx, raw); err != nil {
		return browsercontract.Page{}, err
	}
	e.forgetObservation()
	var result struct {
		Loader   string `json:"loaderId"`
		Error    string `json:"errorText"`
		Download bool   `json:"isDownload"`
	}
	blocked := e.documents.blockedCount.Load()
	err := e.pageCommand(ctx, "Page.navigate", map[string]string{"url": raw}, &result)
	if e.documents.blockedCount.Load() != blocked {
		return browsercontract.Page{}, e.documents.navigationError()
	}
	if err != nil {
		return browsercontract.Page{}, err
	}
	if result.Download {
		return browsercontract.Page{}, browsercontract.ErrBlocked
	}
	if result.Error != "" {
		return browsercontract.Page{}, browsercontract.ErrUnavailable
	}
	return e.inspect(ctx, result.Loader, blocked)
}

func (e *engine) Inspect(ctx context.Context) (browsercontract.Page, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	defer release()
	return e.inspect(ctx, "", e.documents.blockedCount.Load())
}

// ResetReferences invalidates the observation when control changes hands.
func (e *engine) ResetReferences() {
	select {
	case e.slot <- struct{}{}:
		e.forgetObservation()
		e.refPrefix = ""
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = e.releaseMouse(ctx)
		cancel()
		<-e.slot
	case <-e.closed:
	}
}

func (e *engine) forgetObservation() {
	e.refs = nil
	e.manualEpoch++
	e.live.invalidate(e.manualEpoch)
}

func (e *engine) Screenshot(ctx context.Context) ([]byte, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	frame, err := e.topFrame(ctx)
	if err != nil {
		return nil, err
	}
	if err := e.checkDocumentURL(ctx, frame.URL); err != nil {
		return nil, err
	}
	picture, _, err := e.capturePNG(ctx)
	if err != nil {
		return nil, err
	}
	current, err := e.topFrame(ctx)
	if err != nil {
		return nil, err
	}
	if current.ID != frame.ID || current.Loader != frame.Loader {
		return nil, browsercontract.ErrStale
	}
	return picture, nil
}

func (e *engine) capturePNG(ctx context.Context) ([]byte, image.Config, error) {
	size := e.documents.viewport
	width, height := size.Width*size.Scale(), size.Height*size.Scale()
	// Bound the compressed PNG by this surface plus scanline/chunk overhead.
	limit := size.PNGByteLimit()
	data, config, err := e.captureSurface(ctx, width, height, limit)
	if err == nil && (config.Width != width || config.Height != height) {
		return nil, image.Config{}, browsercontract.ErrPreviewUnavailable
	}
	return data, config, err
}

func (e *engine) captureViewport(ctx context.Context, width, height int) ([]byte, image.Config, error) {
	return e.captureSurface(ctx, width, height, maxPNGBytes)
}

func (e *engine) captureSurface(ctx context.Context, width, height, limit int) ([]byte, image.Config, error) {
	var result struct {
		Data []byte `json:"data"`
	}
	params := map[string]any{"format": "png", "fromSurface": true, "captureBeyondViewport": false}
	replyLimit := base64.StdEncoding.EncodedLen(limit) + 4096
	if err := e.pipe.callWithLimit(ctx, "Page.captureScreenshot", e.documents.rootSession(), params, &result, replyLimit); err != nil {
		var rejection *commandRejection
		if errors.As(err, &rejection) {
			// Compositing can fail while the target and its document are
			// still healthy. A closed session must remain terminal.
			frame, checkErr := e.topFrame(ctx)
			if ctx.Err() != nil {
				return nil, image.Config{}, ctx.Err()
			}
			if checkErr == nil && frame.ID != "" && frame.URL != "" {
				return nil, image.Config{}, fmt.Errorf("capture PNG (%d): %w", rejection.code, browsercontract.ErrPreviewUnavailable)
			}
		}
		return nil, image.Config{}, err
	}
	if len(result.Data) > limit {
		return nil, image.Config{}, fmt.Errorf("PNG exceeds capture limit: %w", browsercontract.ErrPreviewUnavailable)
	}
	config, err := png.DecodeConfig(bytes.NewReader(result.Data))
	if err != nil || config.Width > width || config.Height > height {
		return nil, image.Config{}, fmt.Errorf("PNG does not match the viewport: %w", browsercontract.ErrPreviewUnavailable)
	}
	return result.Data, config, nil
}

func (e *engine) inspect(ctx context.Context, loader string, blocked uint64) (browsercontract.Page, error) {
	// A page load can race the frame tree or the creation of an isolated world.
	// Retry only observation; mouse and keyboard input are never replayed.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var validatedURL string
	var revision uint64
	var partialAfter time.Time
	for {
		_, before := e.documents.navigationState()
		f, err := e.topFrame(ctx)
		if e.documents.blockedCount.Load() != blocked {
			return browsercontract.Page{}, e.documents.navigationError()
		}
		if err != nil {
			if err == context.DeadlineExceeded && ctx.Err() != nil {
				break
			}
			return browsercontract.Page{}, err
		}
		if loader != "" && f.Loader != loader {
			validatedURL = ""
		} else {
			if f.URL != validatedURL {
				if err := e.checkDocumentURL(ctx, f.URL); err != nil {
					return browsercontract.Page{}, err
				}
				validatedURL = f.URL
				partialAfter = time.Now().Add(500 * time.Millisecond)
			}
			revision = before
			observed, err := e.observe(ctx, f, time.Now().After(partialAfter))
			if err == context.DeadlineExceeded && ctx.Err() != nil {
				break
			}
			if err == nil && observed.Ready && observed.URL != f.URL {
				err = e.checkDocumentURL(ctx, observed.URL)
			}
			if e.documents.blockedCount.Load() != blocked {
				e.refs = nil
				return browsercontract.Page{}, e.documents.navigationError()
			}
			if err == nil && observed.Ready {
				return e.bindObservation(f, observed)
			}
			if err != nil && !errors.Is(err, errContextChanged) {
				return browsercontract.Page{}, err
			}
		}
		if err := pause(ctx, 50*time.Millisecond); err != nil {
			break
		}
	}
	// Only a matching, checked navigation can leave a usable window. Never
	// substitute the requested URL for a document that hasn't committed.
	pending, current := e.documents.navigationState()
	if e.documents.blockedCount.Load() != blocked {
		return browsercontract.Page{}, e.documents.navigationError()
	}
	if ctx.Err() == context.DeadlineExceeded && loader != "" && validatedURL != "" &&
		pending == nil && current == revision {
		return browsercontract.Page{URL: validatedURL, Loading: true}, ctx.Err()
	}
	return browsercontract.Page{}, ctx.Err()
}

type observation struct {
	browsercontract.Page
	Ready bool `json:"ready"`
	world int
}

func (e *engine) observe(ctx context.Context, f frameInfo, allowPartial bool) (observation, error) {
	var observed observation
	var world struct {
		ID int `json:"executionContextId"`
	}
	if err := e.pageCommand(ctx, "Page.createIsolatedWorld", map[string]any{
		"frameId": f.ID, "worldName": "sprout-observation",
	}, &world); err != nil {
		return observed, errContextChanged
	}
	observed.world = world.ID
	err := e.evaluate(ctx, world.ID, observeScript+"("+strconv.FormatBool(allowPartial)+")", &observed)
	return observed, err
}

func (e *engine) bindObservation(f frameInfo, observed observation) (browsercontract.Page, error) {
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return browsercontract.Page{}, err
	}
	if e.refPrefix == "" || e.loader != f.Loader || e.world != observed.world {
		e.refPrefix = "e" + hex.EncodeToString(nonce) + "-"
	}
	prefix := e.refPrefix
	e.world = observed.world
	e.loader = f.Loader
	e.refs = make(map[string]int, len(observed.Elements))
	for i := range observed.Elements {
		index := observed.Elements[i].Index
		ref := prefix + strconv.Itoa(index)
		observed.Elements[i].Ref = ref
		e.refs[ref] = index
	}
	return observed.Page, nil
}

func (e *engine) checkDocumentURL(ctx context.Context, raw string) error {
	if err := e.checkOrigin(raw); err != nil {
		return err
	}
	if raw == "about:blank" {
		return nil
	}
	return e.network.validateURL(ctx, raw)
}

var errContextChanged = errors.New("Chromium document context changed")

func (e *engine) evaluate(ctx context.Context, world int, script string, dst any) error {
	var result struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if err := e.pageCommand(ctx, "Runtime.evaluate", map[string]any{
		"contextId": world, "expression": script, "returnByValue": true, "silent": true, "awaitPromise": true,
	}, &result); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errContextChanged
	}
	if len(result.Exception) != 0 || len(result.Result.Value) == 0 {
		return errContextChanged
	}
	if err := json.Unmarshal(result.Result.Value, dst); err != nil {
		return fmt.Errorf("%w: decode Chromium observation", browsercontract.ErrUnavailable)
	}
	return nil
}

func pause(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
