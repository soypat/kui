package kuidom

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/kui/kui2go/kuiscene"
	"golang.org/x/image/font/gofont/goregular"
)

var doc = js.Global().Get("document")

// newHost adds an element of 400 by 300 pixels to the page for the duration of a test.
func newHost(t *testing.T) js.Value {
	host := doc.Call("createElement", "div")
	host.Get("style").Set("cssText", "width:400px;height:300px")
	doc.Get("body").Call("prepend", host)
	t.Cleanup(func() { host.Call("remove") })
	return host
}

func newFonts(t *testing.T) Fonts {
	fonts := make(Fonts, 1)
	if err := fonts[0].Configure(FontConfig{Font: goRegular(t), Data: goregular.TTF, Name: "go-regular"}); err != nil {
		t.Fatal(err)
	}
	return fonts
}

func rectOf(el js.Value) (r kui.Rect) {
	b := el.Call("getBoundingClientRect")
	f := func(name string) float32 { return float32(b.Get(name).Float()) }
	return kui.Rect{X: f("x"), Y: f("y"), W: f("width"), H: f("height")}
}

func TestFontErrors(t *testing.T) {
	var f Font
	fnt := goRegular(t)
	for _, cfg := range []FontConfig{{}, {Font: fnt, Data: goregular.TTF}, {Font: fnt, Name: "a"}, {Font: fnt, Data: goregular.TTF, Name: "a;b"}} {
		if f.Configure(cfg) != kui.ErrInvalidConfig {
			t.Errorf("name %q taken", cfg.Name)
		}
	}
	if err := f.Configure(FontConfig{Font: fnt, Data: []byte("not a font"), Name: "a"}); err == nil {
		t.Error("the browser took something that is not a font")
	} else {
		t.Log(err)
	}
}

// TestText checks that text is as wide as measured and its baseline where windows have it.
func TestText(t *testing.T) {
	host, fonts := newHost(t), newFonts(t)
	var p Painter
	if err := p.Configure(host, PainterConfig{Fonts: fonts}); err != nil {
		t.Fatal(err)
	}
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, 0, 8), make([]byte, 0, 256))
	corner := rectOf(host)
	for _, size := range []uint16{9, 11, 12, 13, 15, 18, 40} {
		for _, spacing := range []uint16{0, 2} {
			for _, s := range []string{"Motion gate", "AVAVA To fi ffi", "  a  b ", "ñandú", "日本", "a😀b"} {
				box := kui.Rect{X: 10, Y: 50, W: 300, H: float32(size) + 10}
				l.Clear()
				l.Text(1, box, kui.RGB(0, 0, 0), s, 0, size, spacing, 0)
				p.Paint(&l)
				el := p.shown[0].el
				got := rectOf(el)
				w, line := fonts.Measure(s, &kui.TextStyle{Size: size, LetterSpacing: spacing})
				if math.Abs(float64(got.W-w)) > 0.1 || got.X != corner.X+10 {
					t.Errorf("%q at %d is %g wide at %g, want %g at 10", s, size, got.W, got.X-corner.X, w)
				}
				mark := doc.Call("createElement", "span")
				mark.Get("style").Set("cssText", "display:inline-block;width:0;height:0")
				el.Call("appendChild", mark)
				m := rectOf(mark)
				want := math.Round(float64(box.Y+(box.H-line)/2)) + float64(fonts[0].at(size).ascent)
				if base := float64(m.Y + m.H - corner.Y); math.Abs(base-want) > 0.02 {
					t.Errorf("%q at %d has its baseline at %g, want %g", s, size, base, want)
				}
				p.shown[0].text = "" // Its child is gone in the next paint.
			}
		}
	}
}

type images struct {
	pix   []byte
	asked int
}

func (m *images) Image(id uint32) (pix []byte, stride, w, h int, ok bool) {
	m.asked++
	return m.pix, 4 * 3, 2, 2, id == 1 // Rows are a pixel longer than the image.
}

