//go:build !js

package remotefs

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Handler serves fsys at the root of URLs: see [http.StripPrefix]. Whoever can make requests can read all
// of fsys. To share a directory use [os.Root.FS], which links cannot leave, and not [os.DirFS].
// Files that are neither regular nor directories, such as devices, are listed but not served.
func Handler(fsys fs.FS) http.Handler { return handler{fsys} }

type handler struct{ fsys fs.FS }

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.Trim(r.URL.Path, "/")
	if name == "" {
		name = "."
	}
	if err := h.serve(w, r, name); err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrInvalid):
			status = http.StatusNotFound
		case errors.Is(err, fs.ErrPermission), errors.Is(err, errDir), errors.Is(err, errNotDir):
			status = http.StatusForbidden
		default:
			log.Println("remotefs:", err) // It can tell where files are here.
		}
		http.Error(w, http.StatusText(status), status)
	}
}

func (h handler) serve(w http.ResponseWriter, r *http.Request, name string) error {
	if !fs.ValidPath(name) || strings.Contains(name, "\x00") {
		return fs.ErrInvalid
	}
	i, err := fs.Stat(h.fsys, name) // Before opening, which waits for who writes to a pipe.
	if err != nil {
		if link, e := fs.Lstat(h.fsys, name); e == nil && link.Mode()&fs.ModeSymlink != 0 && !errors.Is(err, fs.ErrNotExist) {
			return fs.ErrPermission // It leaves fsys.
		}
		return err
	}
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff") // A file is not to become a page of this server.
	query := r.URL.Query()
	if query.Has("stat") {
		header.Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(appendLine(nil, i, i.Name()))
		return nil
	} else if query.Has("list") {
		if !i.IsDir() {
			return errNotDir
		}
		limit, _ := strconv.Atoi(query.Get("list"))
		b, err := h.list(name, query.Get("after"), max(limit, minPage))
		if err != nil {
			return err
		}
		header.Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(b)
		return nil
	} else if i.IsDir() {
		return errDir
	} else if !i.Mode().IsRegular() {
		return fs.ErrPermission
	}
	f, err := h.fsys.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	header.Set("Content-Type", "application/octet-stream")
	if s, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, "", i.ModTime(), s)
	} else {
		io.Copy(w, f)
	}
	return nil
}

func (h handler) list(name, after string, limit int) (b []byte, err error) {
	entries, err := fs.ReadDir(h.fsys, name) // Sorted.
	if err != nil {
		return nil, err
	}
	at, found := slices.BinarySearchFunc(entries, after, func(e fs.DirEntry, s string) int { return strings.Compare(e.Name(), s) })
	if found {
		at++
	}
	for _, e := range entries[at:] {
		i, err := e.Info()
		if err != nil {
			continue // Removed meanwhile.
		}
		before := len(b)
		if b = appendLine(b, i, e.Name()); len(b)+len(endLine)+1 > limit {
			return b[:before], nil
		}
	}
	return append(b, endLine+"\n"...), nil
}
