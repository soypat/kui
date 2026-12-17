//go:build !js

package kuidom

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestBrowser runs the tests of this package that need a browser in one without a window. Set
// KUI_BROWSER to the path of a Chrome or Chromium to use.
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
	mux := http.NewServeMux()
	mux.Handle("/test.wasm", http.FileServer(http.Dir(dir)))
	mux.HandleFunc("/wasm_exec.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(runtime.GOROOT(), "lib", "wasm", "wasm_exec.js"))
	})
	mux.HandleFunc("/output", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case output <- string(b):
		default:
		}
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
	profile, err := os.MkdirTemp("", "kuidom")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(profile) // Not t.TempDir, which fails the test if Chrome is still writing there.
	chrome := exec.Command(browser, "--headless=new", "--user-data-dir="+profile, "--no-first-run",
		"--window-size=800,600", "--autoplay-policy=no-user-gesture-required", srv.URL)
	if err := chrome.Start(); err != nil {
		t.Skip(err)
	}
	var out string
	select {
	case out = <-output:
	case <-time.After(time.Minute):
		out = "no output after a minute"
	}
	kill := time.AfterFunc(5*time.Second, func() { chrome.Process.Kill() })
	if chrome.Process.Signal(os.Interrupt) != nil {
		chrome.Process.Kill() // There are no signals in Windows.
	}
	chrome.Wait()
	kill.Stop()
	if !strings.HasSuffix(strings.TrimSpace(out), "PASS") || !strings.Contains(out, "--- PASS") {
		t.Error("in the browser:\n" + out)
	} else if testing.Verbose() {
		t.Log("in the browser:\n" + out)
	}
}