func TestPainter(t *testing.T) {
	host := newHost(t)
	other := doc.Call("createElement", "p")
	host.Call("appendChild", other)
	im := &images{pix: make([]byte, 4*3*2)}
	for i := range im.pix {
		im.pix[i] = 255
	}
	video, customs := doc.Call("createElement", "video"), 0
	var p Painter
	err := p.Configure(host, PainterConfig{Fonts: newFonts(t), Images: im, Custom: func(*kui.DrawCmd) js.Value { customs++; return video }})
	if err != nil {
		t.Fatal(err)
	}
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, 0, 64), make([]byte, 0, 1024))
	red := kui.RGB(255, 0, 0)
	paint := func(shift float32, tint kui.Color, popup bool) {
		l.Clear()
		l.Rect(1, kui.Rect{W: 400, H: 300}, kui.RGB(9, 9, 9), kui.DrawRadii{})
		l.PushClip(2, kui.Rect{X: 20, Y: 20, W: 100, H: 100})
		l.Custom(3, kui.Rect{X: 30 + shift, Y: 30, W: 50, H: 40}, 7, 8)
		l.PushClip(4, kui.Rect{X: 40, Y: 40, W: 10, H: 10})
		l.Rect(4, kui.Rect{X: 40, Y: 40, W: 5, H: 5}, red, kui.DrawRadii{})
		l.PopClip(4)
		l.PopClip(2)
		if popup {
			l.Rect(8, kui.Rect{W: 10, H: 10}, red, kui.DrawRadii{})
		}
		l.Image(5, kui.Rect{X: 200, Y: 10, W: 20, H: 20}, 1, tint, kui.DrawRadii{})
		l.Text(6, kui.Rect{X: 200, Y: 100, W: 90, H: 20}, red, fmt.Sprint("popup ", popup), 0, 13, 0, 0)
		p.Paint(&l)
	}
	check := func(what string, styled, elements int) {
		t.Helper()
		n := host.Call("querySelectorAll", "*").Get("length").Int() - 2 // But other and video.
		if p.styled != styled || n != elements || customs != 1 {
			t.Errorf("%s: styled %d elements of %d, want %d of %d. Custom called %d times", what, p.styled, n, styled, elements, customs)
		}
	}
	corner := rectOf(host)
	at := func(i int) kui.Rect {
		r := rectOf(p.shown[i].el)
		r.X -= corner.X
		r.Y -= corner.Y
		return r
	}
	pixel := func() string {
		for i := range p.shown {
			if m := p.shown[i].image; m != nil {
				return m.ctx.Call("getImageData", 1, 1, 1, 1).Get("data").Call("join").String()
			}
		}
		return "none"
	}
	paint(0, kui.Color{}, false)
	check("first", 7, 7)
	if r := at(2); r != (kui.Rect{X: 30, Y: 30, W: 50, H: 40}) || !video.Get("parentNode").Equal(p.shown[2].el) {
		t.Error("custom command at", r)
	}
	if r := at(4); r != (kui.Rect{X: 40, Y: 40, W: 5, H: 5}) {
		t.Error("rectangle within clips at", r)
	}
	el := p.shown[2].el
	paint(0, kui.Color{}, false)
	check("again", 0, 7)
	paint(5, kui.Color{}, false)
	check("custom command moved", 1, 7)
	if !p.shown[2].el.Equal(el) || at(2).X != 35 {
		t.Error("the element of the custom command changed, or is not where it should")
	}
	paint(5, kui.Color{}, true)
	check("popup", 3, 8)
	if r := at(5); r != (kui.Rect{W: 10, H: 10}) {
		t.Error("popup at", r)
	}
	paint(5, kui.Color{}, false)
	check("no popup", 2, 7)

	if im.asked != 1 || pixel() != "255,255,255,255" {
		t.Error("image read", im.asked, "times, has", pixel())
	}
	im.pix[4*4+1] = 100 // Green of the last pixel.
	paint(5, kui.Color{}, false)
	if im.asked != 1 {
		t.Error("image read with nothing changed")
	}
	p.InvalidateImage(2)
	p.InvalidateImage(1)
	paint(5, kui.Color{}, false)
	if im.asked != 2 || pixel() != "255,100,255,255" {
		t.Error("image changed, read", im.asked, "times, has", pixel())
	}
	paint(5, kui.RGBA(51, 255, 0, 99), false)
	if pixel() != "51,100,0,255" {
		t.Error("tinted image has", pixel())
	}

	if err := p.Configure(host, PainterConfig{}); err != nil || host.Get("children").Get("length").Int() != 1 {
		t.Error("configured again:", err, host.Get("innerHTML"))
	}
}

// page is a UI in the page, with the same UI out of it, which is given the events of a window.
type page struct {
	ui, window struct {
		q     kui2go.EventSPSC
		eng   kui2go.LayoutBasic
		scene kuiscene.Scene
		w     kuiscene.WidgetBuilder
		entry kui.Handle
	}
	in     Input
	host   js.Value
	events []kui.Event // Of the last step of ui.
	clip   string      // Clipboard of window.
	now    int64
}

const entryMax = 40

func newPage(t *testing.T) *page {
	p := &page{host: newHost(t)}
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	check(p.ui.q.Reset(make([]kui.Event, 64), make([]byte, 1024)))
	check(p.window.q.Reset(make([]kui.Event, 64), make([]byte, 1024)))
	check(p.in.Configure(p.host, InputConfig{Events: &p.ui.q, Nanotime: func() int64 { p.now++; return p.now }}))
	t.Cleanup(p.in.Close)
	for _, u := range []*struct {
		q     kui2go.EventSPSC
		eng   kui2go.LayoutBasic
		scene kuiscene.Scene
		w     kuiscene.WidgetBuilder
		entry kui.Handle
	}{&p.ui, &p.window} {
		check(u.eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 16, FontMeasurer: kui2go.TextMono{CharWidth: 7, LineHeight: 13}}))
		check(u.scene.Configure(kuiscene.Config{
			Memory: kuiscene.NewMemory(kuiscene.MemoryConfig{MaxNodes: 15, TextBytes: 1024, MaxEvents: 64}), Engine: &u.eng, Viewport: kui.Size{W: 400, H: 300},
			RootStyle: kui.LayoutStyle{Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0)}}))
		check(u.w.Configure(&u.scene, kuiscene.WidgetConfig{FontMeasurer: kui2go.TextMono{CharWidth: 7, LineHeight: 13}}))
		u.entry = u.w.Entry(u.scene.Root(), "", entryMax)
		u.w.Button(u.scene.Root(), "button")
		check(u.w.Err())
	}
	p.step(t)
	return p
}

// step steps the UI in the page with the events written.
func (p *page) step(t *testing.T) {
	p.now++
	evs := make([]kui.Event, 64)
	p.events = evs[:p.ui.q.DrainEvents(evs)]
	if err := p.ui.scene.Step(p.now, p.events, &p.ui.q); err != nil {
		t.Fatal(err)
	}
	p.in.Apply(p.ui.scene.Requests())
	var credentials [4]kui.TextInput
	p.in.Mirror(p.ui.w.TextInput(), credentials[:p.ui.w.Credentials(credentials[:])])
}

// stepWindow steps the other UI with e, or with text if it is not empty.
func (p *page) stepWindow(t *testing.T, e kui.Event, text string) {
	u := &p.window
	p.now++
	e.Time = p.now
	if e.Kind != kui.EventText {
		u.q.Push(e)
	} else if err := u.q.WriteTextEvent(e, []byte(text)); err != nil {
		t.Fatal(err)
	}
	evs := make([]kui.Event, 64)
	if err := u.scene.Step(p.now, evs[:u.q.DrainEvents(evs)], &u.q); err != nil {
		t.Fatal(err)
	}
	reqs, _ := u.scene.Requests()
	for i := range reqs {
		if reqs[i].Kind == kui.RequestClipboardWrite {
			p.clip = strings.Clone(u.scene.RequestText(&reqs[i]))
		}
	}
}

func (p *page) press(code string, mods kui.KeyMods) (prevented bool) {
	e := js.Global().Get("KeyboardEvent").New("keydown", map[string]any{"code": code, "key": code, "bubbles": true, "cancelable": true,
		"ctrlKey": mods&kui.KeyModCtrl != 0, "shiftKey": mods&kui.KeyModShift != 0})
	return !doc.Get("activeElement").Call("dispatchEvent", e).Bool()
}

