package kuiscene

import (
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/gesture"
)

// edit is the editing state of the focused entry. Entries keep nothing but their text while
// not focused, so a single edit serves them all, like in immediate mode UIs.
type edit struct {
	node      kui.Handle // Entry being edited, zero for none.
	caret     int        // Byte offset of the caret in the text.
	anchor    int        // Other end of the selection; equal to caret when nothing is selected.
	scroll    float32    // Horizontal scroll of the text in pixels.
	selecting bool       // The pointer is dragging out a selection.
}

// clamp keeps the caret and anchor inside s, the entry's text, which the program may have set.
func (ed *edit) clamp(s string) {
	ed.caret, ed.anchor = runeFloor(s, ed.caret), runeFloor(s, ed.anchor)
}

// selection returns the selected byte range.
func (ed *edit) selection() (lo, hi int) { return min(ed.caret, ed.anchor), max(ed.caret, ed.anchor) }

// Entry adds a single line text input holding at most maxLen bytes of text. The bytes are
// reserved in the scene's text arena when the entry is created, so editing never fails: text that
// does not fit is cut, see [ErrTextCut]. Creating it fails with [ErrRequestText] if maxLen is over
// [MemoryConfig.RequestTextBytes], since its text could not be copied whole.
// It emits [EventChanged] when the user changes its text, which [Scene.Text] returns, and
// [EventActivate] when Enter is pressed.
//
// Entries support selection with the pointer and the keyboard, word movement with Ctrl or Alt,
// and the clipboard through [kui.RequestClipboardWrite] and [kui.RequestClipboardRead].
// Input method composition ([kui.EventPreedit]) is not displayed. Hosts with text editing of their
// own read the entry being edited with [WidgetBuilder.TextInput].
func (w *WidgetBuilder) Entry(parent kui.Handle, s string, maxLen int) kui.Handle {
	return w.entry(parent, w.kinds.Entry, kui.PurposeText, s, maxLen)
}

// Credential adds an entry like [WidgetBuilder.Entry] for something the user logs in with, which
// password managers can fill if the host has them, see [WidgetBuilder.Credentials]. When one does
// the entry emits [EventChanged] without getting focus. Text too long to fill it is refused whole,
// see [ErrTextRefused].
//
// Passwords ([kui.TextPurpose.Secret]) are of kind Password. They show [Theme.Mask] in place of each
// letter, so they are in no draw list, cannot be copied nor cut to the clipboard, move and select
// as a single word, and refuse any text that does not fit, also when created.
func (w *WidgetBuilder) Credential(parent kui.Handle, purpose kui.TextPurpose, s string, maxLen int) kui.Handle {
	kind := w.kinds.Entry
	if purpose > kui.PurposeOneTimeCode {
		w.b().Fail(kui.ErrInvalidConfig)
		return 0
	} else if purpose.Secret() {
		kind = w.kinds.Password
	}
	return w.entry(parent, kind, purpose, s, maxLen)
}

// entry adds an entry of the given kind, whose spec must update and paint it like an entry.
func (w *WidgetBuilder) entry(parent kui.Handle, kind Kind, purpose kui.TextPurpose, s string, maxLen int) kui.Handle {
	b := w.b()
	if w.measurer == nil {
		b.Fail(kui.ErrInvalidConfig)
		return 0
	} else if maxLen > cap(w.scene.mem.reqText) && !purpose.Secret() { // Passwords are not copied.
		b.Fail(w.scene.fail(ErrRequestText, 0, maxLen))
		return 0
	}
	vis := w.textVisual(w.theme.Text.Color)
	vis.Text.Wrap = kui.WrapNone
	vis.Background = w.theme.Field
	vis.Radius = kui.Radius(w.theme.Radius)
	p := w.theme.Padding
	_, lineHeight := w.measurer.Measure("", &vis.Text)
	style := kui.LayoutStyle{
		Width: kui.Grow(0, 0), Height: kui.Fixed(lineHeight + 2*p),
		Padding: kui.InsetsAll(p), AlignY: kui.AlignMiddle, ClipX: true,
	}
	h := b.Node(parent, kind, &style, &vis)
	if h != 0 {
		b.Fail(w.scene.SetState(h, uint32(purpose)<<statePurposeShift))
		b.Fail(w.scene.ReserveText(h, maxLen))
		b.Fail(w.SetEntryText(h, s))
		b.SetFlags(h, FlagFocusable)
	}
	return h
}

