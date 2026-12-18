package kui2go

import (
	"bytes"
	"errors"
	"io"
	"math"
	"slices"

	"github.com/soypat/kui"
)

// PollStatus reports what a [DirListing] needs after [DirListing.Poll].
type PollStatus uint8

const (
	// PollIdle means there is nothing to do until the next navigation: the listing completed or failed.
	PollIdle PollStatus = iota
	// PollMore means there is more to do: call Poll again on the next iteration of the host loop. The
	// budget was used up, or a navigation failed and the listing it interrupted goes on.
	PollMore
	// PollBlocked means the lister returned [kui.ErrWouldBlock]: call Poll again once the lister
	// signals it can make progress.
	PollBlocked
)

// ListingFlags configure a [DirListing]. The zero value sorts directories first, then names
// ignoring ASCII case, and leaves hidden entries out.
type ListingFlags uint8

const (
	// ListingUnsorted keeps entries in the order the lister returns them.
	ListingUnsorted ListingFlags = 1 << iota
	// ListingCaseSensitive sorts names by their bytes, without folding ASCII case.
	ListingCaseSensitive
	// ListingShowHidden keeps hidden entries ([kui.EntryHidden] and names starting with '.').
	ListingShowHidden
)

type listState uint8

const (
	stIdle  listState = iota // Nothing to do.
	stStat                   // Stat next to learn whether it is a directory or a file.
	stOpen                   // OpenDir next.
	stList                   // Read entries.
	stCount                  // Out of memory: skip the remaining entries, counting them.
)

var errBadLister = errors.New("kui2go: DirLister returned entries breaking its contract")

// DirListingConfig configures a [DirListing]. Memory is passed in, or sized, here and never
// grows afterwards. Nil buffers reuse the ones of the previous configuration.
type DirListingConfig struct {
	// Path holds the listed path and the path of a pending navigation, each in one half of its
	// capacity: cap(Path)/2 is the longest path that can be listed.
	Path []byte
	// NamesArena holds the names of the listed entries, packed. Its capacity bounds the bytes
	// of names a listing holds: entries past it are counted by [DirListing.Dropped], not listed.
	NamesArena []byte
	// MaxEntries is the number of entries a listing holds, 36 bytes each. Entries past it are
	// counted by [DirListing.Dropped], not listed.
	MaxEntries int
	// MaxNameBeforeTrim is the length names are trimmed to: a longer name is listed as its
	// first MaxNameBeforeTrim bytes, flagged [kui.EntryTrimmed]. 0 means 255 or
	// cap(NamesArena), whichever is smaller; more than cap(NamesArena) is invalid. With
	// cap(NamesArena) of at least MaxEntries×MaxNameBeforeTrim bytes, no entry is dropped for
	// lack of name space.
	MaxNameBeforeTrim int
	Flags             ListingFlags
	// Filter, if not nil, lists only the entries it returns true for, i.e. directories and
	// files of one extension. name is valid only during the call.
	Filter func(e *kui.DirEntry, name []byte) bool
}

// DirListing lists a directory through a [kui.DirLister] into fixed memory and navigates
// between directories. It does no I/O outside of [DirListing.Poll]: navigation methods only
// record where to go, so they may be called from UI event handlers. It is not safe for
// concurrent use and needs no synchronization.
//
// Entries are indexed in display order: sorted once the listing completes (see
// [ListingFlags]), in the order read while it is in progress. A navigation that fails leaves
// the listing as it was, reporting the error with [DirListing.Err].
type DirListing struct {
	pbuf              []byte // Full Path buffer, for reuse.
	path              []byte // Listed directory.
	next              []byte // Path of the pending navigation. Bytes past its length may hold want.
	want              kui.Span
	wantTrimmed       bool // want is a trimmed entry's name: it selects only trimmed entries.
	namesArena        []byte
	recs              []kui.DirEntry // Listed entries, named in namesArena.
	order             []int32        // Display order: indices in recs.
	filter            func(e *kui.DirEntry, name []byte) bool
	maxNameBeforeTrim int
	flags             ListingFlags
	state             listState
	resume            listState // State of the listing a pending navigation interrupted.
	ended             bool      // OpenDir was called since then: the lister does not have it open anymore.
	keepErr           bool      // The pending navigation recovers from a failed one: keep its error.
	sel               int32     // Selected display index, -1 for none.
	gen               uint32
	dropped           int
	err               error
	// stat receives Stat results. Kept here, in memory the listing already holds, since passing
	// a local's address through the kui.DirLister interface moves it to the heap.
	stat kui.DirEntry
}

