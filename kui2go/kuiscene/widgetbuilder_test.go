package kuiscene

import (
	"slices"
	"strings"
	"testing"

	"github.com/soypat/kui"
)

func TestWidgetEntry(t *testing.T) {
	u := newWidgetUI(t)
	k, n := u.k, u.entry
	style := k.Style(n)
	style.Width = kui.Fixed(60) // Narrow, so text overflows and scrolls.
	k.SetStyle(n, &style)
	k.Layout()
	box := k.Bounds(n)
	pad := style.Padding.Left
	// Clicking between "he" and "llo" (7 pixel glyphs) places the caret there.
	u.clickAt(t, 1*ms, box.X+pad+2*7+2, box.Y+box.H/2)
	if k.Focus() != n {
		t.Fatal("entry not focused")
	}
	if lo, hi := u.w.Selection(n); lo != 2 || hi != 2 {
		t.Fatalf("caret %d %d", lo, hi)
	}
	if in := u.w.TextInput(); in.Node != n || in.Text != "hello" || in.Start != 2 || in.End != 2 || in.Max != 16 ||
		in.Box != (kui.Rect{X: box.X + pad, Y: box.Y + pad, W: 60 - 2*pad, H: 13}) {
		t.Fatalf("text input: %+v", in)
	}
	evs := u.typeText(t, 2*ms, "y")
	if _, ok := hasEvent(evs, n, EventChanged); !ok || k.Text(n) != "heyllo" {
		t.Fatalf("typing: %q", k.Text(n))
	}
	// Select everything after the caret and replace it with pasted text.
	u.key(t, 3*ms, kui.KeyEnd, kui.KeyModShift)
	u.typeText(t, 4*ms, ", world\n")
	if k.Text(n) != "hey, world" {
		t.Fatalf("paste: %q", k.Text(n))
	}
	// Word movement and deletion.
	u.key(t, 5*ms, kui.KeyArrowLeft, kui.KeyModCtrl)
	u.key(t, 6*ms, kui.KeyBackspace, kui.KeyModCtrl)
	if k.Text(n) != "world" {
		t.Fatalf("word delete: %q", k.Text(n))
	}
	u.key(t, 7*ms, kui.KeyDelete, 0)
	if k.Text(n) != "orld" {
		t.Fatalf("delete: %q", k.Text(n))
	}
	// Capacity is 16 bytes, so insertions are truncated at a rune boundary.
	u.key(t, 8*ms, kui.KeyEnd, 0)
	u.typeText(t, 9*ms, "1234567890xñ")
	if k.Text(n) != "orld1234567890x" {
		t.Fatalf("truncated insert: %q", k.Text(n))
	}
	// The text overflows the entry, which scrolls to keep the caret visible.
	if got, want := k.Style(n).Scroll.X, -float32(15*7-(60-2*pad-1)); got != want {
		t.Fatalf("entry scroll %v, want %v", got, want)
	}
	// Clipboard: select all, copy, cut and paste requests.
	u.key(t, 10*ms, kui.KeyA, kui.KeyModCtrl)
	u.key(t, 11*ms, kui.KeyC, kui.KeyModCtrl)
	r, _ := k.Requests()
	if len(r) != 1 || r[0].Kind != kui.RequestClipboardWrite || k.RequestText(&r[0]) != "orld1234567890x" {
		t.Fatalf("copy: %+v", r)
	}
	u.key(t, 12*ms, kui.KeyX, kui.KeyModSuper)
	if k.Text(n) != "" {
		t.Fatalf("cut: %q", k.Text(n))
	}
	u.key(t, 13*ms, kui.KeyV, kui.KeyModCtrl)
	if r, _ := k.Requests(); len(r) != 1 || r[0].Kind != kui.RequestClipboardRead || r[0].Code != 16 {
		t.Fatalf("paste request: %+v", r)
	}
	if _, ok := hasEvent(u.key(t, 14*ms, kui.KeyEnter, 0), n, EventActivate); !ok {
		t.Fatal("enter did not activate")
	}
	// Leaving the entry ends editing.
	k.SetText(n, strings.Repeat("long text ", 4)[:16])
	u.click(t, 15*ms, u.lbl)
	if k.Focus() != 0 || k.Style(n).Scroll.X != 0 || k.State(n)&stateCaret != 0 {
		t.Fatal("editing did not end")
	}
	if in := u.w.TextInput(); in != (kui.TextInput{}) {
		t.Fatalf("text input did not stop: %+v", in)
	}
}

