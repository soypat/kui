package kuidom

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/bindings/fonts/kuilefevre" // Bindings do not depend on each other: only to compare.
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/lefevre"
	"golang.org/x/image/font/gofont/goregular"
)

func goRegular(t testing.TB) *lefevre.Font {
	fnt := new(lefevre.Font)
	if err := fnt.LoadBytes(goregular.TTF, 0); err != nil {
		t.Fatal(err)
	}
	return fnt
}

// TestMeasure checks that text measures the same as with the faces of windows.
func TestMeasure(t *testing.T) {
	fnt := goRegular(t)
	sizes := []uint16{1, 11, 12, 13, 15, 18, 24, 100}
	var face kuilefevre.Face
	if err := face.Configure(kuilefevre.Config{Font: fnt, Sizes: sizes[:4]}); err != nil {
		t.Fatal(err)
	}
	gui, fonts := kui2go.TextFaces{&face}, Fonts{{src: fnt}}
	for _, size := range sizes {
		for _, spacing := range []uint16{0, 3} {
			for _, s := range []string{"", " ", "Motion gate", "rtsp://10.0.4.11/stream1", "ñandú año €", "日本 😀", "AVA fi\x00\xff"} {
				st := kui.TextStyle{Size: size, LetterSpacing: spacing}
				w, h := fonts.Measure(s, &st)
				if gw, gh := gui.Measure(s, &st); w != gw || h != gh {
					t.Errorf("%q at %d: %gx%g, in a window %gx%g", s, size, w, h, gw, gh)
				}
				for _, room := range []int{0, 3, 100} {
					a, b := make([]float32, room), make([]float32, room)
					n, gn := fonts.MeasureRunes(a, s, &st), gui.MeasureRunes(b, s, &st)
					if n != gn {
						t.Fatalf("%q: %d runes, in a window %d", s, n, gn)
					}
					for i := range a {
						if a[i] != b[i] {
							t.Errorf("%q at %d rune %d: %g, in a window %g", s, size, i, a[i], b[i])
						}
					}
				}
			}
		}
	}
	none := kui.TextStyle{FontID: 1, Size: 13}
	if w, h := fonts.Measure("abc", &none); w != 0 || h != 0 {
		t.Error("text of no font has a size")
	}
	st, dst := kui.TextStyle{Size: 13}, make([]float32, 8)
	if n := testing.AllocsPerRun(10, func() { fonts.Measure("hello ñ", &st); fonts.MeasureRunes(dst, "hello", &st) }); n != 0 {
		t.Error("allocations:", n)
	}
}

func BenchmarkMeasure(b *testing.B) {
	fonts, st := Fonts{{src: goRegular(b)}}, kui.TextStyle{Size: 13}
	s := strings.Repeat("/home/user/Some videos, ", 4)[:80]
	for b.Loop() {
		fonts.Measure(s, &st)
	}
}

