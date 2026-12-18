package kui2go

import (
	"bytes"
	"io/fs"
	"sync/atomic"

	"github.com/soypat/kui"
)

var _ kui.DirLister = (*AsyncLister)(nil)

// DirCanceler is implemented by a [kui.DirLister] whose calls can be ended early, for [AsyncLister] to
// do so with those nobody waits for anymore. It is optional, so a lister with a method that differs is
// taken for one that cannot: have the compiler check it with
//
//	var _ kui2go.DirCanceler = (*MyLister)(nil)
type DirCanceler interface {
	// Cancel makes the call in progress or about to begin fail soon, and those that follow until
	// CloseDir. It is called while another goroutine may be in any method of the lister but CloseDir.
	Cancel()
}

// AsyncListerConfig sizes the memory of an [AsyncLister], which [AsyncLister.Configure] allocates and
// never grows. Each lister has its own, since one left behind may still write to it.
type AsyncListerConfig struct {
	// MaxPath is the length of the longest path. Longer ones return [kui.ErrShortBuffer]. Defaults to 1024.
	MaxPath int
	// Batch is the number of entries read at once, 32 bytes each. Defaults to 64.
	Batch int
	// NamesBytes is the memory for the names of entries read at once. A name longer than all of it is
	// trimmed, see [kui.EntryTrimmed]. Defaults to 4096 and is at least 255.
	NamesBytes int
}

// AsyncLister is a [kui.DirLister] for a UI that cannot wait, over listers that block, i.e. those of a
// network or of a slow disk. Its methods return [kui.ErrWouldBlock] while a lister works.
//
// It starts no goroutines: the host says how listers run. It takes several of the same filesystem so
// that one that does not return, when the user goes to another directory, is left behind and another
// goes on. There are never more calls in progress than listers: once all are busy the UI waits for one.
//
// Its methods are to be called by a single goroutine, that of the UI, and do not allocate after Configure.
type AsyncLister struct {
	run     func(work func())
	maxPath int
	slots   []*listerSlot // One per lister.
	dir     *listerSlot   // Has the open directory, or the one being opened. Nil for none.
	stat    *listerSlot   // Has the last Stat, until its result is returned. Nil for none.
}

// Configure sets the listers, two at least and all of the same filesystem, and drops what was going on
// with those of before. Those may go on working until they return, so they must not be given again.
//
// Methods of listers are only called inside of work, the function run is given, by one goroutine at a
// time each, but for that of [DirCanceler]. run must have work called once, and the UI call the
// AsyncLister again after work returns. It must not wait for work, unless it calls it directly, which
// makes the AsyncLister block as its listers do.
func (a *AsyncLister) Configure(run func(work func()), listers []kui.DirLister, cfg AsyncListerConfig) error {
	if cfg.MaxPath == 0 {
		cfg.MaxPath = 1024
	}
	if cfg.Batch == 0 {
		cfg.Batch = 64
	}
	if cfg.NamesBytes == 0 {
		cfg.NamesBytes = 4096
	}
	if run == nil || len(listers) < 2 || cfg.MaxPath < 0 || cfg.Batch < 0 || cfg.NamesBytes < 255 {
		return kui.ErrInvalidConfig
	}
	for _, l := range listers {
		if l == nil {
			return kui.ErrInvalidConfig
		}
	}
	a.CloseDir()
	a.dropStat()
	old := a.slots
	*a = AsyncLister{run: run, maxPath: cfg.MaxPath, slots: make([]*listerSlot, len(listers))}
	for i, l := range listers {
		var s *listerSlot
		if i < len(old) && old[i].state.Load() == slotFree {
			s = old[i]
		} else {
			s = new(listerSlot) // The old one, if any, is of the goroutine that works with it.
			s.work = s.do
		}
		s.lister = l
		s.path = reuse(s.path, cfg.MaxPath)
		s.batch = dirBatch{entries: reuse(s.batch.entries, cfg.Batch)[:cfg.Batch], names: reuse(s.batch.names, cfg.NamesBytes)[:cfg.NamesBytes]}
		a.slots[i] = s
	}
	return nil
}

