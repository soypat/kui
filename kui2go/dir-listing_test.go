package kui2go

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/soypat/kui"
)

// memFile is a file of a memLister.
type memFile struct {
	path string // Absolute and cleaned.
	e    kui.DirEntry
}

// memLister is an in-memory [kui.DirLister] that does not allocate, for tests. With block set
// every other call returns kui.ErrWouldBlock, like a lister waiting on a slow device.
type memLister struct {
	files   []memFile
	dirbuf  [256]byte
	dir     []byte // Open directory, a copy: listers must not retain paths.
	open    bool
	cur     int // Index in files of the next candidate entry.
	block   bool
	blocked bool
	calls   int
}

var errMemNotDir = errors.New("not a directory")

func (m *memLister) wouldBlock() bool {
	m.calls++
	if !m.block {
		return false
	}
	m.blocked = !m.blocked
	return m.blocked
}

func (m *memLister) find(p []byte) (kui.DirEntry, bool) {
	if string(p) == "/" {
		return kui.DirEntry{Flags: kui.EntryDir}, true
	}
	for i := range m.files {
		if m.files[i].path == string(p) {
			return m.files[i].e, true
		}
	}
	return kui.DirEntry{}, false
}

func (m *memLister) Stat(p []byte, e *kui.DirEntry) error {
	if m.wouldBlock() {
		return kui.ErrWouldBlock
	}
	found, ok := m.find(p)
	if !ok {
		return fs.ErrNotExist
	}
	*e = found
	return nil
}

func (m *memLister) OpenDir(p []byte) error {
	if m.wouldBlock() {
		return kui.ErrWouldBlock
	}
	e, ok := m.find(p)
	if !ok {
		return fs.ErrNotExist
	} else if !e.IsDir() {
		return errMemNotDir
	}
	m.dir = append(m.dirbuf[:0], p...)
	m.open, m.cur = true, 0
	return nil
}

// next returns the index of the next entry of the open directory at or after m.cur, or -1.
func (m *memLister) next() int {
	for i := m.cur; i < len(m.files); i++ {
		dir, _ := splitPath(m.files[i].path)
		if dir == string(m.dir) {
			return i
		}
	}
	return -1
}

