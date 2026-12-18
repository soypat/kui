package kui2go

import (
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/soypat/kui"
)

// guardLister is a memLister that fails from Cancel to CloseDir, and checks that an AsyncLister calls
// its methods one at a time.
type guardLister struct {
	memLister
	t         testing.TB
	busy      atomic.Bool
	cancelled atomic.Bool
	cancels   atomic.Int32
	onCancel  func() // Called as Cancel begins, if not nil.
}

var _ DirCanceler = (*guardLister)(nil)

var errCancelled = errors.New("cancelled")

func (g *guardLister) enter() error {
	if g.busy.Swap(true) {
		g.t.Error("two calls at a time")
	}
	if g.cancelled.Load() {
		return errCancelled
	}
	return nil
}

func (g *guardLister) exit() { g.busy.Store(false) }

func (g *guardLister) Cancel() {
	if g.onCancel != nil {
		g.onCancel()
	}
	g.cancelled.Store(true)
	g.cancels.Add(1)
}

func (g *guardLister) OpenDir(p []byte) error {
	defer g.exit()
	if err := g.enter(); err != nil {
		return err
	}
	return g.memLister.OpenDir(p)
}

func (g *guardLister) ReadEntries(dst []kui.DirEntry, arena []byte, maxName int) (int, error) {
	defer g.exit()
	if err := g.enter(); err != nil {
		return 0, err
	}
	return g.memLister.ReadEntries(dst, arena, maxName)
}

func (g *guardLister) Stat(p []byte, e *kui.DirEntry) error {
	defer g.exit()
	if err := g.enter(); err != nil {
		return err
	}
	return g.memLister.Stat(p, e)
}

func (g *guardLister) CloseDir() error {
	defer g.exit()
	g.enter()
	g.cancelled.Store(false)
	return g.memLister.CloseDir()
}

// newGuards returns n listers of files.
func newGuards(t testing.TB, n int, files []memFile) (guards []*guardLister, listers []kui.DirLister) {
	for range n {
		g := &guardLister{memLister: memLister{files: files}, t: t}
		guards, listers = append(guards, g), append(listers, g)
	}
	return guards, listers
}

// checkClosed checks that a and its listers, of guards, have nothing open nor in progress.
func checkClosed(t testing.TB, a *AsyncLister, guards []*guardLister) {
	t.Helper()
	for i, s := range a.slots {
		if st := s.state.Load(); st != slotFree {
			t.Errorf("lister %d in state %d", i, st)
		}
	}
	for i, g := range guards {
		if g.open || g.cancelled.Load() {
			t.Errorf("lister %d: open %v, cancelled %v", i, g.open, g.cancelled.Load())
		}
	}
}

// workQueue is a host that runs work when the test says so.
type workQueue []func()

func (q *workQueue) run(work func()) { *q = append(*q, work) }

// do does the i-th work queued, if any.
func (q *workQueue) do(i int) {
	if len(*q) > 0 {
		i %= len(*q)
		work := (*q)[i]
		*q = append((*q)[:i], (*q)[i+1:]...)
		work()
	}
}

// waitLister is an AsyncLister that calls wait each time it would block.
type waitLister struct {
	*AsyncLister
	wait func()
}

func (w waitLister) waited(err error) error {
	if err == kui.ErrWouldBlock {
		w.wait()
	}
	return err
}

func (w waitLister) OpenDir(p []byte) error { return w.waited(w.AsyncLister.OpenDir(p)) }
func (w waitLister) Stat(p []byte, e *kui.DirEntry) error {
	return w.waited(w.AsyncLister.Stat(p, e))
}
func (w waitLister) ReadEntries(dst []kui.DirEntry, arena []byte, maxName int) (int, error) {
	n, err := w.AsyncLister.ReadEntries(dst, arena, maxName)
	return n, w.waited(err)
}
func (w waitLister) SkipEntries(n int) (int, error) {
	n, err := w.AsyncLister.SkipEntries(n)
	return n, w.waited(err)
}