// isSecret reports whether entry n holds a password. Its kind tells, since programs can change the
// state of nodes.
func (w *WidgetBuilder) isSecret(n kui.Handle) bool { return w.scene.Kind(n) == w.kinds.Password }

// purpose returns what the text of entry n is for, [kui.PurposeText] for nodes that are not entries.
func (w *WidgetBuilder) purpose(n kui.Handle) kui.TextPurpose {
	kind := w.scene.Kind(n)
	p := kui.TextPurpose(w.scene.State(n) & statePurposeMask >> statePurposeShift)
	if kind == w.kinds.Password && !p.Secret() {
		return kui.PurposePassword
	} else if kind != w.kinds.Entry && kind != w.kinds.Password {
		return kui.PurposeText
	}
	return p
}

// SetEntryText sets the text of entry h without emitting events, truncated at a rune boundary
// to its capacity, see [ErrTextCut], but for passwords, which keep theirs and return
// [ErrTextRefused]. The caret of an entry being edited moves to the end of the text, while
// [Scene.SetText] leaves it where it was if the text is long enough.
func (w *WidgetBuilder) SetEntryText(h kui.Handle, s string) error {
	k := w.scene
	if c := k.TextCap(h); len(s) > c {
		if w.isSecret(h) {
			return k.fail(ErrTextRefused, h, len(s))
		}
		k.fail(ErrTextCut, h, len(s))
		s = s[:runeFloor(s, c)]
	}
	if err := k.SetText(h, s); err != nil {
		return err
	}
	if w.edit.node == h {
		w.edit.caret, w.edit.anchor = len(s), len(s)
		w.caretMoved(h, k.now)
	}
	return nil
}

// Selection returns the selected byte range of entry h's text. It is empty unless h has focus.
func (w *WidgetBuilder) Selection(h kui.Handle) (start, end int) {
	if w.edit.node != h {
		return 0, 0
	}
	w.edit.clamp(w.scene.Text(h))
	return w.edit.selection()
}

// TextInput returns the entry being edited, of zero Node if there is none, for hosts to read after
// each [Scene.Step].
func (w *WidgetBuilder) TextInput() (in kui.TextInput) {
	w.scene.ensureLayout() // Takes the focus from an entry hidden since.
	if n := w.edit.node; n != 0 && n == w.scene.Focus() {
		in = w.textInput(n)
	}
	return in
}

// Credentials writes to dst the entries of [WidgetBuilder.Credential] that show and receive input, in
// layout order and edited or not, and returns how many, at most len(dst). Hosts with password
// managers read them after each [Scene.Step], to let them fill and save what they have.
func (w *WidgetBuilder) Credentials(dst []kui.TextInput) (n int) {
	k := w.scene
	k.ensureLayout()
	for _, i := range k.mem.tree.Order {
		if n == len(dst) {
			break
		}
		if h := k.handle(i); w.purpose(h) != kui.PurposeText && k.receivesInput(i) && k.visible(i) {
			dst[n] = w.textInput(h)
			n++
		}
	}
	return n
}

func (w *WidgetBuilder) textInput(n kui.Handle) kui.TextInput {
	k := w.scene
	in := kui.TextInput{Node: n, Text: k.Text(n), Max: k.TextCap(n), Box: k.Bounds(n), Style: k.Visual(n).Text, Purpose: w.purpose(n)}
	in.Start, in.End = w.Selection(n)
	pad := k.Style(n).Padding
	in.Box.X += pad.Left
	in.Box.Y += pad.Top
	in.Box.W -= pad.Left + pad.Right
	in.Box.H -= pad.Top + pad.Bottom
	return in
}