func (p *page) pointer(name string, x, y float32, id int, kind string, button, buttons int) {
	r := rectOf(p.host)
	p.host.Call("dispatchEvent", js.Global().Get("PointerEvent").New(name, map[string]any{"clientX": r.X + x, "clientY": r.Y + y,
		"pointerId": id, "pointerType": kind, "button": button, "buttons": buttons, "bubbles": true, "cancelable": true}))
}

// TestEditing edits at random through the browser, and in the same way a UI that gets the events
// of a window. Both must have the same text and selection after each edit, as must the field.
func TestEditing(t *testing.T) {
	p := newPage(t)
	b := p.ui.scene.Bounds(p.ui.entry)
	p.pointer("pointerdown", b.X+5, b.Y+5, 1, "mouse", 0, 1)
	p.step(t)
	p.pointer("pointerup", b.X+5, b.Y+5, 1, "mouse", 0, 0)
	p.step(t)
	p.window.scene.SetFocus(p.window.entry)
	p.stepWindow(t, kui.Event{Kind: kui.EventFocus}, "")
	if p.in.field.node == 0 || !p.in.field.focused() {
		t.Fatal("pressing an entry does not give its field the keyboard")
	}
	el := p.in.field.el
	compose := func(name string) {
		el.Call("dispatchEvent", js.Global().Get("CompositionEvent").New(name, map[string]any{"bubbles": true}))
	}
	texts := []string{"a", "a", " ", "ñ", "日本", "😀", "a longer text"}
	for i := range 4000 {
		op, s, mods := rand.IntN(12), texts[rand.IntN(len(texts))], kui.KeyMods(0)
		if rand.IntN(3) == 0 {
			mods |= kui.KeyModShift
		}
		if rand.IntN(5) == 0 {
			mods |= kui.KeyModCtrl
		}
		what := ""
		switch op {
		case 0, 1, 2:
			what = "type " + s
			doc.Call("execCommand", "insertText", false, s)
			p.stepWindow(t, kui.Event{Kind: kui.EventText}, s)
		case 3: // Two guesses of an input method and what the user chose.
			what = "compose " + s
			start, end := el.Get("selectionStart").Int(), el.Get("selectionEnd").Int()
			was := []rune(el.Get("value").String())
			if len(string(was))+10 > entryMax {
				continue // Windows tell only the last, so what is cut differs.
			}
			_ = end
			compose("compositionstart")
			for _, guess := range []string{"x", "xy"} {
				doc.Call("execCommand", "insertText", false, guess)
				p.step(t)
				el.Call("setSelectionRange", start, start+len(guess))
			}
			doc.Call("execCommand", "insertText", false, "é")
			compose("compositionend")
			p.stepWindow(t, kui.Event{Kind: kui.EventText}, "é")
		case 4:
			what = "select all"
			p.press("KeyA", kui.KeyModCtrl)
			p.stepWindow(t, kui.Event{Kind: kui.EventKeyDown, Code: uint32(kui.KeyA), KeyMods: kui.KeyModCtrl}, "")
		case 5:
			what = "cut"
			doc.Call("execCommand", "delete") // Cuts but for the clipboard.
			if lo, hi := p.window.w.Selection(p.window.entry); lo == hi {
				p.stepWindow(t, kui.Event{Kind: kui.EventKeyDown, Code: uint32(kui.KeyBackspace)}, "")
			} else {
				p.stepWindow(t, kui.Event{Kind: kui.EventKeyDown, Code: uint32(kui.KeyX), KeyMods: kui.KeyModCtrl}, "")
			}
		case 6: // By a menu or a screen reader.
			what = "select by the browser"
			text := p.window.scene.Text(p.window.entry)
			end := offset(text, rand.IntN(units(text)+1))
			start := offset(text, rand.IntN(units(text[:end])+1))
			el.Call("setSelectionRange", units(text[:start]), units(text[:end]))
			// The browser tells later.
			doc.Call("dispatchEvent", js.Global().Get("Event").New("selectionchange"))
			p.stepWindow(t, kui.Event{Kind: kui.EventSelect, Code: uint32(start), Len: uint16(end - start)}, "")
		default:
			code := []string{"ArrowLeft", "ArrowRight", "Home", "End", "Backspace", "Delete"}[rand.IntN(6)]
			what = fmt.Sprint(code, mods)
			if !p.press(code, mods) {
				t.Fatal("the browser handles", code)
			}
			p.stepWindow(t, kui.Event{Kind: kui.EventKeyDown, Code: uint32(ToKey(code)), KeyMods: mods}, "")
		}
		p.step(t)
		text, want := p.ui.scene.Text(p.ui.entry), p.window.scene.Text(p.window.entry)
		lo, hi := p.ui.w.Selection(p.ui.entry)
		wlo, whi := p.window.w.Selection(p.window.entry)
		if text != want || lo != wlo || hi != whi {
			t.Fatalf("%d, %s: %q [%d,%d), in a window %q [%d,%d)", i, what, text, lo, hi, want, wlo, whi)
		}
		flo, fhi := p.in.field.selection(el.Get("value").String())
		if el.Get("value").String() != text || flo != lo || fhi != hi {
			t.Fatalf("%d, %s: %q [%d,%d), the field has %q [%d,%d)", i, what, text, lo, hi, el.Get("value"), flo, fhi)
		}
	}
	if p.in.Dropped() != 0 {
		t.Error("dropped", p.in.Dropped())
	}

	// Leaving the entry gives the keyboard to the UI, without it ever being lost.
	p.pointer("pointerdown", 300, 250, 1, "mouse", 0, 1)
	p.step(t)
	p.step(t)
	for _, e := range p.events {
		if e.Kind == kui.EventBlur {
			t.Error("leaving the entry lost the keyboard")
		}
	}
	if p.ui.w.TextInput().Node != 0 || !doc.Get("activeElement").Equal(p.host) {
		t.Error("the keyboard is not the UI's after leaving the entry")
	}
}

