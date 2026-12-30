package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"golang.org/x/sys/unix"
)

var _ external.ImageDriver = Driver{}

func imageModel(m external.Model) bool {
	return m.Default && m.ImageInput && m.ID != "" && !strings.ContainsAny(m.ID, "/ \t\r\n\x00")
}

func (d Driver) GenerateImage(ctx context.Context, in external.ImageRequest) (body []byte, err error) {
	if len(in.References) > 3 || strings.TrimSpace(in.Prompt) == "" || in.MaxBytes <= 0 {
		return nil, external.ImageInvalid
	}
	defer func() {
		if ctx.Err() != nil {
			body, err = nil, ctx.Err()
		}
	}()
	d, cleanup, err := d.temporary("image")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	// Discover the subscription's default without loading the hosted tool
	// catalog into the process that will actually run the turn.
	status, err := d.Inspect(ctx, false)
	if err != nil {
		return nil, err
	}
	if !status.LoggedIn {
		return nil, external.NotLoggedIn
	}
	if status.ImageProbeFailed {
		return nil, external.ImageProbeFailed
	}
	if !status.ImageGeneration {
		return nil, external.ImageUnsupported
	}
	model := status.Models[slices.IndexFunc(status.Models, imageModel)].ID
	p, err := d.launch(ctx, "", model, imageTool)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	defer p.Kill()
	// isolatedDynamicTools also disables the hosted image tool in 0.180.
	// The private catalog and empty environments disable local tools.
	t, err := p.open(ctx, external.ThreadSpec{Model: model, Ephemeral: true, System: "按原文调用一次生图，不改写，不提问，不输出其他内容。"})
	if err != nil {
		return nil, err
	}
	var input []object
	for _, ref := range in.References {
		input = append(input, object{"type": "image", "url": "data:" + ref.MediaType + ";base64," + base64.StdEncoding.EncodeToString(ref.Data)})
	}
	input = append(input, object{"type": "text", "text": in.Prompt})
	var r struct{ Turn struct{ ID string } }
	if err = p.call(ctx, "turn/start", t.turnParams(input), &r); err != nil {
		return nil, err
	}
	if r.Turn.ID == "" {
		return nil, external.Other
	}
	item, err := t.waitImage(ctx, r.Turn.ID)
	if err != nil {
		return nil, err
	}
	return t.readImage(ctx, r.Turn.ID, item, in.MaxBytes)
}

type imageItem struct {
	Type, ID, Status, SavedPath, Result, FileID string
	Failure                                     *struct {
		Type     string
		ResetsAt int64
	}
}

func (t *thread) waitImage(ctx context.Context, turn string) (imageItem, error) {
	var result imageItem
	var started string
	for {
		select {
		case <-ctx.Done():
			return imageItem{}, ctx.Err()
		case <-t.Done:
			return imageItem{}, external.Interrupted
		case f := <-t.incoming:
			switch f.Method {
			case "item/started", "item/completed":
				var v struct {
					ThreadID, TurnID string
					Item             imageItem
				}
				if json.Unmarshal(f.Params, &v) != nil || v.ThreadID != t.id || v.TurnID != turn {
					return imageItem{}, external.Other
				}
				item := v.Item
				if item.Type != "imageGeneration" {
					continue
				}

				if item.Failure != nil {
					if item.Failure.Type == "usageLimitExceeded" {
						return imageItem{}, quotaFailure(item.Failure.ResetsAt)
					}
					return imageItem{}, external.Other
				}
				if item.ID == "" || result.ID != "" || started != "" && started != item.ID {
					return imageItem{}, external.Other
				}
				if f.Method == "item/started" {
					if started != "" {
						return imageItem{}, external.Other
					}
					started = item.ID
					continue
				}
				if item.Status != "completed" {
					return imageItem{}, external.Other
				}
				result = item
			case "error", "turn/completed", "account/rateLimits/updated":
				e := t.translate(f, turn, nil)
				if e.Kind == external.TurnDone {
					if result.ID == "" {
						return imageItem{}, external.ImageMissing
					}
					return result, nil
				}
				if e.Kind == external.TurnFailed {
					if e.Failure == external.Quota {
						return imageItem{}, quotaFailure(e.ResetsAt)
					}
					return imageItem{}, e.Failure
				}
				// Even a transient stream failure can follow a billable submission.
				if f.Method == "error" {
					return imageItem{}, external.Interrupted
				}
			}
		}
	}
}

func quotaFailure(seconds int64) error {
	if seconds <= 0 || seconds > 253402300799 {
		return external.Quota
	}
	return &external.Limit{ResetsAt: time.Unix(seconds, 0)}
}

func (t *thread) readImage(ctx context.Context, turn string, item imageItem, maxBytes int) ([]byte, error) {
	if item.SavedPath != "" {
		return readSavedImage(filepath.Dir(t.Dir), item.SavedPath, maxBytes)
	}
	raw := item.Result
	if raw == "" && item.FileID != "" {
		var read struct{ Result, URL string }
		err := t.call(ctx, "thread/images/read", object{"threadId": t.id, "turnId": turn, "itemId": item.ID, "index": 0}, &read)
		if err != nil {
			return nil, external.ImageFileUnavailable
		}
		raw = read.Result
		if raw == "" && strings.HasPrefix(read.URL, "data:image/") {
			raw = read.URL
		}
		if raw == "" {
			return nil, external.ImageFileUnavailable
		}
	}
	if raw == "" {
		return nil, external.ImageMissing
	}
	if strings.HasPrefix(raw, "data:image/") {
		_, raw, _ = strings.Cut(raw, ";base64,")
	}
	if len(raw) > base64.StdEncoding.EncodedLen(maxBytes) {
		return nil, external.ImageInvalid
	}
	body, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(body) == 0 || len(body) > maxBytes {
		return nil, external.ImageInvalid
	}
	return body, nil
}

// Walk from the private home by descriptor. Never follow a link, even
// between validation and opening a component, or block on a FIFO.
func readSavedImage(home, path string, maxBytes int) ([]byte, error) {
	rel, err := filepath.Rel(home, path)
	if err != nil || filepath.Clean(path) != path || !filepath.IsLocal(rel) || rel == "." {
		return nil, external.ImageInvalid
	}
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	fd, err := unix.Open(home, flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, external.ImageInvalid
	}
	for component := range strings.SplitSeq(rel, string(filepath.Separator)) {
		next, err := unix.Openat(fd, component, flags, 0)
		unix.Close(fd)
		if err != nil {
			return nil, external.ImageInvalid
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), "image")
	defer f.Close()
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Size < 1 || stat.Size > int64(maxBytes) {
		return nil, external.ImageInvalid
	}
	body, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || int64(len(body)) != stat.Size {
		return nil, external.ImageInvalid
	}
	return body, nil
}
