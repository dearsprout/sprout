package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strconv"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

type browserImageInspection struct {
	Source *struct {
		Screenshot string `json:"screenshot,omitempty"`
		Result     string `json:"result,omitempty"`
		Images     []int  `json:"images,omitempty"`
	} `json:"source,omitempty"`
	Crop        *struct{ X, Y, Width, Height int } `json:"crop,omitempty"`
	Scale       float64                            `json:"scale,omitempty"`
	Annotations []struct {
		Label   string       `json:"label,omitempty"`
		Outline [][2]float64 `json:"outline,omitempty"`
		Points  [][2]float64 `json:"points,omitempty"`
	} `json:"annotations,omitempty"`
}

func DecodeImageInspection(raw json.RawMessage) (browserImageInspection, error) {
	var v browserImageInspection
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil {
		return v, rttool.InputError("invalid image inspection")
	}
	var shape map[string]json.RawMessage
	_ = json.Unmarshal(raw, &shape)
	if shape["scale"] != nil && v.Scale <= 0 {
		return v, rttool.InputError("scale must be positive")
	}
	if v.Crop != nil {
		var crop map[string]json.RawMessage
		_ = json.Unmarshal(shape["crop"], &crop)
		for _, key := range []string{"x", "y", "width", "height"} {
			if crop[key] == nil || string(crop[key]) == "null" {
				return v, rttool.InputError("crop requires x, y, width, height")
			}
		}
	}
	var groups []struct {
		Points  [][]float64
		Outline [][]float64
	}
	if json.Unmarshal(shape["annotations"], &groups) == nil {
		for _, g := range groups {
			for _, points := range [][][]float64{g.Points, g.Outline} {
				for _, p := range points {
					if len(p) != 2 {
						return v, rttool.InputError("annotation points must have two coordinates")
					}
				}
			}
		}
	}
	if v.Scale < 0 || math.IsNaN(v.Scale) || math.IsInf(v.Scale, 0) {
		return v, rttool.InputError("invalid image scale")
	}
	if v.Crop != nil && (v.Crop.X < 0 || v.Crop.Y < 0 || v.Crop.Width < 1 || v.Crop.Height < 1) {
		return v, rttool.InputError("invalid crop")
	}
	if len(v.Annotations) > 0 && v.Source == nil {
		return v, rttool.InputError("annotations require saved image.source")
	}
	if v.Source != nil {
		if (v.Source.Screenshot != "") == (v.Source.Result != "") {
			return v, rttool.InputError("choose one image source")
		}
		if v.Source.Result != "" && (len(v.Source.Images) == 0 || v.Crop != nil || v.Scale != 0 || len(v.Annotations) > 0) {
			return v, rttool.InputError("saved result images cannot be processed")
		}
		if v.Source.Screenshot != "" && len(v.Source.Images) > 0 {
			return v, rttool.InputError("images requires result source")
		}
	}
	return v, nil
}

func (r *Tools) InspectBrowserImage(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
	request, err := DecodeImageInspection(a["image"])
	if err != nil {
		return nil, err
	}
	if request.Source == nil {
		return nil, rttool.InputError("saved image source is required")
	}
	if a.Text("query") != "" || a.Text("ref") != "" || a.Text("view") == "element" {
		return nil, rttool.InputError("saved image inspection cannot refresh a page")
	}
	messages, _ := ctx.Value(assistantdata.TranscriptKey{}).([]runagent.Item)
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != "tool" || m.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		var envelope struct {
			ResultID string `json:"result_id"`
		}
		_ = json.Unmarshal([]byte(m.Text()), &envelope)
		if request.Source.Result != "" && envelope.ResultID == request.Source.Result {
			refs := []media.ModelImage{}
			for _, index := range request.Source.Images {
				if index < 0 || index >= len(m.Images) {
					return nil, rttool.InputError("saved image index is unavailable")
				}
				refs = append(refs, m.Images[index])
			}
			data, _ := json.Marshal(map[string]any{"source": request.Source, "images": request.Source.Images})
			return assistantdata.ImageResult{Text: string(data), Images: refs}, nil
		}
		for _, ref := range m.Images {
			if "i"+ref.SHA256 == request.Source.Screenshot && ref.Source == "browser" {
				if r.WorkspaceFiles == nil {
					return nil, rttool.InputError("image store unavailable")
				}
				img, err := r.WorkspaceFiles.ResolveModelImage(ctx, w.SessionID, ref)
				if err != nil {
					return nil, err
				}
				return r.renderBrowserInspection(ctx, w, request, img, nil)
			}
		}
	}
	return nil, rttool.InputError("saved image is not available in this browser task")
}