func (m *memLister) ReadEntries(dst []kui.DirEntry, arena []byte, maxNameBeforeTrim int) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	} else if m.wouldBlock() {
		return 0, kui.ErrWouldBlock
	} else if !m.open {
		return 0, fs.ErrClosed
	}
	n, used := 0, 0
	for n < len(dst) {
		i := m.next()
		if i < 0 {
			break
		}
		_, base := splitPath(m.files[i].path)
		e := m.files[i].e
		if maxNameBeforeTrim > 0 && len(base) > maxNameBeforeTrim {
			base = base[:maxNameBeforeTrim]
			e.Flags |= kui.EntryTrimmed
		}
		e.Name = kui.Span{Start: uint32(used), Len: uint32(len(base))}
		if len(base) > len(arena)-used {
			if n > 0 {
				break
			}
			dst[0] = e
			return 0, kui.ErrShortBuffer
		}
		used += copy(arena[used:], base)
		dst[n] = e
		n++
		m.cur = i + 1
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (m *memLister) SkipEntries(n int) (int, error) {
	if m.wouldBlock() {
		return 0, kui.ErrWouldBlock
	} else if !m.open {
		return 0, fs.ErrClosed
	}
	for k := range n {
		i := m.next()
		if i < 0 {
			return k, io.EOF
		}
		m.cur = i + 1
	}
	return n, nil
}

func (m *memLister) CloseDir() error {
	m.open = false
	return nil
}

func splitPath(p string) (dir, base string) {
	i := strings.LastIndexByte(p, '/')
	if i == 0 {
		return "/", p[1:]
	}
	return p[:i], p[i+1:]
}

// filesIn returns the files of directory dir, in order.
func filesIn(files []memFile, dir string) (in []memFile) {
	for _, f := range files {
		if d, _ := splitPath(f.path); d == dir {
			in = append(in, f)
		}
	}
	return in
}

// checkDirLister checks that d lists directory dir as want, the files of dir in d's order, and
// keeps the [kui.DirLister] contract for every batch size, arena size and trim length, with
// skips between reads: a call returns entries or an error, never both; names are packed from
// the start of the arena; a short buffer does not advance; a trimmed name is the first maxNameBeforeTrim
// bytes of the name, flagged [kui.EntryTrimmed]. [kui.ErrWouldBlock] is retried.
func checkDirLister(t *testing.T, d kui.DirLister, dir string, want []memFile) {
	t.Helper()
	retry := func(op string, f func() (int, error)) (int, error) {
		t.Helper()
		for range 64 {
			n, err := f()
			if err != kui.ErrWouldBlock {
				return n, err
			} else if n != 0 {
				t.Fatalf("%s %q: %d with ErrWouldBlock", op, dir, n)
			}
		}
		t.Fatalf("%s %q: always blocks", op, dir)
		return 0, nil
	}
	var dstBuf [64]kui.DirEntry
	var arenaBuf [1024]byte
	d.CloseDir()
	if n, err := retry("read closed", func() (int, error) { return d.ReadEntries(dstBuf[:], arenaBuf[:], 0) }); n != 0 || err == nil {
		t.Fatalf("read closed %q: %d %v", dir, n, err)
	}
	tests := []struct {
		batch, arena, maxNameBeforeTrim int
		skip                            int // Entries skipped after every read.
	}{
		{1, 1024, 0, 0},
		{2, 1024, 0, 1},
		{64, 1024, 0, 0},
		{64, 1024, 1, 0},
		{64, 1024, 255, 2},
		{3, 9, 3, 1},
		{2, 6, 0, 0},  // Most names do not fit: short buffers.
		{64, 0, 0, 0}, // No name fits.
	}
	for _, tc := range tests {
		if _, err := retry("open", func() (int, error) { return 0, d.OpenDir([]byte(dir)) }); err != nil {
			t.Fatalf("open %q: %v", dir, err)
		}
		dst, arena := dstBuf[:tc.batch], arenaBuf[:tc.arena]
		read := func() (int, error) { return d.ReadEntries(dst, arena, tc.maxNameBeforeTrim) }
		k := 0 // Index in want of the next entry.
		for {
			n, err := retry("read", read)
			if err == io.EOF {
				break
			} else if (n > 0) == (err != nil) || n < 0 || n > len(dst) || k+n > len(want) {
				t.Fatalf("%q %+v: read %d %v at %d of %d", dir, tc, n, err, k, len(want))
			}
			if err == kui.ErrShortBuffer {
				name, _ := trimName(want[k].path, tc.maxNameBeforeTrim)
				for range 2 {
					if int(dst[0].Name.Len) != len(name) || len(name) <= len(arena) {
						t.Fatalf("%q %+v: short buffer for %q: %+v", dir, tc, name, dst[0])
					} else if n, err = retry("read", read); n != 0 || err != kui.ErrShortBuffer {
						t.Fatalf("%q %+v: short buffer advanced: %d %v", dir, tc, n, err)
					}
				}
				if s, err := retry("skip", func() (int, error) { return d.SkipEntries(1) }); s != 1 || err != nil {
					t.Fatalf("%q %+v: skip short: %d %v", dir, tc, s, err)
				}
				k++
				continue
			} else if err != nil {
				t.Fatalf("%q %+v: %v", dir, tc, err)
			}
			end := uint32(0)
			for _, e := range dst[:n] {
				name, trimmed := trimName(want[k].path, tc.maxNameBeforeTrim)
				if e.Name.Start != end || int(e.Name.End()) > len(arena) || string(e.Name.Bytes(arena)) != name {
					t.Fatalf("%q %+v: entry %d name %+v in %q, want %q at %d", dir, tc, k, e.Name, arena, name, end)
				}
				end = e.Name.End()
				we := want[k].e
				if trimmed {
					we.Flags |= kui.EntryTrimmed
				}
				if e.Name = (kui.Span{}); e != we {
					t.Fatalf("%q %+v: entry %q %+v, want %+v", dir, tc, name, e, we)
				}
				k++
			}
			if tc.skip > 0 {
				s, err := retry("skip", func() (int, error) { return d.SkipEntries(tc.skip) })
				if s != min(tc.skip, len(want)-k) || (s == tc.skip) != (err == nil) || err != nil && err != io.EOF {
					t.Fatalf("%q %+v: skip at %d of %d: %d %v", dir, tc, k, len(want), s, err)
				}
				k += s
			}
		}
		if k != len(want) {
			t.Fatalf("%q %+v: EOF at %d of %d", dir, tc, k, len(want))
		} else if n, err := retry("read", read); n != 0 || err != io.EOF {
			t.Fatalf("%q %+v: read after EOF: %d %v", dir, tc, n, err)
		} else if n, err := d.ReadEntries(nil, arena, 0); n != 0 || err != nil {
			t.Fatalf("%q %+v: empty read: %d %v", dir, tc, n, err)
		}
		d.CloseDir()
	}
}

// trimName returns the base name of path trimmed to maxNameBeforeTrim bytes, 0 for no limit.
func trimName(path string, maxNameBeforeTrim int) (name string, trimmed bool) {
	_, name = splitPath(path)
	if maxNameBeforeTrim > 0 && len(name) > maxNameBeforeTrim {
		return name[:maxNameBeforeTrim], true
	}
	return name, false
}

func TestMemListerContract(t *testing.T) {
	files := append(testTree(), memFile{"/Docs/" + strings.Repeat("y", 300), fileEnt(5)})
	for _, block := range []bool{false, true} {
		d := &memLister{files: files, block: block}
		for _, dir := range []string{"/", "/Docs", "/Docs/sub", "/zeta"} {
			checkDirLister(t, d, dir, filesIn(files, dir))
		}
	}
}

func dirEnt(size int64) kui.DirEntry  { return kui.DirEntry{Flags: kui.EntryDir, Size: size} }
func fileEnt(size int64) kui.DirEntry { return kui.DirEntry{Size: size} }

// testTree is listed in directory order, which sorting rearranges.
func testTree() []memFile {
	return []memFile{
		{"/a.txt", fileEnt(10)},
		{"/zeta", dirEnt(0)},
		{"/.hidden", fileEnt(1)},
		{"/B.txt", fileEnt(20)},
		{"/Docs", dirEnt(0)},
		{"/dev0", kui.DirEntry{Flags: kui.EntryIrregular}},
		{"/Docs/report.pdf", fileEnt(1 << 20)},
		{"/Docs/sub", dirEnt(0)},
		{"/Docs/sub/deep.txt", fileEnt(3)},
		{"/Docs/.cache", dirEnt(0)},
	}
}

func newTestListing(t testing.TB, cfg DirListingConfig) *DirListing {
	t.Helper()
	if cfg.Path == nil {
		cfg.Path = make([]byte, 0, 2*64)
	}
	if cfg.NamesArena == nil {
		cfg.NamesArena = make([]byte, 0, 256)
	}
	if cfg.MaxEntries == 0 {
		cfg.MaxEntries = 16
	}
	l := new(DirListing)
	if err := l.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	return l
}

// pollOnce polls l once, checking that the status tells whether there is more to do.
func pollOnce(t testing.TB, l *DirListing, d kui.DirLister, budget int) (PollStatus, error) {
	t.Helper()
	st, err := l.Poll(d, budget)
	if (st == PollIdle) == l.Pending() || err != nil && st == PollBlocked {
		t.Fatalf("Poll returned %v %v, pending %v", st, err, l.Pending())
	}
	return st, err
}

// pollAll polls l until it is idle, returning the last error and the statuses seen.
func pollAll(t testing.TB, l *DirListing, d kui.DirLister, budget int) (err error, more, blocked int) {
	t.Helper()
	for range 1000 {
		st, e := pollOnce(t, l, d, budget)
		if e != nil {
			err = e
		}
		switch st {
		case PollIdle:
			return err, more, blocked
		case PollMore:
			more++
		case PollBlocked:
			blocked++
		}
	}
	t.Fatal("listing never completed")
	return nil, 0, 0
}

func names(l *DirListing) string {
	var b strings.Builder
	for i := range l.Len() {
		if i > 0 {
			b.WriteByte(' ')
		}
		_, name := l.Entry(i)
		b.Write(name)
	}
	return b.String()
}

func selectedName(l *DirListing) string {
	if i := l.Selected(); i >= 0 {
		_, name := l.Entry(i)
		return string(name)
	}
	return ""
}

func find(t testing.TB, l *DirListing, name string) int {
	t.Helper()
	for i := range l.Len() {
		if _, n := l.Entry(i); string(n) == name {
			return i
		}
	}
	t.Fatalf("no entry %q in %q", name, names(l))
	return -1
}

func TestDirListingNavigate(t *testing.T) {
	d := &memLister{files: testTree()}
	l := newTestListing(t, DirListingConfig{})
	if l.Len() != 0 || l.Pending() || len(l.Path()) != 0 {
		t.Fatal("configured listing not empty")
	}
	gen := l.Gen()
	if err := l.SetPath("/"); err != nil {
		t.Fatal(err)
	}
	if !l.Pending() {
		t.Fatal("navigation not pending")
	}
	if err, _, _ := pollAll(t, l, d, 64); err != nil {
		t.Fatal(err)
	}
	if got, want := names(l), "Docs zeta a.txt B.txt dev0"; got != want {
		t.Fatalf("root: %q, want %q", got, want)
	} else if string(l.Path()) != "/" || l.Gen() == gen || l.Selected() != -1 || d.open {
		t.Fatalf("root: path %q gen %d selected %d open %v", l.Path(), l.Gen(), l.Selected(), d.open)
	}
	if e, _ := l.Entry(find(t, l, "B.txt")); e.Size != 20 {
		t.Fatalf("entry: %+v", e)
	}

	// Enter a directory.
	if err := l.Enter(find(t, l, "a.txt")); err != kui.ErrInvalidHandle {
		t.Fatalf("enter file: %v", err)
	}
	if err := l.Enter(find(t, l, "Docs")); err != nil {
		t.Fatal(err)
	}
	pollAll(t, l, d, 64)
	if got, want := names(l), "sub report.pdf"; got != want || string(l.Path()) != "/Docs" {
		t.Fatalf("/Docs: %q in %q, want %q", got, l.Path(), want)
	}
	var buf [64]byte
	if got := l.AppendPath(buf[:0], find(t, l, "report.pdf")); string(got) != "/Docs/report.pdf" {
		t.Fatalf("AppendPath: %q", got)
	}

	// Going up selects the directory we came from.
	if !l.Up() {
		t.Fatal("up failed")
	}
	pollAll(t, l, d, 64)
	if string(l.Path()) != "/" || selectedName(l) != "Docs" {
		t.Fatalf("up: path %q selected %q", l.Path(), selectedName(l))
	}
	if l.Up() {
		t.Fatal("up from root")
	}

	// Going to a file lists its directory and selects it.
	if err := l.SetPath("/Docs//sub/./deep.txt"); err != nil {
		t.Fatal(err)
	}
	pollAll(t, l, d, 64)
	if string(l.Path()) != "/Docs/sub" || selectedName(l) != "deep.txt" {
		t.Fatalf("go to file: path %q selected %q", l.Path(), selectedName(l))
	}

	// Relative paths resolve against the listed directory.
	l.SetPath("../../zeta/..")
	pollAll(t, l, d, 64)
	if string(l.Path()) != "/" {
		t.Fatalf("relative: %q", l.Path())
	}

	// Refreshing keeps the selection.
	l.Select(find(t, l, "dev0"))
	l.Refresh()
	pollAll(t, l, d, 64)
	if selectedName(l) != "dev0" || names(l) != "Docs zeta a.txt B.txt dev0" {
		t.Fatalf("refresh: selected %q in %q", selectedName(l), names(l))
	}

	// Failed navigation keeps the listing.
	gen = l.Gen()
	l.SetPath("/missing")
	err, _, _ := pollAll(t, l, d, 64)
	if !errors.Is(err, fs.ErrNotExist) || !errors.Is(l.Err(), fs.ErrNotExist) {
		t.Fatalf("missing: %v %v", err, l.Err())
	} else if string(l.Path()) != "/" || l.Gen() != gen || names(l) != "Docs zeta a.txt B.txt dev0" {
		t.Fatalf("missing: listing changed: %q %q", l.Path(), names(l))
	}
	// And the next navigation clears the error.
	l.Refresh()
	pollAll(t, l, d, 64)
	if l.Err() != nil {
		t.Fatal(l.Err())
	}
}

func TestDirListingPathTooLong(t *testing.T) {
	d := &memLister{files: testTree()}
	l := newTestListing(t, DirListingConfig{Path: make([]byte, 2*8)})
	l.SetPath("/Docs")
	pollAll(t, l, d, 64)
	// "/Docs/sub" is 9 bytes: entering it does not fit and leaves the listing as it is.
	if err := l.Enter(find(t, l, "sub")); err != kui.ErrShortBuffer {
		t.Fatalf("enter: %v", err)
	} else if l.Pending() {
		t.Fatal("pending after failed enter")
	}
	if err := l.SetPath("/Docs/sub"); err != kui.ErrShortBuffer {
		t.Fatalf("set path: %v", err)
	}
	if string(l.Path()) != "/Docs" {
		t.Fatalf("path %q", l.Path())
	}
}

func TestDirListingFlags(t *testing.T) {
	tests := []struct {
		name   string
		flags  ListingFlags
		filter func(e *kui.DirEntry, name []byte) bool
		want   string
	}{
		{"default", 0, nil, "Docs zeta a.txt B.txt dev0"},
		{"hidden", ListingShowHidden, nil, "Docs zeta .hidden a.txt B.txt dev0"},
		{"case", ListingCaseSensitive, nil, "Docs zeta B.txt a.txt dev0"},
		{"unsorted", ListingUnsorted, nil, "a.txt zeta B.txt Docs dev0"},
		{"filter", 0, func(e *kui.DirEntry, name []byte) bool { return e.IsDir() || bytes.HasSuffix(name, []byte(".txt")) }, "Docs zeta a.txt B.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := &memLister{files: testTree()}
			l := newTestListing(t, DirListingConfig{Flags: tc.flags, Filter: tc.filter})
			l.SetPath("/")
			pollAll(t, l, d, 64)
			if got := names(l); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if tc.flags&ListingShowHidden != 0 {
				if e, _ := l.Entry(find(t, l, ".hidden")); !e.Flags.HasAny(kui.EntryHidden) {
					t.Fatal("dot name not marked hidden")
				}
			}
		})
	}
}

