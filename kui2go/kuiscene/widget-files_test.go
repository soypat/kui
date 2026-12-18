package kuiscene

import (
	"bytes"
	"io"
	"io/fs"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
)

// testLister is an in-memory kui.DirLister over files listed with absolute paths, in directory
// order. It does not allocate.
type testLister struct {
	files  []testFile
	dirbuf [128]byte
	dir    []byte
	open   bool
	cur    int
}

type testFile struct {
	path string
	e    kui.DirEntry
}

func splitTestPath(p string) (dir, base string) {
	i := strings.LastIndexByte(p, '/')
	if i == 0 {
		return "/", p[1:]
	}
	return p[:i], p[i+1:]
}

func (d *testLister) find(p []byte) (kui.DirEntry, bool) {
	if string(p) == "/" {
		return kui.DirEntry{Flags: kui.EntryDir}, true
	}
	for _, f := range d.files {
		if f.path == string(p) {
			return f.e, true
		}
	}
	return kui.DirEntry{}, false
}

func (d *testLister) Stat(p []byte, e *kui.DirEntry) error {
	found, ok := d.find(p)
	if !ok {
		return fs.ErrNotExist
	}
	*e = found
	return nil
}

func (d *testLister) OpenDir(p []byte) error {
	if e, ok := d.find(p); !ok || !e.IsDir() {
		return fs.ErrNotExist
	}
	d.dir, d.open, d.cur = append(d.dirbuf[:0], p...), true, 0
	return nil
}

func (d *testLister) next() int {
	for i := d.cur; i < len(d.files); i++ {
		if dir, _ := splitTestPath(d.files[i].path); dir == string(d.dir) {
			return i
		}
	}
	return -1
}