func TestPaste(t *testing.T) {
	p := newPage(t)
	p.in.refocus = true
	p.ui.scene.SetFocus(p.ui.entry)
	p.step(t)
	paste := func(s string) {
		data := js.Global().Get("DataTransfer").New()
		data.Call("setData", "text/plain", s)
		p.in.field.el.Call("dispatchEvent", js.Global().Get("ClipboardEvent").New("paste", map[string]any{"clipboardData": data, "cancelable": true}))
		p.step(t)
	}
	paste(strings.Repeat("日", 2000))
	if got, want := p.ui.scene.Text(p.ui.entry), strings.Repeat("日", entryMax/3); got != want {
		t.Errorf("pasting too much: %q", got)
	}
	if len(p.events) != 1 || int(p.events[0].DX) != 6000-entryMax/3*3 || len(p.ui.scene.Errors()) != 1 {
		t.Error("the UI is not told of what was cut:", p.events, p.ui.scene.Errors())
	}
	p.press("KeyA", kui.KeyModCtrl)
	p.step(t)
	paste("") // I.e. an image.
	if p.ui.scene.Text(p.ui.entry) == "" {
		t.Error("pasting nothing deletes the selection")
	}
	paste("one\ntwo")
	if got := p.ui.scene.Text(p.ui.entry); got != "onetwo" {
		t.Errorf("pasted %q", got)
	}
}

// newLogin is newPage with a username and a password to log in with under its entry.
func newLogin(t *testing.T) (p *page, user, password kui.Handle) {
	p = newPage(t)
	user = p.ui.w.Credential(p.ui.scene.Root(), kui.PurposeUsername, "", 40)
	password = p.ui.w.Credential(p.ui.scene.Root(), kui.PurposePassword, "", 40)
	if err := p.ui.w.Err(); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if len(p.in.credentials) != 2 {
		t.Fatal(len(p.in.credentials), "fields of credentials")
	}
	return p, user, password
}

func dispatch(el js.Value, class, name string) {
	el.Call("dispatchEvent", js.Global().Get(class).New(name, map[string]any{"bubbles": true, "cancelable": true}))
}

// TestCredentialFields checks that the page has what password managers look for.
func TestCredentialFields(t *testing.T) {
	p, user, password := newLogin(t)
	inputs := p.host.Call("querySelectorAll", "form input")
	for i, want := range []struct {
		node        kui.Handle
		kind, token string
	}{{user, "text", "username"}, {password, "password", "current-password"}} {
		el := inputs.Index(i)
		if kind, token := el.Get("type").String(), el.Get("autocomplete").String(); kind != want.kind || token != want.token {
			t.Errorf("field %d is of type %s for %s, want %s for %s", i, kind, token, want.kind, want.token)
		}
		b, pad, h := p.ui.scene.Bounds(want.node), p.ui.scene.Style(want.node).Padding, rectOf(p.host)
		box := kui.Rect{X: h.X + b.X + pad.Left, Y: h.Y + b.Y + pad.Top, W: b.W - pad.Left - pad.Right, H: b.H - pad.Top - pad.Bottom}
		if got := rectOf(el); got != box {
			t.Errorf("field %d is at %v, want %v", i, got, box)
		}
		if at := doc.Call("elementFromPoint", box.X+box.W/2, box.Y+box.H/2); !at.Equal(el) {
			t.Errorf("field %d is under %v", i, at.Get("outerHTML"))
		}
		style := js.Global().Call("getComputedStyle", el)
		if style.Get("opacity").String() != "1" || style.Get("visibility").String() != "visible" || el.Get("name").String() != "" {
			t.Errorf("field %d: opacity %v, %v, name %q", i, style.Get("opacity"), style.Get("visibility"), el.Get("name"))
		}
		// But not seen.
		const clear = "rgba(0, 0, 0, 0)"
		selection := js.Global().Call("getComputedStyle", el, "::selection")
		for _, c := range []js.Value{style.Get("backgroundColor"), style.Get("webkitTextFillColor"), style.Get("caretColor"), selection.Get("backgroundColor")} {
			if c.String() != clear {
				t.Errorf("field %d shows something of color %v", i, c)
			}
		}
	}
	// Told only of the one being edited, as hosts that do not know of credentials are.
	p.in.refocus = true
	p.ui.scene.SetFocus(password)
	p.step(t)
	p.in.Mirror(p.ui.w.TextInput(), nil)
	if n := len(p.in.credentials); n != 1 || p.in.editing.el.Get("type").String() != "password" || !p.in.editing.focused() {
		t.Error("the field of a password is none of its own, of", n)
	}
}

// TestFill fills credentials in the ways password managers do.
func TestFill(t *testing.T) {
	for name, fill := range map[string]func(el js.Value, s string){
		// With events that have no key, and without focus.
		"browser": func(el js.Value, s string) {
			dispatch(el, "Event", "focus")
			dispatch(el, "Event", "keydown")
			el.Set("value", s)
			for _, name := range []string{"input", "change", "keyup", "blur"} {
				dispatch(el, "Event", name)
			}
		},
		"extension": func(el js.Value, s string) {
			el.Call("click")
			el.Call("focus")
			dispatch(el, "KeyboardEvent", "keydown")
			el.Set("value", s)
			for _, name := range []string{"keyup", "input", "change"} {
				dispatch(el, "Event", name)
			}
			el.Call("blur")
		},
		"script": func(el js.Value, s string) {
			el.Set("value", s)
			el.Call("dispatchEvent", js.Global().Get("Event").New("change"))
		},
	} {
		for _, focus := range []string{"nothing", "entry", "username", "password"} {
			for _, stepped := range []bool{false, true} { // The UI may step between events, or after them all.
				name := fmt.Sprintf("%s, with %s focused, stepping %v", name, focus, stepped)
				p, user, password := newLogin(t)
				p.in.refocus = true
				p.ui.scene.SetFocus(map[string]kui.Handle{"entry": p.ui.entry, "username": user, "password": password}[focus])
				p.step(t)
				p.step(t)
				for range 2 { // Again replaces it.
					for i, s := range []string{"gopher ñ", "hunter 2😀"} {
						fill(p.in.credentials[i].el, s)
						if stepped {
							p.step(t)
						}
					}
				}
				p.step(t)
				p.step(t)
				if u, pw, e := p.ui.scene.Text(user), p.ui.scene.Text(password), p.ui.scene.Text(p.ui.entry); u != "gopher ñ" || pw != "hunter 2😀" || e != "" {
					t.Errorf("%s: username %q, password %q, the other entry %q", name, u, pw, e)
				}
				if p.in.Dropped() != 0 || len(p.ui.scene.Errors()) != 0 {
					t.Errorf("%s: dropped %d, errors %v", name, p.in.Dropped(), p.ui.scene.Errors())
				}
				p.in.Close()
			}
		}
	}

	p, user, password := newLogin(t)
	fields := p.in.credentials
	for _, s := range []string{"before", strings.Repeat("x", 41)} {
		fields[1].el.Set("value", s)
		dispatch(fields[1].el, "Event", "input")
		p.step(t)
	}
	if got, el := p.ui.scene.Text(password), fields[1].el.Get("value").String(); got != "before" || el != "before" {
		t.Errorf("a password too long leaves %q, and %q in its field", got, el)
	}

	// The UI follows the focus, as that of the arrows of a phone's keyboard.
	fields[0].el.Call("focus")
	p.step(t)
	if p.ui.scene.Focus() != user || !fields[0].focused() {
		t.Error("the UI did not follow the focus to the username")
	}
	fields[1].el.Call("focus")
	p.step(t)
	if p.ui.scene.Focus() != password || !fields[1].focused() || p.in.editing != fields[1] {
		t.Error("the UI did not follow the focus to the password")
	}
	doc.Call("execCommand", "insertText", false, "after")
	p.step(t)
	if !p.press("Backspace", 0) {
		t.Error("the browser handles Backspace")
	}
	p.step(t)
	if got := p.ui.scene.Text(password); got != "beforeafte" && got != "aftebefore" {
		t.Errorf("edited, the password is %q", got)
	}
}

