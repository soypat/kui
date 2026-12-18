package kuiscene

import (
	"math/rand/v2"
	"slices"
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
			Memory:    NewMemory(MemoryConfig{MaxNodes: 7, TextBytes: 2 * len(text), MaxEvents: 16, RequestTextBytes: len(text)}),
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

// longEntry is a scene with a single focused entry of up to size bytes, and the clipboard buffer
// given, zero for the default.
type longEntry struct {
	k     *Scene
	w     *WidgetBuilder
	n     kui.Handle
	queue kui2go.EventSPSC
	now   int64
}

func newLongEntry(t *testing.T, text string, size, copyBytes int) (u *longEntry, err error) {
	t.Helper()
	eng := new(kui2go.LayoutBasic)
	if err := eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 8, FontMeasurer: widgetFont}); err != nil {
		t.Fatal(err)
	}
	u = &longEntry{k: new(Scene), w: new(WidgetBuilder)}
	err = u.k.Configure(Config{
		Memory:   NewMemory(MemoryConfig{MaxNodes: 7, TextBytes: 2 * size, MaxEvents: 32, RequestTextBytes: copyBytes}),
		Engine:   eng,
		Viewport: kui.Size{W: 200, H: 100},
	})
	if err == nil {
		err = u.w.Configure(u.k, WidgetConfig{FontMeasurer: widgetFont})
	}
	if err == nil {
		err = u.queue.Reset(make([]kui.Event, 16), make([]byte, 4096))
	}
	if err != nil {
		t.Fatal(err)
	}
	u.n = u.w.Entry(u.k.Root(), text, size)
	if err := u.w.Err(); err != nil {
		return u, err
	}
	if err := u.k.SetFocus(u.n); err != nil {
		t.Fatal(err)
	}
	u.step(t)
	return u, nil
}

func (u *longEntry) step(t *testing.T, evs ...kui.Event) {
	t.Helper()
	u.now += ms
	for i := range evs {
		evs[i].Time = u.now
	}
	if err := u.k.Step(u.now, evs, &u.queue); err != nil {
		t.Fatal(err)
	}
}

// paste steps with text s held by the queue, as hosts deliver clipboard contents.
func (u *longEntry) paste(t *testing.T, s string) {
	t.Helper()
	if err := u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText}, []byte(s)); err != nil {
		t.Fatal(err)
	}
	var evs [1]kui.Event
	u.queue.DrainEvents(evs[:])
	u.step(t, evs[:]...)
}

// TestEntryLongClipboard checks all of the text of a long entry can be pasted, copied and cut.
func TestEntryLongClipboard(t *testing.T) {
	const size = 1000
	u, err := newLongEntry(t, "", size, size)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("ñandú 世界 ", 100)
	want = want[:runeFloor(want, size)] // What fits.
	u.paste(t, strings.Repeat("ñandú 世界 ", 100))
	if got := u.k.Text(u.n); got != want {
		t.Fatalf("pasted %d bytes, want %d", len(got), len(want))
	}
	all, cut := withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyA)), withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyX))
	u.step(t, all, cut)
	r, _ := u.k.Requests()
	if len(r) != 1 || r[0].Kind != kui.RequestClipboardWrite || u.k.RequestText(&r[0]) != want || u.k.Text(u.n) != "" {
		t.Fatalf("cut: requests %+v, left %d bytes", r, len(u.k.Text(u.n)))
	}
	// In the middle, where the text after it must be kept.
	u.paste(t, "ab")
	u.step(t, events.KeyDown(kui.KeyArrowLeft))
	u.paste(t, "\x01"+strings.Repeat("x", 2*size)+"\n")
	if got := u.k.Text(u.n); got != "a"+strings.Repeat("x", size-3)+"b" {
		t.Fatalf("pasted in the middle: %d bytes, %q", len(got), got[max(len(got)-3, 0):])
	}
	if lo, hi := u.w.Selection(u.n); lo != size-2 || hi != size-2 {
		t.Fatalf("caret %d %d, want %d", lo, hi, size-2)
	}
}

