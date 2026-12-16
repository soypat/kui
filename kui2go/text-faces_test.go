package kui2go

import (
	"testing"
	"unicode/utf8"

	"github.com/soypat/kui"
)

// fixedFace has 8 pixel advances and 13 pixel lines, and glyphs for ASCII only.
type fixedFace struct{}

func (fixedFace) Metrics(uint16) (ascent, lineHeight int) { return 10, 13 }

func (fixedFace) Glyph(_ uint16, r rune) (mask []byte, w, h, dx, dy, advance int, ok bool) {
	return nil, 0, 0, 0, 0, 8, r < 128
}

func (fixedFace) Advances(dst []float32, _ uint16, s string) (width, runes int) {
	for range s {
		if dst != nil && runes == len(dst) {
			break
		} else if dst != nil {
			dst[runes] = 8
		}
		width += 8
		runes++
	}
	return width, runes
}

func TestTextFaces(t *testing.T) {
	faces := TextFaces{fixedFace{}}
	// Runes outside the font still advance.
	if w, h := faces.Measure("héllo世", &kui.TextStyle{LetterSpacing: 1}); w != 6*9 || h != 13 {
		t.Fatalf("measure: %vx%v", w, h)
	}
	if w, h := faces.Measure("hello", &kui.TextStyle{FontID: 1}); w != 0 || h != 0 {
		t.Fatalf("unknown font measured %vx%v", w, h)
	}
	if faces.Face(0) == nil || faces.Face(1) != nil {
		t.Fatal("Face")
	}
	st := kui.TextStyle{}
	dst := make([]float32, 8)
	if allocs := testing.AllocsPerRun(100, func() { faces.Measure("hello", &st); faces.MeasureRunes(dst, "hello", &st) }); allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}

// TestMeasureRunes checks measurers measure every prefix of a text as Measure does.
func TestMeasureRunes(t *testing.T) {
	const text = "héllo, 世\xff!"
	for name, m := range map[string]kui.FontMeasurer{
		"faces": TextFaces{fixedFace{}},
		"mono":  TextMono{CharWidth: 7.5, LineHeight: 13},
	} {
		for _, st := range []kui.TextStyle{{}, {LetterSpacing: 2}, {FontID: 1}} {
			all := utf8.RuneCountInString(text)
			for room := range all + 2 {
				dst := make([]float32, room)
				n := m.MeasureRunes(dst, text, &st)
				if n != min(room, all) {
					t.Fatalf("%s: measured %d runes of %d with room for %d", name, n, all, room)
				}
				end := 0
				for i, got := range dst[:n] {
					_, size := utf8.DecodeRuneInString(text[end:])
					end += size
					if want, _ := m.Measure(text[:end], &st); got != want {
						t.Errorf("%s %+v: rune %d ends at %v, want %v", name, st, i, got, want)
					}
				}
			}
		}
	}
}
