//go:build js

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"syscall/js"
	"time"

	"github.com/soypat/kui"
)

// system is what browsers have instead of an operating system. Requests are made with fetch and not
// net/http, which makes the program 2 MB larger to download.
type system struct {
	window, uint8Array js.Value

	server   string
	storage  js.Value // localStorage.
	prefix   string   // Of the names of settings in storage.
	pictures []picture
}

// picture is the element of a still. It has an <img>, which browsers scale better than a <canvas>,
// and another loads out of sight: changing the file of one would show it half loaded.
type picture struct {
	box   js.Value
	img   js.Value // Out of sight. That of the goroutine that loads, if any.
	shown js.Value // In box, if there is a still to show.
}

func (y *system) init(cfg *PlatformConfig) error {
	y.window = js.Global()
	y.uint8Array = y.window.Get("Uint8Array")
	y.server = y.window.Get("location").Get("origin").String()
	y.prefix = cfg.App + "/"
	y.pictures = make([]picture, cfg.Stills)
	for i := range y.pictures {
		y.pictures[i] = picture{box: y.newElement("div", "width:100%;height:100%"), img: y.newImage(), shown: y.newImage()}
	}
	// Getting it fails where the user refuses that pages keep anything.
	storage, err := call(y.window.Get("Reflect"), "get", y.window, "localStorage")
	if err == nil {
		y.storage = storage
	}
	return nil
}

// await blocks the goroutine, not the page, until promise has a value or fails.
func await(promise js.Value) (v js.Value, err error) {
	done := make(chan struct{})
	then := js.FuncOf(func(_ js.Value, a []js.Value) any { v = a[0]; close(done); return nil })
	failed := js.FuncOf(func(_ js.Value, a []js.Value) any {
		err = errors.New(a[0].Get("message").String())
		close(done)
		return nil
	})
	promise.Call("then", then, failed)
	<-done
	then.Release()
	failed.Release()
	return v, err
}

func (y *system) fetch(ctx context.Context, method, path string, body []byte, off int64, dst []byte, limit int) (status int, b []byte, err error) {
	controller := y.window.Get("AbortController").New()
	options := map[string]any{"method": method, "signal": controller.Get("signal"), "cache": "no-store"}
	if len(body) > 0 {
		u := y.uint8Array.New(len(body))
		js.CopyBytesToJS(u, body)
		options["body"] = u
	}
	if off >= 0 {
		options["headers"] = map[string]any{"Range": fmt.Sprintf("bytes=%d-%d", off, off+int64(limit)-1)}
	}
	stop := context.AfterFunc(ctx, func() { controller.Call("abort") }) // Fails what is awaited.
	defer stop()
	resp, err := await(y.window.Call("fetch", y.server+path, options))
	b = dst
	if err == nil {
		status = resp.Get("status").Int()
		var buf js.Value
		if buf, err = await(resp.Call("arrayBuffer")); err == nil && limit >= 0 {
			b, err = y.appendBytes(b, buf, limit)
		}
	}
	if ctx.Err() != nil && err != nil {
		err = ctx.Err()
	}
	return status, b, err
}

// appendBytes appends to dst the first limit bytes of an ArrayBuffer. There being more is an error.
func (y *system) appendBytes(dst []byte, buf js.Value, limit int) ([]byte, error) {
	size := buf.Get("byteLength").Int()
	n := min(size, limit)
	b := slices.Grow(dst, n)[:len(dst)+n]
	if js.CopyBytesToGo(b[len(dst):], y.uint8Array.New(buf)); n < size {
		return b, kui.ErrShortBuffer
	}
	return b, nil
}

// userFiles has the browser ask for a directory. The way to do so that works in all of them, and also
// without HTTPS, is that to upload one, though nothing leaves the browser. It tells all the files there
// are in it, at any depth, and no empty directories.
func (y *system) userFiles(ctx context.Context) (fsys fs.FS, start string, err error) {
	input := y.newElement("input", "")
	input.Set("type", "file")
	input.Set("webkitdirectory", true)
	done := make(chan struct{}, 2)
	answered := js.FuncOf(func(js.Value, []js.Value) any { done <- struct{}{}; return nil })
	defer answered.Release()
	input.Call("addEventListener", "change", answered)
	input.Call("addEventListener", "cancel", answered)
	input.Call("click")
	select {
	case <-done:
	case <-ctx.Done():
		input.Call("removeEventListener", "change", answered)
		input.Call("removeEventListener", "cancel", answered)
		return nil, "", ctx.Err()
	}
	list := input.Get("files")
	files := make([]treeFile, list.Length())
	for i := range files {
		f := list.Index(i)
		p := f.Get("webkitRelativePath").String() // Begins with the directory chosen.
		if p == "" {
			p = f.Get("name").String() // Some phones have the user choose files.
		}
		files[i] = treeFile{
			path: p, size: int64(f.Get("size").Float()), mod: time.UnixMilli(int64(f.Get("lastModified").Float())), content: blob{y, f},
		}
	}
	if len(files) == 0 {
		return nil, "", errNoFiles
	}
	dir, _, ok := strings.Cut(files[0].path, "/")
	if !ok {
		dir = ""
	}
	return newTreeFS(files), "/" + dir, nil
}