// Configure sets the listing's memory and flags, emptying it. See [DirListingConfig].
func (l *DirListing) Configure(cfg DirListingConfig) error {
	pbuf, arena := cfg.Path, cfg.NamesArena
	if pbuf == nil {
		pbuf = l.pbuf
	}
	if arena == nil {
		arena = l.namesArena
	}
	half := cap(pbuf) / 2
	maxNameBeforeTrim := cfg.MaxNameBeforeTrim
	if maxNameBeforeTrim == 0 {
		maxNameBeforeTrim = min(255, cap(arena))
	}
	if half < 1 || cap(arena) < 1 || uint64(cap(arena)) > math.MaxUint32 || maxNameBeforeTrim < 0 || maxNameBeforeTrim > cap(arena) ||
		cfg.MaxEntries <= 0 || cfg.MaxEntries > math.MaxInt32 {
		return kui.ErrInvalidConfig
	}
	pbuf = pbuf[:cap(pbuf)]
	*l = DirListing{
		pbuf:              pbuf,
		path:              pbuf[:0:half],
		next:              pbuf[half : half : 2*half],
		namesArena:        arena[:0],
		recs:              reuse(l.recs, cfg.MaxEntries),
		order:             reuse(l.order, cfg.MaxEntries),
		filter:            cfg.Filter,
		maxNameBeforeTrim: maxNameBeforeTrim,
		flags:             cfg.Flags,
		sel:               -1,
		gen:               l.gen + 1,
	}
	return nil
}

// reuse returns s emptied with a capacity of n, reusing its memory if large enough.
func reuse[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, 0, n)
	}
	return s[:0:n]
}

// Reset empties the listing, keeping its memory and configuration.
func (l *DirListing) Reset() {
	*l = DirListing{
		pbuf:              l.pbuf,
		path:              l.path[:0],
		next:              l.next[:0],
		namesArena:        l.namesArena[:0],
		recs:              l.recs[:0],
		order:             l.order[:0],
		filter:            l.filter,
		maxNameBeforeTrim: l.maxNameBeforeTrim,
		flags:             l.flags,
		sel:               -1,
		gen:               l.gen + 1,
	}
}

// SetPath navigates to path, which is resolved against the listed directory unless it starts
// with '/' and cleaned lexically. A directory is listed; a file has its directory listed and is
// selected. It returns [kui.ErrShortBuffer], navigating nowhere, if path does not fit the path
// buffer. Use SetPath for constant paths and [DirListing.SetPathBytes] for variable ones.
func (l *DirListing) SetPath(path string) error { return setPath(l, path) }

// SetPathBytes is like [DirListing.SetPath].
func (l *DirListing) SetPathBytes(path []byte) error { return setPath(l, path) }

func setPath[T string | []byte](l *DirListing, p T) error {
	rel := len(p) == 0 || p[0] != '/'
	need := len(p)
	if rel {
		need += max(len(l.path), 1) + 1
	}
	if need > cap(l.next) {
		return kui.ErrShortBuffer
	}
	next := l.next[:0]
	if rel {
		if len(l.path) == 0 {
			next = append(next, '/')
		} else {
			next = append(next, l.path...)
		}
		next = append(next, '/')
	}
	next = append(next, p...)
	l.navigate(cleanPath(next), kui.Span{}, stStat)
	return nil
}

// navigate makes next, with want the name to select once listed, the pending navigation
// starting at state st.
func (l *DirListing) navigate(next []byte, want kui.Span, st listState) {
	if l.state == stList || l.state == stCount {
		l.resume = l.state // The listing in progress, interrupted.
	}
	l.next, l.want, l.wantTrimmed, l.state = next, want, false, st
	l.keepErr = false
}

