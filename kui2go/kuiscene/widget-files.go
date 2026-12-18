package kuiscene

import (
	"math"
	"strconv"
	"unicode/utf8"
	"unsafe"

	"github.com/soypat/kui"
	"github.com/soypat/kui/gesture"
	"github.com/soypat/kui/kui2go"
)

// FileBrowserConfig configures a [FileBrowser].
type FileBrowserConfig struct {
	// Lister is the filesystem browsed. Required.
	Lister kui.DirLister
	// Listing sizes the memory holding the listed directory, see [kui2go.DirListingConfig].
	Listing kui2go.DirListingConfig
	// Budget is the number of lister operations [FileBrowser.Poll] performs at most, see
	// [kui2go.DirListing.Poll]. Defaults to 64.
	Budget int
	// Path is the directory listed first. Defaults to "/".
	Path string
}

// FileBrowser is a directory navigator: an editable path above the entries of the listed
// directory, led by ".." below the root to go up. It takes 5 scene nodes and 2 kinds however
// many entries the directory has: the list paints only the entries in view.
//
// Users select entries by tapping them or with the arrow, Page Up, Page Down, Home and End keys
// and open them by double tapping them or pressing Enter: directories are navigated into and
// files reported. Backspace goes up. Typing a path and pressing Enter navigates to it, selecting
// it if it names a file. Directories are listed with a '/' after their names and files with
// their sizes; special and hidden files are dimmed. Names trimmed by the listing (see
// [kui2go.DirListingConfig.MaxNameBeforeTrim]) end in '…' and cannot be opened.
//
// The browser emits, on [FileBrowser.Node]:
//   - [EventChanged] when the user changes the selection. Code holds the index of the selected
//     entry in [FileBrowser.Listing], or MaxUint32 for none or "..".
//   - [EventActivate] when the user opens a file. Code holds its entry index.
//   - [EventNavigate] when the listing of a directory starts, with the Step after the
//     [FileBrowser.Poll] that started it.
//
// The lister is only called by [FileBrowser.Poll], which the host calls after every Step: all
// filesystem I/O happens there, never in Step or Paint. Like the widgets of [WidgetBuilder], the
// browser does not allocate after configuration, except to format the text of errors.
type FileBrowser struct {
	w        *WidgetBuilder
	lister   kui.DirLister
	listing  kui2go.DirListing
	budget   int
	kindList Kind
	kindPath Kind
	root     kui.Handle
	path     kui.Handle // Entry showing the listed path.
	list     kui.Handle
	content  kui.Handle // Child of list as tall as all rows, so the list scrolls them.
	footer   kui.Handle // Errors and entries not listed. Hidden when empty.
	rowH     kui.Scalar
	lineH    kui.Scalar
	upSel    bool  // ".." is selected.
	reveal   bool  // Scroll the selection into view once the listing completes.
	busy     bool  // The last Poll left work to do: show that the listing is loading.
	navErr   error // Error of a navigation the listing refused, i.e. a path too long.
	// Listing state the nodes show.
	gen     uint32
	rows    int
	pending bool
	shown   footerState
	scratch [64]byte // Formats sizes and footer text.
}

type footerState struct {
	err     error
	dropped int
	loading bool
}