func TestWidgetCaretBlink(t *testing.T) {
	u := newWidgetUI(t)
	k, n := u.k, u.entry
	k.SetFocus(n)
	u.step(t, 0)
	if k.State(n)&stateCaret == 0 {
		t.Fatal("caret hidden after focus")
	}
	half := u.w.theme.CaretBlink / 2
	if d, ok := k.NextDeadline(); !ok || d != half {
		t.Fatalf("blink deadline %d %v", d, ok)
	}
	u.step(t, half)
	if k.State(n)&stateCaret != 0 || !k.NeedsPaint() {
		t.Fatal("caret did not blink")
	}
	u.step(t, 2*half)
	if k.State(n)&stateCaret == 0 {
		t.Fatal("caret did not blink back")
	}
}

// TestWidgetSlider checks stepped sliders, which the behaviour table's slider has none of.
func TestWidgetSlider(t *testing.T) {
	u := newWidgetUI(t)
	s := u.w.Slider(u.k.Root(), 0.3, 4)
	if v := u.w.SliderValue(s); v < 0.249 || v > 0.251 {
		t.Fatalf("snapped value %v", v)
	}
	u.k.SetFocus(s)
	if e, ok := hasEvent(u.key(t, 1*ms, kui.KeyArrowRight, 0), s, EventChanged); !ok || e.Code != SliderMax/2 || u.w.SliderValue(s) < 0.499 || u.w.SliderValue(s) > 0.501 {
		t.Fatalf("step: %v %+v", u.w.SliderValue(s), e)
	}
	if u.w.Slider(u.k.Root(), 0, 256) != 0 || u.w.Err() != kui.ErrOutOfRange {
		t.Fatal("too many steps accepted")
	}
}

func TestWidgetScroll(t *testing.T) {
	u := newWidgetUI(t)
	k, n := u.k, u.scroll
	box := k.Bounds(n)
	thumb, scale, ok := u.w.scrollThumb(n, false)
	if !ok || thumb.H >= box.H || thumb.Y != box.Y {
		t.Fatalf("thumb %+v of %+v", thumb, box)
	}
	u.step(t, 1*ms, at(1*ms, events.Scroll(box.X+10, box.Y+10, 0, 20)))
	if k.Style(n).Scroll.Y != -20 {
		t.Fatalf("wheel: %v", k.Style(n).Scroll)
	}
	// Dragging the thumb scrolls proportionally.
	k.Layout()
	thumb, _, _ = u.w.scrollThumb(n, false)
	tx, ty := thumb.X+thumb.W/2, thumb.Y+thumb.H/2
	u.step(t, 2*ms,
		at(2*ms, events.PointerDown(tx, ty, kui.ButtonPrimary)),
		at(3*ms, events.PointerMove(tx, ty+10, 0)),
		at(4*ms, events.PointerUp(tx, ty+10, kui.ButtonPrimary)))
	if got, want := k.Style(n).Scroll.Y, -20-10*scale; got < want-0.01 || got > want+0.01 {
		t.Fatalf("thumb drag: scroll %v, want %v", got, want)
	}
	// Dragging content (a label) pans it back.
	k.Layout()
	before := k.Style(n).Scroll.Y
	lb := k.Bounds(u.items[3])
	x, y := lb.X+5, lb.Y+5
	u.step(t, 5*ms,
		at(5*ms, from(1, events.PointerDown(x, y, kui.ButtonPrimary))),
		at(6*ms, from(1, events.PointerMove(x, y+15, 0))),
		at(7*ms, from(1, events.PointerUp(x, y+15, kui.ButtonPrimary))))
	if got := k.Style(n).Scroll.Y; got != before+15 {
		t.Fatalf("pan: scroll %v, want %v", got, before+15)
	}
}

// TestScrollIdle checks that a press moving a little activates a button in a scroll container with
// nothing to scroll, and pans it otherwise.
func TestScrollIdle(t *testing.T) {
	u := newWidgetUI(t)
	btn := u.w.Button(u.scroll, "go")
	press := func(now int64) bool {
		u.k.Layout()
		x, y := center(u.k.Bounds(btn))
		_, ok := hasEvent(u.step(t, now,
			at(now, events.PointerDown(x, y, kui.ButtonPrimary)),
			at(now, events.PointerMove(x, y+5, 0)),
			at(now, events.PointerUp(x, y+5, kui.ButtonPrimary))), btn, EventActivate)
		return ok
	}
	u.k.ScrollBy(u.scroll, 0, 1000)
	if press(1*ms) || u.k.Style(u.scroll).Scroll.Y == 0 {
		t.Error("a drag from a button did not pan its container")
	}
	for _, h := range u.items {
		u.k.RemoveNode(h)
	}
	if !press(1000 * ms) {
		t.Error("a press moving a little did not activate the button")
	}
}

