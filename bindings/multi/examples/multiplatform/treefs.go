package main

import (
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

// treeFS is a filesystem of files that are known by their paths alone, as browsers tell those of a
// directory that the user chose. Directories are those in the paths. Make it with newTreeFS.
type treeFS struct {
	files []treeFile // Sorted by path, so those of a directory are together.
}

type treeFile struct {
	path    string
	size    int64
	mod     time.Time
	content io.ReaderAt
}

// newTreeFS returns a filesystem that keeps files. It leaves out those whose paths are invalid.
func newTreeFS(files []treeFile) *treeFS {
	files = slices.DeleteFunc(files, func(f treeFile) bool { return !fs.ValidPath(f.path) || f.path == "." })
	slices.SortFunc(files, func(a, b treeFile) int { return strings.Compare(a.path, b.path) })
	return &treeFS{files: files}
}

// search returns the index of the first file whose path is not before s.
func (t *treeFS) search(s string) int {
	i, _ := slices.BinarySearchFunc(t.files, s, func(f treeFile, s string) int { return strings.Compare(f.path, s) })
	return i
}

// Open implements [fs.FS]. Files are [io.ReaderAt] and [io.Seeker].
func (t *treeFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	i := t.search(name)
	if i < len(t.files) && t.files[i].path == name {
		f := &t.files[i]
		return &openFile{SectionReader: io.NewSectionReader(f.content, 0, f.size), info: f.info()}, nil
	}
	d := &openDir{t: t, prefix: name + "/", info: treeInfo{name: path.Base(name), mode: fs.ModeDir | 0o555}}
	if name == "." {
		d.prefix = ""
	}
	d.at = t.search(d.prefix)
	if name != "." && (d.at == len(t.files) || !strings.HasPrefix(t.files[d.at].path, d.prefix)) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return d, nil
}

func (f *treeFile) info() treeInfo {
	return treeInfo{name: path.Base(f.path), size: f.size, mode: 0o444, mod: f.mod}
}

// treeInfo implements [fs.FileInfo] and [fs.DirEntry].
type treeInfo struct {
	name string
	size int64
	mode fs.FileMode
	mod  time.Time
}

func (i treeInfo) Name() string               { return i.name }
func (i treeInfo) Size() int64                { return i.size }
func (i treeInfo) Mode() fs.FileMode          { return i.mode }
func (i treeInfo) Type() fs.FileMode          { return i.mode.Type() }
func (i treeInfo) ModTime() time.Time         { return i.mod }
func (i treeInfo) IsDir() bool                { return i.mode.IsDir() }
func (i treeInfo) Sys() any                   { return nil }
func (i treeInfo) Info() (fs.FileInfo, error) { return i, nil }
func (i treeInfo) String() string             { return fs.FormatDirEntry(i) }

type openFile struct {
	*io.SectionReader
	info treeInfo
}

func (f *openFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *openFile) Close() error               { return nil }

type openDir struct {
	t      *treeFS
	prefix string // Of the paths of what it has.
	at     int    // Index of the next file.
	info   treeInfo
}

func (d *openDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *openDir) Close() error               { return nil }
func (d *openDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.info.name, Err: errors.New("is a directory")}
}

// ReadDir implements [fs.ReadDirFile].
func (d *openDir) ReadDir(n int) (list []fs.DirEntry, err error) {
	for n <= 0 || len(list) < n {
		if d.at == len(d.t.files) || !strings.HasPrefix(d.t.files[d.at].path, d.prefix) {
			if n > 0 && len(list) == 0 {
				return nil, io.EOF
			}
			break
		}
		f := &d.t.files[d.at]
		name, _, isDir := strings.Cut(f.path[len(d.prefix):], "/")
		if isDir {
			list = append(list, treeInfo{name: name, mode: fs.ModeDir | 0o555})
			d.at = d.t.search(d.prefix + name + "0") // What follows '/', so after all it has.
		} else {
			list = append(list, f.info())
			d.at++
		}
	}
	return list, nil
}
