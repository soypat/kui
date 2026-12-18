//go:build !js

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/soypat/kui"
	"golang.org/x/image/draw"
)

// system is the network and the files of the operating system, with Go's standard library.
type system struct {
	client http.Client
	server string // Without a '/' at the end.
	dir    string // Of settings.
	dirErr error

	pictures []picture
	changed  bool // A picture is not what was painted.
}

// picture has the pixels of a still. The goroutine of main has it, but for loaded while a load runs.
type picture struct {
	shown, loaded frame
	w, h          int  // Pixels of the screen it takes.
	changed       bool // Since it was painted.
}

// frame is a still decoded, and scaled to the pixels of the screen it takes, as browsers do: painters
// of kui take the nearest pixel, which makes small what is fine look broken.
type frame struct {
	img    image.Image // Nil if there is none.
	scaled image.RGBA  // Its memory is used again.
	from   image.Image // What scaled was made of.
	scaler draw.Scaler // From the size of from to that of scaled. It has memory, used again.
}

func (y *system) init(cfg *PlatformConfig) error {
	u, err := url.Parse(cfg.Server)
	if err != nil {
		return err
	} else if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid address of server %q: need one like http://localhost:8080", cfg.Server)
	}
	y.server = strings.TrimRight(cfg.Server, "/")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = cfg.Requests + cfg.Stills // Or it would connect again for most.
	y.client.Transport = transport
	y.pictures = make([]picture, cfg.Stills)
	y.dir, y.dirErr = os.UserConfigDir()
	y.dir = filepath.Join(y.dir, cfg.App)
	return nil
}

func (y *system) fetch(ctx context.Context, method, path string, body []byte, off int64, dst []byte, limit int) (status int, b []byte, err error) {
	var r io.Reader
	if len(body) > 0 {
		r = bytes.NewReader(bytes.Clone(body)) // The client may read it after it returns an error.
	}
	req, err := http.NewRequestWithContext(ctx, method, y.server+path, r)
	if err != nil {
		return 0, dst, err
	}
	if off >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(limit)-1))
	}
	resp, err := y.client.Do(req)
	if e := (*url.Error)(nil); errors.As(err, &e) {
		err = e.Err // Without the method and the address, which who asked knows.
	}
	if err != nil {
		return 0, dst, err
	}
	defer resp.Body.Close()
	if limit < 0 {
		_, err = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, dst, err
	}
	b, end := dst, len(dst)+limit
	for err == nil && len(b) < end {
		if len(b) == cap(b) {
			b = slices.Grow(b, min(end-len(b), int(max(512, resp.ContentLength, int64(len(b))))))
		}
		var n int
		n, err = resp.Body.Read(b[len(b):min(end, cap(b))])
		b = b[:len(b)+n]
	}
	if err == nil {
		var more [1]byte
		if _, err = io.ReadFull(resp.Body, more[:]); err == nil {
			err = kui.ErrShortBuffer
		}
	}
	if err == io.EOF {
		err = nil
	}
	return resp.StatusCode, b, err
}

func (y *system) userFiles(context.Context) (fsys fs.FS, start string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	root := filepath.VolumeName(home) + string(filepath.Separator)
	return os.DirFS(root), "/" + filepath.ToSlash(home[len(root):]), nil
}

// stillLoader returns the function that decodes the file of still i, in another goroutine.
func (y *system) stillLoader(i int) func(file []byte) error {
	p := &y.pictures[i]
	w, h := p.w, p.h
	return func(file []byte) error {
		size, err := jpeg.DecodeConfig(bytes.NewReader(file))
		if err != nil {
			return err
		} else if min(size.Width, size.Height) <= 0 || max(size.Width, size.Height) > maxStillSide {
			return errStill
		}
		img, err := jpeg.Decode(bytes.NewReader(file))
		if err != nil {
			return err
		}
		p.loaded.img = img
		p.loaded.scale(w, h)
		return nil
	}
}

// takeStill makes the still loaded the one that shows, if show, and returns its size.
func (y *system) takeStill(i int, show bool) (w, h int) {
	p := &y.pictures[i]
	if show {
		p.shown, p.loaded = p.loaded, p.shown
		p.changed, y.changed = true, true
		size := p.shown.img.Bounds().Size()
		w, h = size.X, size.Y
	}
	p.loaded.img = nil
	return w, h
}

