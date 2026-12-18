package kui2go

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/soypat/kui"
)

var _ kui.DirLister = (*FSLister)(nil)

var errFSNotDir = errors.New("not a directory")

// FSListerConfig configures an [FSLister].
type FSListerConfig struct {
	// FS is the filesystem listed, i.e. os.DirFS(root), an embed.FS or a testing/fstest.MapFS.
	FS fs.FS
	// Batch is the number of entries read from FS at once. Defaults to 32.
	Batch int
}

// FSLister is a [kui.DirLister] over an [fs.FS]. Paths map to FS names by dropping their
// leading '/': "/" is ".". Names starting with '.' are hidden. Symbolic links are followed to
// describe their targets when FS supports them, as [os.DirFS] does.
//
// FSLister allocates: io/fs returns entries as interfaces and takes and returns names as
// strings. It is meant for hosts where that is acceptable, i.e. desktops, and as a reference
// implementation; microcontroller filesystems have adapters that do not allocate.
type FSLister struct {
	fsys  fs.FS
	batch int
	dir   fs.ReadDirFile
	name  string        // FS name of the open directory.
	ents  []fs.DirEntry // Entries read from dir.
	pos   int           // Next entry in ents.
	err   error         // Error of the last ReadDir, returned once ents is consumed: io.EOF at the end.
}

// Configure sets the filesystem listed, closing the open directory.
func (l *FSLister) Configure(cfg FSListerConfig) error {
	if cfg.FS == nil {
		return kui.ErrInvalidConfig
	}
	l.CloseDir()
	l.fsys, l.batch = cfg.FS, cfg.Batch
	if l.batch <= 0 {
		l.batch = 32
	}
	return nil
}

// FSName returns the name in a [fs.FS] of the path of a [kui.DirLister]: path without its leading '/',
// or "." for "/".
func FSName(path []byte) string {
	if len(path) <= 1 {
		return "."
	}
	return string(path[1:])
}

// OpenDir implements [kui.DirLister].
func (l *FSLister) OpenDir(path []byte) error {
	l.CloseDir()
	if l.fsys == nil {
		return kui.ErrInvalidConfig
	}
	name := FSName(path)
	f, err := l.fsys.Open(name)
	if err != nil {
		return err
	}
	dir, ok := f.(fs.ReadDirFile)
	info, err := f.Stat()
	if err == nil && (!ok || !info.IsDir()) {
		err = &fs.PathError{Op: "opendir", Path: name, Err: errFSNotDir}
	}
	if err != nil {
		f.Close()
		return err
	}
	l.dir, l.name, l.ents, l.pos, l.err = dir, name, l.ents[:0], 0, nil
	return nil
}

// CloseDir implements [kui.DirLister].
func (l *FSLister) CloseDir() error {
	if l.dir == nil {
		return nil
	}
	err := l.dir.Close()
	clear(l.ents) // Release the entries to the garbage collector.
	l.dir, l.ents, l.pos, l.err = nil, l.ents[:0], 0, nil
	return err
}

// fill reads entries if all read ones were consumed. It returns io.EOF at the end of the directory.
func (l *FSLister) fill() error {
	for l.pos >= len(l.ents) {
		if l.dir == nil {
			return fs.ErrClosed
		} else if l.err != nil {
			return l.err
		}
		l.ents, l.err = l.dir.ReadDir(l.batch)
		l.pos = 0
	}
	return nil
}