// asyncHosts are ways to run the listers of an AsyncLister, and to wait for them.
func asyncHosts() map[string]func() (run func(func()), wait func()) {
	return map[string]func() (func(func()), func()){
		"direct": func() (func(func()), func()) { return func(work func()) { work() }, func() {} },
		"queue": func() (func(func()), func()) {
			q := new(workQueue)
			return q.run, func() { q.do(0) }
		},
		"goroutine": func() (func(func()), func()) {
			wake := make(chan struct{}, 1)
			run := func(work func()) {
				go func() {
					work()
					select {
					case wake <- struct{}{}:
					default:
					}
				}()
			}
			return run, func() {
				select {
				case <-wake:
				case <-time.After(10 * time.Millisecond): // A lister that does not block has nothing running.
				}
			}
		},
	}
}

func TestAsyncListerContract(t *testing.T) {
	files := append(testTree(), memFile{"/Docs/" + strings.Repeat("y", 300), fileEnt(5)})
	for name, host := range asyncHosts() {
		for _, block := range []bool{false, true} { // Listers that do not block are not expected, but work.
			for _, batch := range []int{1, 3, 64} {
				guards, listers := newGuards(t, 2, files)
				for _, g := range guards {
					g.block = block
				}
				run, wait := host()
				a := new(AsyncLister)
				if err := a.Configure(run, listers, AsyncListerConfig{Batch: batch, NamesBytes: 1024}); err != nil {
					t.Fatal(err)
				}
				d := waitLister{a, wait}
				for _, dir := range []string{"/", "/Docs", "/Docs/sub", "/zeta"} {
					checkDirLister(t, d, dir, filesIn(files, dir))
				}
				if t.Failed() {
					t.Fatalf("host %s, block %v, batch %d", name, block, batch)
				}
			}
		}
	}
}

// TestAsyncListerFS checks that listing a fs.FS is the same as with an FSLister alone.
func TestAsyncListerFS(t *testing.T) {
	for name, host := range asyncHosts() {
		fsys := testMapFS()
		run, wait := host()
		a := new(AsyncLister)
		if err := a.Configure(run, []kui.DirLister{newFSLister(t, fsys), newFSLister(t, fsys)}, AsyncListerConfig{Batch: 2}); err != nil {
			t.Fatal(err)
		}
		got, want := newTestListing(t, DirListingConfig{}), newTestListing(t, DirListingConfig{})
		for _, path := range []string{"/", "/Docs/sub/deep.txt", "/missing", "/Docs", "/a.txt"} {
			got.SetPath(path)
			want.SetPath(path)
			gotErr, _, _ := pollAll(t, got, waitLister{a, wait}, 3)
			wantErr, _, _ := pollAll(t, want, newFSLister(t, fsys), 3)
			if names(got) != names(want) || string(got.Path()) != string(want.Path()) || selectedName(got) != selectedName(want) ||
				errors.Is(gotErr, fs.ErrNotExist) != errors.Is(wantErr, fs.ErrNotExist) {
				t.Errorf("%s: %s: got %q at %q %v, want %q at %q %v", name, path, names(got), got.Path(), gotErr, names(want), want.Path(), wantErr)
			}
		}
	}
}

// TestAsyncListerStuck has listers that do not return: the UI goes on with the others, and once there
// are none it waits without asking for more.
func TestAsyncListerStuck(t *testing.T) {
	guards, listers := newGuards(t, 3, testTree())
	var q workQueue
	a := new(AsyncLister)
	if err := a.Configure(q.run, listers, AsyncListerConfig{}); err != nil {
		t.Fatal(err)
	}
	for i, dir := range []string{"/", "/Docs", "/zeta", "/Docs/sub", "/"} {
		for range 3 {
			if err := a.OpenDir([]byte(dir)); err != kui.ErrWouldBlock {
				t.Fatal("open:", err)
			}
		}
		if want := min(i+1, len(listers)); len(q) != want {
			t.Fatalf("%d calls in progress, want %d", len(q), want)
		}
	}
	var e kui.DirEntry
	if err := a.Stat([]byte("/"), &e); err != kui.ErrWouldBlock || len(q) != len(listers) {
		t.Fatal("stat:", err, len(q))
	}
	if _, err := a.ReadEntries(make([]kui.DirEntry, 1), make([]byte, 64), 0); err != fs.ErrClosed {
		t.Fatal("read before it is open:", err)
	}
	q.do(1) // The one of /Docs returns, and is free.
	if guards[1].calls != 0 {
		t.Error("did what nobody waits for")
	}
	if err := a.OpenDir([]byte("/")); err != kui.ErrWouldBlock {
		t.Fatal("open:", err)
	}
	q.do(len(q) - 1)
	if err := a.OpenDir([]byte("/")); err != nil {
		t.Fatal("open:", err)
	}
	a.CloseDir()
	for len(q) > 0 {
		q.do(0)
	}
	checkClosed(t, a, guards)
	if guards[0].cancels.Load() != 1 || guards[2].cancels.Load() != 1 {
		t.Error("listers left behind were not told")
	}
}