func (d *testLister) ReadEntries(dst []kui.DirEntry, arena []byte, maxNameBeforeTrim int) (int, error) {
	n, used := 0, 0
	for n < len(dst) {
		i := d.next()
		if !d.open || i < 0 {
			break
		}
		_, base := splitTestPath(d.files[i].path)
		e := d.files[i].e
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
		dst[n], d.cur = e, i+1
		n++
	}
	if n == 0 && len(dst) > 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (d *testLister) SkipEntries(n int) (int, error) {
	for k := range n {
		i := d.next()
		if !d.open || i < 0 {
			return k, io.EOF
		}
		d.cur = i + 1
	}
	return n, nil
}

func (d *testLister) CloseDir() error {
	d.open = false
	return nil
}

func browserFiles() []testFile {
	dir := kui.DirEntry{Flags: kui.EntryDir}
	files := []testFile{
		{"/a.txt", kui.DirEntry{Size: 10}},
		{"/zeta", dir},
		{"/B.txt", kui.DirEntry{Size: 1536}},
		{"/Docs", dir},
		{"/dev0", kui.DirEntry{Flags: kui.EntryIrregular}},
		{"/Docs/report.pdf", kui.DirEntry{Size: 3 << 20}},
		{"/Docs/sub", dir},
		{"/Docs/sub/deep.txt", kui.DirEntry{Size: 3}},
		// Over the 16 bytes of MaxNameBeforeTrim: trimmed, the second within 'ß'.
		{"/Docs/sub/quarterly-report-2026.txt", kui.DirEntry{Size: 2048}},
		{"/Docs/sub/zoë-über-straße.md", kui.DirEntry{Size: 5}},
		{"/big", dir},
	}
	for i := range 40 {
		files = append(files, testFile{"/big/f" + strconv.Itoa(10+i), kui.DirEntry{Size: int64(i)}})
	}
	return files
}

type browserUI struct {
	widgetUI
	fb *FileBrowser
	d  *testLister
}

func newBrowserUI(t testing.TB) *browserUI {
	eng := new(kui2go.LayoutBasic)
	if err := eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 16, FontMeasurer: widgetFont}); err != nil {
		t.Fatal(err)
	}
	u := &browserUI{widgetUI: widgetUI{k: new(Scene), w: new(WidgetBuilder)}, fb: new(FileBrowser), d: &testLister{files: browserFiles()}}
	err := u.k.Configure(Config{
		Memory:    NewMemory(MemoryConfig{MaxNodes: 15, TextBytes: 256, MaxEvents: 64}),
		Engine:    eng,
		Viewport:  kui.Size{W: 240, H: 200},
		RootStyle: kui.LayoutStyle{Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = u.w.Configure(u.k, WidgetConfig{FontMeasurer: widgetFont}); err != nil {
		t.Fatal(err)
	}
	err = u.fb.Configure(u.w, u.k.Root(), FileBrowserConfig{
		Lister: u.d,
		Listing: kui2go.DirListingConfig{
			Path:              make([]byte, 2*64),
			NamesArena:        make([]byte, 512),
			MaxEntries:        64,
			MaxNameBeforeTrim: 16,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	u.queue.Reset(make([]kui.Event, 4), make([]byte, 64))
	u.paint.Reset(make([]kui.DrawCmd, 0, 256), make([]byte, 0, 2048))
	u.poll(t)
	u.frame(t)
	return u
}

// poll polls the browser until it is idle.
func (u *browserUI) poll(t testing.TB) {
	t.Helper()
	for range 100 {
		st, _ := u.fb.Poll()
		if st == kui2go.PollIdle {
			return
		} else if st == kui2go.PollBlocked {
			t.Fatal("blocked")
		}
	}
	t.Fatal("poll never idle")
}

// frame paints the browser like a host would after stepping and polling.
func (u *browserUI) frame(t testing.TB) {
	t.Helper()
	u.paint.Clear()
	if err := u.k.Paint(&u.paint); err != nil {
		t.Fatal(err)
	}
}

// rowPoint returns a point on row r of the list.
func (u *browserUI) rowPoint(r int) (x, y float32) {
	c := u.k.Bounds(u.fb.content)
	return c.X + 10, c.Y + (float32(r)+0.5)*u.fb.rowH
}

func (u *browserUI) tapRow(t testing.TB, now int64, r int) []NodeEvent {
	x, y := u.rowPoint(r)
	return u.clickAt(t, now, x, y)
}

func (u *browserUI) doubleTapRow(t testing.TB, now int64, r int) []NodeEvent {
	u.tapRow(t, now, r)
	return u.tapRow(t, now+50*ms, r)
}

// texts returns the text painted in the list, separated by '|'.
func (u *browserUI) texts() string {
	var b strings.Builder
	for i := range u.paint.Cmds() {
		c := &u.paint.Cmds()[i]
		if c.Op == kui.DrawText && c.Node == u.fb.list {
			if b.Len() > 0 {
				b.WriteByte('|')
			}
			b.Write(u.paint.TextOf(c))
		}
	}
	return b.String()
}

func (u *browserUI) selectedName() string {
	if i := u.fb.Selected(); i >= 0 {
		_, name := u.fb.Listing().Entry(i)
		return string(name)
	}
	return ""
}

func TestFileBrowserNavigate(t *testing.T) {
	u := newBrowserUI(t)
	k, fb := u.k, u.fb
	// Directories first, then files, ignoring case. Sizes are painted before names.
	if got, want := u.texts(), "big|/|Docs|/|zeta|/|10 B|a.txt|1.5 KiB|B.txt|0 B|dev0"; got != want {
		t.Fatalf("root paint: %q, want %q", got, want)
	}
	if k.Text(fb.path) != "/" {
		t.Fatalf("path entry %q", k.Text(fb.path))
	}
	if _, ok := hasEvent(u.step(t, 1*ms), fb.Node(), EventNavigate); !ok {
		t.Fatal("no navigate event")
	}

	// Tapping selects, double tapping a directory enters it.
	evs := u.tapRow(t, 10*ms, 1)
	if e, ok := hasEvent(evs, fb.Node(), EventChanged); !ok || e.Code != 1 || u.selectedName() != "Docs" {
		t.Fatalf("tap: %+v %q", e, u.selectedName())
	} else if k.Focus() != fb.list {
		t.Fatal("list not focused")
	}
	u.doubleTapRow(t, 500*ms, 1)
	u.poll(t)
	if got := string(fb.Listing().Path()); got != "/Docs" || k.Text(fb.path) != "/Docs" {
		t.Fatalf("entered %q, entry %q", got, k.Text(fb.path))
	}
	u.frame(t)
	if got, want := u.texts(), "..|sub|/|3.0 MiB|report.pdf"; got != want {
		t.Fatalf("/Docs paint: %q, want %q", got, want)
	}

	// Keys move the selection and Enter opens files.
	u.key(t, 1000*ms, kui.KeyArrowDown, 0) // ..
	evs = u.key(t, 1001*ms, kui.KeyArrowDown, 0)
	if e, ok := hasEvent(evs, fb.Node(), EventChanged); !ok || e.Code != 0 || u.selectedName() != "sub" {
		t.Fatalf("down: %+v %q", e, u.selectedName())
	}
	u.key(t, 1002*ms, kui.KeyEnd, 0)
	evs = u.key(t, 1003*ms, kui.KeyEnter, 0)
	if e, ok := hasEvent(evs, fb.Node(), EventActivate); !ok || e.Code != 1 {
		t.Fatalf("enter on file: %+v", e)
	}
	var buf [64]byte
	if p := fb.Listing().AppendPath(buf[:0], fb.Selected()); string(p) != "/Docs/report.pdf" {
		t.Fatalf("path %q", p)
	}
	// Home selects "..", with no entry selected.
	if e, _ := hasEvent(u.key(t, 1004*ms, kui.KeyHome, 0), fb.Node(), EventChanged); e.Code != math.MaxUint32 || fb.Selected() != -1 || fb.selRow() != 0 {
		t.Fatalf("home: %+v", e)
	}

	// Backspace goes up, selecting the directory left.
	u.key(t, 1005*ms, kui.KeyBackspace, 0)
	u.poll(t)
	if string(fb.Listing().Path()) != "/" || u.selectedName() != "Docs" {
		t.Fatalf("up: %q selected %q", fb.Listing().Path(), u.selectedName())
	}

	// Typing a file's path selects it in its directory.
	u.click(t, 2000*ms, fb.path)
	u.key(t, 2001*ms, kui.KeyA, kui.KeyModCtrl)
	u.typeText(t, 2002*ms, "Docs/sub/deep.txt")
	u.key(t, 2003*ms, kui.KeyEnter, 0)
	u.poll(t)
	if string(fb.Listing().Path()) != "/Docs/sub" || u.selectedName() != "deep.txt" || k.Focus() != fb.list {
		t.Fatalf("typed path: %q selected %q", fb.Listing().Path(), u.selectedName())
	}
	// Double tapping ".." goes up.
	u.doubleTapRow(t, 3000*ms, 0)
	u.poll(t)
	if string(fb.Listing().Path()) != "/Docs" || u.selectedName() != "sub" {
		t.Fatalf("..: %q selected %q", fb.Listing().Path(), u.selectedName())
	}
}

func TestFileBrowserScroll(t *testing.T) {
	u := newBrowserUI(t)
	k, fb := u.k, u.fb
	fb.Navigate("/big")
	u.poll(t)
	u.frame(t)
	list := k.Bounds(fb.list)
	visible := int(list.H/fb.rowH) + 1
	if fb.numRows() != 41 || k.Bounds(fb.content).H != 41*fb.rowH {
		t.Fatalf("%d rows, content %v", fb.numRows(), k.Bounds(fb.content))
	}
	// Only the rows in view are painted: ".." and a size and name for each file.
	texts := strings.Split(u.texts(), "|")
	if len(texts) > 2*visible || !strings.HasPrefix(u.texts(), "..|0 B|f10|1 B|f11") || strings.Contains(u.texts(), "f49") {
		t.Fatalf("painted %d texts for %d visible rows: %q", len(texts), visible, u.texts())
	}
	// End selects the last entry and scrolls it into view.
	u.tapRow(t, 1*ms, 0)
	u.key(t, 2*ms, kui.KeyEnd, 0)
	u.frame(t)
	if u.selectedName() != "f49" || !strings.HasSuffix(u.texts(), "39 B|f49") {
		t.Fatalf("end: selected %q painted %q", u.selectedName(), u.texts())
	}
	if got, want := k.Style(fb.list).Scroll.Y, -(41*fb.rowH - fb.view()); got != want {
		t.Fatalf("scroll %v, want %v", got, want)
	}
	// The wheel scrolls back to the top.
	u.step(t, 3*ms, at(3*ms, events.Scroll(list.X+10, list.Y+10, 0, -1e4)))
	u.frame(t)
	if k.Style(fb.list).Scroll.Y != 0 || !strings.HasPrefix(u.texts(), "..|") {
		t.Fatalf("wheel: scroll %v painted %q", k.Style(fb.list).Scroll, u.texts())
	}
	// Going to a file out of view scrolls it into view.
	fb.Navigate("/big/f45")
	u.poll(t)
	fb.Navigate("/")
	u.poll(t)
	fb.Navigate("/big/f49")
	u.poll(t)
	u.frame(t)
	if u.selectedName() != "f49" || !strings.Contains(u.texts(), "f49") {
		t.Fatalf("go to f49: selected %q painted %q", u.selectedName(), u.texts())
	}
}

func TestFileBrowserErrors(t *testing.T) {
	u := newBrowserUI(t)
	k, fb := u.k, u.fb
	if k.Flags(fb.footer)&FlagHidden == 0 {
		t.Fatal("footer shown")
	}
	before := u.texts()
	if err := fb.Navigate("/missing"); err != nil {
		t.Fatal(err) // The listing learns the path is missing on Poll.
	}
	u.poll(t)
	u.frame(t)
	if k.Flags(fb.footer)&FlagHidden != 0 || k.Text(fb.footer) != fs.ErrNotExist.Error() {
		t.Fatalf("footer %q flags %v", k.Text(fb.footer), k.Flags(fb.footer))
	} else if u.texts() != before || string(fb.Listing().Path()) != "/" {
		t.Fatalf("failed navigation changed listing: %q", u.texts())
	}
	// A path too long for the listing is refused.
	if err := fb.Navigate("/" + strings.Repeat("x", 80)); err != kui.ErrShortBuffer {
		t.Fatalf("long path: %v", err)
	} else if k.Text(fb.footer) != kui.ErrShortBuffer.Error() {
		t.Fatalf("footer %q", k.Text(fb.footer))
	}
	// The listing a failed navigation interrupts goes on, without waiting for input.
	fb.budget = 4
	fb.Navigate("/big")
	fb.Poll()
	fb.Navigate("/missing")
	if st, err := fb.Poll(); st != kui2go.PollMore || err == nil {
		t.Fatalf("interrupted: %v %v", st, err)
	}
	u.poll(t)
	if n := fb.Listing().Len(); n != 40 || k.Text(fb.footer) != fs.ErrNotExist.Error() {
		t.Fatalf("interrupted: %d entries, footer %q", n, k.Text(fb.footer))
	}
	// Success clears the error.
	fb.Navigate("/Docs")
	u.poll(t)
	if k.Flags(fb.footer)&FlagHidden == 0 {
		t.Fatalf("footer %q after success", k.Text(fb.footer))
	}
}

// TestFileBrowserSetLister changes the filesystem, also to a directory that it does not have.
func TestFileBrowserSetLister(t *testing.T) {
	u := newBrowserUI(t)
	k, fb := u.k, u.fb
	u.tapRow(t, 0, 1)
	navigated := func() (n int) {
		k.Step(0, nil, nil)
		for _, e := range k.Events() {
			if e.Node == fb.Node() && e.Kind == EventNavigate {
				n++
			}
		}
		return n
	}
	navigated()
	other := &testLister{files: []testFile{{"/new", kui.DirEntry{Flags: kui.EntryDir}}, {"/new/x.txt", kui.DirEntry{Size: 7}}}}
	if err := fb.SetLister(other, "/new"); err != nil {
		t.Fatal(err)
	}
	u.frame(t)
	if u.texts() != "" || fb.Selected() != -1 || k.Text(fb.path) != "" || navigated() != 0 {
		t.Fatalf("what there was still shows: %q at %q", u.texts(), k.Text(fb.path))
	}
	u.poll(t)
	u.frame(t)
	if got := u.texts(); got != "..|7 B|x.txt" || k.Text(fb.path) != "/new" || navigated() != 1 {
		t.Fatalf("got %q at %q", got, k.Text(fb.path))
	}

	// It stays in the new one if it cannot list path.
	if err := fb.SetLister(u.d, "/new"); err != nil {
		t.Fatal(err)
	}
	u.poll(t)
	u.frame(t)
	if u.texts() != "" || len(fb.Listing().Path()) != 0 || k.Text(fb.footer) != fs.ErrNotExist.Error() {
		t.Fatalf("got %q at %q, footer %q", u.texts(), fb.Listing().Path(), k.Text(fb.footer))
	}
	if err := fb.SetLister(u.d, "/"+strings.Repeat("x", 80)); err != kui.ErrShortBuffer || k.Text(fb.footer) != kui.ErrShortBuffer.Error() {
		t.Fatalf("long path: %v, footer %q", err, k.Text(fb.footer))
	}
	if err := fb.SetLister(nil, "/"); err != kui.ErrInvalidConfig {
		t.Fatal("no lister:", err)
	}
	fb.Navigate("/Docs")
	u.poll(t)
	if string(fb.Listing().Path()) != "/Docs" {
		t.Fatalf("at %q", fb.Listing().Path())
	}
}

func TestFileBrowserTrimmed(t *testing.T) {
	u := newBrowserUI(t)
	k, fb := u.k, u.fb
	fb.Navigate("/Docs/sub")
	u.poll(t)
	u.frame(t)
	// Names trimmed to MaxNameBeforeTrim bytes end in '…', cut back to a rune start.
	if got, want := u.texts(), "..|3 B|deep.txt|2.0 KiB|quarterly-report|…|5 B|zoë-über-stra|…"; got != want {
		t.Fatalf("paint: %q, want %q", got, want)
	}
	// A trimmed file cannot be opened: no path names it.
	u.tapRow(t, 1*ms, 2)
	if e, ok := hasEvent(u.key(t, 2*ms, kui.KeyEnter, 0), fb.Node(), EventActivate); ok {
		t.Fatalf("opened trimmed file: %+v", e)
	} else if k.Flags(fb.footer)&FlagHidden != 0 || k.Text(fb.footer) != kui.ErrShortBuffer.Error() {
		t.Fatalf("footer %q", k.Text(fb.footer))
	}
	// Going to its full path selects it.
	fb.Navigate("/Docs/sub/zoë-über-straße.md")
	u.poll(t)
	if e, name := fb.Listing().Entry(fb.Selected()); string(name) != "zoë-über-stra\xc3" || !e.Flags.HasAny(kui.EntryTrimmed) {
		t.Fatalf("go to trimmed: selected %q", name)
	}
}

func TestFileBrowserAllocs(t *testing.T) {
	u := newBrowserUI(t)
	now := int64(0)
	frame := func() {
		now += 1e9
		u.tapRow(t, now, 1)                       // Select Docs.
		u.doubleTapRow(t, now+50*ms, 1)           // Enter it.
		u.poll(t)                                 //
		u.key(t, now+500*ms, kui.KeyEnd, 0)       // Select its file.
		u.key(t, now+501*ms, kui.KeyEnter, 0)     // Open it.
		u.key(t, now+502*ms, kui.KeyBackspace, 0) // Go back up.
		u.poll(t)
		u.step(t, now+503*ms) // Deliver EventNavigate.
		u.frame(t)
	}
	frame()
	if allocs := testing.AllocsPerRun(50, frame); allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}

func TestAppendSize(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want string
	}{
		{0, "0 B"}, {1023, "1023 B"}, {1024, "1.0 KiB"}, {1536, "1.5 KiB"}, {1<<20 - 1, "1023.9 KiB"},
		{3 << 20, "3.0 MiB"}, {5 << 30, "5.0 GiB"}, {math.MaxInt64, "7.9 EiB"}, // Truncated, not rounded.
	} {
		if got := appendSize(nil, tc.n); !bytes.Equal(got, []byte(tc.want)) {
			t.Errorf("appendSize(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

// FuzzFileBrowser drives a browser with ops decoded from bytes, two bytes per op, so that
// extending the op set leaves existing corpus entries meaning what they meant. After every op
// it paints and checks the browser's invariants.
func FuzzFileBrowser(f *testing.F) {
	f.Add([]byte{0, 1, 1, 1, 3, 0, 2, 5, 2, 6, 2, 7, 3, 0, 6, 0})
	f.Add([]byte{5, 3, 3, 0, 4, 200, 2, 3, 2, 1, 1, 2, 3, 0, 6, 0})
	targets := []string{"/", "/Docs", "/big", "/big/f33", "/missing", "..", "sub/deep.txt"}
	keys := []kui.Key{kui.KeyArrowUp, kui.KeyArrowDown, kui.KeyPageUp, kui.KeyPageDown, kui.KeyHome, kui.KeyEnd, kui.KeyEnter, kui.KeyBackspace}
	f.Fuzz(func(t *testing.T, data []byte) {
		u := newBrowserUI(t)
		fb := u.fb
		now := int64(0)
		for i := 0; i+1 < len(data); i += 2 {
			now += 400 * ms // Far enough apart not to make double taps.
			op, arg := data[i], int(data[i+1])
			switch op % 7 {
			case 0:
				u.tapRow(t, now, arg%(fb.numRows()+1))
			case 1:
				u.doubleTapRow(t, now, arg%(fb.numRows()+1))
			case 2:
				if !u.k.Valid(u.k.Focus()) {
					u.k.SetFocus(fb.list)
				}
				u.key(t, now, keys[arg%len(keys)], 0)
			case 3:
				fb.Poll()
			case 4:
				list := u.k.Bounds(fb.list)
				u.step(t, now, at(now, events.Scroll(list.X+5, list.Y+5, 0, float32(int8(arg)))))
			case 5:
				fb.Navigate(targets[arg%len(targets)])
			case 6:
				u.poll(t)
			}
			u.frame(t)
			checkBrowser(t, u)
		}
	})
}

func checkBrowser(t *testing.T, u *browserUI) {
	t.Helper()
	k, fb := u.k, u.fb
	if r := fb.selRow(); r < -1 || r >= fb.numRows() {
		t.Fatalf("selected row %d of %d", r, fb.numRows())
	}
	if fb.upSel && !fb.hasUp() {
		t.Fatal(".. selected at the root")
	}
	if got, want := k.Bounds(fb.content).H, kui.Scalar(fb.numRows())*fb.rowH; got != want {
		t.Fatalf("content height %v for %d rows", got, fb.numRows())
	}
	style, view := k.Style(fb.list), fb.view()
	if over := k.ContentSize(fb.list).H - k.Bounds(fb.list).H; style.Scroll.Y > 0 || style.Scroll.Y < -max(over, 0) {
		t.Fatalf("scroll %v out of [%v, 0], view %v", style.Scroll.Y, -over, view)
	}
	if k.Focus() != fb.path && k.Text(fb.path) != string(fb.listing.Path()) {
		t.Fatalf("path entry %q, listing %q", k.Text(fb.path), fb.listing.Path())
	}
}
