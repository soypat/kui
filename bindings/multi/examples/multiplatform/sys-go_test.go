//go:build !js

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/soypat/kui"
	"github.com/soypat/kui/bindings/multi/examples/multiplatform/remotefs"
)

// startServer returns the address of a server for a test.
func startServer(t *testing.T) string {
	srv := httptest.NewServer(testHandler())
	t.Cleanup(srv.Close)
	dir := t.TempDir() // For settings.
	for _, name := range []string{"XDG_CONFIG_HOME", "HOME", "AppData", "USERPROFILE"} {
		t.Setenv(name, dir)
	}
	return srv.URL
}

// testHandler is the server of the tests.
func testHandler() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/test/echo", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s", r.Method, r.URL.RawQuery, b)
	})
	mux.HandleFunc("/test/slow", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("headers") != "" {
			w.Write([]byte("begins"))
			w.(http.Flusher).Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	mux.HandleFunc("/test/still/{name}", func(w http.ResponseWriter, r *http.Request) {
		var width, height, ms int
		switch name := r.PathValue("name"); name {
		case "text":
			io.WriteString(w, "text")
		case "bad":
			io.WriteString(w, "\xff\xd8\xff and no more")
		default:
			if n, _ := fmt.Sscanf(name, "%dx%d-%d", &width, &height, &ms); n != 3 {
				http.NotFound(w, r)
				return
			}
			select {
			case <-r.Context().Done():
			case <-time.After(time.Duration(ms) * time.Millisecond):
				jpeg.Encode(w, image.NewGray(image.Rect(0, 0, width, height)), nil)
			}
		}
	})
	mux.Handle("/files/", http.StripPrefix("/files", remotefs.Handler(testFiles())))
	return mux
}

// TestBrowser runs the tests that are not only for the desktop in a Chrome without a window, if there is one, as the
// test of package kuidom does. Set KUI_BROWSER to the path of another.
func TestBrowser(t *testing.T) {
	browser := os.Getenv("KUI_BROWSER")
	for _, name := range []string{"google-chrome-stable", "google-chrome", "chromium", "chromium-browser", "chrome"} {
		if browser == "" {
			browser, _ = exec.LookPath(name)
		}
	}
	if browser == "" {
		t.Skip("no Chrome or Chromium found")
	} else if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	build := exec.Command("go", "test", "-c", "-o", filepath.Join(dir, "test.wasm"), ".")
	build.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	output := make(chan string, 1)
	mux := testHandler()
	mux.Handle("/test.wasm", http.FileServer(http.Dir(dir)))
	mux.HandleFunc("/wasm_exec.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(runtime.GOROOT(), "lib", "wasm", "wasm_exec.js"))
	})
	mux.HandleFunc("/output", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		output <- string(b)
	})
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><body><script src=wasm_exec.js></script><script>
let out='';const text=new TextDecoder();
globalThis.fs.writeSync=(fd,b)=>{out+=text.decode(b,{stream:true});return b.length};
globalThis.fs.write=(fd,b,off,n,pos,then)=>then(null,globalThis.fs.writeSync(fd,b));
const go=new Go();go.argv=['test','-test.v'];
WebAssembly.instantiateStreaming(fetch('test.wasm'),go.importObject).then(r=>go.run(r.instance)).catch(e=>out+='\n'+e.stack).
 then(()=>fetch('output',{method:'POST',body:out}))</script>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	profile, err := os.MkdirTemp("", "kuimultiplatform")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(profile) // Not t.TempDir, which fails the test if Chrome is still writing there.
	chrome := exec.Command(browser, "--headless=new", "--user-data-dir="+profile, "--no-first-run", srv.URL)
	if err := chrome.Start(); err != nil {
		t.Skip(err)
	}
	out := "no output after a minute"
	select {
	case out = <-output:
	case <-time.After(time.Minute):
	}
	chrome.Process.Kill()
	chrome.Wait()
	if !strings.HasSuffix(strings.TrimSpace(out), "PASS") || !strings.Contains(out, "--- PASS: TestSettings") {
		t.Error("in the browser:\n" + out)
	} else if testing.Verbose() {
		t.Log("in the browser:\n" + out)
	}
}