func (r *Tools) renderBrowserInspection(ctx context.Context, w assistantdata.Invocation, request browserImageInspection, img media.ModelImage, page *b.Result) (any, error) {
	if r.WorkspaceFiles == nil {
		return nil, rttool.InputError("image store unavailable")
	}
	source, _, err := image.Decode(bytes.NewReader(img.Data))
	if err != nil {
		return nil, err
	}
	bounds := source.Bounds()
	crop := bounds
	if c := request.Crop; c != nil {
		crop = image.Rect(c.X, c.Y, c.X+c.Width, c.Y+c.Height).Intersect(bounds)
		if crop.Empty() {
			return nil, rttool.InputError("crop does not intersect image")
		}
	}
	scale := request.Scale
	if scale == 0 {
		scale = 1
	}
	scale = min(scale, 2048/float64(max(crop.Dx(), crop.Dy())))
	width, height := max(1, int(math.Round(float64(crop.Dx())*scale))), max(1, int(math.Round(float64(crop.Dy())*scale)))
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(canvas, canvas.Bounds(), source, crop, draw.Src, nil)
	point := func(p [2]float64) (int, int) {
		return int(math.Round((max(-1e7, min(1e7, p[0])) - float64(crop.Min.X)) * float64(width) / float64(crop.Dx()))), int(math.Round((max(-1e7, min(1e7, p[1])) - float64(crop.Min.Y)) * float64(height) / float64(crop.Dy())))
	}
	red := color.RGBA{R: 255, A: 255}
	seen := map[[2]float64]bool{}
	count, duplicates, outside := 0, 0, 0
	line := func(x0, y0, x1, y1 int) {
		dx, dy := float64(x1-x0), float64(y1-y0)
		steps := int(max(math.Abs(dx), math.Abs(dy)))
		for n := 0; n <= min(steps, 10000); n++ {
			f := float64(n) / float64(max(steps, 1))
			x, y := x0+int(dx*f), y0+int(dy*f)
			canvas.Set(x, y, red)
			canvas.Set(x+1, y, red)
		}
	}
	for group, annotation := range request.Annotations {
		colors := []color.RGBA{{R: 255, A: 255}, {G: 160, B: 255, A: 255}, {R: 220, B: 255, A: 255}, {R: 255, G: 160, A: 255}}
		red = colors[group%len(colors)]
		if len(annotation.Label) > 500 || len(annotation.Points)+len(annotation.Outline) > 10000 {
			return nil, rttool.InputError("annotations exceed inspection limits")
		}
		for i, p := range annotation.Outline {
			q := annotation.Outline[(i+1)%len(annotation.Outline)]
			x, y := point(p)
			xx, yy := point(q)
			line(x, y, xx, yy)
		}
		for _, p := range annotation.Points {
			count++
			if seen[p] {
				duplicates++
			}
			seen[p] = true
			if p[0] < 0 || p[1] < 0 || p[0] >= float64(bounds.Dx()) || p[1] >= float64(bounds.Dy()) {
				outside++
			}
			x, y := point(p)
			line(x-4, y, x+4, y)
			line(x, y-4, x, y+4)
			d := font.Drawer{Dst: canvas, Src: image.NewUniform(red), Face: basicfont.Face7x13, Dot: fixed.P(x+5, y-5)}
			d.DrawString(strconv.Itoa(count))
		}
		if annotation.Label != "" && len(annotation.Outline) > 0 {
			x, y := point(annotation.Outline[0])
			d := font.Drawer{Dst: canvas, Src: image.NewUniform(red), Face: basicfont.Face7x13, Dot: fixed.P(x, max(13, y))}
			d.DrawString(annotation.Label)
		}
	}
	var out bytes.Buffer
	if err = png.Encode(&out, canvas); err != nil {
		return nil, err
	}
	processed, _, err := media.PrepareModelImage(out.Bytes())
	if err != nil {
		return nil, err
	}
	img.Source = "browser"
	processed.Source = "browser"
	first, err := r.WorkspaceFiles.SaveModelImage(ctx, w.SessionID, img)
	if err != nil {
		return nil, err
	}
	second, err := r.WorkspaceFiles.SaveModelImage(ctx, w.SessionID, processed)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]any{"result_id": "r" + w.EffectID(), "source": "i" + first.SHA256, "inspection": "i" + second.SHA256, "page": page, "crop": map[string]int{"x": crop.Min.X, "y": crop.Min.Y, "width": crop.Dx(), "height": crop.Dy()}, "width": width, "height": height, "annotations": map[string]any{"points": count, "duplicates": duplicates, "outside": outside, "status": "proposed"}, "coordinate_mapping": fmt.Sprintf("x=%d+u*%d/%d; y=%d+v*%d/%d", crop.Min.X, crop.Dx(), width, crop.Min.Y, crop.Dy(), height)})
	return assistantdata.ImageResult{Text: string(data), Images: []media.ModelImage{first, second}}, err
}

func browserImageSchema() map[string]any {
	var schema map[string]any
	_ = json.Unmarshal([]byte(`{"type":"object","properties":{"source":{"type":"object","properties":{"screenshot":{"type":"string","minLength":1},"result":{"type":"string","minLength":1},"images":{"type":"array","items":{"type":"integer","minimum":0},"minItems":1}},"additionalProperties":false},"crop":{"type":"object","properties":{"x":{"type":"integer","minimum":0},"y":{"type":"integer","minimum":0},"width":{"type":"integer","minimum":1},"height":{"type":"integer","minimum":1}},"required":["x","y","width","height"],"additionalProperties":false},"scale":{"type":"number","exclusiveMinimum":0},"annotations":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"outline":{"type":"array","items":{"type":"array","items":{"type":"number"},"minItems":2,"maxItems":2}},"points":{"type":"array","items":{"type":"array","items":{"type":"number"},"minItems":2,"maxItems":2}}},"additionalProperties":false}}},"additionalProperties":false}`), &schema)
	return schema
}