// OpenDir implements [kui.DirLister].
func (a *AsyncLister) OpenDir(path []byte) (err error) {
	if a.run == nil {
		return kui.ErrInvalidConfig
	}
	if s := a.dir; s == nil || s.op != opOpen || !bytes.Equal(s.path, path) {
		a.CloseDir()
		if a.dir, err = a.begin(opOpen, path); err != nil {
			if err == kui.ErrWouldBlock {
				a.dropStat() // Who opens a directory may have given up on it: it is not to keep a lister.
			}
			return err
		}
	}
	err = a.dir.result()
	if err != nil && err != kui.ErrWouldBlock {
		a.CloseDir()
	}
	return err
}

// CloseDir implements [kui.DirLister]. It never blocks, and has no error to tell since the directory is
// closed later.
func (a *AsyncLister) CloseDir() error {
	if s := a.dir; s != nil {
		a.dir = nil
		a.release(s)
	}
	return nil
}

// ReadEntries implements [kui.DirLister].
func (a *AsyncLister) ReadEntries(dst []kui.DirEntry, namesArena []byte, maxNameBeforeTrim int) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	} else if err := a.fill(); err != nil {
		return 0, err
	}
	return a.dir.batch.read(dst, namesArena, maxNameBeforeTrim)
}

// SkipEntries implements [kui.DirLister].
func (a *AsyncLister) SkipEntries(n int) (int, error) {
	if n <= 0 {
		return 0, nil
	}
	for {
		s := a.dir
		if s != nil && s.skipped >= n {
			s.skipped -= n
			return n, nil
		}
		err := a.fill()
		if err == kui.ErrWouldBlock || s == nil {
			return 0, err // The next call goes on from the entries skipped so far.
		} else if err != nil {
			skipped := s.skipped
			s.skipped = 0
			return skipped, err
		}
		s.skipped += s.batch.skip(n - s.skipped)
	}
}

// Stat implements [kui.DirLister].
func (a *AsyncLister) Stat(path []byte, e *kui.DirEntry) (err error) {
	if a.run == nil {
		return kui.ErrInvalidConfig
	}
	if s := a.stat; s == nil || s.op != opStat || !bytes.Equal(s.path, path) {
		a.dropStat()
		if a.stat, err = a.begin(opStat, path); err != nil {
			return err
		}
	}
	s := a.stat
	if err = s.result(); err == kui.ErrWouldBlock {
		return err
	}
	a.stat = nil
	s.state.Store(slotFree)
	if err == nil {
		*e = s.entry
	}
	return err
}

func (a *AsyncLister) dropStat() {
	if s := a.stat; s != nil {
		a.stat = nil
		a.release(s)
	}
}

// fill makes the batch of the open directory have entries. It returns the error of the directory once
// there are no more.
func (a *AsyncLister) fill() error {
	s := a.dir
	if s == nil || s.op == opOpen {
		return fs.ErrClosed
	}
	for {
		if s.op == opRead {
			if err := s.result(); err != nil {
				return err
			}
		}
		if b := &s.batch; b.at < b.end {
			return nil
		} else if err := b.err; err != nil {
			if err == kui.ErrWouldBlock {
				b.err = nil // Of a lister that does not block: ask it again.
			}
			return err
		}
		a.start(s, opRead)
	}
}

// begin starts op for path with a free lister. It returns [kui.ErrWouldBlock] if there is none.
func (a *AsyncLister) begin(op listerOp, path []byte) (*listerSlot, error) {
	if len(path) > a.maxPath {
		return nil, kui.ErrShortBuffer
	}
	for _, s := range a.slots {
		if s.state.Load() == slotFree {
			s.path = append(s.path[:0], path...)
			s.skipped = 0
			s.batch.at, s.batch.end, s.batch.err = 0, 0, nil
			a.start(s, op)
			return s, nil
		}
	}
	return nil, kui.ErrWouldBlock
}

// start hands s over to run.
func (a *AsyncLister) start(s *listerSlot, op listerOp) {
	if st := s.state.Load(); st != slotFree && st != slotDone {
		panic("kui2go: lister started while it works")
	}
	s.op = op
	s.state.Store(slotRunning)
	a.run(s.work)
}

// release makes s free once its lister returns and is closed. s must not be used after.
func (a *AsyncLister) release(s *listerSlot) {
	if s.state.Load() == slotRunning {
		// Before letting go of s, since CloseDir, which undoes it, may follow at once.
		if c, ok := s.lister.(DirCanceler); ok {
			c.Cancel()
		}
		if s.state.CompareAndSwap(slotRunning, slotDropped) {
			return
		}
	}
	a.start(s, opClose)
}

