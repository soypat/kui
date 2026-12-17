package kuidom

import (
	"runtime"
	"strconv"
	"syscall/js"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/soypat/kui"
)

// InputConfig configures an [Input].
type InputConfig struct {
	// Events receives the translated events. Required. Its text buffer must hold the longest
	// text an input of the UI can have: what does not fit is lost whole, see [Input.Dropped].
	Events kui.EventWriter
	// Nanotime stamps events, in monotonic nanoseconds. Defaults to the time since Configure.
	Nanotime func() int64
	// ScrollStep is the scroll distance in CSS pixels of a line, for browsers that count the
	// turns of the wheel in lines. Defaults to 20. Most tell pixels, by the user's settings.
	ScrollStep float32
}

// Input translates the events of an HTML element to kui events. Positions and sizes are in CSS
// pixels. Browsers merge the moves of a pointer themselves, to one per frame. The mouse and pens
// are [kui.Event.Source] 0 and fingers 1 to 7. Configure it with Configure and use it from the main
// loop of the UI only, but for [Input.Wake].
type Input struct {
	el         js.Value
	w          kui.EventWriter
	nanotime   func() int64
	events     kui.EventBuilder // Stamps events and holds their modifiers.
	scrollStep float32
	width      int // Last size written, in CSS pixels.
	height     int
	scale      float64 // Pixels of the screen per CSS pixel.
	fingers    [8]int  // Identifiers plus 1 of the pointers that are sources 1 and up. Zero if free.
	pressed    uint8   // Bits of the sources pressed.
	touched    bool    // The last press was of a finger.
	dropped    int
	cursor     kui.Cursor
	buf        [1]kui.Event // A field so writing does not allocate.

	wake     chan struct{}
	timer    *time.Timer // Calls Wake.
	handling int         // Depth of handlers running. They nest: giving an element the focus is an event.
	painted  bool        // Frame returned true in this frame.
	late     bool        // And was called again after.
	framed   js.Func     // Called when the next frame begins.
	request  js.Value    // Identifies the last call asked for.

	listeners []listener
	observer  js.Value // ResizeObserver of el.
	resolved  js.Value // MediaQueryList that tells when scale changes.
	resized   js.Func
	pasted    js.Func // Receives the text of the clipboard.
	refused   js.Func
	limit     int // Most bytes of the clipboard of use.

	field field
}

type listener struct {
	on   js.Value
	name string
	f    js.Func
}

// Configure binds in to el, an HTML element that can have children, so not a <canvas> but its
// parent, and writes a [kui.EventResize] with the size of el, as it does when it changes. It gives el
// the keyboard's focus unless something in the page has it. Removes the listeners in had, if any.
func (in *Input) Configure(el js.Value, cfg InputConfig) error {
	if !el.Truthy() || cfg.Events == nil {
		return kui.ErrInvalidConfig
	}
	if cfg.Nanotime == nil {
		start := time.Now()
		cfg.Nanotime = func() int64 { return int64(time.Since(start)) }
	}
	if cfg.ScrollStep <= 0 {
		cfg.ScrollStep = 20
	}
	in.Close()
	*in = Input{el: el, w: cfg.Events, nanotime: cfg.Nanotime, scrollStep: cfg.ScrollStep, wake: make(chan struct{}, 1)}
	in.timer = time.AfterFunc(time.Hour, in.Wake)
	in.timer.Stop()
	in.events.Configure(kui.EventBuilderConfig{Nanotime: cfg.Nanotime})
	contain(el)
	el.Set("tabIndex", 0)
	style := el.Get("style")
	style.Set("outline", "none")
	style.Set("touchAction", "none") // Dragging a finger is an event, not the browser's scrolling.
	style.Set("userSelect", "none")
	style.Set("webkitUserSelect", "none")

	in.listen(el, "pointerdown", in.pointerDown)
	in.listen(el, "pointermove", in.pointerMove)
	in.listen(el, "pointerup", func(e js.Value) { in.pointerUp(e, kui.EventPointerUp) })
	in.listen(el, "pointercancel", func(e js.Value) { in.pointerUp(e, kui.EventPointerCancel) })
	in.listen(el, "pointerleave", in.pointerLeave)
	in.listen(el, "wheel", in.wheel)
	in.listen(el, "keydown", in.keyDown)
	in.listen(el, "keyup", in.keyUp)
	in.listen(el, "focusin", in.focusIn)
	in.listen(el, "focusout", in.focusOut)
	prevent := func(e js.Value) { e.Call("preventDefault") }
	in.listen(el, "mousedown", prevent) // Moves the focus, which is done by Mirror.
	in.listen(el, "contextmenu", prevent)
	in.field.configure(in)

	in.framed = js.FuncOf(func(js.Value, []js.Value) any {
		in.painted = false
		if in.late {
			in.late = false
			in.Wake()
		}
		return nil
	})
	in.resized = js.FuncOf(func(js.Value, []js.Value) any { in.resize(); return nil })
	in.observer = js.Global().Get("ResizeObserver").New(in.resized)
	in.observer.Call("observe", el)
	in.pasted = js.FuncOf(func(_ js.Value, a []js.Value) any { in.paste(a[0].String(), in.limit); return nil })
	in.refused = js.FuncOf(func(js.Value, []js.Value) any { in.dropped++; return nil })
	in.resize()
	if !in.elsewhere() {
		in.focus(el)
	}
	return nil
}