// Configure adds the browser's nodes as the last child of parent and registers its kinds on the
// scene of w, which must have a FontMeasurer. The nodes reserve 64 bytes of the scene's text
// arena, plus the longest path the listing holds for the path entry. Like
// [WidgetBuilder.Configure] it must be called again after each [Scene.Configure], and the browser
// must not be copied afterwards since its kinds refer to it.
func (fb *FileBrowser) Configure(w *WidgetBuilder, parent kui.Handle, cfg FileBrowserConfig) error {
	if w == nil || w.scene == nil || w.measurer == nil || cfg.Lister == nil {
		return kui.ErrInvalidConfig
	}
	if cfg.Path == "" {
		cfg.Path = "/"
	}
	if cfg.Budget <= 0 {
		cfg.Budget = 64
	}
	*fb = FileBrowser{w: w, lister: cfg.Lister, listing: fb.listing, budget: cfg.Budget}
	if err := fb.listing.Configure(cfg.Listing); err != nil {
		return err
	} else if err = fb.listing.SetPath(cfg.Path); err != nil {
		return err
	}
	k := w.scene
	var err error
	fb.kindList, err = k.RegisterKind(KindSpec{
		Sense:  gesture.SensePress | gesture.SenseDrag | gesture.SenseDoubleTap | gesture.SenseScroll,
		Update: fb.updateList, Paint: fb.paintList, PaintOver: fb.paintListOver,
	})
	if err != nil {
		return err
	}
	fb.kindPath, err = k.RegisterKind(KindSpec{
		Sense:  gesture.SensePress | gesture.SenseHover | gesture.SenseDrag | gesture.SenseDoubleTap,
		Update: fb.updatePath, Paint: w.paintEntry, PaintOver: w.paintEntryOver, Cursor: kui.CursorText,
	})
	if err != nil {
		return err
	}
	th := &w.theme
	_, fb.lineH = w.measurer.Measure("", &th.Text)
	fb.rowH = fb.lineH + th.Padding
	b := w.b()
	fb.root = b.Box(parent, &kui.LayoutStyle{Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0), Gap: th.Gap}, &Visual{})
	fb.path = w.entry(fb.root, fb.kindPath, kui.PurposeText, "", fb.listing.MaxPathLen())
	fb.list = b.Node(fb.root, fb.kindList, &kui.LayoutStyle{
		Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0),
		ClipY: true, Padding: kui.Insets{Right: th.ScrollBarSize},
	}, &Visual{})
	b.SetFlags(fb.list, FlagScrollable|FlagFocusable)
	fb.content = b.Box(fb.list, &kui.LayoutStyle{Width: kui.Grow(0, 0), Height: kui.Fixed(0)}, &Visual{})
	vis := w.textVisual(th.Text.Color)
	vis.Text.Wrap = kui.WrapNone
	fb.footer = b.Box(fb.root, &kui.LayoutStyle{Width: kui.Grow(0, 0), ClipX: true}, &vis)
	if fb.footer != 0 {
		b.Fail(k.ReserveText(fb.footer, len(fb.scratch)))
		b.SetFlags(fb.footer, FlagHidden)
	}
	fb.gen = fb.listing.Gen()
	return b.Err()
}

// Node returns the browser's root node, on which it emits events.
func (fb *FileBrowser) Node() kui.Handle { return fb.root }

// Listing returns the listed directory, i.e. to read the selected entry or its path.
func (fb *FileBrowser) Listing() *kui2go.DirListing { return &fb.listing }

// Selected returns the index of the selected entry in [FileBrowser.Listing], -1 for none.
func (fb *FileBrowser) Selected() int { return fb.listing.Selected() }

// Navigate navigates to path like [kui2go.DirListing.SetPath], on the next Poll.
func (fb *FileBrowser) Navigate(path string) error { return fb.navigated(fb.listing.SetPath(path)) }

// NavigateBytes is like [FileBrowser.Navigate].
func (fb *FileBrowser) NavigateBytes(path []byte) error {
	return fb.navigated(fb.listing.SetPathBytes(path))
}

// SetLister makes the browser show another filesystem, from directory path on, on the next Poll. The
// listing is emptied at once: if path cannot be listed the browser does not go back to the directory of
// before. Only Poll calls listers, so closing the directory of the previous one is up to the caller.
func (fb *FileBrowser) SetLister(lister kui.DirLister, path string) error {
	if lister == nil {
		return kui.ErrInvalidConfig
	}
	fb.lister = lister
	fb.listing.Reset()
	fb.sync() // Before navigating, or the error of doing so would not show.
	return fb.Navigate(path)
}

// Refresh lists the directory again on the next Poll, keeping the selection.
func (fb *FileBrowser) Refresh() { fb.listing.Refresh() }

func (fb *FileBrowser) navigated(err error) error {
	fb.navErr = err
	fb.sync()
	return err
}

// Poll performs the browser's filesystem I/O, at most Budget lister operations, and updates the
// browser with its results. Call it after every Step. While it returns [kui2go.PollMore] call it
// again without waiting for input, and while it returns [kui2go.PollBlocked] call it again once
// the lister signals readiness, whether or not it returns an error: that of a failed navigation,
// which the browser also shows.
func (fb *FileBrowser) Poll() (kui2go.PollStatus, error) {
	st, err := fb.listing.Poll(fb.lister, fb.budget)
	fb.busy = st != kui2go.PollIdle
	fb.sync()
	return st, err
}

