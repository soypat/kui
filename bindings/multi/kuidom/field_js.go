package kuidom

import (
	"strings"
	"syscall/js"

	"github.com/soypat/kui"
)

// field is an <input> over the text a UI is editing, transparent and with the same text and
// selection. The browser edits it, for keyboards, input methods, clipboards and screen readers to
// work as in any page, and what it did is written as events: a selection and the text replacing it.
type field struct {
	el      js.Value
	node    kui.Handle // Input being edited. Zero if none, and el is hidden.
	box     kui.Rect
	size    uint16
	max     int
	text    string // What el has.
	start   int    // Selection of el, in bytes of text.
	end     int
	busy    bool // An input method is composing, and el is left alone.
	refocus bool // The user pressed the UI, so it gets the keyboard.
	css     []byte
}

func (f *field) configure(in *Input) {
	doc := js.Global().Get("document")
	f.el = doc.Call("createElement", "input")
	for _, name := range [...]string{"autocomplete", "autocapitalize", "autocorrect"} {
		f.el.Call("setAttribute", name, "off")
	}
	f.el.Call("setAttribute", "spellcheck", "false")
	f.el.Set("tabIndex", -1)
	f.el.Get("style").Set("cssText", "display:none")
	in.el.Call("appendChild", f.el)
	in.listen(f.el, "input", func(js.Value) { f.changed(in) })
	in.listen(f.el, "compositionstart", func(js.Value) { f.busy = true })
	in.listen(f.el, "compositionend", func(js.Value) { f.busy = false; f.changed(in) })
	in.listen(f.el, "beforeinput", func(e js.Value) {
		if strings.HasPrefix(e.Get("inputType").String(), "history") {
			e.Call("preventDefault") // Undoes edits of el, not those of the UI.
		}
	})
	in.listen(f.el, "paste", func(e js.Value) {
		e.Call("preventDefault")
		if d := e.Get("clipboardData"); d.Truthy() {
			in.paste(d.Call("getData", "text").String(), f.max)
		}
	})
	// By a screen reader or a menu, since the pointer and the keys that move the caret are the UI's.
	in.listen(doc, "selectionchange", func(js.Value) {
		if f.node == 0 || f.busy || !f.focused() || f.el.Get("value").String() != f.text {
			return
		}
		if start, end := f.selection(f.text); start != f.start || end != f.end {
			f.start, f.end = start, end
			in.write(in.events.Select(start, end))
		}
	})
}

func (f *field) focused() bool {
	return js.Global().Get("document").Get("activeElement").Equal(f.el)
}

// selection returns the selection of el, whose text is text, in bytes.
func (f *field) selection(text string) (start, end int) {
	return offset(text, f.el.Get("selectionStart").Int()), offset(text, f.el.Get("selectionEnd").Int())
}

// changed writes what the browser did to the text.
func (f *field) changed(in *Input) {
	if f.node == 0 {
		return
	}
	text := f.el.Get("value").String()
	_, caret := f.selection(text)
	start, end, s := edit(f.text, text, caret)
	f.text = text
	in.write(in.events.Select(start, end))
	in.writeText(s, f.max)
}

// keyDown handles keys pressed while editing. Typing, copying and pasting are the browser's. The rest
// is the UI's, as in a window.
func (f *field) keyDown(in *Input, e js.Value, mods kui.KeyMods) {
	if e.Get("isComposing").Bool() || e.Get("keyCode").Int() == 229 {
		return // Of an input method.
	}
	k := keyOf(e)
	command := mods&(kui.KeyModCtrl|kui.KeyModSuper) != 0
	if k == 0 || command && (k == kui.KeyC || k == kui.KeyX || k == kui.KeyV) {
		return
	}
	in.write(in.events.KeyDown(k))
	if navigates(k) || command && (k == kui.KeyA || k == kui.KeyZ || k == kui.KeyY) {
		e.Call("preventDefault")
	}
}

// mirror makes el be what the UI edits.
func (f *field) mirror(in *Input, t kui.TextInput) {
	if t.Node == 0 {
		was := f.node
		f.node, f.busy = 0, false
		if f.refocus || was != 0 && f.focused() {
			f.refocus = false
			in.focus(in.el) // Before hiding f.el, which would leave the keyboard to nobody.
		}
		if was != 0 {
			f.el.Get("style").Set("display", "none")
		}
		return
	}
	isNew := t.Node != f.node
	if isNew || t.Box != f.box || t.Style.Size != f.size {
		f.box, f.size = t.Box, t.Style.Size
		b := append(f.css[:0], "position:absolute;box-sizing:border-box;margin:0;border:0;padding:0;opacity:0;pointer-events:none;"...)
		b = box(b, t.Box)
		size := float32(f.size)
		if in.touched {
			size = max(size, 16) // Phones zoom in to edit anything smaller.
		}
		f.css = property(b, "font-size", size)
		f.el.Get("style").Set("cssText", string(f.css))
	}
	f.node, f.max = t.Node, t.Max
	if isNew {
		f.busy = false
		f.refocus = f.refocus || !in.elsewhere()
	}
	if f.refocus && in.pressed&^1 == 0 { // Phones show a keyboard only for a focus given when a finger is lifted.
		f.refocus = false
		if !f.focused() {
			in.focus(f.el)
		}
	}
	if f.text != t.Text || isNew {
		f.text = strings.Clone(t.Text) // It is memory of the UI.
		f.el.Set("value", f.text)
		f.busy = false // Ends what was being composed, without telling.
		f.start = -1
	} else if f.busy {
		return
	}
	if t.Start != f.start || t.End != f.end {
		f.start, f.end = t.Start, t.End
		f.el.Call("setSelectionRange", units(f.text[:f.start]), units(f.text[:f.end]))
	}
}
