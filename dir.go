package kui

// DirLister lists one directory at a time for file browsers. It is the filesystem a file
// browser navigates: reading files is up to the application.
//
// Paths are absolute, '/'-separated and cleaned: "/" is the root of the lister's namespace. A
// lister may serve a single volume or present several as directories at "/", i.e. "/C:" or
// "/sd". Implementations must not retain path after a call returns.
//
// Names are opaque bytes that round-trip exactly through OpenDir and Stat: implementations do
// not transcode them, so a name that is not valid UTF-8 can still be opened. Names should be
// UTF-8 and never contain '/' or NUL; implementations over UTF-16 systems should encode
// unpaired surrogates as WTF-8 to keep names lossless. Entries "." and ".." are never returned.
// Entry order is the implementation's, possibly set by its configuration.
//
// Any method may return [ErrWouldBlock] when it cannot complete without blocking: call it again
// later with the same arguments. Implementations that return it must offer a way to tell the
// host when to call again, i.e. a notification callback.
//
// DirLister methods are not safe for concurrent use: implementations need no synchronization.
type DirLister interface {
	// OpenDir starts listing the directory at path, ending any listing in progress.
	OpenDir(path []byte) error
	// ReadEntries reads up to len(dst) entries of the open directory into dst and packs their
	// names in order from namesArena[0]: dst[i].Name.Bytes(namesArena) is the name of entry i,
	// so the bytes used end at dst[n-1].Name.End(). A name longer than maxNameBeforeTrim bytes
	// is trimmed to its first maxNameBeforeTrim bytes and its entry flagged [EntryTrimmed]; 0
	// trims none.
	//
	// It returns n > 0 entries and a nil error, or 0 and an error, never both: io.EOF after the
	// last entry, [ErrWouldBlock], an I/O error, or [ErrShortBuffer] if the name of the next entry,
	// trimmed, does not fit namesArena. ErrShortBuffer does not advance: dst[0] describes the
	// entry, its Name.Len being the length needed, the next call returns it again, and
	// SkipEntries(1) drops it. Implementations failing after reading some entries return those and
	// keep the error for the next call. An empty dst reads nothing and returns 0 and a nil error.
	ReadEntries(dst []DirEntry, namesArena []byte, maxNameBeforeTrim int) (n int, err error)
	// SkipEntries advances past up to n entries of the open directory without reading them and
	// returns the number skipped. Fewer than n skipped along with io.EOF means the listing ended.
	SkipEntries(n int) (skipped int, err error)
	// CloseDir ends the listing in progress, if any.
	CloseDir() error
	// Stat describes the file or directory at path without affecting the open listing, leaving
	// e.Name empty. A missing path returns an error matching io/fs.ErrNotExist.
	Stat(path []byte, e *DirEntry) error
}

// DirEntry describes a file or directory. Its name is held by the names arena passed along with
// it, located by Name, so entries are plain values without pointers.
//
// For symbolic links Size, ModTime and the EntryDir and EntryIrregular flags describe the
// link's target, so a link to a directory can be navigated into. A broken link has only
// [EntrySymlink] set and zero Size and ModTime.
type DirEntry struct {
	Size    int64      // Size in bytes. Meaningless for directories.
	ModTime int64      // Modification time in Unix nanoseconds, zero if unknown.
	Name    Span       // Name in the names arena passed along with the entry: Name.Bytes(arena).
	Flags   EntryFlags // Type and attributes.
}

// IsDir reports whether e is a directory, or a link to one.
func (e *DirEntry) IsDir() bool { return e.Flags&EntryDir != 0 }

// EntryFlags hold the type and attributes of a [DirEntry].
type EntryFlags uint8

const (
	// EntryDir marks directories and links to them: entries that can be navigated into.
	EntryDir EntryFlags = 1 << iota
	// EntrySymlink marks symbolic links. It is only a marker: the other flags describe the target.
	EntrySymlink
	// EntryHidden marks hidden entries: names starting with '.', or with a hidden attribute.
	EntryHidden
	// EntryReadOnly marks entries that cannot be written.
	EntryReadOnly
	// EntryIrregular marks special files: devices, named pipes, sockets and the like.
	EntryIrregular
	// EntryTrimmed marks entries whose name was longer than the maxNameBeforeTrim passed to
	// [DirLister.ReadEntries]: Name holds its first maxNameBeforeTrim bytes, possibly ending in an
	// incomplete UTF-8 sequence. The entry can be displayed but not opened.
	EntryTrimmed
)

// HasAny reports whether any of the flags in query are set.
func (f EntryFlags) HasAny(query EntryFlags) bool { return f&query != 0 }