// Enter navigates into directory entry i. It returns [kui.ErrOutOfRange] for an i out of
// range, [kui.ErrInvalidHandle] if the entry is not a directory and [kui.ErrShortBuffer] if
// its path does not fit the path buffer or its name was trimmed.
func (l *DirListing) Enter(i int) error {
	if i < 0 || i >= len(l.order) {
		return kui.ErrOutOfRange
	}
	e := &l.recs[l.order[i]]
	if !e.IsDir() {
		return kui.ErrInvalidHandle
	}
	name := e.Name.Bytes(l.namesArena)
	if e.Flags&kui.EntryTrimmed != 0 || len(l.path)+1+len(name) > cap(l.next) {
		return kui.ErrShortBuffer
	}
	next := append(l.next[:0], l.path...)
	if len(next) > 1 {
		next = append(next, '/')
	}
	l.navigate(append(next, name...), kui.Span{}, stOpen)
	return nil
}

// Up navigates to the parent directory, selecting the directory left once listed. It returns
// false at the root.
func (l *DirListing) Up() bool {
	if len(l.path) <= 1 {
		return false
	}
	l.navigateParent(append(l.next[:0], l.path...), stOpen)
	return true
}

// navigateParent navigates to the directory of path p, selecting its last element.
func (l *DirListing) navigateParent(p []byte, st listState) {
	slash := bytes.LastIndexByte(p, '/')
	want := kui.Span{Start: uint32(slash + 1), Len: uint32(len(p) - slash - 1)}
	l.navigate(p[:max(slash, 1)], want, st)
}

// Refresh lists the listed directory again, keeping the selected entry selected.
func (l *DirListing) Refresh() {
	if len(l.path) == 0 {
		return
	}
	next := append(l.next[:0], l.path...)
	want, trimmed := kui.Span{}, false
	if l.sel >= 0 {
		e := &l.recs[l.order[l.sel]]
		if name := e.Name.Bytes(l.namesArena); len(next)+len(name) <= cap(next) {
			want = kui.Span{Start: uint32(len(next)), Len: uint32(len(name))}
			trimmed = e.Flags&kui.EntryTrimmed != 0
			next = append(next, name...)
		}
	}
	l.navigate(next[:len(l.path)], want, stOpen)
	l.wantTrimmed = trimmed
}

// Poll performs at most budget operations of the lister d: one per entry read or skipped, one
// per call reading or skipping none, and one per Stat or OpenDir call. It returns the error of
// a failed navigation or listing once, also kept by [DirListing.Err]. It may come along with
// [PollMore], so an error does not mean that Poll is not to be called again. Errors closing
// directories are ignored.
func (l *DirListing) Poll(d kui.DirLister, budget int) (PollStatus, error) {
	for {
		if l.state == stIdle {
			return PollIdle, nil
		} else if budget <= 0 {
			return PollMore, nil
		}
		var err error
		switch l.state {
		case stStat:
			err = d.Stat(l.next, &l.stat)
			if err == nil && !l.stat.IsDir() {
				l.navigateParent(l.next, stOpen) // A file: list its directory and select it.
			} else if err == nil {
				l.state = stOpen
			}
			budget--
		case stOpen:
			l.ended = true // Even if it blocks, and another navigation takes its place.
			err = d.OpenDir(l.next)
			if err == nil {
				l.begin()
			}
			budget--
		case stList:
			var ops int
			ops, err = l.read(d, budget)
			budget -= ops
		case stCount:
			var n int
			n, err = d.SkipEntries(budget)
			l.dropped += n
			budget -= max(n, 1)
		}
		switch {
		case err == nil:
		case err == kui.ErrWouldBlock:
			return PollBlocked, nil
		case err == io.EOF && (l.state == stList || l.state == stCount):
			l.finish(d)
		default:
			if err = l.fail(d, err); l.state != stIdle {
				return PollMore, err
			}
			return PollIdle, err
		}
	}
}

// begin starts listing the directory just opened, the pending navigation.
func (l *DirListing) begin() {
	l.path, l.next = l.next, l.path
	l.namesArena = l.namesArena[:0]
	l.recs = l.recs[:0]
	l.order = l.order[:0]
	l.sel = -1
	l.dropped = 0
	if !l.keepErr {
		l.err = nil
	}
	l.keepErr = false
	l.resume, l.ended = stIdle, false
	l.gen++
	l.state = stList
}