// hasUp reports whether the listing shows "..", as its first row.
func (fb *FileBrowser) hasUp() bool { return len(fb.listing.Path()) > 1 }

// numRows returns the number of rows: entries and "..".
func (fb *FileBrowser) numRows() int {
	if fb.hasUp() {
		return fb.listing.Len() + 1
	}
	return fb.listing.Len()
}

// selRow returns the selected row, -1 for none.
func (fb *FileBrowser) selRow() int {
	switch sel := fb.listing.Selected(); {
	case fb.upSel:
		return 0
	case sel >= 0 && fb.hasUp():
		return sel + 1
	default:
		return sel
	}
}

// entryOf returns the entry index of row r, -1 for "..".
func (fb *FileBrowser) entryOf(r int) int {
	if fb.hasUp() {
		return r - 1
	}
	return r
}

// sync updates the nodes to show the listing.
func (fb *FileBrowser) sync() {
	k := fb.w.scene
	l := &fb.listing
	if gen := l.Gen(); gen != fb.gen {
		// A new directory: show its path and its first rows.
		fb.gen, fb.upSel, fb.navErr, fb.reveal = gen, false, nil, true
		fb.w.SetEntryText(fb.path, bstr(l.Path()))
		style := k.Style(fb.list)
		style.Scroll = kui.Point{}
		k.SetStyle(fb.list, &style)
		if len(l.Path()) > 0 { // Not emptied by SetLister.
			k.Emit(NodeEvent{Node: fb.root, Kind: EventNavigate})
		}
	}
	if rows, pending := fb.numRows(), l.Pending(); rows != fb.rows || pending != fb.pending {
		fb.rows, fb.pending = rows, pending
		style := k.Style(fb.content)
		style.Height = kui.Fixed(kui.Scalar(rows) * fb.rowH)
		k.SetStyle(fb.content, &style)
	}
	if fb.reveal && !l.Pending() {
		fb.reveal = false
		if r := fb.selRow(); r >= 0 {
			fb.scrollTo(r) // Sorted, with the entry to select found, i.e. the directory left going up.
		}
	}
	fb.syncFooter()
}

// syncFooter shows errors and the entries not listed in the footer.
func (fb *FileBrowser) syncFooter() {
	l := &fb.listing
	st := footerState{err: fb.navErr, dropped: l.Dropped(), loading: fb.busy}
	if st.err == nil {
		st.err = l.Err()
	}
	if st == fb.shown {
		return
	}
	fb.shown = st
	k := fb.w.scene
	s := fb.scratch[:0]
	switch {
	case st.err != nil:
		s = append(s, st.err.Error()...)
	case st.loading:
		s = append(s, "Loading..."...)
	case st.dropped > 0:
		s = strconv.AppendInt(s, int64(st.dropped), 10)
		s = append(s, " more entries not listed"...)
	}
	s = s[:runeFloor(bstr(s), cap(fb.scratch))]
	k.SetText(fb.footer, bstr(s))
	flags := k.Flags(fb.footer) &^ FlagHidden
	if len(s) == 0 {
		flags |= FlagHidden
	}
	k.SetFlags(fb.footer, flags)
}

// rowAt returns the row at y relative to the list's box, -1 for none.
func (fb *FileBrowser) rowAt(x, y float32) int {
	k := fb.w.scene
	box, content := k.Bounds(fb.list), k.Bounds(fb.content)
	x, y = x+box.X, y+box.Y
	if x < content.X || x >= content.X+content.W || y < content.Y {
		return -1
	}
	r := int((y - content.Y) / fb.rowH)
	if r >= fb.numRows() {
		return -1
	}
	return r
}

// selectRow selects row r, -1 for none, emitting EventChanged if the selection changes.
func (fb *FileBrowser) selectRow(r int, now int64) {
	if r == fb.selRow() {
		return
	}
	up := fb.hasUp() && r == 0
	fb.upSel = up
	if up {
		fb.listing.Select(-1)
	} else {
		fb.listing.Select(fb.entryOf(r))
	}
	code := uint32(math.MaxUint32)
	if sel := fb.listing.Selected(); sel >= 0 {
		code = uint32(sel)
	}
	fb.w.scene.Emit(NodeEvent{Node: fb.root, Kind: EventChanged, Code: code, Time: now})
	fb.w.scene.Repaint()
}

