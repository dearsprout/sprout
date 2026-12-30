package stickers

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"

	"github.com/dearsprout/sprout/internal/capabilities/imaging"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

var badImage = fmt.Errorf("%w: 请使用完整的 PNG、JPEG、GIF 或 WebP，静态图最多 12 MiB，动图最多 5 MiB", record.ErrInvalid)

type picture struct {
	data.Record
	bytes, preview []byte
	note           string
}

func prepare(raw []byte, remove bool) (picture, error) {
	var p picture
	if len(raw) == 0 || len(raw) > data.MaxInput {
		return p, badImage
	}
	var src image.Image
	var err error
	switch {
	case len(raw) >= 30 && string(raw[:4]) == "RIFF" && string(raw[8:16]) == "WEBPVP8X" && raw[20]&2 != 0:
		src, err = webpPoster(raw)
		p.MediaType, p.Animated = "image/webp", true
	default:
		cfg, kind, e := image.DecodeConfig(bytes.NewReader(raw))
		if e != nil || !media.ValidImageDimensions(cfg) {
			return p, badImage
		}
		switch kind {
		case "jpeg", "png":
			src, err = imaging.ImageCanvas(raw)
		case "gif":
			var anim bool
			anim, err = animatedGIF(raw)
			if err == nil {
				var g *gif.GIF
				g, err = gif.DecodeAll(bytes.NewReader(raw))
				if err == nil {
					canvas := image.NewNRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
					first := g.Image[0]
					draw.Draw(canvas, first.Bounds(), first, first.Bounds().Min, draw.Src)
					src = canvas
					p.MediaType, p.Animated = "image/gif", anim
				}
			}
		case "webp":
			src, err = webp.Decode(bytes.NewReader(raw))
		default:
			return p, badImage
		}
	}
	if err != nil || src == nil {
		return p, badImage
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	p.Width, p.Height = w, h
	if edge := max(w, h); edge > data.Size {
		w, h = max(1, w*data.Size/edge), max(1, h*data.Size/edge)
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	if canvas.Bounds().Size() == src.Bounds().Size() {
		draw.Draw(canvas, canvas.Bounds(), src, src.Bounds().Min, draw.Src)
	} else {
		draw.BiLinear.Scale(canvas, canvas.Bounds(), src, src.Bounds(), draw.Src, nil)
	}
	if remove {
		if p.Animated {
			p.note = "动图保留原动画，未抠背景。"
		} else if !removeBackground(canvas) {
			p.note = "四边没有一致的纯色背景，已保留原图。"
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, canvas); err != nil {
		return p, err
	}
	p.preview = b.Bytes()
	p.bytes = raw
	if !p.Animated {
		p.MediaType, p.Width, p.Height = "image/png", w, h
		p.bytes = p.preview
	}
	p.SHA256 = fmt.Sprintf("%x", sha256.Sum256(p.bytes))
	return p, nil
}

// Bound cumulative decompression before gif.DecodeAll allocates the frames.
func animatedGIF(raw []byte) (bool, error) {
	if len(raw) < 13 {
		return false, badImage
	}
	palette := func(flag byte) int {
		if flag&128 == 0 {
			return 0
		}
		return 3 << (1 + (flag & 7))
	}
	pos := 13 + palette(raw[10])
	var pixels int64
	frames := 0
	for pos < len(raw) {
		switch raw[pos] {
		case 0x3b:
			return frames > 1, nil
		case 0x21:
			pos += 2
		case 0x2c:
			if len(raw)-pos < 10 {
				return false, badImage
			}
			w, h := binary.LittleEndian.Uint16(raw[pos+5:]), binary.LittleEndian.Uint16(raw[pos+7:])
			pixels += int64(w) * int64(h)
			frames++
			if pixels > 96_000_000 || frames > 4096 || frames > 1 && len(raw) > data.MaxAnimated {
				return false, badImage
			}
			pos += 11 + palette(raw[pos+9])
		default:
			return false, badImage
		}
		for {
			if pos >= len(raw) {
				return false, badImage
			}
			n := int(raw[pos])
			pos += n + 1
			if n == 0 {
				break
			}
		}
	}
	return false, badImage
}

func u24(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }

// Each ANMF contains a standalone VP8/VP8L image, optionally with ALPH.
// Decode one frame at a time, keeping only the first composited canvas.
func webpPoster(b []byte) (image.Image, error) {
	if len(b) > data.MaxAnimated || int(binary.LittleEndian.Uint32(b[4:])) != len(b)-8 || binary.LittleEndian.Uint32(b[16:]) != 10 {
		return nil, badImage
	}
	w, h := 1+u24(b[24:]), 1+u24(b[27:])
	if !media.ValidImageDimensions(image.Config{Width: w, Height: h}) {
		return nil, badImage
	}
	var poster *image.NRGBA
	var pixels int64
	var anim bool
	for rest := b[30:]; len(rest) > 0; {
		if len(rest) < 8 {
			return nil, badImage
		}
		n := int(binary.LittleEndian.Uint32(rest[4:]))
		if n+(n&1) > len(rest)-8 {
			return nil, badImage
		}
		tag, frame := string(rest[:4]), rest[8:8+n]
		rest = rest[8+n+(n&1):]
		if tag == "ANIM" {
			anim = n == 6
			continue
		}
		if tag != "ANMF" {
			continue
		}
		if !anim || n < 24 {
			return nil, badImage
		}
		x, y, fw, fh := 2*u24(frame), 2*u24(frame[3:]), 1+u24(frame[6:]), 1+u24(frame[9:])
		pixels += int64(fw) * int64(fh)
		if x+fw > w || y+fh > h || pixels > 96_000_000 {
			return nil, badImage
		}
		single := []byte("RIFF....WEBP")
		if string(frame[16:20]) == "ALPH" {
			single = append(single, []byte("VP8X\x0a\x00\x00\x00\x10\x00\x00\x00")...)
			single = append(single, frame[6:12]...)
		}
		single = append(single, frame[16:]...)
		binary.LittleEndian.PutUint32(single[4:], uint32(len(single)-8))
		cfg, err := webp.DecodeConfig(bytes.NewReader(single))
		if err != nil || cfg.Width != fw || cfg.Height != fh {
			return nil, badImage
		}
		img, err := webp.Decode(bytes.NewReader(single))
		if err != nil || img.Bounds().Dx() != fw || img.Bounds().Dy() != fh {
			return nil, badImage
		}
		if poster == nil {
			poster = image.NewNRGBA(image.Rect(0, 0, w, h))
			draw.Draw(poster, image.Rect(x, y, x+fw, y+fh), img, image.Point{}, draw.Src)
		}
	}
	if poster == nil {
		return nil, badImage
	}
	return poster, nil
}

// Estimate the matte from the perimeter, then visit only four-connected
// pixels. A soft distance ramp preserves anti-aliased foreground edges.
func removeBackground(img *image.NRGBA) bool {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	var border []color.NRGBA
	for y := range h {
		for x := range w {
			if x == 0 || x == w-1 || y == 0 || y == h-1 {
				border = append(border, img.NRGBAAt(x, y))
			}
		}
	}
	var hist [3][256]int
	for _, c := range border {
		hist[0][c.R]++
		hist[1][c.G]++
		hist[2][c.B]++
	}
	median := func(counts [256]int) int {
		n := 0
		for i, v := range counts {
			n += v
			if n > len(border)/2 {
				return i
			}
		}
		return 0
	}
	r, g, b := median(hist[0]), median(hist[1]), median(hist[2])
	diff := func(c color.NRGBA) int {
		if c.A < 225 {
			return 255
		}
		dr, dg, db := int(c.R)-r, int(c.G)-g, int(c.B)-b
		return max(dr, -dr, dg, -dg, db, -db)
	}
	same := 0
	for _, c := range border {
		if diff(c) <= 20 {
			same++
		}
	}
	if same*100 < len(border)*85 {
		return false
	}
	seen := make([]bool, w*h)
	queue := make([]int, 0, w*h)
	push := func(x, y int) {
		i := y*w + x
		if x < 0 || y < 0 || x >= w || y >= h || seen[i] {
			return
		}
		seen[i] = true
		c := img.NRGBAAt(x, y)
		d := diff(c)
		if d >= 58 {
			return
		}
		c.A = uint8(int(c.A) * max(0, d-18) / 40)
		img.SetNRGBA(x, y, c)
		queue = append(queue, i)
	}
	for x := range w {
		push(x, 0)
		push(x, h-1)
	}
	for y := range h {
		push(0, y)
		push(w-1, y)
	}
	for i := 0; i < len(queue); i++ {
		x, y := queue[i]%w, queue[i]/w
		push(x-1, y)
		push(x+1, y)
		push(x, y-1)
		push(x, y+1)
	}
	return true
}