// Close removes what Configure added to the page. Nothing but Configure can be used after it.
func (in *Input) Close() {
	if in.el.IsUndefined() {
		return
	}
	for _, l := range in.listeners {
		l.on.Call("removeEventListener", l.name, l.f)
		l.f.Release()
	}
	in.observer.Call("disconnect")
	in.resolved.Call("removeEventListener", "change", in.resized)
	if in.painted {
		js.Global().Call("cancelAnimationFrame", in.request)
	}
	in.framed.Release()
	in.resized.Release()
	in.pasted.Release()
	in.refused.Release()
	in.field.el.Call("remove")
	in.timer.Stop()
	*in = Input{}
}

// listen calls f with the events of el called name.
func (in *Input) listen(el js.Value, name string, f func(e js.Value)) {
	fn := js.FuncOf(func(_ js.Value, a []js.Value) any {
		in.handling++
		f(a[0])
		in.handling--
		return nil
	})
	el.Call("addEventListener", name, fn, map[string]any{"passive": false})
	in.listeners = append(in.listeners, listener{on: el, name: name, f: fn})
}

// Wait sleeps until the browser has events or, if ok, until the clock of events reaches deadline,
// i.e. the one a UI's next timer is due at. Meanwhile the browser shows the page. The program sleeps
// at least a millisecond if deadline has passed, so that a UI that is always late does not freeze
// the page. [InputConfig.Nanotime] must advance while Wait sleeps.
func (in *Input) Wait(deadline int64, ok bool) {
	if ok {
		in.timer.Reset(max(time.Duration(deadline-in.nanotime()), time.Millisecond))
	}
	<-in.wake
	in.timer.Stop()
	for in.handling > 0 {
		runtime.Gosched() // The garbage collector stopped a handler midway.
	}
}

// Frame reports whether to paint now: the first time it is called in each frame the browser shows.
// Later in the frame it returns false, and Wait returns when the next begins, to ask again. So a loop
// that steps the UI with every event, as it must, does not paint frames nobody sees. While the page
// is hidden there are no frames. It costs nothing when there is nothing to paint.
func (in *Input) Frame() bool {
	if in.painted {
		in.late = true
		return false
	}
	in.painted = true
	in.request = js.Global().Call("requestAnimationFrame", in.framed)
	return true
}

// Wake makes Wait return, now or when next called. Any goroutine may call it, i.e. to show what it
// received.
func (in *Input) Wake() {
	select {
	case in.wake <- struct{}{}:
	default:
	}
}

