package kuiscene

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
)

// wideFont measures runes of different widths, unlike widgetFont.
type wideFont struct{}

func (wideFont) Measure(s string, st *kui.TextStyle) (w, h float32) {
	for _, r := range s {
		w += float32(3+r%7) + float32(st.LetterSpacing)
	}
	return w, 13
}

func (m wideFont) MeasureRunes(dst []float32, s string, st *kui.TextStyle) (n int) {
	for i, r := range s {
		if n == len(dst) {
			break
		}
		dst[n], _ = m.Measure(s[:i+utf8.RuneLen(r)], st)
		n++
	}
	return n
}

// TestWidgetEntryHit checks pressing anywhere on a long text places the caret at the rune
// boundary nearest to the press.
func TestWidgetEntryHit(t *testing.T) {
	text := strings.Repeat("The quick brown ñandú, 世界. ", 8) // Over 200 runes.
	theme := DefaultTheme()
	theme.Text.LetterSpacing = 1
	eng, k, w := new(kui2go.LayoutBasic), new(Scene), new(WidgetBuilder)
	err := eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 8, FontMeasurer: wideFont{}})
	if err == nil {
		err = k.Configure(Config{
			Memory:    NewMemory(MemoryConfig{MaxNodes: 7, TextBytes: 2 * len(text), MaxEvents: 16}),
			Engine:    eng,
			Viewport:  kui.Size{W: 4000, H: 100}, // Wide, so the text does not scroll.
			RootStyle: kui.LayoutStyle{Width: kui.Grow(0, 0), Height: kui.Grow(0, 0)},
		})
	}
	if err == nil {
		err = w.Configure(k, WidgetConfig{Theme: theme, FontMeasurer: wideFont{}})
	}
	if err != nil {
		t.Fatal(err)
	}
	n := w.Entry(k.Root(), text, len(text))
	if err := k.Layout(); err != nil {
		t.Fatal(err)
	}
	st := &k.Visual(n).Text
	box, left := k.Bounds(n), k.Bounds(n).X+k.Style(n).Padding.Left
	width, _ := wideFont{}.Measure(text, st)
	if width > box.W {
		t.Fatalf("text of width %v overflows its entry of width %v", width, box.W)
	}
	evs := make([]kui.Event, 2)
	var now int64
	press := func(x float32) {
		now += 1000 * ms // Slower than a double tap.
		evs[0] = at(now, events.PointerDown(x, box.Y+box.H/2, kui.ButtonPrimary))
		evs[1] = at(now, events.PointerUp(x, box.Y+box.H/2, kui.ButtonPrimary))
		if err := k.Step(now, evs, nil); err != nil {
			t.Fatal(err)
		}
	}
	for x := float32(0); x < width+10; x += 1.5 {
		press(left + x)
		want, dist := 0, x
		for i := range len(text) + 1 {
			if !runeBoundary(text, i) {
				continue
			}
			if w, _ := (wideFont{}).Measure(text[:i], st); abs(w-x) < dist {
				want, dist = i, abs(w-x)
			}
		}
		if lo, hi := w.Selection(n); lo != want || hi != want {
			t.Fatalf("press at %v: caret %d %d, want %d", x, lo, hi, want)
		}
	}
	if allocs := testing.AllocsPerRun(100, func() { press(left + width/2) }); allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}