func TestDirListingTruncation(t *testing.T) {
	files := testTree()
	files = append(files, memFile{"/" + strings.Repeat("x", 40), fileEnt(1)})
	tests := []struct {
		name              string
		maxEntries        int
		names             int
		maxNameBeforeTrim int
		want              string
		dropped           int
	}{
		// 6 visible entries plus .hidden, which is read and filtered out.
		{"fits", 16, 256, 0, "Docs zeta a.txt B.txt dev0 " + strings.Repeat("x", 40), 0},
		// The table fills up at Docs: it and the rest are counted, hidden entries included.
		{"entries", 3, 256, 0, "zeta a.txt B.txt", 3},
		// MaxNameBeforeTrim defaults to the arena's size: the long name, trimmed to it, does not fit
		// what is left of the arena, so it is counted.
		{"long name", 16, 32, 0, "Docs zeta a.txt B.txt dev0", 1},
		// The arena fills up at .hidden: it and the rest are counted.
		{"names", 16, 12, 0, "zeta a.txt", 5},
		// Names are trimmed: with an arena of MaxEntries×MaxNameBeforeTrim nothing is dropped.
		{"trimmed", 16, 16 * 4, 4, "Docs zeta a.tx B.tx dev0 xxxx", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := &memLister{files: files}
			l := newTestListing(t, DirListingConfig{MaxEntries: tc.maxEntries, NamesArena: make([]byte, tc.names), MaxNameBeforeTrim: tc.maxNameBeforeTrim})
			l.SetPath("/")
			pollAll(t, l, d, 64)
			if got := names(l); got != tc.want || l.Dropped() != tc.dropped {
				t.Fatalf("got %q dropped %d, want %q dropped %d", got, l.Dropped(), tc.want, tc.dropped)
			}
			for i := range l.Len() {
				e, name := l.Entry(i)
				full := name
				for _, f := range files {
					if _, base := splitPath(f.path); strings.HasPrefix(base, string(name)) {
						full = []byte(base)
						break
					}
				}
				if trimmed := len(full) > len(name); e.Flags.HasAny(kui.EntryTrimmed) != trimmed {
					t.Errorf("%q of %q: flags %v", name, full, e.Flags)
				}
			}
		})
	}
}

