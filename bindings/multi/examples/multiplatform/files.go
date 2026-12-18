package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync/atomic"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
)

var _ kui.DirLister = (*Files)(nil)

// Files is a [fs.FS] for the loop of the UI, which cannot wait for one that may be slow, i.e. that of a
// server. Methods begin what they do in a goroutine and return [kui.ErrWouldBlock] while it runs.
// [Platform.Wait] returns after it, for the program to call the method again with the same arguments.
//
// It is the [kui.DirLister] of a [kuiscene.FileBrowser]. Call Mount first. If the filesystem has a
// method WithContext(context.Context) fs.FS, it is told with it when nobody wants what it does.
type Files struct {
	kui2go.AsyncLister
	p       *Platform
	fsys    fs.FS
	unmount context.CancelFunc // Ends what goes on in fsys.
	read    task[[]byte]
}

// maxListers is the most goroutines that list directories of a filesystem, those that wait for what the
// user left behind included.
const maxListers = 4

// Mount makes f be about fsys. What was going on in the filesystem of before is dropped.
func (f *Files) Mount(p *Platform, fsys fs.FS) error {
	if f.unmount != nil {
		f.unmount()
		f.read.drop()
	}
	var ctx context.Context
	ctx, f.unmount = context.WithCancel(p.ctx)
	f.p, f.fsys = p, fsys
	listers := make([]kui.DirLister, maxListers)
	for i := range listers {
		l := &fsLister{ctx: ctx, fsys: fsys}
		if err := l.renew(); err != nil {
			return err
		}
		listers[i] = l
	}
	return f.AsyncLister.Configure(p.Go, listers, kui2go.AsyncListerConfig{MaxPath: maxPath})
}

// fsLister lists a filesystem, which it tells with a context to end early.
type fsLister struct {
	kui2go.FSLister
	fsys   fs.FS
	ctx    context.Context    // While it is mounted.
	cancel context.CancelFunc // Of what is done until CloseDir.
}

var _ kui2go.DirCanceler = (*fsLister)(nil)

func (l *fsLister) renew() error {
	ctx, cancel := context.WithCancel(l.ctx)
	l.cancel = cancel
	return l.Configure(kui2go.FSListerConfig{FS: withContext(ctx, l.fsys)})
}

// Cancel implements [kui2go.DirCanceler].
func (l *fsLister) Cancel() { l.cancel() }

// CloseDir implements [kui.DirLister].
func (l *fsLister) CloseDir() error {
	err := l.FSLister.CloseDir()
	l.cancel()
	return errors.Join(err, l.renew())
}

// ReadAt reads the file at path, as those of DirLister, from byte off on. If it returns fewer bytes than
// those of dst the error is [io.EOF].
func (f *Files) ReadAt(path, dst []byte, off int64) (n int, err error) {
	key := fmt.Sprint(len(dst), off, string(path))
	if !f.read.is(key) {
		fsys, name, size := f.fsys, kui2go.FSName(path), len(dst)
		f.read.start(f.p, key, func(ctx context.Context) ([]byte, error) {
			return readAt(withContext(ctx, fsys), name, make([]byte, size), off)
		})
	}
	b, err := f.read.result()
	return copy(dst, b), err
}

func withContext(ctx context.Context, fsys fs.FS) fs.FS {
	if f, ok := fsys.(interface {
		WithContext(context.Context) fs.FS
	}); ok {
		return f.WithContext(ctx)
	}
	return fsys
}

func readAt(fsys fs.FS, name string, b []byte, off int64) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var n int
	if r, ok := f.(io.ReaderAt); ok {
		n, err = r.ReadAt(b, off)
	} else {
		if s, ok := f.(io.Seeker); ok {
			_, err = s.Seek(off, io.SeekStart)
		} else {
			_, err = io.CopyN(io.Discard, f, off)
		}
		if err == nil {
			n, err = io.ReadFull(f, b)
		}
		if err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
	}
	if err == io.EOF && n == len(b) {
		err = nil
	}
	return b[:n], err
}

// readFile returns the content of a file of at most limit bytes.
func readFile(fsys fs.FS, name string, limit int) ([]byte, error) {
	if f, ok := fsys.(interface {
		ReadFileLimit(name string, limit int) ([]byte, error)
	}); ok {
		return f.ReadFileLimit(name, limit)
	}
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err == nil && len(b) > limit {
		err = errors.New("file too large")
	}
	return b, err
}

// task is something that a goroutine does, one at a time, for a loop that cannot wait for it. The loop
// calls its methods.
type task[T any] struct {
	run    *run[T] // Nil if there is none.
	cancel context.CancelFunc
}

// run is the part of a task that its goroutine has too, until done.
type run[T any] struct {
	key  string
	done atomic.Bool
	v    T
	err  error
}

// is reports whether what key tells was started, and its result not yet taken.
func (t *task[T]) is(key string) bool { return t.run != nil && t.run.key == key }

// start drops what t was doing and calls f in a goroutine.
func (t *task[T]) start(p *Platform, key string, f func(context.Context) (T, error)) {
	t.drop()
	r := &run[T]{key: key}
	var ctx context.Context
	ctx, t.cancel = context.WithCancel(p.ctx)
	t.run = r
	p.Go(func() {
		r.v, r.err = f(ctx)
		r.done.Store(true)
	})
}

// result takes the result, once. The error is [kui.ErrWouldBlock] until there is one.
func (t *task[T]) result() (v T, err error) {
	r := t.run
	if !r.done.Load() {
		return v, kui.ErrWouldBlock
	}
	t.drop()
	return r.v, r.err
}

// drop ends what t does, if anything. Nobody gets its result.
func (t *task[T]) drop() {
	if t.run != nil {
		t.cancel()
		*t = task[T]{}
	}
}