// blob is a Blob, such as a File, as an [io.ReaderAt].
type blob struct {
	y *system
	v js.Value
}

func (b blob) ReadAt(p []byte, off int64) (int, error) {
	buf, err := await(b.v.Call("slice", off, off+int64(len(p))).Call("arrayBuffer"))
	if err != nil {
		return 0, err
	}
	got, err := b.y.appendBytes(p[:0], buf, len(p))
	if err == nil && len(got) < len(p) {
		err = io.EOF
	}
	return len(got), err
}

// newImage returns an <img> that shows a file as other platforms do: whole, not turned as the file says.
func (y *system) newImage() js.Value {
	return y.newElement("img", "display:block;width:100%;height:100%;object-fit:contain;image-orientation:none;pointer-events:none")
}

func (y *system) newElement(tag, css string) js.Value {
	el := y.window.Get("document").Call("createElement", tag)
	el.Get("style").Set("cssText", css)
	return el
}

// stillLoader returns the function that decodes the file of still i, in another goroutine.
func (y *system) stillLoader(i int) func(file []byte) error {
	img := y.pictures[i].img
	return func(file []byte) error {
		u := y.uint8Array.New(len(file))
		js.CopyBytesToJS(u, file)
		urls := y.window.Get("URL")
		url := urls.Call("createObjectURL", y.window.Get("Blob").New([]any{u}, map[string]any{"type": "image/jpeg"}))
		defer urls.Call("revokeObjectURL", url)
		img.Set("src", url)
		if _, err := await(img.Call("decode")); err != nil {
			return err
		} else if max(img.Get("naturalWidth").Int(), img.Get("naturalHeight").Int()) > maxStillSide {
			return errStill
		}
		return nil
	}
}

// takeStill makes the still loaded the one that shows, if show, and returns its size.
func (y *system) takeStill(i int, show bool) (w, h int) {
	p := &y.pictures[i]
	if show {
		w, h = p.img.Get("naturalWidth").Int(), p.img.Get("naturalHeight").Int()
		p.box.Call("replaceChildren", p.img)
		p.img, p.shown = p.shown, p.img
	}
	p.img.Call("removeAttribute", "src") // Lets go of the file.
	return w, h
}

func (y *system) removeStill(i int) {
	p := &y.pictures[i]
	p.box.Call("replaceChildren")
	p.shown.Call("removeAttribute", "src")
}

// element returns the element of a custom command, for [kuidom.PainterConfig].
func (y *system) element(c *kui.DrawCmd) js.Value {
	if id, _ := c.CustomData(); uint64(id) < uint64(len(y.pictures)) {
		return y.pictures[id].box
	}
	return js.Undefined()
}

func (y *system) load(dst []byte, name string) (n int, err error) {
	v, err := call(y.storage, "getItem", y.prefix+name)
	if err != nil {
		return 0, err
	} else if v.IsNull() {
		return 0, fs.ErrNotExist
	}
	s := v.String()
	if len(s) > len(dst) {
		return len(s), kui.ErrShortBuffer
	}
	return copy(dst, s), nil
}

func (y *system) save(name string, value []byte) error {
	_, err := call(y.storage, "setItem", y.prefix+name, string(value))
	return err
}

// call calls a method that may throw, for which it returns an error, as it does if there is no v.
func call(v js.Value, method string, args ...any) (res js.Value, err error) {
	if v.IsUndefined() || v.IsNull() {
		return js.Undefined(), errors.New("the browser does not let this page keep settings")
	}
	defer func() {
		switch e := recover().(type) {
		case nil:
		case js.Error:
			err = e
		default:
			panic(e)
		}
	}()
	return v.Call(method, args...), nil
}