// open opens row r: navigates into it if it is a directory or "..", reports it otherwise.
func (fb *FileBrowser) open(r int, now int64) {
	i := fb.entryOf(r)
	if r < 0 || r >= fb.numRows() {
		return
	} else if i < 0 {
		fb.listing.Up()
	} else if e, _ := fb.listing.Entry(i); e.IsDir() {
		fb.navErr = fb.listing.Enter(i)
	} else if e.Flags.HasAny(kui.EntryTrimmed) {
		fb.navErr = kui.ErrShortBuffer // Its name is unknown: no path opens it.
	} else {
		fb.w.scene.Emit(NodeEvent{Node: fb.root, Kind: EventActivate, Code: uint32(i), Time: now})
	}
	fb.sync()
}

// view returns the height of the list's visible rows area.
func (fb *FileBrowser) view() kui.Scalar {
	k := fb.w.scene
	style := k.Style(fb.list)
	return k.Bounds(fb.list).H - style.Padding.Top - style.Padding.Bottom
}

// scrollTo scrolls the list so that row r is in view.
func (fb *FileBrowser) scrollTo(r int) {
	k := fb.w.scene
	style := k.Style(fb.list)
	top, off, view := kui.Scalar(r)*fb.rowH, -style.Scroll.Y, fb.view()
	if top+fb.rowH > off+view {
		off = top + fb.rowH - view
	}
	if top < off {
		off = top
	}
	if off != -style.Scroll.Y {
		style.Scroll.Y = -off // Clamped by the next layout.
		k.SetStyle(fb.list, &style)
	}
}

func (fb *FileBrowser) updateList(k *Scene, n kui.Handle, e *NodeEvent) {
	switch e.Kind {
	case gesture.Tap:
		if r := fb.rowAt(e.X, e.Y); r >= 0 {
			fb.selectRow(r, e.Time)
		}
	case gesture.DoubleTap:
		if r := fb.rowAt(e.X, e.Y); r >= 0 {
			fb.selectRow(r, e.Time)
			fb.open(r, e.Time)
		}
	case kui.EventKeyDown:
		fb.key(e)
	case EventFocusIn, EventFocusOut:
		k.Repaint() // The selection is painted differently.
	}
	fb.w.updateScroll(k, n, e) // Scroll bar and panning.
}

// key handles keys pressed while the list has focus.
func (fb *FileBrowser) key(e *NodeEvent) {
	rows := fb.numRows()
	r, page := fb.selRow(), max(int(fb.view()/fb.rowH)-1, 1)
	switch kui.Key(e.Code) {
	case kui.KeyArrowUp:
		r--
	case kui.KeyArrowDown:
		r++
	case kui.KeyPageUp:
		r -= page
	case kui.KeyPageDown:
		r += page
	case kui.KeyHome:
		r = 0
	case kui.KeyEnd:
		r = rows - 1
	case kui.KeyEnter:
		fb.open(r, e.Time)
		return
	case kui.KeyBackspace:
		fb.listing.Up()
		return
	default:
		return
	}
	if rows == 0 {
		return
	}
	r = min(max(r, 0), rows-1)
	fb.selectRow(r, e.Time)
	fb.scrollTo(r)
}

// updatePath updates the path entry. Its text is a path being typed while it has focus and the
// listed path otherwise.
func (fb *FileBrowser) updatePath(k *Scene, n kui.Handle, e *NodeEvent) {
	fb.w.updateEntry(k, n, e)
	switch {
	case e.Kind == EventFocusOut:
		fb.w.SetEntryText(n, bstr(fb.listing.Path()))
	case e.Kind != kui.EventKeyDown:
	case kui.Key(e.Code) == kui.KeyEnter:
		if fb.Navigate(k.Text(n)) == nil {
			k.SetFocus(fb.list)
		}
	case kui.Key(e.Code) == kui.KeyEscape:
		fb.w.SetEntryText(n, bstr(fb.listing.Path()))
	}
}