// read reads a batch of at most budget entries of the directory being listed straight into
// the listing's memory, keeping the visible ones. It returns the operations performed: the
// entries read or skipped, 1 for a call returning none, 0 for no call.
func (l *DirListing) read(d kui.DirLister, budget int) (ops int, err error) {
	start, base := len(l.recs), len(l.namesArena)
	batch := min(budget, cap(l.recs)-start)
	if batch <= 0 {
		l.state = stCount // Out of entries: count the rest.
		return 0, nil
	}
	recs, arena := l.recs[:start+batch], l.namesArena[:cap(l.namesArena)]
	n, err := d.ReadEntries(recs[start:], arena[base:], l.maxNameBeforeTrim)
	if err == kui.ErrShortBuffer {
		if int(recs[start].Name.Len) > cap(arena) {
			// Broken lister: the name can never fit. Drop it and list the others.
			n, err = d.SkipEntries(1)
			l.dropped += n
			return max(n, 1), err
		}
		l.state = stCount // Out of names: count the rest, this entry included.
		return 1, nil
	} else if err != nil {
		return 1, err
	} else if n <= 0 || n > batch {
		return 1, errBadLister
	}
	// Names are packed in order and only ever move towards the arena's start as entries are
	// dropped, overwriting names already processed.
	w, end, prev := start, uint32(base), uint32(0)
	for i := start; i < start+n; i++ {
		e := &recs[i]
		if e.Name.Start < prev || int(e.Name.End()) > len(arena)-base {
			return n, errBadLister
		}
		prev = e.Name.End()
		e.Name.Start += uint32(base)
		name := e.Name.Bytes(arena)
		if !validName(name) {
			continue
		}
		e.Name.Start = end
		name = arena[end : end+uint32(copy(arena[end:], name))]
		if name[0] == '.' {
			e.Flags |= kui.EntryHidden
		}
		if e.Flags&kui.EntryHidden != 0 && l.flags&ListingShowHidden == 0 || l.filter != nil && !l.filter(e, name) {
			continue
		}
		if l.sel < 0 && l.wanted(e, name) {
			l.sel = int32(len(l.order))
		}
		end += e.Name.Len
		recs[w] = *e
		l.order = append(l.order, int32(w))
		w++
	}
	l.recs, l.namesArena = recs[:w], arena[:end]
	return n, nil
}

// wanted reports whether entry e named name is the one to select once listed. A trimmed entry
// is the one wanted if its name starts the wanted name, unless that is also trimmed.
func (l *DirListing) wanted(e *kui.DirEntry, name []byte) bool {
	if l.want.Len == 0 {
		return false
	}
	want := l.wantName()
	trimmed := e.Flags&kui.EntryTrimmed != 0
	if trimmed && !l.wantTrimmed {
		return len(want) > len(name) && bytes.HasPrefix(want, name)
	}
	return trimmed == l.wantTrimmed && bytes.Equal(name, want)
}

// validName reports whether name can be navigated: not empty, ".", ".." nor holding '/' or NUL.
func validName(name []byte) bool {
	switch {
	case len(name) == 0, string(name) == ".", string(name) == "..":
		return false
	}
	return bytes.IndexByte(name, '/') < 0 && bytes.IndexByte(name, 0) < 0
}

// wantName returns the name to select once listed. It lies past the end of path or next,
// whichever holds the navigation.
func (l *DirListing) wantName() []byte {
	return l.want.Bytes(l.path[:cap(l.path)])
}

// finish completes the listing: closes the directory and sorts the entries.
func (l *DirListing) finish(d kui.DirLister) {
	d.CloseDir()
	l.state = stIdle
	l.want, l.wantTrimmed = kui.Span{}, false
	if l.flags&ListingUnsorted != 0 || len(l.order) < 2 {
		return
	}
	selRec := int32(-1)
	if l.sel >= 0 {
		selRec = l.order[l.sel]
	}
	slices.SortFunc(l.order, l.compare)
	if selRec >= 0 {
		l.sel = int32(slices.Index(l.order, selRec))
	}
}

// fail ends the pending navigation or listing with err. A listing a failed navigation
// interrupted is resumed if the lister still has it open, or listed again otherwise.
func (l *DirListing) fail(d kui.DirLister, err error) error {
	l.err = err
	switch {
	case l.resume == stIdle || l.keepErr || l.state == stList || l.state == stCount:
		// Nothing interrupted, or it could not be listed again, or the listing itself failed: keep
		// what was read.
		l.finish(d)
		l.resume, l.ended, l.keepErr = stIdle, false, false
	case l.ended:
		l.Refresh() // Still interrupted until it begins: the user may navigate before.
		l.keepErr = true
	default:
		l.state, l.resume, l.want = l.resume, stIdle, kui.Span{}
	}
	return err
}