func (w *WidgetBuilder) updateEntry(k *Scene, n kui.Handle, e *NodeEvent) {
	w.updateCommon(n, e)
	ed := &w.edit
	switch e.Kind {
	case EventFocusOut:
		w.endEdit(n)
		return
	case EventFocusIn, gesture.Press:
		// A press arrives before the focus it gives: start editing to place the caret.
		w.beginEdit(n)
	case EventFill:
		w.fill(n, e)
		return
	}
	if ed.node != n {
		return // The remaining events only matter while editing.
	}
	ed.clamp(k.Text(n))
	switch e.Kind {
	case EventFocusIn, kui.EventFocus: // The caret stays where it is.
	case kui.EventBlur: // The window's: the entry is still being edited.
		k.CancelTimer(n, timerBlink)
		k.SetState(n, k.State(n)&^stateCaret)
		return
	case kui.EventSelect:
		ed.anchor, ed.caret = int(e.Code), int(e.Code)+int(e.Len)
		ed.clamp(k.Text(n))
	case gesture.Press:
		ed.caret, ed.selecting = w.offsetAt(n, e.X), true
		if e.KeyMods&kui.KeyModShift == 0 {
			ed.anchor = ed.caret
		}
	case gesture.DragStart, gesture.Drag:
		if !ed.selecting {
			return
		}
		ed.caret = w.offsetAt(n, e.X)
	case gesture.DragEnd, gesture.Release:
		ed.selecting = false
		return
	case gesture.DoubleTap:
		s := k.Text(n)
		ed.anchor, ed.caret = wordStart(s, ed.caret), wordEnd(s, ed.caret)
		if w.isSecret(n) {
			ed.anchor, ed.caret = 0, len(s)
		}
	case kui.EventKeyDown:
		w.editKey(n, e)
	case kui.EventText:
		w.insertText(n, e)
	case EventTimer:
		if blink := w.theme.CaretBlink; e.Code == timerBlink && blink > 0 {
			k.SetState(n, k.State(n)^stateCaret)
			k.SetTimer(n, timerBlink, e.Time+blink/2)
		}
		return
	default:
		return
	}
	w.caretMoved(n, e.Time)
}

// beginEdit makes n the edited entry with the caret at the end of its text.
func (w *WidgetBuilder) beginEdit(n kui.Handle) {
	if w.edit.node == n {
		return
	}
	w.endEdit(w.edit.node)
	end := len(w.scene.Text(n))
	w.edit = edit{node: n, caret: end, anchor: end}
}

// endEdit stops editing entry n, scrolling it back to the start of its text.
func (w *WidgetBuilder) endEdit(n kui.Handle) {
	k := w.scene
	if w.edit.node != n || n == 0 {
		return
	}
	w.edit = edit{}
	k.CancelTimer(n, timerBlink)
	k.SetState(n, k.State(n)&^stateCaret)
	if style := k.Style(n); style.Scroll.X != 0 {
		style.Scroll.X = 0
		k.SetStyle(n, &style)
	}
}

func (w *WidgetBuilder) editKey(n kui.Handle, e *NodeEvent) {
	k := w.scene
	ed := &w.edit
	s := k.Text(n)
	extend := e.KeyMods&kui.KeyModShift != 0
	word := e.KeyMods&(kui.KeyModCtrl|kui.KeyModAlt) != 0 // Ctrl, or Option on macOS.
	// Ctrl, or Command on macOS. Not with Alt: on Windows Ctrl and Alt are AltGr, which types.
	shortcut := e.KeyMods&(kui.KeyModCtrl|kui.KeyModSuper) != 0 && e.KeyMods&kui.KeyModAlt == 0
	secret := w.isSecret(n)
	prevStop, nextStop := prevStop, nextStop
	if word && secret { // Where its spaces are is not told.
		prevStop = func(string, int, bool) int { return 0 }
		nextStop = func(s string, _ int, _ bool) int { return len(s) }
	}
	move := func(to int) {
		ed.caret = to
		if !extend {
			ed.anchor = to
		}
	}
	lo, hi := ed.selection()
	switch key := kui.Key(e.Code); {
	case key == kui.KeyArrowLeft && lo < hi && !extend:
		move(lo)
	case key == kui.KeyArrowLeft:
		move(prevStop(s, ed.caret, word))
	case key == kui.KeyArrowRight && lo < hi && !extend:
		move(hi)
	case key == kui.KeyArrowRight:
		move(nextStop(s, ed.caret, word))
	case key == kui.KeyHome:
		move(0)
	case key == kui.KeyEnd:
		move(len(s))
	case key == kui.KeyBackspace:
		if lo == hi {
			lo = prevStop(s, lo, word)
		}
		w.replace(n, lo, hi, "")
	case key == kui.KeyDelete:
		if lo == hi {
			hi = nextStop(s, hi, word)
		}
		w.replace(n, lo, hi, "")
	case key == kui.KeyEnter:
		k.Emit(NodeEvent{Node: n, Kind: EventActivate, Time: e.Time})
	case shortcut && key == kui.KeyA:
		ed.anchor, ed.caret = 0, len(s)
	case shortcut && (key == kui.KeyC || key == kui.KeyX) && lo < hi && !secret:
		err := k.Request(kui.Request{Kind: kui.RequestClipboardWrite, Node: n}, s[lo:hi])
		if key == kui.KeyX && err == nil { // Text that was not copied would be lost.
			w.replace(n, lo, hi, "")
		}
	case shortcut && key == kui.KeyV:
		k.Request(kui.Request{Kind: kui.RequestClipboardRead, Node: n, Code: uint32(k.TextCap(n))}, "")
	}
}