func (fb *FileBrowser) paintList(k *Scene, n kui.Handle, l *kui.DrawList) {
	th := &fb.w.theme
	box, content := k.Bounds(n), k.Bounds(fb.content)
	l.Rect(n, box, th.Field, kui.Radius(th.Radius))
	first := max(int((box.Y-content.Y)/fb.rowH), 0)
	last := min(int((box.Y+box.H-content.Y)/fb.rowH)+1, fb.numRows())
	sel, focused := fb.selRow(), k.Focus() == n
	for r := first; r < last; r++ {
		row := kui.Rect{X: content.X, Y: content.Y + kui.Scalar(r)*fb.rowH, W: content.W, H: fb.rowH}
		if r == sel {
			c := th.Selection
			if !focused {
				c.A /= 2
			}
			l.Rect(n, row, c, kui.Radius(th.Radius))
		}
		fb.paintRow(n, l, r, row)
	}
}

// paintRow paints the name and size of row r within rect row.
func (fb *FileBrowser) paintRow(n kui.Handle, l *kui.DrawList, r int, row kui.Rect) {
	w := fb.w
	th := &w.theme
	st := &th.Text
	var e kui.DirEntry
	var name []byte
	if i := fb.entryOf(r); i >= 0 {
		e, name = fb.listing.Entry(i)
	} else {
		e.Flags, name = kui.EntryDir, dotdot[:]
	}
	c := st.Color
	if e.Flags.HasAny(kui.EntryHidden | kui.EntryIrregular) {
		c.A /= 2
	}
	pad := th.Padding
	y := row.Y + (row.H-fb.lineH)/2
	right := row.X + row.W - pad // Right end of the name.
	if !e.IsDir() {
		size := bstr(appendSize(fb.scratch[:0], e.Size))
		sw := w.measure(size, st)
		right -= sw + 2*pad
		l.Text(n, kui.Rect{X: row.X + row.W - pad - sw, Y: y, W: sw, H: fb.lineH}, c, size, st.FontID, st.Size, st.LetterSpacing, st.LineHeight)
	}
	// Clip the name to the room left by the size.
	l.PushClip(n, kui.Rect{X: row.X, Y: row.Y, W: max(right-row.X, 0), H: row.H})
	s := bstr(name)
	x := row.X + pad
	if e.Flags.HasAny(kui.EntryTrimmed) {
		s = dropPartialRune(s) // Trimmed bytes may cut a rune.
	}
	x = fb.paintText(n, l, s, x, y, c)
	if e.Flags.HasAny(kui.EntryTrimmed) {
		x = fb.paintText(n, l, "…", x, y, c)
	}
	if e.IsDir() && fb.entryOf(r) >= 0 {
		fb.paintText(n, l, "/", x, y, c)
	}
	l.PopClip(n)
}

// paintText paints s at x, y in color c with the theme's text style, returning its right end.
func (fb *FileBrowser) paintText(n kui.Handle, l *kui.DrawList, s string, x, y kui.Scalar, c kui.Color) kui.Scalar {
	st := &fb.w.theme.Text
	sw := fb.w.measure(s, st)
	l.Text(n, kui.Rect{X: x, Y: y, W: sw, H: fb.lineH}, c, s, st.FontID, st.Size, st.LetterSpacing, st.LineHeight)
	return x + sw
}

// dropPartialRune returns s without a rune cut short at its end.
func dropPartialRune(s string) string {
	if i := runeFloor(s, len(s)-1); len(s) > 0 && !utf8.FullRuneInString(s[i:]) {
		return s[:i]
	}
	return s
}

var dotdot = [2]byte{'.', '.'}

func (fb *FileBrowser) paintListOver(k *Scene, n kui.Handle, l *kui.DrawList) {
	fb.w.paintScrollBar(k, n, l)
	fb.w.paintFocus(n, l, k.Bounds(n), kui.Radius(fb.w.theme.Radius))
}

// appendSize appends file size n to dst in bytes or binary units with one decimal, i.e. "1.5 KiB".
func appendSize(dst []byte, n int64) []byte {
	if n < 1024 {
		return append(strconv.AppendInt(dst, n, 10), " B"...)
	}
	u, div := 0, int64(1024)
	for u < 5 && n/div >= 1024 {
		div *= 1024
		u++
	}
	tenths := n / (div / 1024) * 10 / 1024
	dst = strconv.AppendInt(dst, tenths/10, 10)
	return append(dst, '.', byte('0'+tenths%10), ' ', "KMGTPE"[u], 'i', 'B')
}

// bstr returns the bytes of b as a string without copying. b must not be modified while the
// string is in use.
func bstr(b []byte) string { return unsafe.String(unsafe.SliceData(b), len(b)) }
