//go:build !js

package remotefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// share returns fsys as it is at the other side of a server, and counts requests.
func share(t *testing.T, fsys fs.FS) (f *FS, requests *int) {
	requests = new(int)
	mux := http.NewServeMux()
	h := http.StripPrefix("/files", Handler(fsys))
	mux.HandleFunc("/files/", func(w http.ResponseWriter, r *http.Request) { *requests++; h.ServeHTTP(w, r) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New(getter(srv.URL), "/files/"), requests
}

func getter(server string) Get {
	return func(ctx context.Context, path string, off int64, dst []byte, limit int) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", server+path, nil)
		if err != nil {
			return 0, dst, err
		}
		if off >= 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(limit)-1))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, dst, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		if err == nil && len(b) > limit {
			b, err = b[:limit], io.ErrShortBuffer
		}
		return resp.StatusCode, append(dst, b...), err
	}
}

func TestFS(t *testing.T) {
	mod := time.Unix(1700000000, 123456789)
	fsys := fstest.MapFS{
		"a.txt":                 {Data: []byte("hello"), ModTime: mod},
		"empty":                 {ModTime: mod},
		"dir/b%20c d?e=f&g#h":   {Data: []byte("escaped")},
		"dir/ñ日\x01\n":          {Data: []byte("name")},
		"dir/sub/deep/file.bin": {Data: bytes.Repeat([]byte("0123456789"), 10)},
		"nothing":               {Mode: fs.ModeDir},
	}
	f, _ := share(t, fsys)
	if err := fstest.TestFS(f, "a.txt", "empty", "dir/b%20c d?e=f&g#h", "dir/ñ日\x01\n", "dir/sub/deep/file.bin", "nothing"); err != nil {
		t.Fatal(err)
	}
	if i, err := f.Stat("a.txt"); err != nil || i.Size() != 5 || !i.ModTime().Equal(mod) || i.Name() != "a.txt" {
		t.Error("got", i, err)
	}
	if i, err := f.Stat("."); err != nil || !i.IsDir() || i.Name() != "." {
		t.Error("got", i, err)
	}
	if _, err := f.Open("none"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("got", err)
	}
	if b, err := f.ReadFileLimit("a.txt", 4); err == nil {
		t.Error("read more than the limit", b)
	}
}

// TestPages checks that a directory that takes many requests is listed whole, whatever is read at once.
func TestPages(t *testing.T) {
	const files = 2000
	fsys := make(fstest.MapFS)
	for i := range files {
		fsys[fmt.Sprintf("many/%04d-%s", i, strings.Repeat("x", i%200))] = &fstest.MapFile{Data: []byte{1}}
	}
	want, err := fs.ReadDir(fsys, "many")
	if err != nil {
		t.Fatal(err)
	}
	f, requests := share(t, fsys)
	for _, n := range []int{-1, 1, 64, files + 1} {
		*requests = 0
		dir, err := f.Open("many")
		if err != nil {
			t.Fatal(err)
		}
		var got []fs.DirEntry
		for err == nil {
			var list []fs.DirEntry
			list, err = dir.(fs.ReadDirFile).ReadDir(n)
			if got = append(got, list...); n <= 0 {
				break
			}
		}
		if n > 0 && err != io.EOF || len(got) != files || *requests < 3 || *requests > 6 { // Lists grow.
			t.Fatal(n, "got", len(got), err, "in requests", *requests)
		}
		for i := range got {
			if got[i].Name() != want[i].Name() {
				t.Fatal("got", got[i].Name(), "want", want[i].Name())
			}
		}
	}
}

// TestParts checks that reading a part of a file asks for that part only.
func TestParts(t *testing.T) {
	data := make([]byte, 1<<20)
	for i := range data {
		data[i] = byte(i >> 4)
	}
	f, requests := share(t, fstest.MapFS{"big": {Data: data}})
	file, err := f.Open("big")
	if err != nil {
		t.Fatal(err)
	}
	*requests = 0
	b := make([]byte, 100)
	if n, err := file.(io.ReaderAt).ReadAt(b, 1<<19); n != 100 || err != nil || !bytes.Equal(b, data[1<<19:][:100]) || *requests != 1 {
		t.Error("got", n, err, "in requests", *requests)
	}
	if n, err := file.(io.ReaderAt).ReadAt(b, 1<<20-10); n != 10 || err != io.EOF {
		t.Error("at the end, got", n, err)
	}
	if n := testing.AllocsPerRun(1, func() { file.(io.ReaderAt).ReadAt(b, 1<<20) }); n != 0 || *requests != 2 {
		t.Error("asks for what is past the end")
	}
}

func TestDirectory(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret")
	if err := errors.Join(os.WriteFile(secret, []byte("x"), 0o600), os.WriteFile(filepath.Join(dir, "page.html"), []byte("<script>"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "out")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink("page.html", filepath.Join(dir, "in")); err != nil {
		t.Skip(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, _ := share(t, root.FS())
	if _, err := f.ReadFile("out"); !errors.Is(err, fs.ErrPermission) {
		t.Error("a link leaves the directory:", err)
	}
	if b, err := f.ReadFile("in"); err != nil || string(b) != "<script>" {
		t.Error("a link inside does not work", b, err)
	}
	for _, path := range []string{"/../secret", "/%2e%2e/secret", "/..%2fsecret", "/a/../../secret", "/%00", "//etc/passwd"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		if Handler(root.FS()).ServeHTTP(w, r); w.Code != 404 {
			t.Errorf("%s: got %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	Handler(root.FS()).ServeHTTP(w, httptest.NewRequest("GET", "/page.html", nil))
	if h := w.Header(); h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("a file would be a page of the server:", h)
	}
}

// TestServerLies checks that a list that is no good ends with an error, whatever the server sends.
func TestServerLies(t *testing.T) {
	dir := "2147483648 0 0 d\n" // fs.ModeDir.
	for _, list := range []string{"", "\n", "x", "420 1 0 a\n420 1 0 a\n", "420 1 0 b\n420 1 0 a\n", "420 -1 0 a\nend\n", "420 1 0 ..\nend\n",
		"420 1 0 a%2fb\nend\n", "420 1 0 %zz\nend\n", "420 1 0 .\nend\n", "420 1 0\nend\n", "99999999999 1 0 a\nend\n"} {
		f := New(func(_ context.Context, path string, _ int64, dst []byte, _ int) (int, []byte, error) {
			if strings.HasSuffix(path, "?stat") {
				return 200, append(dst, dir...), nil
			}
			return 200, append(dst, list...), nil
		}, "/")
		if entries, err := fs.ReadDir(f, "."); err == nil {
			t.Errorf("%q: got %v", list, entries)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("420 1 0 a")
	f.Add("2147483648 0 1700000000123456789 %C3%B1")
	f.Fuzz(func(t *testing.T, line string) {
		i, err := parse(line)
		if err != nil {
			return
		}
		j, err := parse(strings.TrimSuffix(string(appendLine(nil, i, i.Name())), "\n"))
		if err != nil || *i != *j {
			t.Errorf("%q: got %+v and then %+v %v", line, i, j, err)
		}
	})
}
