package chromium

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
)

// PrintPDF prints generated HTML in a fresh browser with outbound networking
// closed before startup. It does not open or modify a conversation browser.
func (l *Launcher) PrintPDF(ctx context.Context, html string, output io.Writer) error {
	scope := newProxyScope()
	scope.close()
	e, err := l.launch(ctx, scope)
	if err != nil {
		return err
	}
	defer e.Close()

	if err := e.pageCommand(ctx, "Emulation.setScriptExecutionDisabled", map[string]bool{"value": true}, nil); err != nil {
		return err
	}
	frame, err := e.topFrame(ctx)
	if err != nil {
		return err
	}
	if err := e.pageCommand(ctx, "Page.setDocumentContent", map[string]string{
		"frameId": frame.ID, "html": html,
	}, nil); err != nil {
		return err
	}
	var result struct {
		Stream string `json:"stream"`
	}
	if err := e.pageCommand(ctx, "Page.printToPDF", map[string]any{
		"preferCSSPageSize": true, "printBackground": true, "transferMode": "ReturnAsStream",
	}, &result); err != nil {
		return err
	}
	if result.Stream == "" {
		return errors.New("Chromium did not return a PDF stream")
	}
	return e.copyPDF(ctx, result.Stream, output)
}

func (e *engine) copyPDF(ctx context.Context, handle string, output io.Writer) error {
	for {
		var chunk struct {
			Data   string `json:"data"`
			Base64 bool   `json:"base64Encoded"`
			EOF    bool   `json:"eof"`
		}
		if err := e.pageCommand(ctx, "IO.read", map[string]any{
			"handle": handle, "size": 128 << 10,
		}, &chunk); err != nil {
			return err
		}
		data := []byte(chunk.Data)
		if chunk.Base64 {
			var err error
			data, err = base64.StdEncoding.DecodeString(chunk.Data)
			if err != nil {
				return err
			}
		}
		if n, err := output.Write(data); err != nil {
			return err
		} else if n != len(data) {
			return io.ErrShortWrite
		}
		if chunk.EOF {
			return nil
		}
		if len(data) == 0 {
			return errors.New("Chromium returned an empty PDF chunk")
		}
	}
}