// TestScrollView scrolls a view too small for its content: text flexes first, dialogs stay put.
func TestScrollView(t *testing.T) {
	u := newWidgetUI(t)
	k, w, root := u.k, u.w, u.k.Root()
	st := k.Style(root)
	st.Padding = kui.InsetsAll(w.Theme().ScrollBarSize)
	k.SetStyle(root, &st)
	st = k.Style(u.scroll)
	st.Height = kui.Grow(30, 0)
	k.SetStyle(u.scroll, &st)
	text := w.Label(root, "some text long enough to take several lines in a narrow window")
	wide := w.Button(root, "wide")
	k.SetStyle(wide, &kui.LayoutStyle{Width: kui.Fixed(300), Height: kui.Fixed(40)})
	dialog := w.b().Box(root, &kui.LayoutStyle{
		Width: kui.Fixed(50), Height: kui.Fixed(50),
		Floating: kui.Floating{AttachTo: kui.AttachRoot, Element: kui.AttachCenterCenter, Parent: kui.AttachCenterCenter},
	}, &Visual{})
	nodes := []kui.Handle{dialog, w.Label(dialog, "a"), u.lbl, u.btn, u.chk, u.entry, u.slider, u.scroll, u.items[3], text, wide}
	now := int64(0)
	step := func(evs ...kui.Event) []NodeEvent {
		t.Helper()
		now += 1e9
		for i := range evs {
			evs[i].Time = now
		}
		return u.step(t, now, evs...)
	}
	resize := func(width, height float32) { step(kui.Event{Kind: kui.EventResize, X: width, Y: height}) }
	drag := func(x, y, dx, dy float32) []NodeEvent {
		return step(events.PointerDown(x, y, kui.ButtonPrimary), events.PointerMove(x+dx, y+dy, 0), events.PointerUp(x+dx, y+dy, kui.ButtonPrimary))
	}
	scrolled := func(what string, x, y float32) {
		t.Helper()
		if got := k.Style(root).Scroll; got != (kui.Point{X: -x, Y: -y}) {
			t.Errorf("%s: view scrolled by %+v, want %v, %v", what, got, -x, -y)
		}
	}
	boxes := func() (b []kui.Rect) {
		k.Layout()
		for _, h := range nodes {
			b = append(b, k.Bounds(h))
		}
		return b
	}
	const small, narrow = 200, 330 // Narrower than the wide button, and not.
	resize(small, 100)
	cropped := boxes()
	resize(600, 600)
	fitting, textH := boxes(), k.Bounds(text).H

	w.ScrollView(true)
	if got := boxes(); !slices.Equal(got, fitting) {
		t.Errorf("a view that fits changed: %v, want %v", got, fitting)
	}
	x, y := center(k.Bounds(wide))
	if _, ok := hasEvent(drag(x, y, 10, 0), wide, EventActivate); !ok {
		t.Error("press moving a little did not activate a button with nothing to scroll")
	}
	resize(narrow, 600)
	if got := k.ContentSize(root); got != (kui.Size{W: narrow, H: 600}) || k.Bounds(text).H <= textH {
		t.Errorf("text %v did not flex before the view scrolled: content %v", k.Bounds(text), got)
	}

	resize(small, 100)
	if got := boxes(); !slices.Equal(got, cropped) {
		t.Errorf("view not scrolled yet: %v, want it as cropped %v", got, cropped)
	}
	view, content := k.Bounds(root), k.ContentSize(root)
	if view != (kui.Rect{W: small, H: 100}) || content.W != 312 || content.H <= 200 {
		t.Fatalf("root %+v with content %+v", view, content)
	}
	step(events.Scroll(20, 10, 5, 7))
	w.ShowPopup(u.popup, true)
	k.Layout()
	if b, p := k.Bounds(u.btn), k.Bounds(u.popup); p.X != b.X || p.Y != b.Y+b.H+4 {
		t.Errorf("popup at %v left its button at %v", p, b)
	}
	w.ShowPopup(u.popup, false)
	for i, got := range boxes() {
		want := cropped[i]
		if i >= 2 { // Not the dialog nor its label.
			want.X, want.Y = want.X-5, want.Y-7
		}
		if got != want {
			t.Errorf("node %d at %v, want %v", i, got, want)
		}
	}
	i, _ := k.resolve(text)
	if line, b := k.mem.tree.NodeLines(int(i))[0].Rect, k.Bounds(text); line.X != b.X || line.Y != b.Y {
		t.Errorf("text at %v left its node at %v", line, b)
	}
	step(events.Scroll(20, 10, -1000, 1000))
	scrolled("clamped", 0, content.H-100)
	b := k.Bounds(u.scroll)
	k.ScrollBy(u.scroll, 0, 1000)
	k.ScrollBy(root, 0, b.Y-30)
	k.Layout()
	before := -k.Style(root).Scroll.Y
	b = k.Bounds(u.scroll)
	step(events.Scroll(b.X+5, b.Y+5, 0, 3))
	scrolled("rest of a scroll container", 0, before+3)

	// Bars drag, also over a button, which takes drags elsewhere to pan the view.
	b = k.Bounds(wide)
	k.ScrollBy(root, 0, b.Y-20)
	k.Layout()
	thumb, scale, ok := w.scrollThumb(root, false)
	b = k.Bounds(wide)
	if x, y = center(thumb.Intersect(b)); !ok || thumb.Intersect(b).Empty() {
		t.Fatalf("no thumb %v over button %v", thumb, b)
	}
	before = -k.Style(root).Scroll.Y
	if evs := drag(x, y, 0, -5); len(evs) == 0 || evs[0].Node != root {
		t.Errorf("thumb drag went elsewhere: %v", evs)
	}
	scrolled("vertical bar", 0, before-5*scale)
	step(events.Scroll(20, 10, 0, -1000))
	thumb, scale, _ = w.scrollThumb(root, true)
	x, y = center(thumb)
	drag(x, y, 5, 0)
	scrolled("horizontal bar", 5*scale, 0)
	x, y = center(k.Bounds(u.btn))
	if _, ok := hasEvent(drag(x, y, 0, -10), u.btn, EventActivate); ok {
		t.Error("panning the view from a button activated it")
	}
	scrolled("pan", 5*scale, 10)

	if allocs := testing.AllocsPerRun(20, func() {
		k.ScrollBy(root, 0, 1)
		k.Layout()
		u.paint.Clear()
		k.Paint(&u.paint)
	}); allocs != 0 {
		t.Error("allocations:", allocs)
	}
	resize(600, 600)
	scrolled("viewport grown", 0, 0)
	resize(small, 100)
	k.ScrollBy(root, 20, 20)
	if w.ScrollView(true); k.Style(root).Scroll != (kui.Point{X: -20, Y: -20}) {
		t.Error("switching on again scrolled back")
	}
	w.ScrollView(false)
	if got := boxes(); !slices.Equal(got, cropped) {
		t.Errorf("switched off: %v, want %v", got, cropped)
	}
}