// TestPasswordSecret checks that a password is only in its field, which does not give it, and not once
// it is not shown.
func TestPasswordSecret(t *testing.T) {
	const secret = "hunter2"
	p, user, password := newLogin(t)
	var painter Painter
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, 0, 64), make([]byte, 0, 1024))
	if err := painter.Configure(p.host, PainterConfig{Fonts: newFonts(t)}); err != nil {
		t.Fatal(err)
	}
	p.in.refocus = true
	p.ui.scene.SetFocus(password)
	p.step(t)
	doc.Call("execCommand", "insertText", false, secret)
	p.press("KeyA", kui.KeyModCtrl)
	p.step(t)
	paint := func() string {
		l.Clear()
		if err := p.ui.scene.Paint(&l); err != nil {
			t.Fatal(err)
		}
		painter.Paint(&l)
		return p.host.Get("outerHTML").String()
	}
	html, el := paint(), p.in.editing.el
	if p.ui.scene.Text(password) != secret || strings.Contains(html, secret) || !strings.Contains(html, strings.Repeat("*", len(secret))) {
		t.Errorf("password %q painted as %s", p.ui.scene.Text(password), html)
	}
	if b := rectOf(el); !doc.Call("elementFromPoint", b.X+1, b.Y+b.H/2).Equal(el) {
		t.Error("what is painted is over the field")
	}
	for _, command := range []string{"copy", "cut"} {
		if el.Get("selectionEnd").Int() != len(secret) || doc.Call("execCommand", command).Bool() {
			t.Error("the browser can", command, "the password")
		}
	}

	// Showing the entry again later has the password, and the page nothing meanwhile.
	p.ui.scene.SetFlags(password, kuiscene.FlagFocusable|kuiscene.FlagHidden)
	p.step(t)
	p.step(t)
	if len(p.in.credentials) != 1 || el.Get("isConnected").Bool() || el.Get("value").String() != "" || !doc.Get("activeElement").Equal(p.host) {
		t.Errorf("hidden: %d fields, in the page %v with %q, the focus is at %v", len(p.in.credentials), el.Get("isConnected"), el.Get("value"), doc.Get("activeElement").Get("outerHTML"))
	}
	p.ui.scene.SetFlags(password, kuiscene.FlagFocusable)
	p.step(t)
	if len(p.in.credentials) != 2 || p.in.credentials[1].el.Get("value").String() != secret {
		t.Error("shown again without the password")
	}
	el = p.in.credentials[1].el
	p.ui.scene.RemoveNode(user)
	p.ui.scene.RemoveNode(password)
	p.step(t)
	if p.host.Call("querySelector", "form input").Truthy() || el.Get("value").String() != "" {
		t.Error("removed, but not from the page")
	}

	// Nor do entries leave what was written in them.
	p.ui.scene.SetFocus(p.ui.entry)
	p.step(t)
	doc.Call("execCommand", "insertText", false, secret)
	p.step(t)
	p.ui.scene.SetFocus(0)
	p.step(t)
	p.step(t)
	if p.ui.scene.Text(p.ui.entry) != secret || p.in.field.el.Get("value").String() != "" {
		t.Errorf("left an entry with %q, and its field with %q", p.ui.scene.Text(p.ui.entry), p.in.field.el.Get("value"))
	}
	p.ui.scene.SetFocus(p.ui.entry)
	p.step(t)
	if p.in.field.el.Get("value").String() != secret {
		t.Error("editing again without the text")
	}
}