// listerOp is what a lister is asked to do.
type listerOp uint8

const (
	opNone  listerOp = iota // Nothing, or the result of what it did was taken.
	opOpen                  // OpenDir.
	opRead                  // ReadEntries, into the batch.
	opStat                  // Stat.
	opClose                 // CloseDir, after which the slot is free.
)

// States of a listerSlot.
const (
	slotFree    uint32 = iota // Its lister is closed. It is the AsyncLister's.
	slotRunning               // It is that of work, which the AsyncLister waits for.
	slotDone                  // work returned. It is the AsyncLister's.
	slotDropped               // It is that of work, which nobody waits for.
)

// listerSlot is a lister and the memory of what it does. All but state have a single owner at a time,
// work or the AsyncLister, as state tells.
type listerSlot struct {
	lister  kui.DirLister
	state   atomic.Uint32
	op      listerOp
	path    []byte
	batch   dirBatch
	skipped int          // Entries skipped by a SkipEntries that has yet to return how many.
	entry   kui.DirEntry // Result of opStat.
	err     error        // Result of opOpen and opStat.
	work    func()       // Is do. Kept since making it allocates.
}

// do carries out op. It is the only one to call methods of the lister.
func (s *listerSlot) do() {
	if s.state.Load() == slotRunning { // Or it was dropped before it began.
		switch s.op {
		case opOpen:
			s.err = s.lister.OpenDir(s.path)
		case opRead:
			s.err = nil
			s.batch.fill(s.lister)
		case opStat:
			s.entry = kui.DirEntry{}
			s.err = s.lister.Stat(s.path, &s.entry)
		case opClose:
			s.lister.CloseDir()
			s.state.Store(slotFree)
			return
		default:
			panic("kui2go: lister with nothing to do")
		}
		if s.state.CompareAndSwap(slotRunning, slotDone) {
			return
		}
	}
	s.lister.CloseDir()
	s.state.Store(slotFree)
}

// result takes the error of what s was started for, [kui.ErrWouldBlock] while it runs.
func (s *listerSlot) result() error {
	switch s.state.Load() {
	case slotRunning:
		return kui.ErrWouldBlock
	case slotDone:
		s.op = opNone
		return s.err
	}
	panic("kui2go: result of a lister not started")
}

// dirBatch is entries of a directory read and not returned yet.
type dirBatch struct {
	entries []kui.DirEntry // Named in names.
	names   []byte
	at, end int   // Of entries, those not returned yet.
	err     error // Of the entries after these, i.e. io.EOF.
}

// fill replaces the entries by the next ones of l.
func (b *dirBatch) fill(l kui.DirLister) {
	b.at, b.end = 0, 0
	n, err := l.ReadEntries(b.entries, b.names, len(b.names))
	if err == nil && (n <= 0 || n > len(b.entries)) || err == kui.ErrShortBuffer {
		err = errBadLister // Names are trimmed to fit.
	}
	if b.err = err; err != nil {
		return
	}
	prev := uint32(0)
	for i := range b.entries[:n] {
		name := b.entries[i].Name
		if name.Start < prev || name.End() < name.Start || uint64(name.End()) > uint64(len(b.names)) {
			b.err = errBadLister
			return
		}
		prev = name.End()
	}
	b.end = n
}

// read implements ReadEntries of [kui.DirLister] for the entries of a batch that has some.
func (b *dirBatch) read(dst []kui.DirEntry, namesArena []byte, maxNameBeforeTrim int) (n int, err error) {
	used := 0
	for ; n < len(dst) && b.at < b.end; n++ {
		e := b.entries[b.at]
		name := e.Name.Bytes(b.names)
		if maxNameBeforeTrim > 0 && len(name) > maxNameBeforeTrim {
			name = name[:maxNameBeforeTrim]
			e.Flags |= kui.EntryTrimmed
		}
		e.Name = kui.Span{Start: uint32(used), Len: uint32(len(name))}
		if len(name) > len(namesArena)-used {
			if n > 0 {
				break
			}
			dst[0] = e
			return 0, kui.ErrShortBuffer
		}
		used += copy(namesArena[used:], name)
		dst[n] = e
		b.at++
	}
	return n, nil
}

// skip passes over up to n entries and returns how many.
func (b *dirBatch) skip(n int) int {
	n = min(n, b.end-b.at)
	b.at += n
	return n
}