// Pending reports whether Poll has work to do: a navigation or listing is in progress.
func (l *DirListing) Pending() bool { return l.state != stIdle }

// Gen returns a number that changes every time a directory listing starts, i.e. when a
// navigation succeeds or the listing is reset.
func (l *DirListing) Gen() uint32 { return l.gen }

// Path returns the listed directory, empty before the first navigation succeeds. It is valid
// until the next navigation completes.
func (l *DirListing) Path() []byte { return l.path }

// MaxPathLen returns the length of the longest path the listing can list.
func (l *DirListing) MaxPathLen() int { return cap(l.path) }

// Len returns the number of entries listed.
func (l *DirListing) Len() int { return len(l.order) }

// Entry returns entry i in display order. name is valid until the next Poll. A name flagged
// [kui.EntryTrimmed] holds only the first bytes of the entry's name, which cannot be opened.
func (l *DirListing) Entry(i int) (e kui.DirEntry, name []byte) {
	if i < 0 || i >= len(l.order) {
		return kui.DirEntry{}, nil
	}
	ep := &l.recs[l.order[i]]
	return *ep, ep.Name.Bytes(l.namesArena)
}

// Select selects entry i, -1 for none. Out of range values select none.
func (l *DirListing) Select(i int) {
	if i < 0 || i >= len(l.order) {
		i = -1
	}
	l.sel = int32(i)
}

// Selected returns the selected entry, -1 for none.
func (l *DirListing) Selected() int { return int(l.sel) }

// AppendPath appends the path of entry i to dst, i.e. to open the file it names. The path of an
// entry flagged [kui.EntryTrimmed] ends in the trimmed name: it names no file.
func (l *DirListing) AppendPath(dst []byte, i int) []byte {
	_, name := l.Entry(i)
	dst = append(dst, l.path...)
	if len(l.path) > 1 {
		dst = append(dst, '/')
	}
	return append(dst, name...)
}

// Dropped returns the number of entries of the listed directory that did not fit the
// listing's memory, along with hidden or filtered entries read after it filled up.
func (l *DirListing) Dropped() int { return l.dropped }

// Err returns the error of the last navigation or listing, cleared by the next successful one.
func (l *DirListing) Err() error { return l.err }

// compare orders records a and b for display: directories first, then by name.
func (l *DirListing) compare(a, b int32) int {
	ra, rb := &l.recs[a], &l.recs[b]
	if da, db := ra.IsDir(), rb.IsDir(); da != db {
		if da {
			return -1
		}
		return 1
	}
	na, nb := ra.Name.Bytes(l.namesArena), rb.Name.Bytes(l.namesArena)
	if l.flags&ListingCaseSensitive == 0 {
		if c := compareFold(na, nb); c != 0 {
			return c
		}
	}
	return bytes.Compare(na, nb)
}

// compareFold compares a and b ignoring ASCII case.
func compareFold(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		ca, cb := lowerASCII(a[i]), lowerASCII(b[i])
		if ca != cb {
			return int(ca) - int(cb)
		}
	}
	return len(a) - len(b)
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// cleanPath cleans the rooted path b in place, lexically like path.Clean, and returns it.
// Writes never overtake reads, so no copy is needed.
func cleanPath(b []byte) []byte {
	n := len(b)
	r, w := 1, 1 // Read and write positions past the root '/'.
	for r < n {
		switch {
		case b[r] == '/':
			r++ // Empty element.
		case b[r] == '.' && (r+1 == n || b[r+1] == '/'):
			r++ // "." element.
		case b[r] == '.' && b[r+1] == '.' && (r+2 == n || b[r+2] == '/'):
			r += 2 // ".." element: back up to the previous '/'.
			if w > 1 {
				w--
				for w > 1 && b[w] != '/' {
					w--
				}
			}
		default:
			if w != 1 {
				b[w] = '/'
				w++
			}
			for ; r < n && b[r] != '/'; r++ {
				b[w] = b[r]
				w++
			}
		}
	}
	return b[:w]
}