// TestEntryTextCut checks text longer than its entry is reported, however it got there.
func TestEntryTextCut(t *testing.T) {
	text := func(s string, cut float32) func(t *testing.T, u *longEntry) {
		return func(t *testing.T, u *longEntry) {
			ev := kui.Event{Kind: kui.EventText, DX: cut}
			if err := u.queue.WriteTextEvent(ev, []byte(s)); err != nil {
				t.Fatal(err)
			}
			var evs [1]kui.Event
			u.queue.DrainEvents(evs[:])
			u.step(t, evs[:]...)
		}
	}
	set := func(s string) func(t *testing.T, u *longEntry) {
		return func(t *testing.T, u *longEntry) {
			if err := u.w.SetEntryText(u.n, s); err != nil {
				t.Fatal(err)
			}
			u.step(t)
		}
	}
	for _, c := range []struct {
		name, start string
		do          func(t *testing.T, u *longEntry)
		want        string
		need        uint32 // Zero for text that is not cut.
	}{
		{"typed, fits", "1234567", text("8", 0), "12345678", 0},
		{"typed", "12345678", text("9", 0), "12345678", 9},
		{"typed, half a rune of room", "1234567", text("ñ", 0), "1234567", 9},
		{"control character", "12345678", text("\n", 0), "12345678", 0},
		{"pasted, fits", "1234", text("5678", 0), "12345678", 0},
		{"pasted", "1234", text("567890", 0), "12345678", 10},
		{"cut by the host", "", text("12345678", 992), "12345678", 1000},
		{"cut by the host, at a rune", "", text("1234567", 2), "1234567", 9},
		{"cut by the host, with room left", "", text("12", 1), "12", 3},
		{"set, fits", "", set("12345678"), "12345678", 0},
		{"set", "1", set("1234567ñ"), "1234567", 9},
		{"created", "1234567890", func(*testing.T, *longEntry) {}, "12345678", 10},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, err := newLongEntry(t, c.start, 8, 8)
			if err != nil {
				t.Fatal(err)
			}
			c.do(t, u)
			if got := u.k.Text(u.n); got != c.want {
				t.Errorf("text %q, want %q", got, c.want)
			}
			var want []ErrorEvent
			if c.need != 0 {
				want = []ErrorEvent{{Node: u.n, Need: c.need, Kind: ErrTextCut}}
			}
			if got := u.k.Errors(); !slices.Equal(got, want) {
				t.Errorf("errors %+v, want %+v", got, want)
			}
			if u.step(t); len(u.k.Errors()) != 0 {
				t.Errorf("errors delivered twice: %+v", u.k.Errors())
			}
		})
	}
}

// TestEntryCutFull checks text that cannot be copied is not cut.
func TestEntryCutFull(t *testing.T) {
	u, err := newLongEntry(t, "keep me", 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	for u.k.Request(kui.Request{Kind: kui.RequestCursor}, "") == nil { // The host asks for nothing more this step.
	}
	u.step(t, withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyA)), withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyX)))
	if got := u.k.Text(u.n); got != "keep me" {
		t.Fatalf("cut without copying: left %q", got)
	}
}

// TestEntryCopyBytes checks an entry whose text could not be copied whole is not created.
func TestEntryCopyBytes(t *testing.T) {
	for _, c := range []struct {
		size, copyBytes int
		want            error
	}{{256, 0, nil}, {257, 0, ErrRequestText}, {1000, 999, ErrRequestText}, {1000, 1000, nil}} {
		if _, err := newLongEntry(t, "", c.size, c.copyBytes); err != c.want {
			t.Errorf("entry of %d, %d to copy: %v, want %v", c.size, c.copyBytes, err, c.want)
		}
	}
}