func TestDirListingTrimmed(t *testing.T) {
	long := "averyveryverylongdirectoryname"
	d := &memLister{files: []memFile{
		{"/short", fileEnt(1)},
		{"/" + long, dirEnt(0)},
		{"/" + long + "/f", fileEnt(2)},
	}}
	l := newTestListing(t, DirListingConfig{MaxNameBeforeTrim: 8})
	l.SetPath("/")
	pollAll(t, l, d, 64)
	if got := names(l); got != "averyver short" {
		t.Fatalf("root: %q", got)
	}
	i := find(t, l, "averyver")
	if e, _ := l.Entry(i); !e.IsDir() || !e.Flags.HasAny(kui.EntryTrimmed) {
		t.Fatalf("trimmed entry %+v", e)
	}
	// The full name is unknown, so the directory cannot be entered...
	if err := l.Enter(i); err != kui.ErrShortBuffer || l.Pending() {
		t.Fatalf("enter trimmed: %v", err)
	}
	// ...but a typed path reaches it, and going up selects its trimmed entry.
	l.SetPath("/" + long + "/f")
	pollAll(t, l, d, 64)
	if string(l.Path()) != "/"+long || selectedName(l) != "f" {
		t.Fatalf("typed path: %q selected %q", l.Path(), selectedName(l))
	}
	l.Up()
	pollAll(t, l, d, 64)
	if string(l.Path()) != "/" || selectedName(l) != "averyver" {
		t.Fatalf("up: %q selected %q", l.Path(), selectedName(l))
	}
	// An untrimmed entry sharing the trimmed prefix is not taken for it.
	d.files = append(d.files, memFile{"/averyver", fileEnt(3)})
	l.Refresh()
	pollAll(t, l, d, 64)
	if e, name := l.Entry(l.Selected()); string(name) != "averyver" || !e.Flags.HasAny(kui.EntryTrimmed) {
		t.Fatalf("refresh selected %q %+v", name, e)
	}
}

