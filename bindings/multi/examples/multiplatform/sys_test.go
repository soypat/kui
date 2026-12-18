package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/soypat/kui"
)

// The tests of this file run on the desktop and, by TestBrowser, in a browser.

// newSystem returns a platform that has no screen, and a function that waits until cond.
func newSystem(t *testing.T, timeout time.Duration) (*Platform, func(what string, cond func() bool)) {
	t.Helper()
	server := startServer(t)
	p, wakes := new(Platform), make(chan struct{}, 1)
	cfg := PlatformConfig{App: "kui-test", Server: server, Requests: 2, Stills: 2, Timeout: timeout}
	err := p.initSystem(&cfg, func() {
		select {
		case wakes <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.closeSystem)
	return p, func(what string, cond func() bool) {
		t.Helper()
		late := time.After(8 * time.Second)
		for p.takeStills(); !cond(); p.takeStills() {
			select {
			case <-wakes:
			case <-late:
				t.Fatal("never came: " + what)
			}
		}
	}
}

func TestRequests(t *testing.T) {
	p, until := newSystem(t, 5*time.Second)
	pop := func(key uint32) (res Result) {
		t.Helper()
		until("result", func() (done bool) { res, done = p.Pop(key); return done })
		return res
	}
	dst := make([]byte, 64)
	for _, test := range []struct {
		r      Request
		dst    int // Bytes of it. Negative for nil.
		status int
		want   string
		err    error
	}{
		{Request{Path: []byte("/test/echo?a=b%20c")}, 64, 200, "GET a=b%20c ", nil},
		{Request{Method: "PUT", Path: []byte("/test/echo"), Body: []byte("\x00ñ\xff")}, 64, 200, "PUT  \x00ñ\xff", nil},
		{Request{Method: "POST", Path: []byte("/test/echo"), Body: []byte{}}, 64, 200, "POST  ", nil},
		{Request{Method: "DELETE", Path: []byte("/test/echo")}, 9, 200, "DELETE  ", nil},
		{Request{Method: "DELETE", Path: []byte("/test/echo")}, 8, 200, "DELETE  ", nil}, // Just fits.
		{Request{Method: "DELETE", Path: []byte("/test/echo")}, 7, 200, "DELETE ", kui.ErrShortBuffer},
		{Request{Method: "DELETE", Path: []byte("/test/echo")}, 0, 200, "", kui.ErrShortBuffer},
		{Request{Path: []byte("/test/echo")}, -1, 200, "", nil},
		{Request{Method: "HEAD", Path: []byte("/test/echo")}, 64, 200, "", nil},
		{Request{Path: []byte("//example.com/x")}, -1, 404, "", nil}, // Goes to the server all the same.
		{Request{Path: []byte("/test/none")}, -1, 404, "", nil},
	} {
		clear(dst)
		if test.dst >= 0 {
			test.r.Dst = dst[:test.dst:test.dst]
		}
		key, err := p.Start(test.r)
		if err != nil || key == 0 {
			t.Fatal(string(test.r.Path), key, err)
		}
		res := pop(key)
		if res.Status != test.status || res.Err != test.err || string(dst[:res.N]) != test.want {
			t.Errorf("%s %s into %d: got %+v %q, want %d %v %q", test.r.Method, test.r.Path, test.dst, res, dst[:res.N], test.status, test.err, test.want)
		}
		if dst[res.N] != 0 {
			t.Error("wrote more than it tells")
		}
		if res, done := p.Pop(key); !done || res.Err != kui.ErrInvalidHandle {
			t.Error("popped twice", res, done)
		}
	}
	for _, r := range []Request{
		{Path: nil}, {Path: []byte("test")}, {Path: []byte("@example.com/")}, {Path: []byte("/a b")}, {Path: []byte("/a\n")},
		{Path: []byte("/ñ")}, {Path: []byte("/a#b")}, {Path: []byte("/\\x")}, {Method: "get", Path: []byte("/")},
		{Method: "CONNECT", Path: []byte("/")}, {Path: []byte("/"), Body: []byte("x")},
	} {
		if key, err := p.Start(r); err == nil || key != 0 {
			t.Errorf("took %+v", r)
		}
	}
}

func TestRequestsEnd(t *testing.T) {
	p, until := newSystem(t, 300*time.Millisecond)
	for _, path := range []string{"/test/slow", "/test/slow?headers=1"} {
		var keys [2]uint32
		var dst [2][16]byte
		for i := range keys {
			var err error
			if keys[i], err = p.Start(Request{Path: []byte(path), Dst: dst[i][:]}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := p.Start(Request{Path: []byte(path)}); err != kui.ErrCapacity {
			t.Error("there is no room for a third, got", err)
		}
		if _, done := p.Pop(keys[0]); done {
			t.Error("done too soon")
		}
		p.Abort(keys[0])
		p.Abort(0)
		p.Abort(keys[0] + 1<<8)
		for i, want := range []error{context.Canceled, context.DeadlineExceeded} {
			var res Result
			until("end", func() (done bool) { res, done = p.Pop(keys[i]); return done })
			if !errors.Is(res.Err, want) {
				t.Errorf("%s: got %v, want %v", path, res.Err, want)
			}
		}
	}
}

func TestStills(t *testing.T) {
	p, until := newSystem(t, 5*time.Second)
	server := p.ServerFiles("/test/still")
	show := func(id uint32, name string) {
		t.Helper()
		if err := p.ShowStill(id, server, name); err != nil {
			t.Fatal(err)
		}
	}
	loaded := func(id uint32) func() bool { return func() bool { return !p.Still(id).Loading } }
	show(0, "64x32-0")
	show(1, "32x64-0")
	until("both", func() bool { return loaded(0)() && loaded(1)() })
	if a, b := p.Still(0), p.Still(1); a != (Still{Width: 64, Height: 32, Loads: 1}) || b != (Still{Width: 32, Height: 64, Loads: 1}) {
		t.Fatal("got", a, b)
	}
	p.RefreshStill(0)
	if got := p.Still(0); got != (Still{Width: 64, Height: 32, Loads: 1, Loading: true}) {
		t.Error("loading again, got", got)
	}
	p.RefreshStill(0) // Does nothing.
	until("again", loaded(0))
	if got := p.Still(0); got.Loads != 2 {
		t.Error("got", got)
	}

	// The last file is the one that shows, however many there were, and only that counts.
	for i := range 20 {
		show(0, fmt.Sprintf("%dx8-%d", 8+i, 20-i))
		if i%3 == 0 {
			p.takeStills()
		}
		if i%5 == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if got := p.Still(0); got.Loading && got.Width != 0 {
			t.Error("what showed before another file was not removed", got)
		}
	}
	until("the last", loaded(0))
	if got := p.Still(0); got != (Still{Width: 27, Height: 8, Loads: 1}) {
		t.Error("the last, got", got)
	}
	show(0, "64x32-50")
	p.ShowStill(0, nil, "")
	p.ShowStill(0, nil, "")
	if p.RefreshStill(0); p.Still(0) != (Still{}) {
		t.Error("none, got", p.Still(0))
	}
	show(0, "16x16-0")
	until("after none", loaded(0))
	if got := p.Still(0); got != (Still{Width: 16, Height: 16, Loads: 1}) {
		t.Error("after none, got", got)
	}

	for name, want := range map[string]string{
		"none":     fs.ErrNotExist.Error(),
		"text":     errNotJPEG.Error(),
		"bad":      "", // Any error.
		"8193x8-0": errStill.Error(),
	} {
		show(1, name)
		until(name, loaded(1))
		if err := p.Still(1).Err; err == nil || !strings.Contains(err.Error(), want) || p.Still(1).Loads != 0 {
			t.Errorf("%s: got %v, want %s", name, err, want)
		}
	}
	if p.ShowStill(2, nil, "") == nil || p.RefreshStill(2) == nil || p.Still(2) != (Still{}) {
		t.Error("took what is invalid")
	}
}

func TestSettings(t *testing.T) {
	p, _ := newSystem(t, time.Second)
	dst := make([]byte, 8)
	if n, err := p.Load(dst, "tasks"); n != 0 || !errors.Is(err, fs.ErrNotExist) {
		t.Error("none kept yet, got", n, err)
	}
	for _, value := range []string{"ñ\n\x00日", "a", "", "12345678"} {
		if err := p.Save("tasks", []byte(value)); err != nil {
			t.Fatal(err)
		}
		if n, err := p.Load(dst, "tasks"); err != nil || string(dst[:n]) != value {
			t.Errorf("got %q %v, want %q", dst[:n], err, value)
		}
	}
	if n, err := p.Load(dst[:7], "tasks"); n != 8 || err != kui.ErrShortBuffer {
		t.Error("too long, got", n, err)
	}
	if err := p.Save("tasks", []byte("\xff")); err == nil {
		t.Error("saved what is not text")
	}
	for _, name := range []string{"", "..", "a/b", "A", "a.b", "ñ", strings.Repeat("a", 65)} {
		if _, err := p.Load(dst, name); err != errSetting || p.Save(name, nil) != errSetting {
			t.Errorf("took name %q", name)
		}
	}
	if n, err := p.Load(dst, "tasks"); err != nil || !bytes.Equal(dst[:n], []byte("12345678")) {
		t.Error("lost what there was", n, err)
	}
}
