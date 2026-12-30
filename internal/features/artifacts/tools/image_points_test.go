package tools

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

func TestNumberedImageEdgesAndTwoDigitLabels(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 960, 540))
	draw.Draw(src, src.Bounds(), image.NewUniform(color.RGBA{90, 140, 180, 255}), image.Point{}, draw.Src)
	var data bytes.Buffer
	if err := jpeg.Encode(&data, src, nil); err != nil {
		t.Fatal(err)
	}
	var points []chatdata.ImagePoint
	for y := range 4 {
		for x := range 5 {
			points = append(points, chatdata.ImagePoint{X: float64(x) / 4, Y: float64(y) / 3})
		}
	}
	points[6] = chatdata.ImagePoint{X: 0.491, Y: 0.33}
	marked, err := markImage(data.Bytes(), "image/jpeg", points)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(marked))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != src.Bounds() {
		t.Fatalf("resized normal JPEG to %v", got.Bounds())
	}
	// Every label has white ink inside a dark disc, including the corners and
	// the two points whose targets are closer together than one radius.
	var used []image.Point
	for i, point := range points {
		p := image.Pt(int(point.X*959+0.5), int(point.Y*539+0.5))
		center := labelCenter(p, got.Bounds(), 20, used)
		for _, q := range used {
			if d := q.Sub(center); d.X*d.X+d.Y*d.Y <= 40*40 {
				t.Fatalf("label %d overlaps %v", i+1, q)
			}
		}
		used = append(used, center)
		var white, black int
		for y := -9; y <= 9; y++ {
			for x := -12; x <= 12; x++ {
				r, g, b, _ := got.At(center.X+x, center.Y+y).RGBA()
				if min(r, g, b) > 0xd000 {
					white++
				}
				if max(r, g, b) < 0x2000 {
					black++
				}
			}
		}
		if white < 20 || black < 140 {
			t.Fatalf("label %d at %v: white=%d black=%d", i+1, center, white, black)
		}
	}
}