// Scale returns the number of pixels of the screen per CSS pixel, as in the last
// [kui.EventResize] written.
func (in *Input) Scale() float32 { return float32(in.scale) }

// FramebufferSize returns the size in pixels of the screen of the element, which a <canvas> that
// fills it should have.
func (in *Input) FramebufferSize() (width, height int) {
	return int(float64(in.width)*in.scale + 0.5), int(float64(in.height)*in.scale + 0.5)
}

// Dropped returns the number of events dropped because they did not fit the writer, or because the
// browser did not let the page read the clipboard.
func (in *Input) Dropped() int { return in.dropped }

// Apply carries out the requests of a UI step: it sets the cursor shape and writes or reads the
// clipboard. The text of request r is text[r.Text.Start:r.Text.End()]. The clipboard's contents
// arrive later as a [kui.EventText], cut to the length the UI can use. Browsers give them to pages
// served with HTTPS only, and may ask the user first. Pasting in a text input needs neither.
func (in *Input) Apply(reqs []kui.Request, text []byte) {
	for i := range reqs {
		switch r := &reqs[i]; r.Kind {
		case kui.RequestCursor:
			in.setCursor(r.Cursor)
		case kui.RequestClipboardWrite:
			if r.Text.Len > 0 && uint64(r.Text.End()) <= uint64(len(text)) {
				in.copy(string(text[r.Text.Start:r.Text.End()]))
			}
		case kui.RequestClipboardRead:
			c := js.Global().Get("navigator").Get("clipboard")
			if !c.Truthy() || !c.Get("readText").Truthy() {
				in.dropped++
				continue
			}
			in.limit = int(r.Code)
			c.Call("readText").Call("then", in.pasted, in.refused)
		}
	}
}

func (in *Input) setCursor(c kui.Cursor) {
	shapes := [...]string{
		kui.CursorDefault: "default",
		kui.CursorPointer: "pointer",
		kui.CursorText:    "text",
		kui.CursorGrab:    "grab",
		kui.CursorResize:  "ew-resize",
	}
	if int(c) < len(shapes) && c != in.cursor {
		in.cursor = c
		in.el.Get("style").Set("cursor", shapes[c])
	}
}

// copy writes s to the clipboard, also in pages served with plain HTTP, which have no
// navigator.clipboard.
func (in *Input) copy(s string) {
	if c := js.Global().Get("navigator").Get("clipboard"); c.Truthy() {
		c.Call("writeText", s)
		return
	}
	doc := js.Global().Get("document")
	had := doc.Get("activeElement")
	area := doc.Call("createElement", "textarea")
	area.Set("value", s)
	area.Get("style").Set("cssText", "position:absolute;left:0;top:0;width:1px;height:1px;opacity:0")
	in.el.Call("appendChild", area)
	in.focus(area)
	area.Call("select")
	doc.Call("execCommand", "copy")
	if had.Truthy() {
		in.focus(had)
	}
	area.Call("remove")
}

// paste writes the first limit bytes of s as text, telling how many it cut. A zero limit is none.
func (in *Input) paste(s string, limit int) {
	if s != "" {
		in.writeText(s, limit)
	}
}

// writeText is paste for an empty s too, which deletes what is selected.
func (in *Input) writeText(s string, limit int) {
	const most = 1<<16 - 1 // What an event can tell the length of.
	if limit <= 0 || limit > most {
		limit = most
	}
	ev := in.events.NewEvent(kui.EventText)
	size := len(s)
	s = cut(s, limit)
	ev.DX = float32(size - len(s))
	if in.w.WriteTextEvent(ev, unsafe.Slice(unsafe.StringData(s), len(s))) != nil {
		in.dropped++
	}
	in.Wake()
}

func (in *Input) write(e kui.Event) {
	in.buf[0] = e
	in.dropped += 1 - in.w.WriteEvents(in.buf[:])
	in.Wake()
}