// TestScrollViewRounding checks that views fit viewports their layout overshoots by a rounding error.
func TestScrollViewRounding(t *testing.T) {
	u := newWidgetUI(t)
	u.w.ScrollView(true)
	for size := float32(400); size < 1400; size++ {
		u.k.SetStyle(u.lbl, &kui.LayoutStyle{Width: kui.Fixed(37.3 + size/21), Height: kui.Fixed(11.1 + size/27)})
		u.k.SetViewport(kui.Size{W: size / 1.25, H: size / 1.1})
		u.k.Layout()
		if x, y := u.k.overflows(u.k.root); x || y {
			t.Fatalf("view of %+v scrolls in %+v", u.k.ContentSize(u.k.Root()), u.k.Bounds(u.k.Root()))
		}
	}
}

func TestWidgetFrameAllocs(t *testing.T) {
	u := newWidgetUI(t)
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, 0, 128), make([]byte, 0, 512))
	sb := u.k.Bounds(u.slider)
	scroll := u.k.Bounds(u.scroll)
	now := int64(0)
	frame := func() {
		now += 1e9
		u.click(t, now, u.btn)
		u.click(t, now+1*ms, u.chk)
		u.click(t, now+2*ms, u.entry)
		u.typeText(t, now+3*ms, "abc")
		u.key(t, now+4*ms, kui.KeyBackspace, kui.KeyModCtrl)
		u.step(t, now+5*ms,
			at(now+5*ms, events.PointerDown(sb.X+5, sb.Y+5, kui.ButtonPrimary)),
			at(now+6*ms, events.PointerMove(sb.X+sb.W/2, sb.Y+5, 0)),
			at(now+7*ms, events.PointerUp(sb.X+sb.W/2, sb.Y+5, kui.ButtonPrimary)),
			at(now+8*ms, events.Scroll(scroll.X+5, scroll.Y+5, 0, 7)))
		u.w.ShowPopup(u.popup, true)
		u.key(t, now+9*ms, kui.KeyEscape, 0)
		l.Clear()
		if err := u.k.Paint(&l); err != nil {
			t.Fatal(err)
		}
	}
	frame()
	if allocs := testing.AllocsPerRun(50, frame); allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}