func TestStyle(t *testing.T) {
	fonts := Fonts{{src: goRegular(t), name: "'go'",
		baseline: func(size uint16, line int) float64 { return 12.5 },
		width:    func(size uint16, s string) float64 { return 100 },
	}}
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, 0, 32), make([]byte, 0, 256))
	red, r := kui.RGBA(255, 16, 0, 128), kui.Rect{X: 15, Y: 27, W: 40, H: 20}
	one := kui.DrawBorders{Left: 1, Right: 2, Top: 3, Bottom: 4}
	for _, test := range []struct {
		draw func()
		want string // After what all commands have.
	}{
		{func() { l.Rect(1, r, red, kui.DrawRadii{}) }, "left:5px;top:7px;width:40px;height:20px;background:#ff100080;"},
		{func() { l.Rect(1, r, red, kui.DrawRadii{1, 2, 3, 400}) }, // As GPU painters, no radius above half the height.
			"left:5px;top:7px;width:40px;height:20px;border-radius:1px 2px 10px 3px ;background:#ff100080;"},
		{func() { l.Border(1, r, red, one, kui.DrawRadii{}) },
			"left:5px;top:7px;width:40px;height:20px;border-style:solid;border-width:3px 2px 4px 1px ;border-color:#ff100080;"},
		{func() { l.Border(1, r, red, kui.DrawBorders{Top: 10, Bottom: 10}, kui.DrawRadii{}) },
			"left:5px;top:7px;width:40px;height:20px;background:#ff100080;"},
		{func() { l.Add(kui.DrawCmd{Op: kui.DrawCircle, Node: 1, Rect: r, Color: red}) },
			"left:15px;top:7px;width:20px;height:20px;border-radius:50%;background:#ff100080;"},
		{func() { l.Line(1, kui.Point{X: 15, Y: 27}, kui.Point{X: 18, Y: 31}, 4, red) },
			"left:0px;top:0px;width:9px;height:4px;border-radius:2px;transform-origin:2px;transform:translate(3px,5px)rotate(0.9272952rad);background:#ff100080;"},
		{func() { l.Image(1, r, 7, kui.Color{}, kui.DrawRadii{}) }, "left:5px;top:7px;width:40px;height:20px;image-rendering:pixelated;"},
		{func() { l.Image(1, r, 7, kui.RGBA(1, 2, 3, 51), kui.DrawRadii{}) },
			"left:5px;top:7px;width:40px;height:20px;image-rendering:pixelated;opacity:0.2000;"},
		{func() { l.PushClip(1, r) }, "left:5px;top:7px;width:40px;height:20px;overflow:hidden;"},
		{func() { l.Custom(1, r, 1, 2) }, "left:5px;top:7px;width:40px;height:20px;"},
	} {
		l.Clear()
		test.draw()
		c := &l.Cmds()[0]
		if !fonts.visible(c) {
			t.Errorf("%v is not visible", c.Op)
		}
		const all = "position:absolute;box-sizing:border-box;pointer-events:none;z-index:3;"
		if got := string(fonts.style(nil, c, "", 10, 20, 3)); got != all+test.want {
			t.Errorf("%v:\n%s\nwant\n%s", c.Op, strings.TrimPrefix(got, all), test.want)
		}
	}

	// Text of 100 pixels in the browser is measured with whole advances.
	l.Clear()
	l.Text(1, r, red, "日本", 0, 13, 2, 0)
	z := fonts[0].at(13)
	w, _ := fonts.Measure("日本", &kui.TextStyle{Size: 13})
	got := string(fonts.style(nil, &l.Cmds()[0], "日本", 10, 20, 1))
	for _, want := range []string{
		"left:5px;",
		string(property(nil, "top", float32(27+(20-z.line+1)/2+z.ascent)-12.5-20)),
		string(property(nil, "letter-spacing", (w-100)/2+2)),
		"font:normal 13px/", "'go';", "color:#ff100080;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("text: %s\nwant %s", got, want)
		}
	}

	l.Clear()
	l.Rect(1, r, kui.RGBA(1, 2, 3, 0), kui.DrawRadii{})
	l.Rect(1, kui.Rect{W: -1, H: 5}, red, kui.DrawRadii{})
	l.Text(1, r, red, "", 0, 13, 0, 0)
	l.Text(1, r, red, "no such font", 1, 13, 0, 0)
	l.Image(1, r, 1, kui.RGBA(1, 2, 3, 0), kui.DrawRadii{})
	for i := range l.Cmds() {
		if fonts.visible(&l.Cmds()[i]) {
			t.Errorf("command %d is visible", i)
		}
	}
}

func TestEdit(t *testing.T) {
	letters := []rune("aaab ñ日😀")
	random := func(n int) string {
		r := make([]rune, rand.IntN(n+1))
		for i := range r {
			r[i] = letters[rand.IntN(len(letters))]
		}
		return string(r)
	}
	for range 100000 {
		a, b, c, d := random(4), random(3), random(3), random(4)
		old, text, caret := a+b+d, a+c+d, len(a+c)
		if rand.IntN(8) == 0 {
			caret = len(a) // Elsewhere, as after a deletion or by a script.
		}
		start, end, ins := edit(old, text, caret)
		if start > end || old[:start]+ins+old[end:] != text || !utf8.ValidString(old[:start]) || !utf8.ValidString(old[end:]) || !utf8.ValidString(ins) {
			t.Fatalf("%q to %q caret %d: [%d,%d) %q", old, text, caret, start, end, ins)
		}
		if caret == len(a+c) && start+len(ins) != caret {
			t.Fatalf("%q to %q caret %d: caret would be %d", old, text, caret, start+len(ins))
		}
		if i := len(a); offset(old, units(old[:i])) != i {
			t.Fatalf("%q: offset of the units of its first %d bytes is %d", old, i, offset(old, units(old[:i])))
		}
		if got := cut(old, 5); len(got) > 5 || !strings.HasPrefix(old, got) || !utf8.ValidString(got) || len(old) > 5 && len(got) < 2 {
			t.Fatalf("%q cut to %q", old, got)
		}
	}
}

func TestToKey(t *testing.T) {
	for code, want := range map[string]kui.Key{
		"KeyA": kui.KeyA, "KeyZ": kui.KeyZ, "Digit1": kui.Key1, "Digit9": kui.Key9, "Digit0": kui.Key0, "F1": kui.KeyF1, "F9": kui.KeyF9,
		"F12": kui.KeyF12, "Enter": kui.KeyEnter, "NumpadEnter": kui.KeyEnter, "ArrowUp": kui.KeyArrowUp, "MetaRight": kui.KeyRightSuper,
		"": 0, "a": 0, "Key": 0, "Keyñ": 0, "Digit": 0, "F": 0, "F0": 0, "F13": 0, "Numpad1": 0, "Unidentified": 0,
	} {
		if got := ToKey(code); got != want {
			t.Errorf("%q: %v, want %v", code, got, want)
		}
	}
	for b, want := range []kui.PointerButton{kui.ButtonPrimary, kui.ButtonTertiary, kui.ButtonSecondary, kui.ButtonBack, kui.ButtonForward, kui.ButtonNone} {
		if got := ToButton(b); got != want {
			t.Errorf("button %d: %v, want %v", b, got, want)
		}
	}
	if ToButton(-1) != kui.ButtonNone {
		t.Error("button -1")
	}
}