// fill replaces all of the text of n, a credential entry, with that of event e.
func (w *WidgetBuilder) fill(n kui.Handle, e *NodeEvent) {
	k := w.scene
	if w.purpose(n) == kui.PurposeText {
		return
	}
	size, err := k.insertEventText(n, 0, len(k.Text(n)), e, true)
	if err != nil {
		return
	}
	if w.edit.node == n {
		w.edit.caret, w.edit.anchor = size, size
		w.caretMoved(n, e.Time)
	}
	k.Emit(NodeEvent{Node: n, Kind: EventChanged})
}

// insertText replaces the selection with the text of event e and places the caret after it. See
// [Scene.insertEventText].
func (w *WidgetBuilder) insertText(n kui.Handle, e *NodeEvent) {
	lo, hi := w.edit.selection()
	size, err := w.scene.insertEventText(n, lo, hi, e, w.isSecret(n))
	if err != nil || size == 0 && lo == hi {
		return
	}
	w.edit.caret = lo + size
	w.edit.anchor = w.edit.caret
	w.scene.Emit(NodeEvent{Node: n, Kind: EventChanged})
}

// replace replaces bytes [lo, hi) of entry n's text with s, truncating s to the entry's
// capacity, and places the caret after it.
func (w *WidgetBuilder) replace(n kui.Handle, lo, hi int, s string) {
	k := w.scene
	room := k.TextCap(n) - len(k.Text(n)) + hi - lo
	s = s[:runeFloor(s, room)]
	if lo == hi && s == "" {
		return
	}
	if k.EditText(n, lo, hi, s) != nil {
		return
	}
	w.edit.caret = lo + len(s)
	w.edit.anchor = w.edit.caret
	k.Emit(NodeEvent{Node: n, Kind: EventChanged})
}

// caretMoved shows the caret, restarting its blink, and scrolls the text to keep it visible.
func (w *WidgetBuilder) caretMoved(n kui.Handle, now int64) {
	k := w.scene
	ed := &w.edit
	k.SetState(n, k.State(n)|stateCaret)
	if blink := w.theme.CaretBlink; blink > 0 {
		k.SetTimer(n, timerBlink, now+blink/2)
	}
	k.Repaint()
	style := k.Style(n)
	view := k.Bounds(n).W - style.Padding.Left - style.Padding.Right - 1 // Room for the caret.
	x := w.widthTo(n, ed.caret)
	if x-ed.scroll > view {
		ed.scroll = x - view
	} else if x < ed.scroll {
		ed.scroll = x
	}
	ed.scroll = max(min(ed.scroll, w.widthTo(n, len(k.Text(n)))-view), 0)
	if style.Scroll.X != -ed.scroll {
		style.Scroll.X = -ed.scroll
		k.SetStyle(n, &style)
	}
}

func (w *WidgetBuilder) measure(s string, st *kui.TextStyle) float32 {
	width, _ := w.measurer.Measure(s, st)
	return width
}

// widthTo returns the width of the first i bytes of entry n's text as they show.
func (w *WidgetBuilder) widthTo(n kui.Handle, i int) (width float32) {
	s, st := w.scene.Text(n)[:i], &w.scene.Visual(n).Text
	if !w.isSecret(n) {
		return w.measure(s, st)
	}
	for left := utf8.RuneCountInString(s); left > 0; left -= len(w.widths) {
		width += w.measure(w.masks(left), st)
	}
	return width
}

