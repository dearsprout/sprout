package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"image/jpeg"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const maxLiveJPEGBytes = 2 << 20

var _ browsercontract.LiveFrameSource = (*engine)(nil)

type liveScreencast struct {
	acks         chan screencastAck // owned by the CDP reader
	mu           sync.Mutex
	active       *screencast
	captures     map[string]*screencast
	frame        frameInfo
	frameSession string
	navigation   uint64
	generation   uint64
	epoch        uint64
	changedAt    time.Time
}

type screencastAck struct {
	session string
	id      int
}

type screencast struct {
	ctx           context.Context
	cancel        context.CancelFunc
	session       string
	previewOrigin string
	publish       func(browsercontract.LiveFrame)
	startedAt     time.Time
	lastFrame     time.Time
	castID        int
	viewport      browsercontract.Viewport
}

type screencastMetadata struct {
	OffsetTop    float64 `json:"offsetTop"`
	PageScale    float64 `json:"pageScaleFactor"`
	DeviceWidth  float64 `json:"deviceWidth"`
	DeviceHeight float64 `json:"deviceHeight"`
	ScrollX      float64 `json:"scrollOffsetX"`
	ScrollY      float64 `json:"scrollOffsetY"`
	Timestamp    float64 `json:"timestamp"`
}

type liveAnchor struct {
	Manual     manualAnchor
	Navigation uint64
	Generation uint64
}

