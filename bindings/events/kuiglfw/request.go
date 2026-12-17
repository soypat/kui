package kuiglfw

import (
	"math"
	"unicode/utf8"
	"unsafe"

	"github.com/soypat/kui"
)

// Apply carries out the requests of a UI step: it sets the cursor shape and writes or reads
// the clipboard. The text of request r is text[r.Text.Start:r.Text.End()]. Clipboard
// contents read arrive as a [kui.EventText] written after the events already written, cut to the
// length the UI can use; reading allocates, in GLFW. They are dropped whole, and counted by
// [Input.Dropped], if the writer has no room for that length.
func (in *Input) Apply(reqs []kui.Request, text []byte) {
	for i := range reqs {
		switch r := &reqs[i]; r.Kind {
		case kui.RequestCursor:
			in.setCursor(r.Cursor)
		case kui.RequestClipboardWrite:
			if r.Text.Len > 0 && uint64(r.Text.End()) <= uint64(len(text)) {
				in.win.SetClipboardString(unsafe.String(&text[r.Text.Start], int(r.Text.Len)))
			}
		case kui.RequestClipboardRead:
			in.paste(in.win.GetClipboardString(), r.Code)
		}
	}
}

// paste writes the first limit bytes of s, or fewer not to cut a rune, as text telling how many it
// cut. A zero limit is none.
func (in *Input) paste(s string, limit uint32) {
	if limit == 0 || limit > math.MaxUint16 {
		limit = math.MaxUint16 // What an event can tell the length of.
	}
	size := len(s)
	if n := int(limit); n < size {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	if s == "" {
		return
	}
	in.Flush()
	ev := in.events.NewEvent(kui.EventText)
	ev.DX = float32(size - len(s))
	if in.w.WriteTextEvent(ev, unsafe.Slice(unsafe.StringData(s), len(s))) != nil {
		in.dropped++
	}
}

func (in *Input) setCursor(c kui.Cursor) {
	if int(c) >= numCursors || c == in.cursor {
		return
	}
	in.cursor = c
	in.win.SetCursor(in.cursors[c])
}