func TestDirListingBudgetAndBlocking(t *testing.T) {
	ref := &memLister{files: testTree()}
	want := newTestListing(t, DirListingConfig{})
	want.SetPath("/Docs/sub/deep.txt")
	pollAll(t, want, ref, 64)
	for _, block := range []bool{false, true} {
		for _, budget := range []int{1, 2, 3, 64} {
			d := &memLister{files: testTree(), block: block}
			l := newTestListing(t, DirListingConfig{MaxEntries: 1})
			l.SetPath("/Docs/sub/deep.txt")
			err, more, blocked := pollAll(t, l, d, budget)
			if err != nil {
				t.Fatal(err)
			} else if names(l) != names(want) || selectedName(l) != "deep.txt" || string(l.Path()) != "/Docs/sub" {
				t.Fatalf("block %v budget %d: %q", block, budget, names(l))
			} else if (blocked > 0) != block || !block && (more > 0) != (budget < 4) {
				// Stat, OpenDir, one entry and EOF: 4 operations.
				t.Fatalf("block %v budget %d: more %d blocked %d", block, budget, more, blocked)
			}
		}
	}
}

// endingLister is a memLister whose OpenDir ends the listing in progress also if it blocks.
type endingLister struct {
	memLister
	blockOpen bool
}

func (m *endingLister) OpenDir(p []byte) error {
	m.CloseDir()
	if m.blockOpen {
		return kui.ErrWouldBlock
	}
	return m.memLister.OpenDir(p)
}

