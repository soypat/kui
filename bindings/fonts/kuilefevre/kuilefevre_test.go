package kuilefevre

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/kui/kui2go/kuiscene"
	"github.com/soypat/lefevre"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func goRegular(t testing.TB) *Face {
	t.Helper()
	fnt := new(lefevre.Font)
	if err := fnt.LoadBytes(goregular.TTF, 0); err != nil {
		t.Fatal(err)
	}
	var face Face
	if err := face.Configure(Config{Font: fnt, Sizes: []uint16{13, 24}}); err != nil {
		t.Fatal(err)
	}
	return &face
}

func TestConfigure(t *testing.T) {
	var face Face
	if err := face.Configure(Config{}); err != kui.ErrInvalidConfig {
		t.Fatal("want invalid config without a font, got", err)
	}
}

func TestGlyph(t *testing.T) {
	face := goRegular(t)
	mask, w, h, _, dy, adv, ok := face.Glyph(24, 'A')
	if !ok || w <= 0 || h <= 0 || len(mask) != w*h || dy >= 0 || adv <= 0 {
		t.Fatalf("unexpected glyph w=%d h=%d dy=%d adv=%d ok=%v len=%d", w, h, dy, adv, ok, len(mask))
	}
	var ink int
	for _, a := range mask {
		if a != 0 {
			ink++
		}
	}
	if ink == 0 {
		t.Fatal("glyph 'A' has no ink")
	}
	if mask, _, _, _, _, adv, ok := face.Glyph(24, ' '); !ok || len(mask) != 0 || adv <= 0 {
		t.Fatalf("space: ok=%v len=%d adv=%d", ok, len(mask), adv)
	}
	// Runes and sizes not rasterized still advance the pen.
	if _, _, _, _, _, adv, ok := face.Glyph(24, 'é'); ok || adv <= 0 {
		t.Fatalf("unrasterized rune: ok=%v adv=%d", ok, adv)
	}
	if _, _, _, _, _, adv, ok := face.Glyph(30, 'A'); ok || adv <= 0 {
		t.Fatalf("unrasterized size: ok=%v adv=%d", ok, adv)
	}
}

func TestMetrics(t *testing.T) {
	face := goRegular(t)
	a13, lh13 := face.Metrics(13)
	a24, lh24 := face.Metrics(24)
	if a13 <= 0 || a13 > lh13 || a24 <= a13 || lh24 <= lh13 {
		t.Fatalf("metrics: 13px ascent=%d line=%d, 24px ascent=%d line=%d", a13, lh13, a24, lh24)
	}
}

// TestAdvances checks glyphs advance by the font's advance whether they were rasterized or not,
// so text measured by kui2go.TextFaces fits where it is painted.
func TestAdvances(t *testing.T) {
	face := goRegular(t)
	for _, size := range []uint16{13, 30} {
		for _, r := range "Hello, wörld!" {
			_, _, _, _, _, adv, _ := face.Glyph(size, r)
			if want := kui.FontAdvance(face.font, face.font.GlyphID(r), size); adv != want {
				t.Errorf("%q at %d: advance %d, want %d", r, size, adv, want)
			}
		}
	}
}

// TestAdvancesOfText checks text advances by its glyphs' advances.
func TestAdvancesOfText(t *testing.T) {
	const text = "Hello, wörld 世!" // The font has no glyph for 世.
	face := goRegular(t)
	for _, size := range []uint16{13, 30} {
		var want []float32
		var sum int
		for _, r := range text {
			_, _, _, _, _, adv, _ := face.Glyph(size, r)
			want = append(want, float32(adv))
			sum += adv
		}
		if w, n := face.Advances(nil, size, text); w != sum || n != len(want) {
			t.Errorf("size %d: advance %d of %d runes, want %d of %d", size, w, n, sum, len(want))
		}
		dst := make([]float32, len(want)+1)
		if w, n := face.Advances(dst, size, text); w != sum || !slices.Equal(dst[:n], want) {
			t.Errorf("size %d: advances %v sum %d, want %v sum %d", size, dst[:n], w, want, sum)
		}
		if w, n := face.Advances(dst[:2], size, text); n != 2 || float32(w) != want[0]+want[1] {
			t.Errorf("size %d: advance %d of %d runes with room for 2", size, w, n)
		}
	}
	if w, n := new(Face).Advances(nil, 13, text); w != 0 || n != utf8.RuneCountInString(text) {
		t.Errorf("unconfigured face: advance %d of %d runes", w, n)
	}
}

