package kuidom

import (
	"math"
	"unicode/utf8"

	"github.com/soypat/kui"
)

// Source is a [kui.Font] with the vertical metrics lines of text are placed with. A *lefevre.Font
// implements it.
type Source interface {
	kui.Font
	// VMetrics reports the vertical metrics in font units. descent is negative, below the baseline.
	VMetrics() (ascent, descent, lineGap, capHeight int16)
}

// FontConfig configures a [Font]. All fields are required.
type FontConfig struct {
	Font Source // Font measured.
	Data []byte // File of Font, i.e. TrueType, for the browser to draw with. It is copied.
	// Name is how the browser calls the font: ASCII letters, digits and hyphens, different from
	// the names of other fonts in the page.
	Name string
}

// Font is a font drawn by the browser and measured as kuilefevre's faces do: each rune advances
// whole pixels, with no kerning nor shaping. Runes the font has no glyph for are drawn with
// another one, in the width a face leaves for them. Configure it with Configure.
type Font struct {
	src   Source
	name  string
	sizes []fontSize
	// What the browser does, set by Configure.
	baseline func(size uint16, line int) float64 // From the top of lines of height line.
	width    func(size uint16, s string) float64 // Of s as drawn with no spacing.
	close    func()
}

// fontSize holds what is known of a font at a size.
type fontSize struct {
	size         uint16
	placed       bool // drawn is known.
	ascent, line int
	drawn        float64              // Where the browser draws the baseline in a line.
	advances     [utf8.RuneSelf]int32 // Finding these in the font took most of the time of layouts.
}

// at returns what is known of size. The pointer is valid until the next call.
func (f *Font) at(size uint16) *fontSize {
	for i := range f.sizes {
		if f.sizes[i].size == size {
			return &f.sizes[i]
		}
	}
	asc, desc, gap, _ := f.src.VMetrics()
	scale := float64(size) / float64(f.src.UnitsPerEm())
	f.sizes = append(f.sizes, fontSize{
		size:   size,
		ascent: int(math.Round(float64(asc) * scale)),
		line:   int(math.Round(float64(int(asc)-int(desc)+int(gap)) * scale)),
	})
	z := &f.sizes[len(f.sizes)-1]
	for r := range z.advances {
		z.advances[r] = int32(kui.FontAdvance(f.src, f.src.GlyphID(rune(r)), size))
	}
	return z
}

func (f *Font) advance(z *fontSize, r rune) int {
	if r < utf8.RuneSelf {
		return int(z.advances[r])
	}
	return kui.FontAdvance(f.src, f.src.GlyphID(r), z.size)
}

// stretch returns the pixels to add after each rune of s for the browser to make s as wide as it
// was measured.
func (f *Font) stretch(z *fontSize, s string) float64 {
	measured, runes, missing := 0, 0, false
	var own int64 // Width of s in font units.
	for _, r := range s {
		g := f.src.GlyphID(r)
		own += int64(f.src.GlyphAdvance(g))
		measured += f.advance(z, r)
		runes++
		missing = missing || g == 0
	}
	if runes == 0 {
		return 0
	}
	drawn := float64(own) * float64(z.size) / float64(f.src.UnitsPerEm())
	if missing {
		drawn = f.width(z.size, s)
	}
	return (float64(measured) - drawn) / float64(runes)
}

// Fonts maps the font identifiers of [kui.TextStyle] and of text draw commands to fonts: font i is
// Fonts[i]. Use the same for layouts, to measure, and for a [Painter]. It asks the browser nothing
// to measure, and allocates only the first time a size of a font is used.
type Fonts []Font

var _ kui.FontMeasurer = Fonts(nil)

// font returns the font of an identifier, or nil if there is none.
func (fs Fonts) font(id uint16) *Font {
	if int(id) >= len(fs) || fs[id].src == nil {
		return nil
	}
	return &fs[id]
}

// Measure implements [kui.FontMeasurer]. The width of s is the sum of its advances plus letter
// spacing; its height the font's line height. Text of a font there is not has no size.
func (fs Fonts) Measure(s string, st *kui.TextStyle) (w, h float32) {
	f := fs.font(st.FontID)
	if f == nil {
		return 0, 0
	}
	z := f.at(st.Size)
	width := 0
	for _, r := range s {
		width += f.advance(z, r) + int(st.LetterSpacing)
	}
	return float32(width), float32(z.line)
}

// MeasureRunes implements [kui.FontMeasurer].
func (fs Fonts) MeasureRunes(dst []float32, s string, st *kui.TextStyle) (n int) {
	f := fs.font(st.FontID)
	if f == nil {
		n = min(len(dst), utf8.RuneCountInString(s))
		clear(dst[:n])
		return n
	}
	z := f.at(st.Size)
	width := 0
	for _, r := range s {
		if n == len(dst) {
			break
		}
		width += f.advance(z, r) + int(st.LetterSpacing)
		dst[n] = float32(width)
		n++
	}
	return n
}