// resize writes the size of the element, unless it did not change or is not shown.
func (in *Input) resize() {
	win := js.Global()
	w, h, scale := in.el.Get("clientWidth").Int(), in.el.Get("clientHeight").Int(), win.Get("devicePixelRatio").Float()
	if scale != in.scale && scale > 0 {
		// Moving the window to another screen can change the scale alone.
		if in.resolved.Truthy() {
			in.resolved.Call("removeEventListener", "change", in.resized)
		}
		in.resolved = win.Call("matchMedia", "(resolution:"+strconv.FormatFloat(scale, 'f', -1, 64)+"dppx)")
		in.resolved.Call("addEventListener", "change", in.resized)
	}
	if w <= 0 || h <= 0 || scale <= 0 || w == in.width && h == in.height && scale == in.scale {
		return
	}
	in.width, in.height, in.scale = w, h, scale
	in.write(in.events.Resize(float32(w), float32(h), float32(scale)))
}

// setMods sets the modifiers of events to those of e.
func (in *Input) setMods(e js.Value) kui.KeyMods {
	var mods kui.KeyMods
	if e.Get("shiftKey").Bool() {
		mods |= kui.KeyModShift
	}
	if e.Get("ctrlKey").Bool() {
		mods |= kui.KeyModCtrl
	}
	if e.Get("altKey").Bool() {
		mods |= kui.KeyModAlt
	}
	if e.Get("metaKey").Bool() {
		mods |= kui.KeyModSuper
	}
	if mods&(kui.KeyModCtrl|kui.KeyModAlt) == kui.KeyModCtrl|kui.KeyModAlt && e.Call("getModifierState", "AltGraph").Bool() {
		mods &^= kui.KeyModCtrl | kui.KeyModAlt // How Windows tells AltGr, which types letters.
	}
	in.events.SetKeyMods(mods)
	return mods
}

// position returns where in the element e, an event of a pointer, is.
func (in *Input) position(e js.Value) (x, y float32) {
	r := in.el.Call("getBoundingClientRect")
	x = float32(e.Get("clientX").Float() - r.Get("left").Float() - in.el.Get("clientLeft").Float())
	y = float32(e.Get("clientY").Float() - r.Get("top").Float() - in.el.Get("clientTop").Float())
	return x, y
}

// source returns the source of the pointer of e. A new finger is given a free one if add. ok is false
// if the finger has none.
func (in *Input) source(e js.Value, add bool) (src uint8, ok bool) {
	if e.Get("pointerType").String() != "touch" {
		return 0, true
	}
	id := e.Get("pointerId").Int() + 1
	free := 0
	for i := len(in.fingers) - 1; i > 0; i-- {
		if in.fingers[i] == id {
			return uint8(i), true
		} else if in.fingers[i] == 0 {
			free = i
		}
	}
	if !add || free == 0 {
		return 0, false
	}
	in.fingers[free] = id
	return uint8(free), true
}

func (in *Input) pointer(kind kui.EventKind, e js.Value, src uint8, b kui.PointerButton) {
	in.setMods(e)
	ev := in.events.NewEvent(kind)
	ev.X, ev.Y = in.position(e)
	ev.Source, ev.Button = src, b
	in.write(ev)
}

func (in *Input) pointerDown(e js.Value) {
	src, ok := in.source(e, true)
	b := ToButton(e.Get("button").Int())
	if !ok || b == kui.ButtonNone {
		return
	}
	if e.Get("isTrusted").Bool() { // Scripts may make events of pointers there are not.
		in.el.Call("setPointerCapture", e.Get("pointerId"))
	}
	in.pressed |= 1 << src
	in.touched = src != 0
	in.field.refocus = true
	in.pointer(kui.EventPointerDown, e, src, b)
}

func (in *Input) pointerMove(e js.Value) {
	src, ok := in.source(e, false)
	if !ok {
		return
	}
	// Buttons pressed or released while another is are told as moves.
	if b := e.Get("button").Int(); b >= 0 && b < 5 {
		kind := kui.EventPointerUp
		if bit := [5]int{1, 4, 2, 8, 16}[b]; e.Get("buttons").Int()&bit != 0 {
			kind = kui.EventPointerDown
		}
		in.pointer(kind, e, src, ToButton(b))
		return
	}
	in.pointer(kui.EventPointerMove, e, src, kui.ButtonNone)
}

