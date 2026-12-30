// Package pdf renders local text artifacts as printable documents.
package pdf

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"html/template"
	"io"
	"slices"
	"time"
	"unicode/utf8"
)

const maxOutputBytes = 32 << 20

var textMediaTypes = []string{"text/markdown", "text/plain"}

var (
	ErrTooLarge    = errors.New("document exceeds the PDF export size limit")
	ErrInvalidText = errors.New("document is not valid UTF-8")
	ErrUnsupported = errors.New("PDF export requires Markdown or plain text")
	ErrBusy        = errors.New("PDF export is busy")
	ErrUnavailable = errors.New("PDF export unavailable")
)

type Printer interface {
	PrintPDF(context.Context, string, io.Writer) error
}

type Exporter struct {
	printer Printer
	slots   chan struct{}
}

func New(printer Printer) *Exporter {
	return &Exporter{printer: printer, slots: make(chan struct{}, 2)}
}

func (e *Exporter) Available() bool {
	if live, ok := e.printer.(interface{ Available() bool }); ok {
		return live.Available()
	}
	return e.printer != nil
}

func MediaTypes() []string {
	return slices.Clone(textMediaTypes)
}

func CheckSource(mediaType string, size int) error {
	if !slices.Contains(textMediaTypes, mediaType) {
		return ErrUnsupported
	}
	if size > artifactsdata.MaxWorkspaceTextBytes {
		return ErrTooLarge
	}
	return nil
}

func (e *Exporter) Export(ctx context.Context, mediaType string, source []byte) ([]byte, error) {
	if err := CheckSource(mediaType, len(source)); err != nil {
		return nil, err
	}
	if !utf8.Valid(source) {
		return nil, ErrInvalidText
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case e.slots <- struct{}{}:
		defer func() { <-e.slots }()
	default:
		return nil, ErrBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var document bytes.Buffer
	document.WriteString(printHeader)
	if mediaType == "text/markdown" {
		// Goldmark's default renderer drops raw HTML.
		markdown := goldmark.New(goldmark.WithExtensions(extension.GFM))
		if err := markdown.Convert(source, &document); err != nil {
			return nil, err
		}
	} else {
		document.WriteString("<pre>")
		template.HTMLEscape(&document, source)
		document.WriteString("</pre>")
	}
	document.WriteString("</main></body></html>")
	var output pdfBuffer
	err := e.printer.PrintPDF(ctx, document.String(), &output)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if errors.Is(err, ErrTooLarge) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	data := output.buf.Bytes()
	if !bytes.HasPrefix(data, []byte("%PDF-")) || !bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
		return nil, fmt.Errorf("%w: incomplete Chromium PDF", ErrUnavailable)
	}
	return data, nil
}

type pdfBuffer struct {
	buf bytes.Buffer
}

func (b *pdfBuffer) Write(chunk []byte) (int, error) {
	if len(chunk) > maxOutputBytes-b.buf.Len() {
		return 0, ErrTooLarge
	}
	return b.buf.Write(chunk)
}

const printHeader = `<!doctype html><html><head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<style>
@page { size: A4; margin: 18mm; }
body { margin: 0; color: #20242b; font: 11pt/1.6 system-ui, "PingFang SC", "Noto Sans CJK SC", sans-serif; overflow-wrap: anywhere; }
h1, h2, h3, h4, h5, h6 { line-height: 1.3; break-after: avoid; }
pre, code { font-family: ui-monospace, "PingFang SC", "Noto Sans CJK SC", monospace; }
pre { white-space: pre-wrap; overflow-wrap: anywhere; padding: 0.7em; background: #f4f5f7; }
blockquote { margin-left: 0; padding-left: 1em; border-left: 2px solid #a5abb4; }
a { color: #244f97; }
table { width: 100%; border-collapse: collapse; }
th, td { padding: 0.25em 0.5em; border: 1px solid #d5d7dc; }
tr { break-inside: avoid; }
</style></head><body><main>
`