// TestEntrySetText checks a program can replace the text of the entry being edited with
// [Scene.SetText], shorter than where its caret is.
func TestEntrySetText(t *testing.T) {
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, 0, 64), make([]byte, 0, 256))
	for _, text := range []string{"", "ñ", "世"} {
		u, err := newLongEntry(t, "a long text", 16, 16)
		if err != nil {
			t.Fatal(err)
		}
		u.step(t, withMods(kui.KeyModShift, events.KeyDown(kui.KeyArrowLeft)))
		if err := u.k.SetText(u.n, text); err != nil {
			t.Fatal(err)
		}
		if lo, hi := u.w.Selection(u.n); lo != len(text) || hi != len(text) {
			t.Fatalf("%q: selection %d %d", text, lo, hi)
		}
		l.Clear()
		if err := u.k.Paint(&l); err != nil {
			t.Fatal(err)
		}
		u.step(t, events.Rune('x'))
		if got := u.k.Text(u.n); got != text+"x" {
			t.Fatalf("typed after %q: %q", text, got)
		}
	}
}

// TestEntryAltGr checks AltGr, Ctrl and Alt on Windows, types: in Polish AltGr+A is ą.
func TestEntryAltGr(t *testing.T) {
	u, err := newLongEntry(t, "cam", 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []kui.Key{kui.KeyA, kui.KeyC, kui.KeyX, kui.KeyV} {
		u.step(t, withMods(kui.KeyModCtrl|kui.KeyModAlt, events.KeyDown(key)), events.Rune('ą'))
		if r, _ := u.k.Requests(); len(r) != 0 {
			t.Fatalf("%v: requests %+v", key, r)
		}
	}
	if got := u.k.Text(u.n); got != "camąąąą" {
		t.Fatalf("typed %q", got)
	}
}

// TestEntryWindowBlur checks the caret shows only while the window has focus, where it was.
func TestEntryWindowBlur(t *testing.T) {
	u, err := newLongEntry(t, "text", 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	u.step(t, events.KeyDown(kui.KeyArrowLeft))
	u.step(t, events.NewEvent(kui.EventBlur))
	if _, ok := u.k.NextDeadline(); ok || u.k.State(u.n)&stateCaret != 0 || u.k.Focus() != u.n {
		t.Fatalf("blurred: timer %v, caret %v, focus %v", ok, u.k.State(u.n)&stateCaret != 0, u.k.Focus())
	}
	u.step(t, events.NewEvent(kui.EventFocus))
	lo, hi := u.w.Selection(u.n)
	if _, ok := u.k.NextDeadline(); !ok || u.k.State(u.n)&stateCaret == 0 || lo != 3 || hi != 3 {
		t.Fatalf("focused: timer %v, caret %v at %d %d", ok, u.k.State(u.n)&stateCaret != 0, lo, hi)
	}
}

// TestEntrySelect edits as hosts with text fields of their own do, with [kui.EventSelect] and
// [kui.EventText], checking against the same edits of a string.
func TestEntrySelect(t *testing.T) {
	const size = 64
	u, err := newLongEntry(t, "", size, size)
	if err != nil {
		t.Fatal(err)
	}
	texts := []string{"", "a", "ñ", "世界", "two words", "x😀y"}
	rng := rand.New(rand.NewPCG(1, 2))
	var evs [2]kui.Event
	edit := func(start, end int, s string) {
		u.queue.WriteEvents([]kui.Event{events.Select(start, end)})
		if err := u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText}, []byte(s)); err != nil {
			t.Fatal(err)
		}
		u.step(t, evs[:u.queue.DrainEvents(evs[:])]...)
	}
	want := ""
	for i := range 20000 {
		start := runeFloor(want, rng.IntN(len(want)+1))
		end := max(start, runeFloor(want, rng.IntN(len(want)+1)))
		s := texts[rng.IntN(len(texts))]
		edit(start, end, s)
		var errs []ErrorEvent
		if need := len(want) - (end - start) + len(s); need > size {
			errs = []ErrorEvent{{Node: u.n, Need: uint32(need), Kind: ErrTextCut}}
		}
		if got := u.k.Errors(); !slices.Equal(got, errs) {
			t.Fatalf("edit %d of [%d,%d) with %q: errors %+v, want %+v", i, start, end, s, got, errs)
		}
		s = s[:runeFloor(s, size-len(want)+end-start)]
		want = want[:start] + s + want[end:]
		in := u.w.TextInput()
		if in.Text != want || in.Start != start+len(s) || in.End != in.Start {
			t.Fatalf("edit %d of [%d,%d) with %q: %q, caret %d %d, want %q", i, start, end, s, in.Text, in.Start, in.End, want)
		}
	}
	// Ranges that are not of the text, which the program may have changed since, are cut to it.
	u.k.SetText(u.n, "añb")
	for _, c := range [][4]int{{0, 4, 0, 4}, {2, 3, 1, 3}, {3, 60, 3, 4}, {60, 64, 4, 4}} {
		u.step(t, events.Select(c[0], c[1]))
		if lo, hi := u.w.Selection(u.n); lo != c[2] || hi != c[3] {
			t.Errorf("select %d %d: %d %d, want %d %d", c[0], c[1], lo, hi, c[2], c[3])
		}
	}
	sel := []kui.Event{events.Select(0, 1), events.Rune('z')}
	if allocs := testing.AllocsPerRun(100, func() { u.step(t, sel...) }); allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}