func (in *Input) pointerUp(e js.Value, kind kui.EventKind) {
	src, ok := in.source(e, false)
	if !ok {
		return
	}
	in.pressed &^= 1 << src
	in.field.refocus = true
	in.pointer(kind, e, src, ToButton(e.Get("button").Int()))
}

func (in *Input) pointerLeave(e js.Value) {
	src, ok := in.source(e, false)
	if !ok {
		return
	}
	in.fingers[src] = 0
	ev := in.events.NewEvent(kui.EventPointerLeave)
	ev.Source = src
	in.write(ev)
}

func (in *Input) wheel(e js.Value) {
	mods := in.setMods(e)
	if mods&kui.KeyModCtrl != 0 {
		return // Zooms the page.
	}
	e.Call("preventDefault")
	dx, dy := float32(e.Get("deltaX").Float()), float32(e.Get("deltaY").Float())
	if dx == 0 && mods&kui.KeyModShift != 0 {
		dx, dy = dy, 0 // Some browsers do it themselves.
	}
	switch e.Get("deltaMode").Int() {
	case 1: // Lines.
		dx, dy = dx*in.scrollStep, dy*in.scrollStep
	case 2: // Pages.
		dx, dy = dx*float32(in.width), dy*float32(in.height)
	}
	x, y := in.position(e)
	in.write(in.events.Scroll(x, y, dx, dy))
}

func keyOf(e js.Value) kui.Key {
	if k := ToKey(e.Get("code").String()); k != 0 {
		return k
	}
	return ToKey(e.Get("key").String()) // Keyboards on a screen tell no code. Most names are the same.
}

func (in *Input) keyDown(e js.Value) {
	mods := in.setMods(e)
	if in.field.node != 0 {
		in.field.keyDown(in, e, mods)
		return
	}
	k := keyOf(e)
	command := mods&(kui.KeyModCtrl|kui.KeyModSuper) != 0
	if k != 0 {
		in.write(in.events.KeyDown(k))
		if (navigates(k) || k == kui.KeySpace) && !command && mods&kui.KeyModAlt == 0 || k == kui.KeyA && command {
			e.Call("preventDefault")
		}
	}
	if s := e.Get("key").String(); !command {
		if r, n := utf8.DecodeRuneInString(s); n > 0 && n == len(s) {
			in.write(in.events.Rune(r))
		}
	}
}

func (in *Input) keyUp(e js.Value) {
	in.setMods(e)
	if k := keyOf(e); k != 0 {
		in.write(in.events.KeyUp(k))
	}
}

// focusIn writes that the element or its text field has the keyboard, if it was elsewhere.
func (in *Input) focusIn(e js.Value) {
	if !in.el.Call("contains", e.Get("relatedTarget")).Bool() {
		in.write(in.events.NewEvent(kui.EventFocus))
	}
	if in.field.node != 0 && e.Get("target").Equal(in.el) {
		in.focus(in.field.el)
	}
}

func (in *Input) focusOut(e js.Value) {
	if !in.el.Call("contains", e.Get("relatedTarget")).Bool() {
		in.write(in.events.NewEvent(kui.EventBlur))
	}
}

func (in *Input) focus(el js.Value) { el.Call("focus", map[string]any{"preventScroll": true}) }

// elsewhere reports whether the keyboard's focus is at a part of the page that is not in's.
func (in *Input) elsewhere() bool {
	doc := js.Global().Get("document")
	at := doc.Get("activeElement")
	return at.Truthy() && !at.Equal(doc.Get("body")) && !in.el.Call("contains", at).Bool()
}

// Mirror tells in which text the UI is editing, as it returns it after a step. Call it after each
// step, so the browser's text field has the same.
func (in *Input) Mirror(t kui.TextInput) { in.field.mirror(in, t) }