// TestClose checks that close does not wait for a server that does not answer, and that nobody wakes
// the window after it.
func TestClose(t *testing.T) {
	p, _ := newSystem(t, time.Minute)
	var closed, late atomic.Bool
	wake := p.wakeUp
	p.wakeUp = func() { late.Store(closed.Load()); wake() }
	key, err := p.Start(Request{Path: []byte("/test/slow?headers=1"), Dst: make([]byte, 16)})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ShowStill(0, p.ServerFiles("/test"), "slow"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	p.closeSystem()
	closed.Store(true)
	if d := time.Since(start); d > time.Second {
		t.Error("took", d)
	}
	for done := false; !done; time.Sleep(time.Millisecond) {
		var res Result
		if res, done = p.Pop(key); done && !errors.Is(res.Err, context.Canceled) {
			t.Error("got", res)
		}
	}
	if late.Load() {
		t.Error("woken after close")
	}
}

// TestUserFiles checks that the files of the user are those of the disk, shown from their directory.
func TestUserFiles(t *testing.T) {
	p, until := newSystem(t, time.Second)
	home := os.Getenv("HOME")
	if err := os.WriteFile(filepath.Join(home, "mine.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	fsys, start, err := p.UserFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var files Files
	files.Mount(p, fsys)
	var b [8]byte
	var n int
	until("file", func() bool {
		n, err = files.ReadAt([]byte(start+"/mine.txt"), b[:], 1)
		return err != kui.ErrWouldBlock
	})
	if string(b[:n]) != "ine" || err != io.EOF {
		t.Errorf("got %q %v", b[:n], err)
	}
}

func TestSettingsFiles(t *testing.T) {
	p, _ := newSystem(t, time.Second)
	for range 3 {
		if err := p.Save("tasks", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(p.sys.dir)
	if err != nil || len(files) != 1 {
		t.Fatal("want one file, got", files, err)
	}
	if info, err := files[0].Info(); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Error("others can read it:", info.Mode(), err)
	}
}

func TestServerAddress(t *testing.T) {
	for server, ok := range map[string]bool{
		"http://localhost:8080": true, "https://a.example/base/": true, "localhost:8080": false, "": false,
		"file:///etc": false, "http://": false, "http://a?b": false,
	} {
		cfg := PlatformConfig{App: "a", Server: server, Timeout: 1}
		p := new(Platform)
		if err := p.initSystem(&cfg, nil); (err == nil) != ok {
			t.Errorf("%q: got %v", server, err)
		}
	}
}

func TestDrawStills(t *testing.T) {
	for _, test := range []struct {
		w, h  int
		scale float32
		rect  kui.Rect
		want  image.Rectangle // In pixels of the screen.
	}{
		{100, 50, 1, kui.Rect{X: 10, Y: 20, W: 50, H: 50}, image.Rect(10, 32, 60, 57)},
		{50, 100, 1, kui.Rect{X: 10, Y: 20, W: 50, H: 50}, image.Rect(22, 20, 47, 70)},
		{100, 50, 1.5, kui.Rect{X: 10, Y: 20, W: 50, H: 50}, image.Rect(15, 48, 90, 86)},
		{10, 10, 2, kui.Rect{W: 30, H: 30}, image.Rect(0, 0, 60, 60)},
	} {
		y := system{pictures: make([]picture, 2)}
		y.pictures[1].shown.img = image.NewGray(image.Rect(0, 0, test.w, test.h))
		var l kui.DrawList
		invalid := 0
		draw := func() kui.DrawCmd {
			l.Reset(make([]kui.DrawCmd, 0, 8), make([]byte, 0, 8))
			l.Custom(1, test.rect, 1, 0)
			l.Custom(1, test.rect, 0, 0) // Has no still.
			l.Custom(1, test.rect, 7, 0) // There is none.
			invalid = 0
			y.drawStills(&l, test.scale, func(id uint32) { invalid++ })
			if l.Cmds()[1].Op != kui.DrawNone || l.Cmds()[2].Op != kui.DrawNone {
				t.Error("draws what is not there")
			}
			return l.Cmds()[0]
		}
		c := draw()
		_, _, w, h, ok := y.Image(1)
		got := image.Rect(0, 0, w, h).Add(image.Pt(int(c.Rect.X*test.scale+0.5), int(c.Rect.Y*test.scale+0.5)))
		if c.Op != kui.DrawImage || c.ImageID() != 1 || !ok || invalid != 1 || got != test.want {
			t.Errorf("%+v: got %v %v %d, invalidated %d", test, c.Op, got, c.ImageID(), invalid)
		}
		if draw(); invalid != 0 {
			t.Error("uploads again what did not change")
		}
		if n := testing.AllocsPerRun(10, func() { y.drawStills(&l, test.scale, func(uint32) {}) }); n != 0 {
			t.Error("allocates", n)
		}
	}
}
