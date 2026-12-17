package kuidom

import (
	"strings"
	"syscall/js"

	"github.com/soypat/kui"
)

// field is an <input> over the text of an entry of a UI, transparent and with the same text and
// selection. The browser edits it, for keyboards, input methods, clipboards and screen readers to
// work as in any page, and what it did is written as events: a selection and the text replacing it.
//
// One field serves all entries but credentials, while one is edited. Each credential has a field of
// its own as long as it shows, since password managers look for them all, with the attributes that
// tell what they are, and not for those that are invisible or change. Those of passwords are of
// type password, which browsers neither show, copy nor read aloud.
type field struct {
	el      js.Value
	node    kui.Handle // Entry it is of. Zero if none, and el is hidden.
	purpose kui.TextPurpose
	shown   bool // Of a credential in the last list mirrored. The others are removed.
	box     kui.Rect
	size    uint16
	max     int
	text    string // What el has.
	start   int    // Selection of el, in bytes of text. Negative if unknown.
	end     int
	busy    bool // An input method is composing, and el is left alone.
	css     []byte
}

func (f *field) configure(in *Input, p kui.TextPurpose) {
	doc := js.Global().Get("document")
	f.purpose = p
	f.el = doc.Call("createElement", "input")
	kind, token := autocomplete(p)
	f.el.Set("type", kind)
	f.el.Call("setAttribute", "autocomplete", token)
	for _, name := range [...]string{"autocapitalize", "autocorrect"} {
		f.el.Call("setAttribute", name, "off")
	}
	f.el.Call("setAttribute", "spellcheck", "false")
	f.el.Set("tabIndex", -1)
	f.el.Get("style").Set("cssText", "display:none")
	if p == kui.PurposeText {
		in.el.Call("appendChild", f.el)
	} else {
		f.el.Set("className", credentialClass) // See Input.credential, which adds it to the form.
	}
}

func (f *field) focused() bool {
	return js.Global().Get("document").Get("activeElement").Equal(f.el)
}

// selection returns the selection of el, whose text is text, in bytes.
func (f *field) selection(text string) (start, end int) {
	return offset(text, f.el.Get("selectionStart").Int()), offset(text, f.el.Get("selectionEnd").Int())
}

// changed writes what the browser did to the text being edited.
func (f *field) changed(in *Input) {
	text := f.el.Get("value").String()
	_, caret := f.selection(text)
	start, end, s := edit(f.text, text, caret)
	f.text = text
	f.writeSelect(in, start, end)
	in.writeText(0, s, f.max)
}

// fill writes the text of a credential that is not being edited, which a password manager filled.
func (f *field) fill(in *Input) {
	f.text = f.el.Get("value").String()
	in.writeText(f.node, f.text, f.max)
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

// selected writes the selection, if not what the UI has: of a screen reader or a menu, since the
// pointer and the keys that move the caret are the UI's.
func (f *field) selected(in *Input) {
	if f.busy || !f.focused() || f.el.Get("value").String() != f.text {
		return
	}
	if start, end := f.selection(f.text); start != f.start || end != f.end {
		f.start, f.end = start, end
		f.writeSelect(in, start, end)
	}
}

// writeSelect writes the selection of a field, whose entry gets the focus of the UI if it is a
// credential: password managers may go through several before the UI steps.
func (f *field) writeSelect(in *Input, start, end int) {
	ev := in.events.Select(start, end)
	if f.purpose != kui.PurposeText {
		ev.Node = f.node
	}
	in.write(ev)
}

// place puts el where the text of t is.
func (f *field) place(in *Input, t *kui.TextInput) {
	if len(f.css) == 0 || t.Node != f.node || t.Box != f.box || t.Style.Size != f.size {
		f.box, f.size = t.Box, t.Style.Size
		b := append(f.css[:0], "position:absolute;box-sizing:border-box;margin:0;border:0;padding:0;"...)
		if f.purpose == kui.PurposeText {
			b = append(b, "opacity:0;pointer-events:none;"...)
		} else {
			b = append(b, credentialStyle...)
		}
		b = box(b, t.Box)
		size := float32(f.size)
		if in.touched {
			size = max(size, 16) // Phones zoom in to edit anything smaller.
		}
		f.css = property(b, "font-size", size)
		f.el.Get("style").Set("cssText", string(f.css))
	}
	f.node, f.max = t.Node, t.Max
}

// mirror makes el have the text of t and, if it is being edited, its selection. isNew is whether it
// was not until now.
func (f *field) mirror(t *kui.TextInput, edited, isNew bool) {
	if f.text != t.Text || isNew && f.purpose == kui.PurposeText {
		f.setText(t.Text)
	} else if f.busy {
		return
	}
	if isNew {
		f.start = -1
	}
	if edited && (t.Start != f.start || t.End != f.end) {
		f.start, f.end = t.Start, t.End
		f.el.Call("setSelectionRange", units(cut(f.text, f.start)), units(cut(f.text, f.end)))
	}
}

// setText makes the text of el be s, which may be memory of the UI.
func (f *field) setText(s string) {
	f.text = strings.Clone(s)
	f.el.Set("value", f.text)
	f.busy = false // Ends what was being composed, without telling.
	f.start = -1
}

// clear hides el and takes its text out of the page.
func (f *field) clear() {
	f.node, f.text, f.busy = 0, "", false
	f.el.Set("value", "")
	f.el.Get("style").Set("display", "none")
}
