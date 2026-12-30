package chromium

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"time"
)

// RenderSVG uses a new offline renderer, outside all user browser contexts.
// The SVG is an image document, never interpolated as HTML. Chromium disables
// external resources and scripts in SVG images, even for nested references.
func (l *Launcher) RenderSVG(ctx context.Context, svg []byte) ([]byte, error) {
	// Inline snippets often omit the default namespace required by SVG image documents.
	svg = bytes.TrimSpace(svg)
	if bytes.HasPrefix(svg, []byte("<svg")) {
		if end := bytes.IndexByte(svg, '>'); end > 3 && !bytes.Contains(svg[:end], []byte("xmlns=")) {
			svg = append([]byte(`<svg xmlns="http://www.w3.org/2000/svg"`), svg[4:]...)
		}
	}
	if err := checkSVG(svg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	scope := newProxyScope()
	scope.close()
	e, err := l.launch(ctx, scope)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	for _, step := range []struct {
		name string
		args map[string]any
	}{
		{"Emulation.setScriptExecutionDisabled", map[string]any{"value": true}},
		{"Emulation.setDeviceMetricsOverride", map[string]any{"width": 512, "height": 512, "deviceScaleFactor": 1, "mobile": false}},
		{"Emulation.setDefaultBackgroundColorOverride", map[string]any{"color": map[string]any{"r": 0, "g": 0, "b": 0, "a": 0}}},
	} {
		if err = e.pageCommand(ctx, step.name, step.args, nil); err != nil {
			return nil, err
		}
	}
	frame, err := e.topFrame(ctx)
	if err != nil {
		return nil, err
	}
	html := `<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'"><style>body{margin:0}img{width:512px;height:512px;display:block;object-fit:contain}</style><img src="data:image/svg+xml;base64,` + base64.StdEncoding.EncodeToString(svg) + `">`
	if err = e.pageCommand(ctx, "Page.setDocumentContent", map[string]string{"frameId": frame.ID, "html": html}, nil); err != nil {
		return nil, err
	}
	var result struct{ Data string }
	if err = e.pageCommand(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "fromSurface": true}, &result); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(result.Data)
}

func checkSVG(b []byte) error {
	bad := errors.New("invalid static SVG")
	decoder := xml.NewDecoder(bytes.NewReader(b))
	depth, roots := 0, 0
	for {
		tok, err := decoder.Token()
		if err == io.EOF && depth == 0 && roots == 1 {
			return nil
		}
		if err != nil {
			return bad
		}
		switch n := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if n.Name.Local != "svg" || n.Name.Space != "http://www.w3.org/2000/svg" {
					return bad
				}
				roots++
			}
			depth++
			switch strings.ToLower(n.Name.Local) {
			case "script", "foreignobject", "image", "iframe", "animate", "animatemotion", "animatetransform", "set":
				return bad
			}
			for _, a := range n.Attr {
				key := strings.ToLower(a.Name.Local)
				if strings.HasPrefix(key, "on") || key == "href" && !strings.HasPrefix(a.Value, "#") {
					return bad
				}
			}
		case xml.EndElement:
			depth--
		case xml.Directive:
			return bad
		case xml.ProcInst:
			if n.Target != "xml" {
				return bad
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(n)) != 0 {
				return bad
			}
		}
	}
}
