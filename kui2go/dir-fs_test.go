package kui2go

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/soypat/kui"
)

var testModTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testMapFS() fstest.MapFS {
	return fstest.MapFS{
		"a.txt":               {Data: []byte("0123456789"), ModTime: testModTime, Mode: 0o644},
		"B.txt":               {Data: make([]byte, 20), Mode: 0o444},
		".hidden":             {Data: []byte("x")},
		"Docs/report.pdf":     {Data: make([]byte, 100)},
		"Docs/sub/deep.txt":   {Data: []byte("abc")},
		"zeta":                {Mode: fs.ModeDir | 0o755},
		"long-name-12345.txt": {},
	}
}

func newFSLister(t testing.TB, fsys fs.FS) *FSLister {
	t.Helper()
	l := new(FSLister)
	if err := l.Configure(FSListerConfig{FS: fsys, Batch: 2}); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestFSListerContract(t *testing.T) {
	l := newFSLister(t, testMapFS())
	if err := l.OpenDir([]byte("/missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("open missing: %v", err)
	} else if err = l.OpenDir([]byte("/a.txt")); err == nil {
		t.Fatal("opened file as directory")
	}
	// MapFS lists names sorted and synthesizes directories missing from the map with mode 0555.
	checkDirLister(t, l, "/", []memFile{
		{"/.hidden", kui.DirEntry{Size: 1, Flags: kui.EntryHidden}},
		{"/B.txt", kui.DirEntry{Size: 20, Flags: kui.EntryReadOnly}},
		{"/Docs", kui.DirEntry{Flags: kui.EntryDir | kui.EntryReadOnly}},
		{"/a.txt", kui.DirEntry{Size: 10, ModTime: testModTime.UnixNano()}},
		{"/long-name-12345.txt", kui.DirEntry{}},
		{"/zeta", kui.DirEntry{Flags: kui.EntryDir}},
	})
	checkDirLister(t, l, "/Docs", []memFile{
		{"/Docs/report.pdf", kui.DirEntry{Size: 100}},
		{"/Docs/sub", kui.DirEntry{Flags: kui.EntryDir | kui.EntryReadOnly}},
	})

	var e kui.DirEntry
	stats := []struct {
		path  string
		flags kui.EntryFlags
		size  int64
	}{
		// MapFS synthesizes directories missing from the map with mode 0555.
		{"/", kui.EntryDir | kui.EntryReadOnly, 0},
		{"/Docs", kui.EntryDir | kui.EntryReadOnly, 0},
		{"/zeta", kui.EntryDir, 0},
		{"/B.txt", kui.EntryReadOnly, 20},
		{"/Docs/sub/deep.txt", 0, 3},
		{"/.hidden", kui.EntryHidden, 1},
	}
	for _, tc := range stats {
		e.Name = kui.Span{Start: 1, Len: 2}
		if err := l.Stat([]byte(tc.path), &e); err != nil || e.Flags != tc.flags || !e.IsDir() && e.Size != tc.size || e.Name != (kui.Span{}) {
			t.Errorf("stat %q: %+v %v", tc.path, e, err)
		}
	}
	if err := l.Stat([]byte("/missing"), &e); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat missing: %v", err)
	}
}

func TestFSListerListing(t *testing.T) {
	d := newFSLister(t, testMapFS())
	l := newTestListing(t, DirListingConfig{})
	l.SetPath("/Docs/sub/deep.txt")
	if err, _, _ := pollAll(t, l, d, 3); err != nil {
		t.Fatal(err)
	}
	if string(l.Path()) != "/Docs/sub" || selectedName(l) != "deep.txt" {
		t.Fatalf("go to file: %q selected %q", l.Path(), selectedName(l))
	}
	l.SetPath("/")
	pollAll(t, l, d, 3)
	if got, want := names(l), "Docs zeta a.txt B.txt long-name-12345.txt"; got != want {
		t.Fatalf("root: %q, want %q", got, want)
	}
}

func TestFSListerSymlinks(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Skip("cannot create test files:", err)
		}
	}
	must(os.Mkdir(filepath.Join(dir, "d"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "f"), make([]byte, 7), 0o644))
	must(os.Symlink("d", filepath.Join(dir, "ld")))
	must(os.Symlink("f", filepath.Join(dir, "lf")))
	must(os.Symlink("nowhere", filepath.Join(dir, "broken")))
	d := newFSLister(t, os.DirFS(dir))
	tests := []struct {
		path  string
		flags kui.EntryFlags
		size  int64
	}{
		{"/ld", kui.EntryDir | kui.EntrySymlink, -1},
		{"/lf", kui.EntrySymlink, 7},
		{"/broken", kui.EntrySymlink, 0},
	}
	l := newTestListing(t, DirListingConfig{})
	l.SetPath("/")
	pollAll(t, l, d, 64)
	for _, tc := range tests {
		var e kui.DirEntry
		if err := d.Stat([]byte(tc.path), &e); err != nil || e.Flags != tc.flags || tc.size >= 0 && e.Size != tc.size {
			t.Errorf("stat %q: %+v %v", tc.path, e, err)
		}
		e, _ = l.Entry(find(t, l, tc.path[1:]))
		if e.Flags != tc.flags || tc.size >= 0 && e.Size != tc.size {
			t.Errorf("entry %q: %+v", tc.path, e)
		}
	}
	// Links to directories can be navigated into.
	l.Enter(find(t, l, "ld"))
	if err, _, _ := pollAll(t, l, d, 64); err != nil || string(l.Path()) != "/ld" {
		t.Fatalf("enter link: %q %v", l.Path(), err)
	}
}

func TestFSName(t *testing.T) {
	for _, test := range [][2]string{{"/", "."}, {"", "."}, {"/a", "a"}, {"/Docs/sub", "Docs/sub"}} {
		if got := FSName([]byte(test[0])); got != test[1] || !fs.ValidPath(got) {
			t.Errorf("%q: got %q, want %q", test[0], got, test[1])
		}
	}
}
