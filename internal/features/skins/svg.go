package skins

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

const svgNamespace = "http://www.w3.org/2000/svg"

var geometry = map[string]string{
	"svg": "viewBox width height", "g": "", "path": "d", "circle": "cx cy r", "ellipse": "cx cy rx ry",
	"rect": "x y width height rx ry", "line": "x1 y1 x2 y2", "polyline": "points", "polygon": "points",
}
var pathChars = regexp.MustCompile(`^[Mm][MmZzLlHhVvCcSsQqTtAaEe0-9,.+[:space:]-]+$`)
var missingArgs = regexp.MustCompile(`[MmLlHhVvCcSsQqTtAa][,[:space:]]*([a-zA-Z]|$)`)
var svgNumber = regexp.MustCompile(`[+-]?(?:[0-9]*\.[0-9]+|[0-9]+\.?)(?:[eE][+-]?[0-9]+)?`)

func numeric(v string) (float64, bool) {
	x, err := strconv.ParseFloat(v, 64)
	return x, err == nil && math.Abs(x) <= 1e6
}

func attribute(tag, key, v string) bool {
	switch key {
	case "fill", "stroke":
		return v == "currentColor" || v == "none"
	case "fill-rule":
		return v == "evenodd" || v == "nonzero"
	case "stroke-linecap":
		return v == "round" || v == "butt" || v == "square"
	case "stroke-linejoin":
		return v == "round" || v == "miter" || v == "bevel"
	case "stroke-width", "stroke-miterlimit":
		n, ok := numeric(v)
		return ok && n >= 0
	case "opacity", "stroke-opacity", "fill-opacity":
		n, ok := numeric(v)
		return ok && n >= 0 && n <= 1
	}
	if !slices.Contains(strings.Fields(geometry[tag]), key) {
		return false
	}
	switch key {
	case "d":
		if !pathChars.MatchString(v) || missingArgs.MatchString(v) {
			return false
		}
		for _, value := range svgNumber.FindAllString(v, -1) {
			if _, ok := numeric(value); !ok {
				return false
			}
		}
		return true
	case "points", "viewBox":
		values := strings.Fields(strings.ReplaceAll(v, ",", " "))
		if len(values) < 4 || len(values)%2 != 0 {
			return false
		}
		nums := make([]float64, len(values))
		for i, value := range values {
			x, ok := numeric(value)
			if !ok {
				return false
			}
			nums[i] = x
		}
		return key != "viewBox" || len(nums) == 4 && nums[2] > 0 && nums[2] == nums[3]
	default:
		_, ok := numeric(v)
		return ok
	}
}

// Re-encode the checked subset for the renderer. No CSS, IRI, processing
// instruction, foreign namespace or document type reaches either client.
func checkedSVG(data []byte) ([]byte, []bool, error) {
	if len(data) > maxSVG {
		return nil, nil, fmt.Errorf("SVG 超过 %d KiB", maxSVG>>10)
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	type group struct {
		tag     string
		nonzero bool
	}
	var stack []group
	var winding []bool
	seen := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("SVG 格式错误: %w", err)
		}
		switch e := token.(type) {
		case xml.StartElement:
			tag := e.Name.Local
			parent := group{nonzero: true}
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			_, ok := geometry[tag]
			if !ok || (e.Name.Space != "" && e.Name.Space != svgNamespace) || (len(stack) == 0 && (seen || tag != "svg")) || (len(stack) > 0 && (tag == "svg" || parent.tag != "svg" && parent.tag != "g")) {
				return nil, nil, fmt.Errorf("不允许 SVG 元素 <%s> 或嵌套位置无效", tag)
			}
			seen = true
			next := group{tag, parent.nonzero}
			attrs := map[string]bool{}
			start := xml.StartElement{Name: xml.Name{Local: tag}}
			for _, a := range e.Attr {
				k, v := a.Name.Local, strings.TrimSpace(a.Value)
				if a.Name.Space != "" || attrs[k] {
					return nil, nil, fmt.Errorf("不允许 SVG 命名空间属性或重复属性 %s", k)
				}
				attrs[k] = true
				if k == "xmlns" && tag == "svg" && a.Value == svgNamespace {
					continue
				}
				if !attribute(tag, k, v) {
					return nil, nil, fmt.Errorf("不允许 <%s> 的 %s 属性或取值，请检查正方形 viewBox、几何参数和单色描边填充", tag, k)
				}
				if k == "fill-rule" {
					next.nonzero = v == "nonzero"
				}
				if v == "currentColor" {
					v = "#000000"
				}
				a.Value = v
				start.Attr = append(start.Attr, a)
			}
			if tag == "svg" {
				if !attrs["viewBox"] {
					return nil, nil, errors.New("SVG 需要正方形 viewBox")
				}
				// Match SVG defaults where oksvg differs.
				for k, v := range map[string]string{"stroke-width": "1", "stroke-linejoin": "miter"} {
					if !attrs[k] {
						start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: k}, Value: v})
					}
				}
			} else if tag != "g" {
				winding = append(winding, next.nonzero)
			}
			stack = append(stack, next)
			if err := enc.EncodeToken(start); err != nil {
				return nil, nil, err
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			if err := enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: e.Name.Local}}); err != nil {
				return nil, nil, err
			}
		case xml.CharData:
			if len(bytes.TrimSpace(e)) != 0 {
				return nil, nil, errors.New("SVG 只允许矢量图形")
			}
		case xml.Comment:
		default:
			return nil, nil, errors.New("SVG 不允许文档类型、指令或外部引用")
		}
	}
	if !seen || len(stack) != 0 {
		return nil, nil, errors.New("需要完整的 SVG 根元素")
	}
	if err := enc.Flush(); err != nil {
		return nil, nil, err
	}
	return out.Bytes(), winding, nil
}

func render(data []byte) (result []byte, err error) {
	// Malformed paths must not take down startup, including a renderer panic.
	defer func() {
		if recover() != nil {
			result = nil
			err = errors.New("SVG 路径无法转换，请检查图形参数")
		}
	}()
	raw, winding, err := checkedSVG(data)
	if err != nil {
		return nil, err
	}
	icon, err := oksvg.ReadIconStream(bytes.NewReader(raw), oksvg.StrictErrorMode)
	if err != nil {
		return nil, fmt.Errorf("SVG 无法转换: %w", err)
	}
	if len(icon.SVGPaths) != len(winding) {
		return nil, errors.New("SVG 含空图形或无效路径")
	}
	const size = 96
	box := icon.ViewBox
	scale := size / box.W
	icon.Transform = rasterx.Identity.Scale(scale, scale).Translate(-box.X, -box.Y)
	for i := range icon.SVGPaths {
		stroke := &icon.SVGPaths[i]
		stroke.UseNonZeroWinding = winding[i]
		stroke.LineWidth *= scale
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	icon.Draw(rasterx.NewDasher(size, size, rasterx.NewScannerGV(size, size, dst, dst.Bounds())), 1)
	var out bytes.Buffer
	if err = png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