// TestConfigureEditing checks that configuring the widgets again leaves the entry being edited as it
// was, unless it is not focused any more or the scene is another.
func TestConfigureEditing(t *testing.T) {
	long := strings.Repeat("long ", 20)
	newEdited := func() *longEntry {
		u, err := newLongEntry(t, long, 200, 200)
		if err != nil {
			t.Fatal(err)
		}
		u.step(t, withMods(kui.KeyModShift, events.KeyDown(kui.KeyArrowLeft)))
		if u.k.Style(u.n).Scroll.X == 0 || u.k.State(u.n)&stateCaret == 0 {
			t.Fatal("the entry does not scroll or has no caret")
		}
		return u
	}
	configure := func(u *longEntry) {
		if err := u.w.Configure(u.k, WidgetConfig{FontMeasurer: widgetFont}); err != nil {
			t.Fatal(err)
		}
	}

	u := newEdited()
	was, scroll := u.w.TextInput(), u.k.Style(u.n).Scroll
	configure(u)
	u.step(t)
	if in := u.w.TextInput(); in != was || u.k.Style(u.n).Scroll != scroll {
		t.Errorf("edits %+v scrolled by %v, was %+v by %v", in, u.k.Style(u.n).Scroll, was, scroll)
	}
	if u.step(t, events.Rune('x')); u.k.Text(u.n) != long[:len(long)-1]+"x" {
		t.Errorf("typed into %q", u.k.Text(u.n))
	}
	if _, blinks := u.k.NextDeadline(); !blinks {
		t.Error("the caret stopped blinking")
	}

	u = newEdited()
	u.k.SetFocus(0)
	configure(u) // Before the step that tells the entry.
	u.step(t)
	if in := u.w.TextInput(); in.Node != 0 || u.k.Style(u.n).Scroll.X != 0 || u.k.State(u.n)&stateCaret != 0 {
		t.Errorf("left, edits %+v scrolled by %v", in, u.k.Style(u.n).Scroll)
	}

	u = newEdited()
	if err := u.k.Configure(Config{Memory: u.k.mem, Engine: u.k.engine, Viewport: u.k.viewport}); err != nil {
		t.Fatal(err)
	}
	configure(u)
	if n := u.w.Entry(u.k.Root(), "new", 16); n != u.n || u.w.edit != (edit{}) {
		t.Errorf("in another scene, node %x, as was %x, is being edited: %+v", n, u.n, u.w.edit)
	}
}

// TestTextInputRemoved checks a host learns that the entry being edited is gone.
func TestTextInputRemoved(t *testing.T) {
	for _, gone := range []func(u *longEntry){
		func(u *longEntry) { u.k.RemoveNode(u.n) },
		func(u *longEntry) { u.k.SetFlags(u.n, FlagFocusable|FlagHidden) },
		func(u *longEntry) { u.k.SetFocus(0) },
	} {
		u, err := newLongEntry(t, "text", 16, 16)
		if err != nil {
			t.Fatal(err)
		}
		if in := u.w.TextInput(); in.Node != u.n {
			t.Fatalf("edited: %+v", in)
		}
		gone(u)
		u.step(t)
		if in := u.w.TextInput(); in != (kui.TextInput{}) {
			t.Fatalf("gone: %+v", in)
		}
	}
}