// TestSubmit checks that submitting the form is an Enter, once, and never leaves the page.
func TestSubmit(t *testing.T) {
	p, _, password := newLogin(t)
	submits := 0
	count := js.FuncOf(func(_ js.Value, a []js.Value) any {
		if submits++; !a[0].Get("defaultPrevented").Bool() {
			t.Error("the page submits the form")
		}
		return nil
	})
	defer count.Release()
	doc.Call("addEventListener", "submit", count)
	defer doc.Call("removeEventListener", "submit", count)
	enters := func() (n int) {
		p.step(t)
		for _, e := range p.ui.scene.Events() {
			if e.Kind == kuiscene.EventActivate {
				n++
			}
		}
		return n
	}
	p.in.form.Call("requestSubmit")
	if n := enters(); n != 0 || submits != 1 {
		t.Errorf("submitted without editing: %d submits, %d activated", submits, n)
	}
	p.in.refocus = true
	p.ui.scene.SetFocus(password)
	p.step(t)
	p.in.form.Call("requestSubmit")
	if n := enters(); n != 1 || submits != 2 {
		t.Errorf("submitted: %d submits, %d activated", submits, n)
	}
	if !p.press("Enter", 0) || enters() != 1 || submits != 2 {
		t.Error("Enter is not the UI's alone")
	}
	at := js.Global().Get("location").Get("href").String()
	p.in.form.Call("submit")
	for range 2 { // Without credentials, then with.
		p.in.Submitted("gopher", "hunter2")
		p.ui.w.SetEntryText(password, "hunter2")
		p.ui.w.SetEntryText(p.ui.w.Credential(p.ui.scene.Root(), kui.PurposeUsername, "", 40), "gopher")
		if n := enters(); n != 0 {
			t.Error("telling password managers is an Enter")
		}
	}
	if submits != 4 {
		t.Error("password managers are told", submits-2, "times, want 2")
	}
	time.Sleep(50 * time.Millisecond)
	if now := js.Global().Get("location").Get("href").String(); now != at {
		t.Errorf("went from %s to %s", at, now)
	}
	sheets := func() int { return doc.Get("adoptedStyleSheets").Length() }
	before := sheets()
	p.in.Close()
	if n := sheets(); n != before-1 || p.host.Get("children").Length() != 0 {
		t.Errorf("closed, leaves %s and %d style sheets of %d", p.host.Get("innerHTML"), n, before)
	}
}

// TestSubmitted checks that password managers are told what the server accepted, and not what the user
// typed while it answered, which stays in the UI.
func TestSubmitted(t *testing.T) {
	var stored, read string
	store := js.FuncOf(func(_ js.Value, a []js.Value) any {
		stored = a[0].Get("id").String() + " " + a[0].Get("password").String()
		return js.Global().Get("Promise").Call("resolve")
	})
	defer store.Release()
	credentials := js.Global().Get("navigator").Get("credentials")
	credentials.Set("store", store)
	defer credentials.Delete("store")
	var p *page
	submit := js.FuncOf(func(js.Value, []js.Value) any { // As extensions do.
		read = ""
		for _, f := range p.in.credentials {
			read += f.el.Get("value").String() + " "
		}
		return nil
	})
	defer submit.Release()
	doc.Call("addEventListener", "submit", submit)
	defer doc.Call("removeEventListener", "submit", submit)

	p, user, password := newLogin(t)
	expect := func(name, wantRead, wantStored string) {
		t.Helper()
		if read != wantRead || stored != wantStored {
			t.Errorf("%s: fields have %q, stored %q, want %q and %q", name, read, stored, wantRead, wantStored)
		}
		read, stored = "", ""
	}
	p.ui.w.SetEntryText(user, "gopher")
	p.ui.w.SetEntryText(password, "accepted")
	p.in.refocus = true
	p.ui.scene.SetFocus(password)
	p.step(t)
	doc.Call("execCommand", "insertText", false, "X")
	p.step(t)
	p.in.Submitted("gopher", "accepted")
	expect("edited since", "gopher accepted ", "gopher accepted")
	p.step(t)
	time.Sleep(20 * time.Millisecond) // For the browser to tell of selections.
	p.step(t)
	if got, el := p.ui.scene.Text(password), p.in.editing.el.Get("value").String(); got != "acceptedX" || el != got {
		t.Errorf("after submitting the entry has %q and its field %q", got, el)
	}
	if start, end := p.ui.w.Selection(password); start != len("acceptedX") || end != start {
		t.Errorf("after submitting [%d,%d) is selected", start, end)
	}

	p.in.Submitted("gopher", "")
	expect("username alone", "gopher acceptedX ", "")

	p.ui.w.Credential(p.ui.scene.Root(), kui.PurposeNewPassword, "", 40)
	p.step(t)
	p.in.Submitted("gopher", "new")
	expect("password changed", "gopher acceptedX new ", "gopher new")
}