// TestDirListingResume has navigations fail after another one, that interrupted a listing, blocked: the
// listing begins again, since the lister does not have it open.
func TestDirListingResume(t *testing.T) {
	d := &endingLister{memLister: memLister{files: testTree()}}
	l := newTestListing(t, DirListingConfig{})
	interrupt := func() {
		t.Helper()
		l.Reset()
		l.SetPath("/Docs")
		if st, err := l.Poll(d, 3); st != PollMore || err != nil || l.Len() != 1 {
			t.Fatalf("%v %v with %d entries, want one", st, err, l.Len())
		}
		l.Up()
		d.blockOpen = true
		if st, err := l.Poll(d, 8); st != PollBlocked || err != nil {
			t.Fatal(st, err)
		}
		d.blockOpen = false
	}
	fail := func() {
		t.Helper()
		l.SetPath("/missing")
		if st, err := pollOnce(t, l, d, 8); st != PollMore || !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(st, err)
		}
	}
	check := func(path, want string, wantErr error) {
		t.Helper()
		if err, _, _ := pollAll(t, l, d, 8); err != nil {
			t.Fatal(err)
		}
		if got := names(l); got != want || string(l.Path()) != path || !errors.Is(l.Err(), wantErr) {
			t.Fatalf("got %q at %q, error %v", got, l.Path(), l.Err())
		}
	}
	// The lister still has the directory open if nothing but Stat was called.
	l.SetPath("/Docs")
	pollOnce(t, l, d, 3)
	fail()
	check("/Docs", "sub report.pdf", fs.ErrNotExist)

	for failures := 1; failures <= 3; failures++ { // Each before the listing begins again.
		interrupt()
		for range failures {
			fail()
		}
		check("/Docs", "sub report.pdf", fs.ErrNotExist)
	}

	// An error is not kept by a navigation that the user makes before the listing begins again.
	interrupt()
	fail()
	l.SetPath("/Docs/sub")
	check("/Docs/sub", "deep.txt", nil)

	// Listing it again fails, which is not tried forever.
	interrupt()
	d.files = nil
	fail()
	if err, _, _ := pollAll(t, l, d, 8); !errors.Is(err, fs.ErrNotExist) || l.Pending() || l.Len() != 1 {
		t.Fatalf("got %v, pending %v, with %d entries", err, l.Pending(), l.Len())
	}
}

