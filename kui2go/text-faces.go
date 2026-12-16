package kui2go

import (
	"unicode/utf8"

	"github.com/soypat/kui"
)

var _ kui.FontMeasurer = TextFaces(nil)

// TextFaces maps the font identifiers of [kui.TextStyle] and of text draw commands to faces:
// font i is drawn and measured with TextFaces[i]. It implements [kui.FontMeasurer] with the glyph
// advances painters draw with, so measured and painted widths agree.
type TextFaces []kui.FontFace

// Face returns the face of font id, or nil if there is none.
func (fs TextFaces) Face(id uint16) kui.FontFace {
	if int(id) >= len(fs) {
		return nil
	}
	return fs[id]
}

// Measure implements [kui.FontMeasurer]. The width of s is the sum of its glyph advances, including
// those of glyphs the face does not have, plus letter spacing; its height the font's line height.
func (fs TextFaces) Measure(s string, st *kui.TextStyle) (w, h float32) {
	f := fs.Face(st.FontID)
	if f == nil {
		return 0, 0
	}
	width, runes := f.Advances(nil, st.Size, s)
	_, lineHeight := f.Metrics(st.Size)
	return float32(width + runes*int(st.LetterSpacing)), float32(lineHeight)
}

// MeasureRunes implements [kui.FontMeasurer]. Text of a font without a face has no width.
func (fs TextFaces) MeasureRunes(dst []float32, s string, st *kui.TextStyle) int {
	f := fs.Face(st.FontID)
	if f == nil {
		n := min(len(dst), utf8.RuneCountInString(s))
		clear(dst[:n])
		return n
	} else if len(dst) == 0 {
		return 0 // A nil dst would measure all of s.
	}
	_, n := f.Advances(dst, st.Size, s)
	var width float32
	for i, advance := range dst[:n] {
		width += advance + float32(st.LetterSpacing)
		dst[i] = width
	}
	return n
}
