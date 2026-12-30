package identity

import (
	"fmt"
	"image"
)

const DefaultThemeColor = "#e3dbd2"

// Count hue in 15-degree sectors centered on red, orange, etc. Sampling is
// bounded independently of upload resolution. RGBA channels include alpha.
func avatarTheme(img image.Image) string {
	var hues [24]int
	b := img.Bounds()
	var visible, colored int
	dx, dy := (b.Dx()+255)/256, (b.Dy()+255)/256
	for y := b.Min.Y + dy/2; y < b.Max.Y; y += dy {
		for x := b.Min.X + dx/2; x < b.Max.X; x += dx {
			red, green, blue, alpha := img.At(x, y).RGBA()
			if alpha < 0x8000 {
				continue
			}
			visible++
			r, g, b := int(red), int(green), int(blue)
			hi, lo := max(r, g, b), min(r, g, b)
			delta := hi - lo
			if hi*10 <= int(alpha) || lo*10 >= int(alpha)*9 || delta*5 < hi || delta*10 < int(alpha) {
				continue
			}
			var h int
			switch hi {
			case r:
				h = 60 * (g - b) / delta
			case g:
				h = 120 + 60*(b-r)/delta
			default:
				h = 240 + 60*(r-g)/delta
			}
			hues[((h+360+7)/15)%len(hues)]++
			colored++
		}
	}
	if colored*100 < visible || colored == 0 {
		return DefaultThemeColor
	}
	best := 0
	for i, n := range hues {
		if n > hues[best] {
			best = i
		}
	}
	// Fix lightness and chroma so even dark, vivid subjects yield pastel fills.
	channel := func(offset int) int {
		k := (best + offset) % 24
		return 224 - 24*max(-2, min(2, k-6, 18-k))/2
	}
	return fmt.Sprintf("#%02x%02x%02x", channel(0), channel(16), channel(8))
}