// TestHostile has the page, its scripts and the program do anything at random, in any order: events of
// the wrong class, fields edited while their entry is removed, hidden or loses the focus, and text
// inputs no UI has. Nothing may panic, which ends the program, no password may be cut nor be anywhere
// but in its entry and field, and once things settle fields have what their entries do.
func TestHostile(t *testing.T) {
	const secretRunes = "QЖ😈"
	secrets := []string{"Q", "QЖ", "😈 Q", "Q\tЖ", "", strings.Repeat("Q", 40), strings.Repeat("Ж", 21), strings.Repeat("Q", 70000)}
	plain := []string{"a", "ñ", "gopher", "", "two words", "\ta", strings.Repeat("x", 41)}
	names := []string{"pointerdown", "pointermove", "pointerup", "pointercancel", "pointerleave", "wheel", "keydown", "keyup", "focusin", "focusout",
		"mousedown", "contextmenu", "input", "change", "compositionstart", "compositionend", "beforeinput", "paste", "submit", "selectionchange"}
	classes := []string{"Event", "MouseEvent", "PointerEvent", "WheelEvent", "KeyboardEvent", "InputEvent", "FocusEvent", "CompositionEvent", "ClipboardEvent", "SubmitEvent"}
	filled := 0
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 0))
		p, user, password := newLogin(t)
		var trace []string
		log := func(format string, args ...any) { trace = append(trace, fmt.Sprintf(format, args...)) }
		fatalf := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d: %s\n%s", seed, fmt.Sprintf(format, args...), strings.Join(trace[max(len(trace)-20, 0):], "\n"))
		}
		defer func() {
			if e := recover(); e != nil {
				fatalf("panic: %v", e)
			}
		}()
		scene, w := &p.ui.scene, &p.ui.w
		// textFor returns what to write in el, of a password or not.
		textFor := func(el js.Value) string {
			if el.Get("className").String() == credentialClass && el.Get("autocomplete").String() == "current-password" {
				return secrets[r.IntN(len(secrets))]
			}
			return plain[r.IntN(len(plain))]
		}
		was := ""
		check := func() {
			got := scene.Text(password)
			if got != was && got != "" {
				filled++
			}
			was = strings.Clone(got)
			if s := scene.Text(user) + scene.Text(p.ui.entry); strings.ContainsAny(s, secretRunes) {
				fatalf("a password is in another entry, %q", s)
			}
			if s := p.host.Get("outerHTML").String(); strings.ContainsAny(s, secretRunes) {
				fatalf("a password is in the page, %s", s)
			}
		}
		for range 150 {
			targets := []js.Value{p.host, p.in.field.el, doc.Get("activeElement")}
			for _, f := range p.in.credentials {
				targets = append(targets, f.el, f.el)
			}
			el := targets[r.IntN(len(targets))]
			isField := el.Get("tagName").String() == "INPUT"
			id := el.Get("tagName").String() + " " + el.Get("autocomplete").String()
			switch op := r.IntN(13); op {
			case 0: // Fill, telling with events of any class.
				if !isField {
					continue
				}
				s := textFor(el)
				log("fill %s with %.60q", id, s)
				el.Set("value", s)
				told := []string{"input", "change"}[r.IntN(2)] // With one of these at least.
				for _, name := range []string{"keydown", "input", "keyup", "change"} {
					if name == told || r.IntN(2) > 0 {
						dispatch(el, classes[r.IntN(len(classes))], name)
					}
				}
			case 1:
				log("focus %s", id)
				el.Call("focus")
			case 2:
				log("blur %s", id)
				el.Call("blur")
			case 3:
				at := doc.Get("activeElement")
				s := textFor(at)
				log("type %.60q in %v", s, at.Get("autocomplete"))
				if len(s) < 100 {
					doc.Call("execCommand", "insertText", false, s)
				}
			case 4:
				if !isField {
					continue
				}
				s := textFor(el)
				log("paste %.60q in %s", s, id)
				data := js.Global().Get("DataTransfer").New()
				data.Call("setData", "text/plain", s)
				el.Call("dispatchEvent", js.Global().Get("ClipboardEvent").New("paste", map[string]any{"clipboardData": data, "cancelable": true, "bubbles": true}))
			case 5:
				class, name := classes[r.IntN(len(classes))], names[r.IntN(len(names))]
				log("%s %s at %s", class, name, id)
				dispatch(el, class, name)
			case 6:
				n := []kui.Handle{user, password, p.ui.entry}[r.IntN(3)]
				f := []kuiscene.Flags{kuiscene.FlagFocusable, kuiscene.FlagFocusable, kuiscene.FlagFocusable | kuiscene.FlagHidden, kuiscene.FlagFocusable | kuiscene.FlagDisabled}[r.IntN(4)]
				log("flags of %x: %b", n, f)
				scene.SetFlags(n, f)
			case 7:
				n := []kui.Handle{user, password, p.ui.entry, 0}[r.IntN(4)]
				log("the program focuses %x", n)
				scene.SetFocus(n)
			case 8:
				if r.IntN(4) > 0 {
					continue
				}
				log("the program replaces the password")
				scene.RemoveNode(password)
				password = w.Credential(scene.Root(), kui.PurposePassword, "", 40)
				was = ""
			case 9:
				code := []string{"ArrowLeft", "ArrowRight", "Home", "End", "Backspace", "Delete", "Enter", "Tab", "KeyA"}[r.IntN(9)]
				log("press %s", code)
				p.press(code, []kui.KeyMods{0, kui.KeyModShift, kui.KeyModCtrl}[r.IntN(3)])
			case 10:
				in := kui.TextInput{Node: []kui.Handle{0, user, password, p.ui.entry, math.MaxUint32}[r.IntN(5)], Purpose: kui.TextPurpose(r.IntN(7)),
					Text: plain[r.IntN(len(plain))], Start: r.IntN(90) - 20, End: r.IntN(90) - 20, Max: r.IntN(60) - 10}
				if in.Purpose == kui.PurposePassword && in.Node != password {
					in.Purpose = kui.PurposeNewPassword // Or secrets would be written for it, above.
				}
				log("mirror %+v", in)
				p.in.Mirror(in, []kui.TextInput{in, {}, {Node: in.Node, Purpose: kui.PurposeUsername}}[:r.IntN(4)])
			case 11:
				log("submitted")
				p.in.Submitted("gopher", "")
			default:
				log("step")
				p.step(t)
				check()
			}
		}
		for range 3 {
			p.step(t)
			check()
		}
		var told [4]kui.TextInput
		creds := told[:w.Credentials(told[:])]
		if n := p.host.Call("querySelectorAll", "form input").Length(); n != len(creds) || len(p.in.credentials) != n {
			fatalf("%d credentials, %d fields, %d in the page", len(creds), len(p.in.credentials), n)
		}
		inputs := p.host.Call("querySelectorAll", "form input")
		for i, f := range p.in.credentials {
			if got := f.el.Get("value").String(); !inputs.Index(i).Equal(f.el) || f.node != creds[i].Node || got != creds[i].Text || f.text != got {
				fatalf("field %d has %q for %x, the UI %q for %x", i, got, f.node, creds[i].Text, creds[i].Node)
			}
		}
		if in := w.TextInput(); (p.in.editing == nil) != (in.Node == 0) || in.Node != 0 && p.in.editing.node != in.Node {
			fatalf("edits %+v, the UI %+v", p.in.editing, in)
		}
		p.in.Close()
		p.host.Call("remove")
	}
	if filled < 60 {
		t.Error("the password changed only", filled, "times")
	}
}