func TestDirListingConfigure(t *testing.T) {
	var l DirListing
	bad := []DirListingConfig{
		{Path: make([]byte, 1), NamesArena: make([]byte, 8), MaxEntries: 1},
		{Path: make([]byte, 8), NamesArena: nil, MaxEntries: 1},
		{Path: make([]byte, 8), NamesArena: make([]byte, 8), MaxEntries: 0},
		{Path: make([]byte, 8), NamesArena: make([]byte, 8), MaxEntries: 1, MaxNameBeforeTrim: 9},
	}
	for i, cfg := range bad {
		if err := l.Configure(cfg); err != kui.ErrInvalidConfig {
			t.Errorf("config %d: %v", i, err)
		}
	}
	d := &memLister{files: testTree()}
	if err := l.Configure(DirListingConfig{Path: make([]byte, 64), NamesArena: make([]byte, 64), MaxEntries: 8}); err != nil {
		t.Fatal(err)
	}
	l.SetPath("/")
	pollAll(t, &l, d, 64)
	// Reconfiguring with nil buffers reuses them, and empties the listing.
	if err := l.Configure(DirListingConfig{MaxEntries: 4, Flags: ListingUnsorted}); err != nil {
		t.Fatal(err)
	}
	if l.Len() != 0 || len(l.Path()) != 0 || l.Pending() {
		t.Fatal("reconfigured listing not empty")
	}
	l.SetPath("/")
	pollAll(t, &l, d, 64)
	if got := names(&l); got != "a.txt zeta B.txt Docs" || l.Dropped() != 1 {
		t.Fatalf("reconfigured: %q dropped %d", got, l.Dropped())
	}
	l.Reset()
	if l.Len() != 0 || len(l.Path()) != 0 || l.Pending() || l.Dropped() != 0 {
		t.Fatal("reset listing not empty")
	}
}

func TestDirListingAllocs(t *testing.T) {
	files := testTree()
	for i := range 100 {
		files = append(files, memFile{"/Docs/f" + strings.Repeat("o", i%17) + string(rune('a'+i%26)), fileEnt(int64(i))})
	}
	d := &memLister{files: files}
	l := newTestListing(t, DirListingConfig{MaxEntries: 128, NamesArena: make([]byte, 4096)})
	l.SetPath("/Docs/report.pdf")
	pollAll(t, l, d, 64)
	allocs := testing.AllocsPerRun(20, func() {
		l.Refresh()
		for st := PollMore; st != PollIdle; {
			st, _ = l.Poll(d, 16)
		}
		l.Up()
		for st := PollMore; st != PollIdle; {
			st, _ = l.Poll(d, 16)
		}
		l.Enter(0)
		for st := PollMore; st != PollIdle; {
			st, _ = l.Poll(d, 16)
		}
	})
	if allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
	if l.Len() != 102 || string(l.Path()) != "/Docs" {
		t.Fatalf("listing %d entries of %q", l.Len(), l.Path())
	}
}

func TestCleanPath(t *testing.T) {
	for _, p := range []string{
		"/", "//", "/a", "/a/", "/a/b", "/a//b", "/a/./b", "/a/../b", "/../a", "/a/b/../../..",
		"/.", "/..", "/...", "/a/...", "/a/.b", "/a/b/c/../d/./e/..", "/C:/Users",
	} {
		if got, want := string(cleanPath([]byte(p))), path.Clean(p); got != want {
			t.Errorf("cleanPath(%q) = %q, want %q", p, got, want)
		}
	}
}