// ReadEntries implements [kui.DirLister]. An error reading the directory after some entries
// were read is returned by the next call.
func (l *FSLister) ReadEntries(dst []kui.DirEntry, namesArena []byte, maxNameBeforeTrim int) (int, error) {
	n, used := 0, 0
	for n < len(dst) {
		if err := l.fill(); err != nil {
			if n > 0 {
				break // l.err is kept: fill returns it again.
			}
			return 0, err
		}
		de := l.ents[l.pos]
		nm := de.Name()
		k := len(nm)
		if maxNameBeforeTrim > 0 && k > maxNameBeforeTrim {
			k = maxNameBeforeTrim
		}
		fits := k <= len(namesArena)-used
		if !fits && n > 0 {
			break
		}
		e := l.entryOf(de, nm)
		e.Name = kui.Span{Start: uint32(used), Len: uint32(k)}
		if k < len(nm) {
			e.Flags |= kui.EntryTrimmed
		}
		if !fits {
			dst[0] = e
			return 0, kui.ErrShortBuffer
		}
		used += copy(namesArena[used:], nm[:k])
		dst[n] = e
		n++
		l.pos++
	}
	return n, nil
}

// entryOf describes directory entry de named nm, following it if it is a symbolic link. An
// entry whose information cannot be read, i.e. removed since the directory was read, is
// described by its type alone.
func (l *FSLister) entryOf(de fs.DirEntry, nm string) kui.DirEntry {
	var info fs.FileInfo
	var err error
	var e kui.DirEntry
	if de.Type()&fs.ModeSymlink != 0 {
		e.Flags = kui.EntrySymlink
		info, err = fs.Stat(l.fsys, l.join(nm))
	} else {
		info, err = de.Info()
	}
	if err == nil {
		e = entryOfInfo(info, e.Flags)
	} else if e.Flags == 0 {
		e.Flags = EntryFlagsOf(de.Type())
	}
	if strings.HasPrefix(nm, ".") {
		e.Flags |= kui.EntryHidden
	}
	return e
}

func (l *FSLister) join(nm string) string {
	if l.name == "." {
		return nm
	}
	return l.name + "/" + nm
}

func entryOfInfo(info fs.FileInfo, flags kui.EntryFlags) kui.DirEntry {
	e := kui.DirEntry{Size: info.Size(), Flags: flags | EntryFlagsOf(info.Mode())}
	if t := info.ModTime(); !t.IsZero() {
		e.ModTime = t.UnixNano()
	}
	return e
}

// SkipEntries implements [kui.DirLister].
func (l *FSLister) SkipEntries(n int) (int, error) {
	skipped := 0
	for skipped < n {
		if err := l.fill(); err != nil {
			return skipped, err
		}
		k := min(n-skipped, len(l.ents)-l.pos)
		l.pos += k
		skipped += k
	}
	return skipped, nil
}

// Stat implements [kui.DirLister].
func (l *FSLister) Stat(path []byte, e *kui.DirEntry) error {
	if l.fsys == nil {
		return kui.ErrInvalidConfig
	}
	name := FSName(path)
	info, err := fs.Lstat(l.fsys, name)
	if err != nil {
		return err
	}
	var flags kui.EntryFlags
	if info.Mode()&fs.ModeSymlink != 0 {
		flags = kui.EntrySymlink
		if info, err = fs.Stat(l.fsys, name); err != nil {
			*e = kui.DirEntry{Flags: flags} // Broken link.
			return nil
		}
	}
	*e = entryOfInfo(info, flags)
	if base := name[strings.LastIndexByte(name, '/')+1:]; strings.HasPrefix(base, ".") && base != "." {
		e.Flags |= kui.EntryHidden
	}
	return nil
}

// EntryFlagsOf returns the entry flags of file mode m: its type and whether it is read only,
// i.e. for [kui.DirLister] implementations over filesystems describing files with [fs.FileMode].
// A symbolic link has [kui.EntrySymlink] alone: the flags of its target are those of the mode
// the link resolves to.
func EntryFlagsOf(m fs.FileMode) kui.EntryFlags {
	var f kui.EntryFlags
	switch {
	case m&fs.ModeSymlink != 0:
		return kui.EntrySymlink
	case m.IsDir():
		f = kui.EntryDir
	case m&(fs.ModeDevice|fs.ModeCharDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeIrregular) != 0:
		f = kui.EntryIrregular
	}
	if perm := m.Perm(); perm != 0 && perm&0o222 == 0 {
		f |= kui.EntryReadOnly
	}
	return f
}