// masks returns n masks of passwords, or as many as there are.
func (w *WidgetBuilder) masks(n int) string {
	size := len(w.mask) / len(w.widths) // Of one. The program may have changed the theme's since.
	return w.mask[:min(n*size, len(w.mask))]
}

// offsetAt returns the byte offset of the rune boundary of entry n's text nearest to x,
// relative to n's box.
func (w *WidgetBuilder) offsetAt(n kui.Handle, x float32) int {
	k := w.scene
	s := k.Text(n)
	st := &k.Visual(n).Text
	secret := w.isSecret(n)
	x += w.edit.scroll - k.Style(n).Padding.Left
	best, bestDist := 0, abs(x)
	for i := 0; i < len(s); {
		shown := s[i:]
		if secret {
			shown = w.masks(utf8.RuneCountInString(shown))
		}
		n := w.measurer.MeasureRunes(w.widths[:], shown, st)
		if n == 0 {
			break
		}
		for _, width := range w.widths[:n] {
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
			if d := abs(width - x); d < bestDist {
				best, bestDist = i, d
			}
		}
		x -= w.widths[n-1] // The next runes are measured from the end of these.
	}
	return best
}

func abs(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func (w *WidgetBuilder) paintEntry(k *Scene, n kui.Handle, l *kui.DrawList) {
	box := k.Bounds(n)
	vis := k.Visual(n)
	l.Rect(n, box, vis.Background, vis.Radius)
	ed := &w.edit
	style := k.Style(n)
	x0 := box.X + style.Padding.Left + style.Scroll.X
	inner := kui.Rect{Y: box.Y + style.Padding.Top, H: box.H - style.Padding.Top - style.Padding.Bottom}
	if ed.node != n {
		w.paintEntryText(n, l, x0, inner)
		return
	}
	ed.clamp(k.Text(n))
	if lo, hi := ed.selection(); lo < hi {
		a, b := w.widthTo(n, lo), w.widthTo(n, hi)
		inner.X, inner.W = x0+a, b-a
		l.Rect(n, inner, w.theme.Selection, kui.DrawRadii{})
	}
	w.paintEntryText(n, l, x0, inner)
	if k.State(n)&stateCaret != 0 {
		inner.X, inner.W = x0+w.widthTo(n, ed.caret), 1
		l.Rect(n, inner, w.theme.Caret, kui.DrawRadii{})
	}
}

// paintEntryText draws the text of entry n, or its masks, from x0 on and in the height of line.
func (w *WidgetBuilder) paintEntryText(n kui.Handle, l *kui.DrawList, x0 float32, line kui.Rect) {
	st := &w.scene.Visual(n).Text
	if !w.isSecret(n) {
		w.scene.PaintText(n, l, st.Color)
		return
	}
	line.X = x0
	for left := utf8.RuneCountInString(w.scene.Text(n)); left > 0; left -= len(w.widths) {
		s := w.masks(left)
		line.W = w.measure(s, st)
		l.Text(n, line, st.Color, s, st.FontID, st.Size, st.LetterSpacing, st.LineHeight)
		line.X += line.W
	}
}

// paintEntryOver draws the focus ring outside the entry's clip.
func (w *WidgetBuilder) paintEntryOver(k *Scene, n kui.Handle, l *kui.DrawList) {
	w.paintFocus(n, l, k.Bounds(n), k.Visual(n).Radius)
}

// runeFloor returns the largest rune boundary of s not after n.
func runeFloor(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return max(n, 0)
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' }

// prevStop returns the caret position before i: the previous rune, or with word the start of
// the previous word.
func prevStop(s string, i int, word bool) int {
	if !word {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		return i - size
	}
	for i > 0 && isSpace(s[i-1]) {
		i--
	}
	return wordStart(s, i)
}

// nextStop returns the caret position after i: the next rune, or with word the end of the
// next word.
func nextStop(s string, i int, word bool) int {
	if !word {
		_, size := utf8.DecodeRuneInString(s[i:])
		return i + size
	}
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	return wordEnd(s, i)
}

// wordStart returns the start of the word containing or ending at i.
func wordStart(s string, i int) int {
	for i > 0 && !isSpace(s[i-1]) {
		i--
	}
	return i
}

// wordEnd returns the end of the word containing or starting at i.
func wordEnd(s string, i int) int {
	for i < len(s) && !isSpace(s[i]) {
		i++
	}
	return i
}