// TestAdvancesReconfigured checks the advances of every ASCII rune against the font, also after the
// face is configured again with another font and sizes.
func TestAdvancesReconfigured(t *testing.T) {
	face := goRegular(t)
	mono := new(lefevre.Font)
	if err := mono.LoadBytes(gomono.TTF, 0); err != nil {
		t.Fatal(err)
	}
	for _, sizes := range [][]uint16{{13, 24}, {24}} {
		for _, size := range []uint16{13, 24} {
			for r := range rune(utf8.RuneSelf) {
				want := kui.FontAdvance(face.font, face.font.GlyphID(r), size)
				if got, _ := face.Advances(nil, size, string(r)); got != want {
					t.Fatalf("sizes %v: %q at %d advances %d, want %d", sizes, r, size, got, want)
				}
			}
		}
		if err := face.Configure(Config{Font: mono, Sizes: []uint16{24}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAllocs(t *testing.T) {
	face := goRegular(t)
	faces := kui2go.TextFaces{face}
	st := kui.TextStyle{Size: 13}
	dst := make([]float32, 8)
	allocs := testing.AllocsPerRun(100, func() {
		face.Glyph(13, 'g')
		face.Metrics(13)
		faces.Measure("hello", &st)
		faces.MeasureRunes(dst, "hello", &st)
	})
	if allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}

// benchText returns n runes of ASCII text.
func benchText(n int) string { return strings.Repeat("/home/user/Some videos, ", n/24+1)[:n] }

func BenchmarkMeasure(b *testing.B) {
	faces := kui2go.TextFaces{goRegular(b)}
	st := kui.TextStyle{Size: 13}
	for _, n := range []int{16, 80} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s := benchText(n)
			b.ReportAllocs()
			for b.Loop() {
				faces.Measure(s, &st)
			}
		})
	}
}

// BenchmarkEntryDrag measures selecting text of an entry by dragging, per pointer move.
func BenchmarkEntryDrag(b *testing.B) {
	faces := kui2go.TextFaces{goRegular(b)}
	for _, n := range []int{80, 1024} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var eng kui2go.LayoutBasic
			var scene kuiscene.Scene
			var widgets kuiscene.WidgetBuilder
			var events kui.EventBuilder
			err := eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 8, FontMeasurer: faces})
			if err == nil {
				err = scene.Configure(kuiscene.Config{
					Memory:    kuiscene.NewMemory(kuiscene.MemoryConfig{MaxNodes: 7, TextBytes: 2 * n, MaxEvents: 16}),
					Engine:    &eng,
					Viewport:  kui.Size{W: 10000, H: 100},
					RootStyle: kui.LayoutStyle{Width: kui.Grow(0, 0), Height: kui.Grow(0, 0)},
				})
			}
			if err == nil {
				err = widgets.Configure(&scene, kuiscene.WidgetConfig{FontMeasurer: faces})
			}
			if err != nil {
				b.Fatal(err)
			}
			entry := widgets.Entry(scene.Root(), benchText(n), n)
			var now int64
			step := func(ev kui.Event) {
				now += 1e6
				ev.Time = now
				if err := scene.Step(now, []kui.Event{ev}, nil); err != nil {
					b.Fatal(err)
				}
			}
			step(events.PointerMove(10, 10, 0))
			step(events.PointerDown(10, 10, kui.ButtonPrimary))
			step(events.PointerMove(200, 10, 0))
			if lo, hi := widgets.Selection(entry); lo == hi {
				b.Fatal("dragging selected nothing")
			}
			b.ReportAllocs()
			for b.Loop() {
				step(events.PointerMove(200+float32(now/1e6&1)*50, 10, 0))
			}
		})
	}
}
