package kuiscene

import "github.com/soypat/kui"

//go:generate stringer -type=ErrorKind -linecomment -output=errorkind_string.go

// ErrorKind is a way a scene fails to do as its program or user expects, for lack of room. It is
// an error: methods return it, without allocating, and [Scene.Errors] lists those that happened,
// whether or not the caller looked at what was returned.
type ErrorKind uint8

const (
	_ ErrorKind = iota
	// ErrTextCut is text, typed, pasted or set by the program, longer than its entry holds, see
	// [WidgetBuilder.Entry]. What fits is kept.
	ErrTextCut // text cut to fit its entry
	// ErrTextBytes is text not fitting [MemoryConfig.TextBytes]. The node keeps the text it had.
	ErrTextBytes // text not set: TextBytes too small
	// ErrRequestText is a request dropped because its text, i.e. text to copy, does not fit
	// [MemoryConfig.RequestTextBytes].
	ErrRequestText // text not copied: RequestTextBytes too small
	ErrMaxRequests // request dropped: MaxRequests too small
	ErrMaxTimers   // timer not set: MaxTimers too small
	ErrMaxEvents   // widget event dropped: MaxEvents too small
	// ErrTextRefused is text longer than what its password entry holds, however it got there, or
	// than the entry that a password manager fills, see [WidgetBuilder.Credential]. The entry keeps
	// the text it had, since the user could not tell that a password was cut.
	ErrTextRefused // text refused: too long for its entry
	numErrors
)

// Error implements the error interface.
func (kind ErrorKind) Error() string { return kind.String() }

// ErrorEvent tells what failed and where.
type ErrorEvent struct {
	Node kui.Handle // Node that failed, i.e. to highlight. Zero if none.
	// Need is the size in bytes that would have been enough: of the entry for [ErrTextCut] and
	// [ErrTextRefused], of the buffer for [ErrTextBytes] and [ErrRequestText]. Zero for other kinds.
	Need uint32
	Kind ErrorKind
}

// errorList holds the failures of the last Step and, after them, those to deliver with the next.
// Each has at most one of each kind, so the list is never full.
type errorList struct {
	list [2 * (numErrors - 1)]ErrorEvent
	n    int // Failures held.
	end  int // Failures delivered, see Scene.stepEnd.
}

// Errors returns what failed during the last [Scene.Step] and between it and the one before, in
// order: the first failure of each kind. They are the scene's memory, valid until the next Step.
// A user's text that is cut may also change its entry: then the same Step's [Scene.Events] have
// its [EventChanged].
func (scene *Scene) Errors() []ErrorEvent { return scene.errs.list[:scene.errs.end] }

// fail records that node n failed with the given kind, needing need bytes, and returns kind.
func (scene *Scene) fail(kind ErrorKind, n kui.Handle, need int) error {
	errs := &scene.errs
	for i := errs.end; i < errs.n; i++ {
		if errs.list[i].Kind == kind {
			return kind
		}
	}
	errs.list[errs.n] = ErrorEvent{Node: n, Need: uint32(need), Kind: kind}
	errs.n++
	return kind
}
