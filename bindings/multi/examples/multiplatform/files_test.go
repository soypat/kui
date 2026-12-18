package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
)

// testFiles are those that the server of the tests shares.
func testFiles() fstest.MapFS {
	fsys := fstest.MapFS{
		"a.txt":               {Data: []byte("hello"), ModTime: time.Unix(1700000000, 0)},
		"empty":               {},
		"dir/b%20c d?e=f&g#h": {Data: []byte("escaped")},
		"dir/ñ日":              {Data: []byte("name")},
		"dir/sub/file.bin":    {Data: bytes.Repeat([]byte("0123456789"), 5)},
	}
	for i := range 700 { // More than a request, and than a batch.
		fsys[fmt.Sprintf("many/%03d-%s", i, strings.Repeat("x", i%200))] = &fstest.MapFile{Data: make([]byte, i)}
	}
	return fsys
}

// small returns testFiles without those that make fstest.TestFS take long.
func small(fsys fstest.MapFS) (names []string) {
	for name := range fsys {
		if strings.HasPrefix(name, "many/") {
			delete(fsys, name)
		} else {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// list lists directory dir of d as a file browser does.
func list(t *testing.T, until func(string, func() bool), d kui.DirLister, l *kui2go.DirListing, dir string) (names []string, err error) {
	t.Helper()
	if err := l.SetPath(dir); err != nil {
		t.Fatal(err)
	}
	until("list of "+dir, func() bool {
		status := kui2go.PollMore
		for status == kui2go.PollMore {
			var e error
			if status, e = l.Poll(d, 64); e != nil {
				err = e
			}
		}
		return status == kui2go.PollIdle
	})
	for i := range l.Len() {
		e, name := l.Entry(i)
		names = append(names, fmt.Sprintf("%s %d %v %d", name, e.Size, e.Flags&kui.EntryDir != 0, e.ModTime))
	}
	return names, err
}

func newListing(t *testing.T, maxName int) *kui2go.DirListing {
	l := new(kui2go.DirListing)
	err := l.Configure(kui2go.DirListingConfig{Path: make([]byte, 1024), NamesArena: make([]byte, 1<<18), MaxEntries: 1000, MaxNameBeforeTrim: maxName})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestServerFiles checks that the files of the server are those it has, read at once and by the UI.
func TestServerFiles(t *testing.T) {
	p, until := newSystem(t, 5*time.Second)
	want := testFiles()
	server := p.ServerFiles("/files")
	var files Files
	files.Mount(p, server)
	for _, maxName := range []int{0, 20} {
		got, direct := newListing(t, maxName), newListing(t, maxName)
		var lister kui2go.FSLister
		if err := lister.Configure(kui2go.FSListerConfig{FS: want}); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{"/", "/dir", "/dir/sub", "/many", "/a.txt"} {
			g, err := list(t, until, &files, got, dir)
			w, _ := list(t, until, &lister, direct, dir)
			if err != nil || !slices.Equal(g, w) || string(got.Path()) != string(direct.Path()) || got.Selected() != direct.Selected() {
				t.Errorf("%s: got %d entries %v, want %d\n%.300q\n%.300q", dir, len(g), err, len(w), g, w)
			}
		}
		if _, err := list(t, until, &files, got, "/none"); !errors.Is(err, fs.ErrNotExist) {
			t.Error("got", err)
		}
	}
	if b, err := fs.ReadFile(server, "dir/b%20c d?e=f&g#h"); err != nil || string(b) != "escaped" {
		t.Errorf("got %q %v", b, err)
	}
	read := func(path string, size int, off int64) (s string, err error) {
		b := make([]byte, size)
		var n int
		until("read", func() bool { n, err = files.ReadAt([]byte(path), b, off); return err != kui.ErrWouldBlock })
		return string(b[:n]), err
	}
	for _, test := range []struct {
		path string
		size int
		off  int64
		want string
		err  error
	}{
		{"/a.txt", 5, 0, "hello", nil}, {"/a.txt", 9, 0, "hello", io.EOF}, {"/a.txt", 2, 1, "el", nil}, {"/a.txt", 2, 9, "", io.EOF},
		{"/empty", 2, 0, "", io.EOF}, {"/dir/ñ日", 4, 0, "name", nil}, {"/dir/sub/file.bin", 3, 47, "789", nil},
	} {
		if got, err := read(test.path, test.size, test.off); got != test.want || err != test.err {
			t.Errorf("%+v: got %q %v", test, got, err)
		}
	}
	if _, err := read("/dir", 4, 0); err == nil {
		t.Error("read a directory")
	}
}

// TestServerFS checks the files of the server with the tests of the standard library.
func TestServerFS(t *testing.T) {
	p, _ := newSystem(t, 5*time.Second)
	if testing.Short() {
		t.Skip("short")
	}
	sub, err := fs.Sub(p.ServerFiles("/files"), "dir")
	if err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(sub, "b%20c d?e=f&g#h", "ñ日", "sub/file.bin"); err != nil {
		t.Error(err)
	}
}

func TestTreeFS(t *testing.T) {
	want := testFiles()
	names := small(want)
	want["a-b"], want["a/z"], want["a0"] = want["a.txt"], want["empty"], want["empty"] // Around the '/' in order.
	names = append(names, "a-b", "a/z", "a0")
	var files []treeFile
	for _, name := range names {
		f := want[name]
		files = append(files, treeFile{path: name, size: int64(len(f.Data)), mod: f.ModTime, content: bytes.NewReader(f.Data)})
	}
	rand.Shuffle(len(files), func(i, j int) { files[i], files[j] = files[j], files[i] })
	files = append(files, treeFile{path: "../x"}, treeFile{path: ""}, treeFile{path: "/y"}, treeFile{path: "."})
	if err := fstest.TestFS(newTreeFS(files), names...); err != nil {
		t.Error(err)
	}
	if err := fstest.TestFS(newTreeFS(nil)); err != nil {
		t.Error("empty:", err)
	}
}

// slowFS takes as long as a test wants, and tells what is open.
type slowFS struct {
	fstest.MapFS
	delay *func()
	open  *atomic.Int32
	ctx   context.Context
}

func (s slowFS) WithContext(ctx context.Context) fs.FS { s.ctx = ctx; return s }

func (s slowFS) Open(name string) (fs.File, error) {
	(*s.delay)()
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	f, err := s.MapFS.Open(name)
	if err != nil {
		return nil, err
	}
	s.open.Add(1)
	return slowFile{f, s}, nil
}

// slowFile has none of the methods that files may have, such as ReadAt.
type slowFile struct {
	fs.File
	s slowFS
}

func (f slowFile) ReadDir(n int) ([]fs.DirEntry, error) {
	(*f.s.delay)()
	return f.File.(fs.ReadDirFile).ReadDir(n)
}

func (f slowFile) Close() error {
	f.s.open.Add(-1)
	return f.File.Close()
}

// TestFilesChange has a user go from one directory to another, and to another filesystem, before any
// shows: what shows is the last, and nothing stays open.
func TestFilesChange(t *testing.T) {
	p, until := newSystem(t, 5*time.Second)
	var open atomic.Int32
	delay := func() { time.Sleep(time.Duration(rand.IntN(300)) * time.Microsecond) }
	fsys := slowFS{MapFS: fstest.MapFS{}, delay: &delay, open: &open}
	for i := range 5 {
		for j := range 100 * i {
			fsys.MapFS[fmt.Sprintf("%d/%d", i, j)] = &fstest.MapFile{}
		}
		fsys.MapFS[fmt.Sprintf("%d/last", i)] = &fstest.MapFile{Data: []byte{byte(i)}}
	}
	var files Files
	files.Mount(p, fsys)
	l := newListing(t, 0)
	var b [1]byte
	for range 300 {
		switch rand.IntN(8) {
		case 0:
			files.Mount(p, fsys)
			l.Reset()
		case 1:
			l.SetPath("/none")
		default:
			l.SetPath(fmt.Sprintf("/%d", rand.IntN(5)))
		}
		files.ReadAt(fmt.Appendf(nil, "/%d/last", rand.IntN(5)), b[:], 0)
		for range rand.IntN(6) {
			l.Poll(&files, 1+rand.IntN(64))
			time.Sleep(time.Duration(rand.IntN(200)) * time.Microsecond)
		}
	}
	for i := range 5 {
		got, err := list(t, until, &files, l, fmt.Sprintf("/%d", i))
		if err != nil || len(got) != 100*i+1 {
			t.Errorf("directory %d: got %d entries %v", i, len(got), err)
		}
		until("file", func() bool {
			_, err = files.ReadAt(fmt.Appendf(nil, "/%d/last", i), b[:], 0)
			return err != kui.ErrWouldBlock
		})
		if err != nil || int(b[0]) != i {
			t.Error("read", b[0], "of", i, err)
		}
	}
	files.Mount(p, fsys)
	for deadline := time.Now().Add(5 * time.Second); open.Load() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(open.Load(), "files are open")
		}
	}
}

func TestTextOf(t *testing.T) {
	long := strings.Repeat("ñ", maxPreview)
	for _, test := range [][2]string{
		{"", ""}, {"a\tb\r\nc", "a    b\nc"}, {"日", "日"}, {"\x00\x01", "00000000  00 01                                             |..|\n"},
		{("x" + long)[:maxPreview], "x" + long[:maxPreview-2]}, {strings.Repeat("\n", 300), strings.Repeat("\n", maxLines-1)},
	} {
		if got := textOf([]byte(test[0])); got != test[1] {
			t.Errorf("%.20q: got %d bytes %.80q", test[0], len(got), got)
		}
	}
	if n := len(textOf(bytes.Repeat([]byte{'\t'}, maxPreview))); n > 2*maxPreview {
		t.Error("longer than there is room for", n)
	}
}