// TestAsyncListerCancelLate has a call return just as it is cancelled: the lister must be closed after that,
// or it would be of no use from then on.
func TestAsyncListerCancelLate(t *testing.T) {
	guards, listers := newGuards(t, 2, testTree())
	var q workQueue
	for _, g := range guards {
		g.onCancel = func() { q.do(0) }
	}
	a := new(AsyncLister)
	a.Configure(q.run, listers, AsyncListerConfig{})
	a.OpenDir([]byte("/"))
	a.CloseDir()
	for len(q) > 0 {
		q.do(0)
	}
	if guards[0].cancels.Load() != 1 {
		t.Error("not cancelled")
	}
	checkClosed(t, a, guards)
}

// TestAsyncListerStatKeepsNone checks that a Stat given up on does not keep a lister that OpenDir needs.
func TestAsyncListerStatKeepsNone(t *testing.T) {
	guards, listers := newGuards(t, 2, testTree())
	var q workQueue
	a := new(AsyncLister)
	a.Configure(q.run, listers, AsyncListerConfig{})
	var e kui.DirEntry
	a.OpenDir([]byte("/"))
	a.Stat([]byte("/Docs"), &e)
	q.do(1) // Stat is done, but its result is never taken, and the first directory is stuck.
	for range 2 {
		if err := a.OpenDir([]byte("/Docs")); err != kui.ErrWouldBlock {
			t.Fatal("open:", err)
		}
		q.do(len(q) - 1)
	}
	if err := a.OpenDir([]byte("/Docs")); err != nil {
		t.Fatal("open:", err)
	}
	a.CloseDir()
	for len(q) > 0 {
		q.do(0)
	}
	checkClosed(t, a, guards)
}

// badLister breaks the contract of kui.DirLister.
type badLister struct {
	memLister
	n    int
	err  error
	name kui.Span
}

func (b *badLister) ReadEntries(dst []kui.DirEntry, arena []byte, maxName int) (int, error) {
	dst[0].Name = b.name
	return b.n, b.err
}

