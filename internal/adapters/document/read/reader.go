// Package read runs the pinned, byte-only document decoder. It has no
// model-facing command interface and never passes a user path to the process.
package read

import (
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
)

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type Reader struct {
	resolve func() (string, error)
	slots   chan struct{}
}

func (r *Reader) Convert(ctx context.Context, data []byte, extension string) (string, error) {
	if r == nil || r.resolve == nil {
		return "", documentcontract.ErrUnavailable
	}
	if len(data) == 0 || len(data) > documentcontract.MaxInput || len(extension) > 12 {
		return "", &documentcontract.Error{Code: "resourceLimit"}
	}
	for _, c := range extension {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return "", &documentcontract.Error{Code: "unsupported"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	command, err := r.resolve()
	if err != nil || !filepath.IsAbs(command) {
		return "", errors.Join(documentcontract.ErrUnavailable, err)
	}
	cmd := exec.CommandContext(ctx, command, extension)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.Dir = filepath.Dir(command)
	cmd.WaitDelay = time.Second
	output := &boundedBuffer{limit: documentcontract.MaxOutput*6 + 1024}
	cmd.Stdout = output
	cmd.Stderr = io.Discard // Parser diagnostics may contain document content.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var pathErr *exec.Error
		if errors.As(err, &pathErr) || errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return "", documentcontract.ErrUnavailable
		}
		return "", &documentcontract.Error{Code: "decoder_failed"}
	}
	var result struct {
		Markdown *string `json:"markdown"`
		Error    string  `json:"error"`
	}
	if json.Unmarshal(output.Bytes(), &result) != nil {
		return "", &documentcontract.Error{Code: "invalid_response"}
	}
	if result.Error != "" {
		switch result.Error {
		case "unsupported", "malformed", "encrypted", "resourceLimit", "missingPart", "io", "empty":
			return "", &documentcontract.Error{Code: result.Error}
		default:
			return "", &documentcontract.Error{Code: "invalid_response"}
		}
	}
	if result.Markdown == nil || len(*result.Markdown) > documentcontract.MaxOutput || !utf8.ValidString(*result.Markdown) || strings.ContainsRune(*result.Markdown, 0) || strings.TrimSpace(*result.Markdown) == "" {
		return "", &documentcontract.Error{Code: "invalid_response"}
	}
	return *result.Markdown, nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, &documentcontract.Error{Code: "resourceLimit"}
	}
	return b.Buffer.Write(p)
}

func New(command string) *Reader {
	return &Reader{resolve: func() (string, error) { return command, nil }, slots: make(chan struct{}, 2)}
}
