package kui

// Cursor is a pointer cursor shape requested from the host.
type Cursor uint8

const (
	CursorDefault Cursor = iota // default
	// CursorPointer is a hand, for clickable elements.
	CursorPointer // pointer
	// CursorText is an I-beam, for text input.
	CursorText   // text
	CursorGrab   // grab
	CursorResize // resize
)

// RequestKind is the kind of a [Request].
type RequestKind uint8

const (
	// RequestCursor asks the host to change the pointer cursor to Cursor.
	RequestCursor RequestKind = iota + 1 // cursor
	// RequestClipboardWrite asks the host to copy the request's text to the clipboard.
	RequestClipboardWrite // clipboard-write
	// RequestClipboardRead asks the host to paste: deliver the clipboard's contents as an
	// [EventText] event. Code, if not zero, is the most bytes of use: hosts cut the rest, since
	// text that does not fit the event queue is lost whole, and tell its length in the event's DX.
	RequestClipboardRead // clipboard-read
)

// TextPurpose is what the text of an input is for. Hosts tell it to password managers, for them to
// know what to fill.
type TextPurpose uint8

const (
	PurposeText TextPurpose = iota // text
	// PurposeUsername is the name of an account, or the email or telephone used as one.
	PurposeUsername // username
	// PurposePassword is the password an account has.
	PurposePassword // password
	// PurposeNewPassword is a password being chosen, when signing up or changing it.
	PurposeNewPassword // new password
	// PurposeOneTimeCode is a code sent to the user or generated to log in once.
	PurposeOneTimeCode // one-time code
)

// Secret reports whether the text is a password: neither shown nor copied by UIs.
func (p TextPurpose) Secret() bool { return p == PurposePassword || p == PurposeNewPassword }

// TextInput is the text of an input of a UI, i.e. the one being edited. Hosts whose platform has
// input methods, soft keyboards, text fields or password managers of its own (phones, browsers) read
// it after each step, and deliver what those do to the text as [EventSelect] and [EventText] events.
type TextInput struct {
	Node Handle // Input being edited. Zero for none: hide soft keyboards.
	Text string // Memory of the UI, valid until its next step. Not masked if it is a password.
	// Start and End are the selected byte range of Text, equal when nothing is selected.
	Start, End int
	Max        int  // Most bytes Text can have.
	Box        Rect // Where the text is, to be kept visible.
	Style      TextStyle
	Purpose    TextPurpose
}

// Request is a request from a UI to its host platform, the counterpart of input [Event]s.
// It contains no pointers: its text, if any, is held in a buffer passed along with it.
type Request struct {
	Kind   RequestKind
	Cursor Cursor
	// Node is the node the request concerns, i.e. the focused text input.
	Node Handle
	// Code is a request specific value, see [RequestKind].
	Code uint32
	Rect Rect
	// Text is the byte range of the request's text in the buffer passed along with it.
	Text Span
}
