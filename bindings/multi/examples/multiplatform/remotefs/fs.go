// Package remotefs shares a filesystem over HTTP: [Handler] serves any [fs.FS] and [FS] is the same
// filesystem elsewhere, i.e. in a browser. It is read only.
//
// Requests are GET of the path of a file or directory, with one of these queries:
//   - None, for the content of a file. The header Range asks for a part.
//   - ?stat describes the file or directory with a line.
//   - ?list=N&after=NAME lists a directory, sorted by name, with a line for each entry after NAME, in N
//     bytes at most. A last line "end" tells that there are no more.
//
// Lines have the mode as in [fs.FileMode], the size in bytes, the time of modification in nanoseconds
// since 1970, zero if unknown, and the name escaped as in an URL.
package remotefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// Bytes of the first list asked for, some 500 entries, and at most of the next ones, each twice as long:
	// the server reads all of the directory for each.
	firstPage = 32 << 10
	lastPage  = 256 << 10
	minPage   = 4 << 10 // Of lists served. Has any entry: names are of up to 255 bytes, 3 times that escaped.
	endLine   = "end"
)

var (
	errFormat = errors.New("invalid answer from the server")
	errDir    = errors.New("is a directory")
	errNotDir = errors.New("not a directory")
)

// Get makes a GET request of path, escaped and with its query, and returns the status of the response
// and dst with the body appended. It asks for limit bytes from offset off on, or for all if off is
// negative. If there are more than limit it returns an error and the first limit. It may block, until
// ctx ends at most.
type Get func(ctx context.Context, path string, off int64, dst []byte, limit int) (status int, body []byte, err error)

// FS is a filesystem that a [Handler] serves. It is safe for concurrent use if its Get is. Its methods
// and those of its files block while the server answers.
type FS struct {
	get  Get
	base string
	ctx  context.Context
}

var (
	_ fs.StatFS     = (*FS)(nil)
	_ fs.ReadFileFS = (*FS)(nil)
)

// New returns the filesystem served at path, i.e. "/files".
func New(get Get, path string) *FS {
	return &FS{get: get, base: strings.TrimRight(path, "/"), ctx: context.Background()}
}

// WithContext returns f with requests that end with ctx.
func (f *FS) WithContext(ctx context.Context) fs.FS {
	return &FS{get: f.get, base: f.base, ctx: ctx}
}

func (f *FS) request(op, name, query string, off int64, dst []byte, limit int) ([]byte, error) {
	if !fs.ValidPath(name) {
		return dst, &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	var b strings.Builder
	b.WriteString(f.base)
	b.WriteByte('/')
	if name != "." {
		for i, part := range strings.Split(name, "/") {
			if i > 0 {
				b.WriteByte('/')
			}
			b.WriteString(url.PathEscape(part))
		}
	}
	b.WriteString(query)
	status, body, err := f.get(f.ctx, b.String(), off, dst, limit)
	switch {
	case status == 404:
		err = fs.ErrNotExist
	case status == 401 || status == 403:
		err = fs.ErrPermission
	case status != 0 && status != 200 && status != 206:
		err = fmt.Errorf("HTTP %d", status)
	case err == nil && off > 0 && status != 206:
		err = errors.New("the server does not send parts of files")
	}
	if err != nil {
		return dst, &fs.PathError{Op: op, Path: name, Err: err}
	}
	return body, nil
}

// Stat implements [fs.StatFS].
func (f *FS) Stat(name string) (fs.FileInfo, error) {
	b, err := f.request("stat", name, "?stat", -1, nil, minPage)
	if err != nil {
		return nil, err
	}
	i, err := parse(strings.TrimSuffix(string(b), "\n"))
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	i.name = path.Base(name)
	return i, nil
}

// Open implements [fs.FS]. Files are [io.ReaderAt] and [io.Seeker]. Each read is a request.
func (f *FS) Open(name string) (fs.File, error) {
	i, err := f.Stat(name)
	if err != nil {
		err.(*fs.PathError).Op = "open"
		return nil, err
	}
	return &file{fs: f, name: name, info: i.(*info)}, nil
}

// ReadFile implements [fs.ReadFileFS], with a limit of 1 GB.
func (f *FS) ReadFile(name string) ([]byte, error) { return f.ReadFileLimit(name, 1<<30) }

// ReadFileLimit reads a file of at most limit bytes with a single request, which asks for nothing that
// is of this package: servers of other files serve.
func (f *FS) ReadFileLimit(name string, limit int) ([]byte, error) {
	return f.request("read", name, "", -1, nil, limit)
}

// info is a line. It implements [fs.FileInfo] and [fs.DirEntry].
type info struct {
	name string
	size int64
	mode fs.FileMode
	mod  time.Time
}

func (i *info) Name() string               { return i.name }
func (i *info) Size() int64                { return i.size }
func (i *info) Mode() fs.FileMode          { return i.mode }
func (i *info) Type() fs.FileMode          { return i.mode.Type() }
func (i *info) ModTime() time.Time         { return i.mod }
func (i *info) IsDir() bool                { return i.mode.IsDir() }
func (i *info) Sys() any                   { return nil }
func (i *info) Info() (fs.FileInfo, error) { return i, nil }
func (i *info) String() string             { return fs.FormatDirEntry(i) }

func appendLine(b []byte, i fs.FileInfo, name string) []byte {
	b = strconv.AppendUint(b, uint64(i.Mode()), 10)
	b = append(b, ' ')
	b = strconv.AppendInt(b, i.Size(), 10)
	b = append(b, ' ')
	mod := int64(0)
	if t := i.ModTime(); !t.IsZero() {
		mod = t.UnixNano()
	}
	b = strconv.AppendInt(b, mod, 10)
	b = append(b, ' ')
	b = append(b, url.PathEscape(name)...)
	return append(b, '\n')
}

// parse is the opposite of appendLine, without the end of line. What a server sends may be anything.
func parse(line string) (*info, error) {
	mode, line, _ := strings.Cut(line, " ")
	size, line, _ := strings.Cut(line, " ")
	mod, name, _ := strings.Cut(line, " ")
	m, err1 := strconv.ParseUint(mode, 10, 32)
	n, err2 := strconv.ParseInt(size, 10, 64)
	t, err3 := strconv.ParseInt(mod, 10, 64)
	name, err4 := url.PathUnescape(name)
	if err := errors.Join(err1, err2, err3, err4); err != nil || n < 0 || name == "" || name == ".." || strings.Contains(name, "/") {
		return nil, errFormat
	}
	i := &info{name: name, size: n, mode: fs.FileMode(m)}
	if t != 0 {
		i.mod = time.Unix(0, t)
	}
	return i, nil
}

// file is an open file or directory.
type file struct {
	fs     *FS
	name   string
	info   *info
	off    int64
	closed bool

	// Of directories.
	entries []fs.DirEntry // Of the last list, not returned yet.
	last    string        // Name of the last of them.
	page    int           // Size of the last list asked for.
	end     bool          // There are no more.
}

func (f *file) fail(op string, err error) error {
	return &fs.PathError{Op: op, Path: f.name, Err: err}
}

func (f *file) Stat() (fs.FileInfo, error) {
	if f.closed {
		return nil, f.fail("stat", fs.ErrClosed)
	}
	return f.info, nil
}

func (f *file) Close() error {
	if f.closed {
		return f.fail("close", fs.ErrClosed)
	}
	f.closed = true
	return nil
}

func (f *file) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, err := f.ReadAt(p, f.off)
	f.off += int64(n)
	if n > 0 && err == io.EOF {
		err = nil
	}
	return n, err
}