func TestPointers(t *testing.T) {
	p := newPage(t)
	expect := func(want ...string) {
		t.Helper()
		p.step(t)
		var got []string
		for _, e := range p.events {
			if e.Kind != kui.EventFocus && e.Kind != kui.EventBlur {
				got = append(got, fmt.Sprint(e.Kind, " ", e.Source, " ", e.X, " ", e.Y, " ", e.Button))
			}
		}
		if strings.Join(got, "; ") != strings.Join(want, "; ") {
			t.Errorf("events %q, want %q", got, want)
		}
	}
	down, up, move, leave, cancel := kui.EventPointerDown.String(), kui.EventPointerUp.String(), kui.EventPointerMove.String(),
		kui.EventPointerLeave.String(), kui.EventPointerCancel.String()
	p.pointer("pointerdown", 250, 200, 1, "mouse", 2, 2)
	expect(down + " 0 250 200 secondary")
	p.pointer("pointermove", 251, 200, 1, "mouse", 0, 3) // The left one with the right one down.
	expect(down + " 0 251 200 primary")
	p.pointer("pointermove", 251, 200, 1, "mouse", 2, 1)
	expect(up + " 0 251 200 secondary")
	p.pointer("pointermove", 252, 200, 1, "mouse", -1, 1)
	expect(move + " 0 252 200 none")
	p.pointer("pointerup", 252, 200, 1, "mouse", 0, 0)
	expect(up + " 0 252 200 primary")

	p.pointer("pointerdown", 10, 200, 20, "touch", 0, 1)
	p.pointer("pointerdown", 20, 200, 0, "touch", 0, 1)
	p.pointer("pointermove", 11, 200, 20, "touch", -1, 1)
	expect(down+" 1 10 200 primary", down+" 2 20 200 primary", move+" 1 11 200 none")
	p.pointer("pointerup", 11, 200, 20, "touch", 0, 0)
	p.pointer("pointerleave", 11, 200, 20, "touch", 0, 0)
	p.pointer("pointerdown", 30, 200, 21, "touch", 0, 1)
	p.pointer("pointercancel", 20, 200, 0, "touch", 0, 0)
	p.pointer("pointerleave", 20, 200, 0, "touch", 0, 0)
	expect(up+" 1 11 200 primary", leave+" 1 0 0 none", down+" 1 30 200 primary", cancel+" 2 20 200 primary", leave+" 2 0 0 none")
	for i := range 9 { // More fingers than sources.
		p.pointer("pointerdown", 10, 200, 100+i, "touch", 0, 1)
	}
	p.pointer("pointermove", 10, 200, 108, "touch", -1, 1)
	p.step(t)
	if len(p.events) != 6 {
		t.Error("events of 10 fingers:", len(p.events))
	}
}

// TestTouchKeyboard checks that an entry touched gets the focus when the finger is lifted.
func TestTouchKeyboard(t *testing.T) {
	p := newPage(t)
	b := p.ui.scene.Bounds(p.ui.entry)
	p.pointer("pointerdown", b.X+5, b.Y+5, 20, "touch", 0, 1)
	p.step(t)
	if p.in.field.focused() {
		t.Error("phones show no keyboard for a focus given with the finger down")
	}
	p.pointer("pointerup", b.X+5, b.Y+5, 20, "touch", 0, 0)
	p.step(t)
	if p.in.field.node == 0 || !p.in.field.focused() {
		t.Error("the field has no focus")
	}
}

func TestKeyboardFocus(t *testing.T) {
	outside := doc.Call("createElement", "input")
	doc.Get("body").Call("appendChild", outside)
	defer outside.Call("remove")
	outside.Call("focus")
	p := newPage(t)
	p.ui.scene.SetFocus(p.ui.entry)
	p.step(t)
	if !doc.Get("activeElement").Equal(outside) {
		t.Error("the UI took the keyboard from the rest of the page")
	}
	p.host.Call("focus") // As the Tab key does.
	p.step(t)
	if !p.in.field.focused() || len(p.events) != 1 || p.events[0].Kind != kui.EventFocus {
		t.Error("the field does not get the focus of the UI:", p.events)
	}
	outside.Call("focus")
	p.step(t)
	if !doc.Get("activeElement").Equal(outside) || len(p.events) != 1 || p.events[0].Kind != kui.EventBlur {
		t.Error("the UI is not told that the keyboard left:", p.events)
	}
}

func TestWait(t *testing.T) {
	p := newPage(t)
	now := time.Now()
	p.in.nanotime = func() int64 { return int64(time.Since(now)) }
	for range 3 { // Those of Configure, and of the browser.
		p.in.Wait(p.in.nanotime()+int64(20*time.Millisecond), true)
	}
	p.step(t)
	start := p.in.nanotime()
	p.in.Wait(start+int64(50*time.Millisecond), true)
	if d := time.Duration(p.in.nanotime() - start); d < 45*time.Millisecond || d > 500*time.Millisecond {
		t.Error("waited", d, "want 50ms")
	}

	p.host.Get("style").Set("width", "300px")
	p.in.Wait(0, false)
	p.step(t)
	if len(p.events) != 1 || p.events[0].Kind != kui.EventResize || p.events[0].X != 300 || p.events[0].Y != 300 {
		t.Error("the element got narrower:", p.events)
	}
	if w, h := p.in.FramebufferSize(); float32(w) != 300*p.in.Scale() || float32(h) != 300*p.in.Scale() {
		t.Error("framebuffer is", w, "by", h)
	}

	p.in.Wait(p.in.nanotime()+int64(50*time.Millisecond), true)
	if !p.in.Frame() || p.in.Frame() {
		t.Error("a frame can be painted once")
	}
	p.in.Wait(0, false) // For the next one.
	if !p.in.Frame() {
		t.Error("the next frame is not painted")
	}

	go func() { time.Sleep(10 * time.Millisecond); p.in.Wake() }()
	p.in.Wait(0, false)
}

func TestClose(t *testing.T) {
	p := newPage(t)
	for range 2 {
		if err := p.in.Configure(p.host, InputConfig{Events: &p.ui.q}); err != nil {
			t.Fatal(err)
		}
	}
	p.step(t)
	p.pointer("pointermove", 5, 5, 1, "mouse", -1, 0)
	p.step(t)
	if len(p.events) != 1 || p.host.Get("children").Get("length").Int() != 1 {
		t.Error("configured thrice, an event is", len(p.events), "and fields", p.host.Get("children").Get("length"))
	}
	p.in.Close()
	p.pointer("pointermove", 6, 5, 1, "mouse", -1, 0)
	evs := make([]kui.Event, 8)
	if n := p.ui.q.DrainEvents(evs); n != 0 || p.host.Get("children").Get("length").Int() != 0 {
		t.Error("closed, has", n, "events")
	}
	var in Input
	in.Close()
	if in.Configure(js.Undefined(), InputConfig{Events: &p.ui.q}) == nil || in.Configure(p.host, InputConfig{}) == nil {
		t.Error("configured with nothing")
	}
}
