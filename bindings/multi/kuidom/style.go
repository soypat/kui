package kuidom

import (
	"math"
	"strconv"

	"github.com/soypat/kui"
)

// visible reports whether c paints something with these fonts. GPU painters skip the same.
func (fs Fonts) visible(c *kui.DrawCmd) bool {
	switch c.Op {
	case kui.DrawRect, kui.DrawBorder, kui.DrawCircle:
		return c.Color.A != 0 && c.Rect.W > 0 && c.Rect.H > 0
	case kui.DrawLine:
		return c.Color.A != 0
	case kui.DrawText:
		font, size, _, _ := c.TextStyle()
		return c.Color.A != 0 && c.B != 0 && size != 0 && fs.font(font) != nil
	case kui.DrawImage:
		return (c.Color.A != 0 || c.Color == kui.Color{}) && c.Rect.W > 0 && c.Rect.H > 0
	case kui.DrawClipPush, kui.DrawCustom:
		return true
	}
	return false
}

// style appends to b the CSS that makes an element paint c, whose text is s, as GPU painters do. The
// element is the z-th of its parent, whose corner is at (x0, y0). Borders and paddings are none of
// its size. The CSS has all that matters, so that pages need none, but not what only a rule for
// every element of a page would change.
func (fs Fonts) style(b []byte, c *kui.DrawCmd, s string, x0, y0 float32, z int) []byte {
	r := c.Rect
	r.X -= x0
	r.Y -= y0
	b = append(b, "position:absolute;box-sizing:border-box;pointer-events:none;z-index:"...)
	b = strconv.AppendInt(b, int64(z), 10)
	b = append(b, ';')
	switch c.Op {
	case kui.DrawRect:
		b = box(b, r)
		b = radii(b, c.Radii, r)
		b = color(b, "background", c.Color)
	case kui.DrawBorder:
		b = box(b, r)
		b = radii(b, c.Radii, r)
		w := c.BorderWidths()
		if float32(w.Left)+float32(w.Right) >= r.W || float32(w.Top)+float32(w.Bottom) >= r.H {
			return color(b, "background", c.Color) // Nothing is left inside.
		}
		b = append(b, "border-style:solid;border-width:"...)
		for _, side := range [4]uint8{w.Top, w.Right, w.Bottom, w.Left} {
			b = strconv.AppendUint(b, uint64(side), 10)
			b = append(b, "px "...)
		}
		b = append(b, ';')
		b = color(b, "border-color", c.Color)
	case kui.DrawCircle:
		d := min(r.W, r.H)
		b = box(b, kui.Rect{X: r.X + (r.W-d)/2, Y: r.Y + (r.H-d)/2, W: d, H: d})
		b = append(b, "border-radius:50%;"...)
		b = color(b, "background", c.Color)
	case kui.DrawLine:
		// A box as long as the line with round ends past both, turned around its start. Browsers
		// round the place of boxes to whole pixels, but not how a transform moves them.
		w := max(c.LineWidth(), 1)
		length := float32(math.Hypot(float64(r.W), float64(r.H)))
		b = box(b, kui.Rect{W: length + w, H: w})
		b = property(b, "border-radius", w/2)
		b = property(b, "transform-origin", w/2)
		b = append(b, "transform:translate("...)
		b = pixels(b, r.X-w/2)
		b = append(b, ',')
		b = pixels(b, r.Y-w/2)
		b = append(b, ")rotate("...)
		b = strconv.AppendFloat(b, math.Atan2(float64(r.H), float64(r.W)), 'f', -1, 32)
		b = append(b, "rad);"...)
		b = color(b, "background", c.Color)
	case kui.DrawText:
		font, size, spacing, _ := c.TextStyle()
		f := &fs[font]
		t := f.at(size)
		if !t.placed {
			t.placed, t.drawn = true, f.baseline(size, t.line)
		}
		// The line is centered within the box of the command. Its baseline is a whole pixel.
		baseline := math.Round(float64(c.Rect.Y)+(float64(r.H)-float64(t.line))/2) + float64(t.ascent)
		b = property(b, "left", r.X)
		b = property(b, "top", float32(baseline-t.drawn-float64(y0)))
		b = f.font(b, size, t.line)
		b = property(b, "letter-spacing", float32(f.stretch(t, s)+float64(spacing)))
		b = append(b, "white-space:pre;direction:ltr;unicode-bidi:bidi-override;text-transform:none;text-indent:0;word-spacing:0;"...)
		b = color(b, "color", c.Color)
	case kui.DrawImage:
		b = box(b, r)
		b = radii(b, c.Radii, r)
		b = append(b, "image-rendering:pixelated;"...)
		if c.Color.A != 0 && c.Color.A != 255 {
			b = append(b, "opacity:"...)
			b = strconv.AppendFloat(b, float64(c.Color.A)/255, 'f', 4, 32)
			b = append(b, ';')
		}
	case kui.DrawClipPush:
		b = box(b, r)
		b = append(b, "overflow:hidden;"...)
	case kui.DrawCustom:
		b = box(b, r)
	}
	return b
}

// font appends the CSS that selects f with no shaping, in lines of height line.
func (f *Font) font(b []byte, size uint16, line int) []byte {
	b = append(b, "font:normal "...)
	b = strconv.AppendUint(b, uint64(size), 10)
	b = append(b, "px/"...)
	b = strconv.AppendInt(b, int64(line), 10)
	b = append(b, "px "...)
	b = append(b, f.name...)
	return append(b, ";font-kerning:none;font-variant-ligatures:none;text-rendering:geometricPrecision;"...)
}

func box(b []byte, r kui.Rect) []byte {
	b = property(b, "left", r.X)
	b = property(b, "top", r.Y)
	b = property(b, "width", max(r.W, 0))
	return property(b, "height", max(r.H, 0))
}

// radii appends corner radii no larger than GPU painters draw in r.
func radii(b []byte, radii kui.DrawRadii, r kui.Rect) []byte {
	if radii == (kui.DrawRadii{}) {
		return b
	}
	b = append(b, "border-radius:"...)
	for _, i := range [4]int{0, 1, 3, 2} { // Clockwise.
		b = pixels(b, min(float32(radii[i]), r.W/2, r.H/2))
		b = append(b, ' ')
	}
	return append(b, ';')
}

func color(b []byte, name string, c kui.Color) []byte {
	const hex = "0123456789abcdef"
	b = append(b, name...)
	b = append(b, ":#"...)
	for _, v := range [4]uint8{c.R, c.G, c.B, c.A} {
		b = append(b, hex[v>>4], hex[v&15])
	}
	return append(b, ';')
}

func property(b []byte, name string, v float32) []byte {
	b = append(b, name...)
	b = append(b, ':')
	b = pixels(b, v)
	return append(b, ';')
}

func pixels(b []byte, v float32) []byte {
	return append(strconv.AppendFloat(b, float64(v), 'f', -1, 32), "px"...)
}