// ReadAt implements [io.ReaderAt].
func (f *file) ReadAt(p []byte, off int64) (int, error) {
	switch {
	case f.closed:
		return 0, f.fail("read", fs.ErrClosed)
	case f.info.IsDir():
		return 0, f.fail("read", errDir)
	case off < 0:
		return 0, f.fail("read", fs.ErrInvalid)
	case off >= f.info.size:
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), f.info.size-off))
	if n == 0 {
		return 0, nil
	}
	b, err := f.fs.request("read", f.name, "", off, p[:0:n], n)
	if err != nil {
		return 0, err
	} else if len(b) < n {
		return len(b), f.fail("read", io.ErrUnexpectedEOF) // It is shorter than when opened.
	} else if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Seek implements [io.Seeker].
func (f *file) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += f.off
	case io.SeekEnd:
		off += f.info.size
	}
	if f.closed {
		return 0, f.fail("seek", fs.ErrClosed)
	} else if off < 0 || whence < io.SeekStart || whence > io.SeekEnd {
		return 0, f.fail("seek", fs.ErrInvalid)
	}
	f.off = off
	return off, nil
}

// ReadDir implements [fs.ReadDirFile].
func (f *file) ReadDir(n int) (list []fs.DirEntry, err error) {
	if f.closed {
		return nil, f.fail("readdir", fs.ErrClosed)
	} else if !f.info.IsDir() {
		return nil, f.fail("readdir", errNotDir)
	}
	for n <= 0 || len(list) == 0 {
		if len(f.entries) == 0 {
			if f.end {
				break
			} else if err = f.list(); err != nil {
				return list, err
			}
			continue
		}
		k := len(f.entries)
		if n > 0 {
			k = min(k, n)
		}
		list = append(list, f.entries[:k]...)
		f.entries = f.entries[k:]
	}
	if n > 0 && len(list) == 0 {
		return nil, io.EOF
	}
	return list, nil
}

// list asks for the entries that follow.
func (f *file) list() error {
	f.page = min(max(2*f.page, firstPage), lastPage)
	query := "?list=" + strconv.Itoa(f.page) + "&after=" + url.QueryEscape(f.last)
	b, err := f.fs.request("readdir", f.name, query, -1, nil, f.page)
	if err != nil {
		return err
	}
	f.entries = f.entries[:0:0] // Those returned are the caller's.
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSuffix(line, "\n")
		if line == endLine {
			f.end = true
			return nil
		}
		i, err := parse(line)
		if err != nil || i.name <= f.last || i.name == "." { // It would never end otherwise.
			return f.fail("readdir", errFormat)
		}
		f.entries, f.last = append(f.entries, i), i.name
	}
	if len(f.entries) == 0 {
		return f.fail("readdir", errFormat)
	}
	return nil
}