func (y *system) removeStill(i int) {
	p := &y.pictures[i]
	p.shown.img = nil
	p.changed, y.changed = true, true
}

// drawStills makes the custom commands of l draw stills as images, in a screen of scale pixels per
// logical pixel, and calls invalidate with the identifiers of those that changed.
func (y *system) drawStills(l *kui.DrawList, scale float32, invalidate func(id uint32)) {
	cmds := l.Cmds()
	for i := range cmds {
		c := &cmds[i]
		if c.Op != kui.DrawCustom {
			continue
		}
		c.Op = kui.DrawNone
		id, _ := c.CustomData()
		if uint64(id) >= uint64(len(y.pictures)) {
			continue
		}
		p := &y.pictures[id]
		p.w, p.h = int(c.Rect.W*scale+0.5), int(c.Rect.H*scale+0.5)
		if p.shown.img == nil {
			continue
		} else if p.shown.scale(p.w, p.h) {
			p.changed = true
		}
		// In whole pixels of the screen, or the nearest would not be each in turn.
		size := p.shown.scaled.Rect.Size()
		x, top := int(c.Rect.X*scale+0.5)+(p.w-size.X)/2, int(c.Rect.Y*scale+0.5)+(p.h-size.Y)/2
		c.Op, c.Color, c.Radii = kui.DrawImage, kui.Color{}, kui.DrawRadii{}
		c.Rect = kui.Rect{X: float32(x) / scale, Y: float32(top) / scale, W: float32(size.X) / scale, H: float32(size.Y) / scale}
	}
	for i := range y.pictures {
		if p := &y.pictures[i]; p.changed {
			p.changed = false
			invalidate(uint32(i))
		}
	}
	y.changed = false
}

// Image implements [kui.ImageSource] for the commands that drawStills makes.
func (y *system) Image(id uint32) (pix []byte, stride, w, h int, ok bool) {
	if uint64(id) >= uint64(len(y.pictures)) || y.pictures[id].shown.img == nil {
		return nil, 0, 0, 0, false
	}
	s := &y.pictures[id].shown.scaled
	return s.Pix, s.Stride, s.Rect.Dx(), s.Rect.Dy(), !s.Rect.Empty()
}

// scale makes f.scaled be f.img as large as fits whole in w by h pixels. It reports whether it was not.
func (f *frame) scale(w, h int) bool {
	size := f.img.Bounds().Size()
	if w*size.Y > h*size.X {
		w = (h*size.X + size.Y/2) / size.Y
	} else {
		h = (w*size.Y + size.X/2) / size.X
	}
	s := &f.scaled
	if f.from == f.img && s.Rect.Dx() == w && s.Rect.Dy() == h {
		return false
	}
	if f.from == nil || f.from.Bounds().Size() != size || s.Rect.Dx() != w || s.Rect.Dy() != h {
		f.scaler = draw.BiLinear.NewScaler(w, h, size.X, size.Y)
	}
	f.from = f.img
	s.Pix = slices.Grow(s.Pix[:0], 4*w*h)[:4*w*h]
	s.Stride, s.Rect = 4*w, image.Rect(0, 0, w, h)
	f.scaler.Scale(s, s.Rect, f.img, f.img.Bounds(), draw.Src, nil)
	return true
}

func (y *system) load(dst []byte, name string) (n int, err error) {
	if y.dirErr != nil {
		return 0, y.dirErr
	}
	b, err := os.ReadFile(filepath.Join(y.dir, name))
	if err != nil {
		return 0, err
	} else if len(b) > len(dst) {
		return len(b), kui.ErrShortBuffer
	}
	return copy(dst, b), nil
}

// save replaces the file whole, so there is always the one of before or the new one.
func (y *system) save(name string, value []byte) error {
	if y.dirErr != nil {
		return y.dirErr
	} else if err := os.MkdirAll(y.dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(y.dir, name+".*.tmp") // Only the user can read it.
	if err != nil {
		return err
	}
	_, err = f.Write(value)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(y.dir, name))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
