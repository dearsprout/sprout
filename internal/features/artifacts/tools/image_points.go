package tools

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strconv"

	"github.com/dearsprout/sprout/internal/capabilities/imaging"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// markImage only runs while assembling a model request. The source bytes and
// artifact metadata stay unchanged, including the path used by editing tools.
func markImage(data []byte, mediaType string, points []chatdata.ImagePoint) ([]byte, error) {
	canvas, err := imaging.ImageCanvas(data)
	if err != nil {
		return nil, err
	}
	w, h := canvas.Bounds().Dx(), canvas.Bounds().Dy()
	// Leave enough pixels for two digits even on a small icon.
	if scale := min(160/float64(min(w, h)), 2048/float64(max(w, h))); scale > 1 {
		w, h = int(math.Round(float64(w)*scale)), int(math.Round(float64(h)*scale))
		larger := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.BiLinear.Scale(larger, larger.Bounds(), canvas, canvas.Bounds(), draw.Src, nil)
		canvas = larger
	}
	radius := max(12, min(max(w, h)/48, min(w, h)/10))
	f, err := opentype.Parse(gobold.TTF)
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(radius) * 1.12, DPI: 72})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	labels := make([]image.Point, 0, len(points))
	for _, point := range points {
		target := image.Pt(int(math.Round(point.X*float64(w-1))), int(math.Round(point.Y*float64(h-1))))
		center := labelCenter(target, canvas.Bounds(), radius, labels)
		labels = append(labels, center)
		// At edges and closely spaced points a short line preserves the exact target.
		delta := center.Sub(target)
		if n := max(abs(delta.X), abs(delta.Y)); n > 0 {
			for _, stroke := range []struct {
				width int
				color color.Color
			}{{max(2, radius/6), color.White}, {max(1, radius/10), color.Black}} {
				for j := 0; j <= n; j++ {
					disc(canvas, target.Add(delta.Mul(j).Div(n)), stroke.width, stroke.color)
				}
			}
		}
	}
	d := font.Drawer{Dst: canvas, Src: image.White, Face: face}
	for i, center := range labels {
		disc(canvas, center, radius, color.White)
		disc(canvas, center, radius-max(2, radius/10), color.Black)
		label := strconv.Itoa(i + 1)
		box, _ := font.BoundString(face, label)
		d.Dot = fixed.P(center.X, center.Y).Sub(box.Min.Add(box.Max).Div(fixed.I(2)))
		d.DrawString(label)
	}
	var out bytes.Buffer
	if mediaType == "image/jpeg" {
		err = jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 93})
	} else {
		err = png.Encode(&out, canvas)
	}
	if err == nil && out.Len() > media.MaxImageBytes {
		// A new encoding of a valid, highly compressed input may exceed 12 MiB.
		scale := min(1.0, math.Sqrt(3_000_000/float64(w*h)))
		small := image.NewNRGBA(image.Rect(0, 0, max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))))
		draw.BiLinear.Scale(small, small.Bounds(), canvas, canvas.Bounds(), draw.Src, nil)
		out.Reset()
		err = png.Encode(&out, small)
	}
	return out.Bytes(), err
}

func labelCenter(target image.Point, bounds image.Rectangle, radius int, used []image.Point) image.Point {
	inner := bounds.Inset(radius + 1)
	if inner.Empty() {
		return target
	}
	start := image.Pt(max(inner.Min.X, min(inner.Max.X-1, target.X)), max(inner.Min.Y, min(inner.Max.Y-1, target.Y)))
	// Search rings around the tap, preferring a centered label whenever possible.
	for ring := 0; ring <= 5; ring++ {
		for step := 0; step < max(1, 8*ring); step++ {
			a := 2 * math.Pi * float64(step) / float64(max(1, 8*ring))
			distance := float64(ring * (2*radius + 2))
			p := start.Add(image.Pt(int(math.Round(distance*math.Cos(a))), int(math.Round(distance*math.Sin(a)))))
			if !p.In(inner) {
				continue
			}
			free := true
			for _, q := range used {
				if v := p.Sub(q); v.X*v.X+v.Y*v.Y <= 4*radius*radius {
					free = false
					break
				}
			}
			if free {
				return p
			}
		}
	}
	return start
}

func disc(dst *image.NRGBA, p image.Point, r int, c color.Color) {
	fill := image.NewUniform(c)
	for y := -r; y <= r; y++ {
		dx := int(math.Sqrt(float64(r*r - y*y)))
		draw.Draw(dst, image.Rect(p.X-dx, p.Y+y, p.X+dx+1, p.Y+y+1), fill, image.Point{}, draw.Src)
	}
}

func abs(v int) int { return max(v, -v) }