func FuzzCleanPath(f *testing.F) {
	for _, p := range []string{"/a/b/../c", "/./../x//y/"} {
		f.Add(p)
	}
	f.Fuzz(func(t *testing.T, p string) {
		p = "/" + p
		if got, want := string(cleanPath([]byte(p))), path.Clean(p); got != want {
			t.Fatalf("cleanPath(%q) = %q, want %q", p, got, want)
		}
	})
}

// FuzzDirListing drives a listing with ops decoded from bytes, two bytes per op, so that
// extending the op set leaves existing corpus entries meaning what they meant. After every op
// it checks the listing against the tree.
func FuzzDirListing(f *testing.F) {
	f.Add([]byte{0, 0, 4, 64, 1, 0, 4, 1, 4, 1, 4, 1, 2, 0, 4, 64})
	f.Add([]byte{0, 3, 4, 2, 5, 1, 4, 1, 3, 0, 4, 64, 6, 1, 4, 64})
	targets := []string{"/", "/Docs", "/Docs/sub/deep.txt", "/missing", "..", "sub", "/Docs/report.pdf", "/dev0"}
	f.Fuzz(func(t *testing.T, data []byte) {
		d := &memLister{files: testTree()}
		// Names over 6 bytes are trimmed, i.e. report.pdf and deep.txt.
		l := newTestListing(t, DirListingConfig{MaxEntries: 4, NamesArena: make([]byte, 24), MaxNameBeforeTrim: 6, Path: make([]byte, 2*24)})
		for i := 0; i+1 < len(data); i += 2 {
			op, arg := data[i], int(data[i+1])
			switch op % 7 {
			case 0:
				l.SetPath(targets[arg%len(targets)])
			case 1:
				if l.Len() > 0 {
					l.Enter(arg % l.Len())
				}
			case 2:
				l.Up()
			case 3:
				l.Refresh()
			case 4:
				pollOnce(t, l, d, 1+arg%8)
			case 5:
				d.block = arg%2 == 1
			case 6:
				l.Select(arg%(l.Len()+1) - 1)
			}
			checkListing(t, l, d)
		}
	})
}

func checkListing(t *testing.T, l *DirListing, d *memLister) {
	t.Helper()
	p := l.Path()
	if len(p) > 0 && string(cleanPath(slices.Clone(p))) != string(p) {
		t.Fatalf("path not clean: %q", p)
	}
	if sel := l.Selected(); sel < -1 || sel >= l.Len() {
		t.Fatalf("selected %d of %d", sel, l.Len())
	}
	if l.Len() > 4 {
		t.Fatalf("%d entries", l.Len())
	}
	if l.Pending() || len(p) == 0 {
		return
	}
	// A complete listing holds the visible entries of its directory, sorted, as many as fit.
	var want []string
	for _, f := range d.files {
		if dir, base := splitPath(f.path); dir == string(p) && base[0] != '.' {
			want = append(want, base)
		}
	}
	if l.Len()+l.Dropped() < len(want) {
		t.Fatalf("%q: %d entries and %d dropped, want %d", p, l.Len(), l.Dropped(), len(want))
	}
	for i := 1; i < l.Len(); i++ {
		if l.compare(l.order[i-1], l.order[i]) > 0 {
			t.Fatalf("%q: not sorted: %q", p, names(l))
		}
	}
	for i := range l.Len() {
		e, name := l.Entry(i)
		found, ok := findListed(d, string(p), e, name, l.maxNameBeforeTrim)
		e.Name, e.Flags = kui.Span{}, e.Flags&^(kui.EntryTrimmed|kui.EntryHidden)
		if !ok || found != e {
			t.Fatalf("%q: entry %q %+v not in tree", p, name, e)
		}
	}
}

// findListed returns the file of directory dir listed as entry e named name, trimmed to maxNameBeforeTrim.
func findListed(d *memLister, dir string, e kui.DirEntry, name []byte, maxNameBeforeTrim int) (kui.DirEntry, bool) {
	for _, f := range d.files {
		fdir, base := splitPath(f.path)
		if fdir != dir {
			continue
		}
		trimmed := len(base) > maxNameBeforeTrim
		if trimmed {
			base = base[:maxNameBeforeTrim]
		}
		if base == string(name) && trimmed == e.Flags.HasAny(kui.EntryTrimmed) {
			return f.e, true
		}
	}
	return kui.DirEntry{}, false
}