func TestAsyncListerErrors(t *testing.T) {
	a := new(AsyncLister)
	var e kui.DirEntry
	if a.OpenDir([]byte("/")) != kui.ErrInvalidConfig || a.Stat([]byte("/"), &e) != kui.ErrInvalidConfig || a.CloseDir() != nil {
		t.Error("the zero value works")
	}
	direct := func(work func()) { work() }
	_, two := newGuards(t, 2, testTree())
	for i, err := range []error{
		a.Configure(nil, two, AsyncListerConfig{}), a.Configure(direct, two[:1], AsyncListerConfig{}),
		a.Configure(direct, []kui.DirLister{two[0], nil}, AsyncListerConfig{}), a.Configure(direct, two, AsyncListerConfig{MaxPath: -1}),
		a.Configure(direct, two, AsyncListerConfig{Batch: -1}), a.Configure(direct, two, AsyncListerConfig{NamesBytes: 254}),
	} {
		if err != kui.ErrInvalidConfig {
			t.Errorf("configuration %d: %v", i, err)
		}
	}
	if err := a.Configure(direct, two, AsyncListerConfig{MaxPath: 5}); err != nil {
		t.Fatal(err)
	}
	if err := a.OpenDir([]byte("/Docs")); err != nil {
		t.Error("longest path:", err)
	}
	if a.OpenDir([]byte("/Docs/")) != kui.ErrShortBuffer || a.Stat([]byte("/Docs/"), &e) != kui.ErrShortBuffer {
		t.Error("took a path too long")
	}
	if _, err := a.SkipEntries(1); err != fs.ErrClosed {
		t.Error("skip closed:", err)
	}
	for _, bad := range []badLister{
		{}, {n: -1}, {n: 1000}, {err: kui.ErrShortBuffer}, {n: 1, name: kui.Span{Start: 4000, Len: 97}}, {n: 1, name: kui.Span{Start: 1, Len: 1<<32 - 1}},
	} {
		bad.files = testTree()
		other := bad
		if err := a.Configure(direct, []kui.DirLister{&bad, &other}, AsyncListerConfig{}); err != nil {
			t.Fatal(err)
		} else if err = a.OpenDir([]byte("/")); err != nil {
			t.Fatal(err)
		}
		if n, err := a.ReadEntries(make([]kui.DirEntry, 4), make([]byte, 64), 0); n != 0 || err != errBadLister {
			t.Errorf("%d %v %+v: got %d %v", bad.n, bad.err, bad.name, n, err)
		}
	}
}

func TestAsyncListerAllocs(t *testing.T) {
	files := testTree()
	a := new(AsyncLister)
	err := a.Configure(func(work func()) { work() }, []kui.DirLister{&memLister{files: files}, &memLister{files: files}}, AsyncListerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	l := newTestListing(t, DirListingConfig{})
	n := testing.AllocsPerRun(20, func() {
		for _, path := range []string{"/Docs", "/Docs/sub/deep.txt", "/"} {
			l.SetPath(path)
			for st := PollMore; st != PollIdle; st, _ = l.Poll(a, 4) {
			}
		}
	})
	if n != 0 {
		t.Errorf("%v allocations", n)
	}
}

// FuzzAsyncLister navigates with calls that end in any order, also after others took their place.
func FuzzAsyncLister(f *testing.F) {
	f.Add([]byte{0, 0, 1, 64, 2, 0, 1, 64, 0, 1, 1, 64, 2, 0, 2, 0, 1, 64})
	f.Add([]byte{0, 1, 1, 8, 0, 2, 1, 8, 3, 1, 1, 8, 2, 3, 4, 0, 1, 8, 5, 2, 2, 1})
	targets := []string{"/", "/Docs", "/Docs/sub/deep.txt", "/missing", "..", "sub", "/zeta"}
	f.Fuzz(func(t *testing.T, data []byte) {
		files := testTree()
		var q workQueue
		var all, guards []*guardLister
		a := new(AsyncLister)
		configure := func(n int) {
			var listers []kui.DirLister
			guards, listers = newGuards(t, n, files)
			all = append(all, guards...)
			if err := a.Configure(q.run, listers, AsyncListerConfig{Batch: 1 + n%3, MaxPath: 64}); err != nil {
				t.Fatal(err)
			}
		}
		configure(2)
		l := newTestListing(t, DirListingConfig{MaxEntries: 4, NamesArena: make([]byte, 24), MaxNameBeforeTrim: 6, Path: make([]byte, 2*24)})
		model := &memLister{files: files}
		for i := 0; i+1 < len(data); i += 2 {
			op, arg := data[i], int(data[i+1])
			switch op % 6 {
			case 0:
				l.SetPath(targets[arg%len(targets)])
			case 1:
				if st, _ := pollOnce(t, l, a, 1+arg%8); st == PollBlocked && len(q) == 0 {
					t.Fatal("waits for nothing")
				}
			case 2:
				q.do(arg)
			case 3:
				configure(2 + arg%3)
				l.Reset()
			case 4:
				l.Up()
			case 5:
				var e kui.DirEntry
				a.Stat([]byte(targets[arg%4]), &e)
			}
			busy := 0
			for _, s := range a.slots {
				if st := s.state.Load(); st == slotRunning || st == slotDropped {
					busy++
				}
			}
			if busy > len(q) {
				t.Fatalf("%d listers busy with %d calls", busy, len(q))
			}
			if !l.Pending() {
				checkListing(t, l, model)
			}
		}
		l.SetPath("/Docs")
		if err, _, _ := pollAll(t, l, waitLister{a, func() { q.do(0) }}, 8); err != nil || string(l.Path()) != "/Docs" {
			t.Fatalf("at %q: %v", l.Path(), err)
		}
		checkListing(t, l, model)
		a.CloseDir()
		a.dropStat()
		for len(q) > 0 {
			q.do(0)
		}
		checkClosed(t, a, all)
	})
}

// TestAsyncListerGoroutines navigates while goroutines work, for the race detector.
func TestAsyncListerGoroutines(t *testing.T) {
	files := testTree()
	dirs := []string{"/", "/Docs", "/Docs/sub", "/zeta"}
	run, wait := asyncHosts()["goroutine"]()
	slow := func(work func()) {
		d := time.Duration(rand.IntN(50)) * time.Microsecond
		run(func() { time.Sleep(d); work() })
	}
	var all []*guardLister
	a, l := new(AsyncLister), newTestListing(t, DirListingConfig{})
	for i := range 2000 {
		if i%100 == 0 {
			guards, listers := newGuards(t, 2+rand.IntN(3), files)
			all = append(all, guards...)
			if err := a.Configure(slow, listers, AsyncListerConfig{Batch: 2}); err != nil {
				t.Fatal(err)
			}
			l.Reset()
		}
		l.SetPath(dirs[rand.IntN(len(dirs))])
		for range rand.IntN(4) {
			if st, err := pollOnce(t, l, a, 4); err != nil {
				t.Fatal(err)
			} else if st == PollBlocked && rand.IntN(2) == 0 {
				wait()
			}
		}
	}
	for _, dir := range dirs {
		l.SetPath(dir)
		if err, _, _ := pollAll(t, l, waitLister{a, wait}, 4); err != nil || string(l.Path()) != dir {
			t.Fatalf("at %q, want %q: %v", l.Path(), dir, err)
		}
		checkAllListed(t, l, files, dir)
	}
	a.CloseDir()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		free := true
		for _, s := range a.slots {
			free = free && s.state.Load() == slotFree
		}
		if free {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("listers never ended")
		}
	}
	checkClosed(t, a, all[len(all)-len(a.slots):])
}