func (a liveAnchor) fingerprint() (string, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (s *liveScreencast) invalidate(epoch uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch = epoch
	s.changedAt = time.Now()
}

// StreamFrames holds the root page's native screencast for the viewer lifetime.
// After starting the stream, page actions can use the control pipe concurrently.
func (e *engine) StreamFrames(ctx context.Context, publish func(browsercontract.LiveFrame)) (err error) {
	if publish == nil {
		return browsercontract.ErrInvalid
	}
	capture, err := e.startScreencast(ctx, publish)
	if capture == nil {
		return err
	}
	defer func() {
		if stopErr := e.stopScreencast(capture); stopErr != nil && !errors.Is(stopErr, browsercontract.ErrUnavailable) {
			err = errors.Join(err, stopErr)
		}
	}()
	if err != nil {
		return err
	}
	select {
	case <-capture.ctx.Done():
		return capture.ctx.Err()
	case <-e.pipe.done:
		return e.pipe.err()
	}
}

// A returned capture owns its stop even when the start reply fails.
func (e *engine) startScreencast(ctx context.Context, publish func(browsercontract.LiveFrame)) (*screencast, error) {
	startup, cancel := context.WithTimeout(ctx, cdpCommandTimeout)
	defer cancel()
	release, err := e.enter(startup)
	if err != nil {
		return nil, err
	}
	defer release()
	session := e.documents.rootSession()
	if session == "" {
		return nil, browsercontract.ErrUnavailable
	}
	s := &e.live
	s.mu.Lock()
	revision := s.navigation
	s.mu.Unlock()
	root, err := e.topFrame(startup)
	if err != nil {
		return nil, err
	}
	if root.ID == "" {
		return nil, browsercontract.ErrUnavailable
	}
	if root.URL != "about:blank" {
		if err := e.checkDocumentURL(startup, root.URL); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	if s.captures[session] != nil {
		s.mu.Unlock()
		return nil, browsercontract.ErrBusy
	}
	if s.frameSession != session || revision == s.navigation && s.frame != root {
		s.setDocument(session, root)
	}
	if s.active != nil {
		s.active.cancel()
	}
	captureCtx, stop := context.WithCancel(ctx)
	capture := &screencast{
		ctx: captureCtx, cancel: stop, session: session, publish: publish, startedAt: time.Now(),
		previewOrigin: permissions.Origin(root.URL), viewport: e.documents.viewport,
	}
	if s.captures == nil {
		s.captures = make(map[string]*screencast)
	}
	s.captures[session] = capture
	s.active = capture
	s.generation++
	s.mu.Unlock()
	size := capture.viewport
	err = e.pipe.call(startup, "Page.startScreencast", capture.session, map[string]any{
		"format": "jpeg", "quality": 75, "everyNthFrame": 1, "maxWidth": size.Width * size.Scale(), "maxHeight": size.Height * size.Scale(),
	}, nil)
	return capture, err
}

func (e *engine) stopScreencast(capture *screencast) error {
	capture.cancel()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(capture.ctx), 2*time.Second)
	defer cancel()
	// Keep ownership of this session until the stop completes so an old stop
	// cannot race a new capture on the same session.
	err := e.pipe.call(ctx, "Page.stopScreencast", capture.session, nil, nil)
	s := &e.live
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.captures[capture.session] == capture {
		delete(s.captures, capture.session)
	}
	if s.active == capture {
		s.active = nil
	}
	return err
}

func (e *engine) handleCDPFrame(f frame) error {
	// Chrome still needs the ACK when an old capture finishes encoding a frame.
	if f.Method == "Page.screencastFrame" {
		e.ackScreencast(f)
		return nil
	}
	if e.documents.isRootSession(f.Session) {
		switch f.Method {
		case "Page.frameNavigated", "Page.navigatedWithinDocument":
			if err := e.live.updateDocument(f); err != nil {
				return err
			}
		}
	}
	return e.documents.handleFrame(f)
}

func (s *liveScreencast) setDocument(session string, root frameInfo) {
	s.frame = root
	s.frameSession = session
	s.navigation++
	s.changedAt = time.Now()
}

func (s *liveScreencast) updateDocument(f frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Method == "Page.frameNavigated" {
		var event struct {
			Frame struct {
				frameInfo
				Parent string `json:"parentId"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(f.Params, &event); err != nil {
			return err
		}
		if event.Frame.Parent == "" {
			s.setDocument(f.Session, event.Frame.frameInfo)
		}
		return nil
	}
	var event struct {
		FrameID string `json:"frameId"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(f.Params, &event); err != nil {
		return err
	}
	if f.Session == s.frameSession && event.FrameID == s.frame.ID {
		root := s.frame
		var found bool
		root.URL, root.Fragment, found = strings.Cut(event.URL, "#")
		if found {
			root.Fragment = "#" + root.Fragment
		}
		s.setDocument(f.Session, root)
	}
	return nil
}

func (e *engine) ackScreencast(f frame) {
	var event struct {
		SessionID int                `json:"sessionId"`
		Data      string             `json:"data"`
		Metadata  screencastMetadata `json:"metadata"`
	}
	if err := json.Unmarshal(f.Params, &event); err != nil || f.Session == "" || event.SessionID <= 0 {
		slog.Warn("Chromium screencast frame discarded", "reason", "invalid_frame")
		return
	}
	// Never make the sole CDP reader wait for command pipe capacity. Chrome
	// itself limits the number of outstanding frames on each session.
	if e.live.acks == nil {
		e.live.acks = make(chan screencastAck, 16)
		go e.writeScreencastAcks(e.live.acks)
	}
	select {
	case e.live.acks <- screencastAck{f.Session, event.SessionID}:
	default:
		slog.Warn("Chromium screencast ACK skipped", "reason", "queue_full")
	}
	if e.documents.isRootSession(f.Session) {
		e.live.publishFrame(f.Session, event.SessionID, event.Data, event.Metadata)
	}
}

func (e *engine) writeScreencastAcks(acks <-chan screencastAck) {
	for {
		select {
		case <-e.pipe.done:
			return
		case ack := <-acks:
			for {
				_, err := e.pipe.send("Page.screencastFrameAck", ack.session, map[string]int{"sessionId": ack.id})
				// A deadline here guarantees no bytes were written. A partial
				// write or a broken pipe already stopped the protocol.
				if !errors.Is(err, context.DeadlineExceeded) || e.pipe.err() != nil {
					break
				}
				slog.Warn("Chromium screencast ACK delayed", "reason", "write_timeout")
			}
		}
	}
}

func (s *liveScreencast) publishFrame(session string, castID int, data string, metadata screencastMetadata) {
	s.mu.Lock()
	defer s.mu.Unlock()
	capture := s.active
	if capture == nil || capture.session != session || s.frameSession != session || capture.ctx.Err() != nil ||
		len(data) == 0 || len(data) > base64.StdEncoding.EncodedLen(maxLiveJPEGBytes) {
		return
	}
	origin := permissions.Origin(s.frame.URL)
	regularPage := origin != ""
	if !regularPage && s.frame.URL != "about:blank" {
		return
	}
	// Chromium can attach the current cast ID to a frame encoded after a
	// restart. Its capture timestamp must also belong to this capture.
	capturedAt := time.Unix(0, int64(metadata.Timestamp*float64(time.Second)))
	if !capturedAt.After(capture.startedAt) || !capturedAt.After(capture.lastFrame) ||
		capture.castID != 0 && capture.castID != castID {
		return
	}
	body, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(body) > maxLiveJPEGBytes {
		return
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(body))
	size := capture.viewport
	if err != nil || config.Width != size.Width*size.Scale() || config.Height != size.Height*size.Scale() {
		return
	}
	capture.castID = castID
	capture.lastFrame = capturedAt
	frame := browsercontract.LiveFrame{TabID: s.frame.ID, JPEG: body, Width: size.Width, Height: size.Height, PixelRatio: size.Scale()}
	// Only the origin checked at stream startup can supply a card. After
	// cross-site navigation, a fresh screenshot runs checkDocumentURL again.
	frame.LiveOnly = origin != capture.previewOrigin || !capturedAt.After(s.changedAt)
	// An otherwise valid frame without exact viewport mapping can still be viewed.
	if regularPage && s.frame.Loader != "" && len(s.frame.URL)+len(s.frame.Fragment) <= 4096 &&
		capturedAt.After(s.changedAt) && metadata.OffsetTop == 0 && metadata.PageScale == 1 &&
		metadata.DeviceWidth == float64(size.Width) && metadata.DeviceHeight == float64(size.Height) {
		anchor := manualAnchor{Frame: s.frame, Epoch: s.epoch, Viewport: manualViewport{
			PageX: metadata.ScrollX, PageY: metadata.ScrollY, ClientWidth: metadata.DeviceWidth,
			ClientHeight: metadata.DeviceHeight, Scale: metadata.PageScale,
		}}
		frame.Anchor, _ = (liveAnchor{anchor, s.navigation, s.generation}).fingerprint()
	}
	capture.publish(frame)
}

// validateLiveFrame requires the action slot. Compare the current frame tree
// and visual viewport to the frame's private anchor immediately before input.
func (e *engine) validateLiveFrame(ctx context.Context, frame browsercontract.LiveFrame) (manualAnchor, error) {
	if frame.Anchor == "" || frame.Width != e.documents.viewport.Width || frame.Height != e.documents.viewport.Height {
		return manualAnchor{}, browsercontract.ErrStale
	}
	current, err := e.manualAnchor(ctx)
	if err != nil {
		return manualAnchor{}, err
	}
	s := &e.live
	session := e.documents.rootSession()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || s.active.session != session || s.frameSession != session || s.active.ctx.Err() != nil ||
		s.frame != current.Frame || s.epoch != current.Epoch ||
		current.Viewport.ClientWidth > float64(frame.Width) || current.Viewport.ClientHeight > float64(frame.Height) {
		return manualAnchor{}, browsercontract.ErrStale
	}
	// The screencast surface includes scrollbar gutters. The action caller
	// still receives the actual CSS viewport to bound input coordinates.
	surface := current
	surface.Viewport.ClientWidth = float64(frame.Width)
	surface.Viewport.ClientHeight = float64(frame.Height)
	actual, err := (liveAnchor{surface, s.navigation, s.generation}).fingerprint()
	if err != nil || frame.Anchor != actual {
		return manualAnchor{}, browsercontract.ErrStale
	}
	return current, nil
}