// checkAllListed checks that l has the files of dir that are not hidden.
func checkAllListed(t *testing.T, l *DirListing, files []memFile, dir string) {
	t.Helper()
	want := 0
	for _, f := range filesIn(files, dir) {
		if _, base := splitPath(f.path); base[0] != '.' {
			find(t, l, base)
			want++
		}
	}
	if l.Len() != want {
		t.Fatalf("%s: %d entries, want %d", dir, l.Len(), want)
	}
}

// TestAsyncListerSkip checks that entries skipped before a call blocks are not lost nor counted twice.
func TestAsyncListerSkip(t *testing.T) {
	files := testTree()
	_, listers := newGuards(t, 2, files)
	var q workQueue
	a := new(AsyncLister)
	a.Configure(q.run, listers, AsyncListerConfig{Batch: 1})
	a.OpenDir([]byte("/"))
	q.do(0)
	a.OpenDir([]byte("/"))
	skip := func(n int) (int, error) {
		for {
			if skipped, err := a.SkipEntries(n); err != kui.ErrWouldBlock {
				return skipped, err
			} else if skipped != 0 {
				t.Fatal("skipped", skipped, "and blocked")
			}
			q.do(0)
		}
	}
	total := len(filesIn(files, "/"))
	if n, err := skip(total - 1); n != total-1 || err != nil {
		t.Fatal(n, err)
	} else if n, err = skip(5); n != 1 || err != io.EOF {
		t.Fatal(n, err)
	} else if n, err = skip(5); n != 0 || err != io.EOF {
		t.Fatal(n, err)
	}
}
