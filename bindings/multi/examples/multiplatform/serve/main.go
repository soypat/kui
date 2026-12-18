// Command serve is the server of the multiplatform example, which shares the files of a directory. It also
// shows the example as a web page: it builds it for browsers when it starts.
//
// Run: go run ./multi/examples/multiplatform/serve (from the bindings directory), and open what it
// prints or run the example in a window. Flag -dir chooses the directory.
package main

import (
	"bytes"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/soypat/kui/bindings/multi/examples/multiplatform/remotefs"
)

const page = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>kui multiplatform</title>
<body>
<div id="ui"></div>
<script src="wasm_exec.js"></script>
<script>
const go = new Go();
WebAssembly.instantiateStreaming(fetch("main.wasm"), go.importObject).then(r => go.run(r.instance));
</script>
`

func main() {
	addr := flag.String("http", "localhost:8080", "address to serve at")
	dir := flag.String("dir", ".", "directory to share, to read, with whoever can connect to the address")
	flag.Parse()
	name, err := filepath.Abs(*dir)
	check(err)
	root, err := os.OpenRoot(name) // Links cannot leave it.
	check(err)
	wasm, err := build()
	check(err)
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	check(err)
	support, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(goroot)), "lib", "wasm", "wasm_exec.js"))
	check(err)
	start := time.Now()
	content := func(name string, b []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, name, start, bytes.NewReader(b))
		}
	}
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", content("index.html", []byte(page)))
	mux.Handle("GET /wasm_exec.js", content("wasm_exec.js", support))
	mux.Handle("GET /main.wasm", content("main.wasm", wasm))
	mux.Handle("GET /files/", http.StripPrefix("/files", remotefs.Handler(root.FS())))
	mux.HandleFunc("GET /name", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, name) })
	log.Printf("serving at http://%s the files of %s", *addr, name)
	check(http.ListenAndServe(*addr, onlyHere(mux)))
}

// build returns the example built for browsers.
func build() ([]byte, error) {
	dir, err := os.MkdirTemp("", "kuimultiplatform")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "main.wasm")
	cmd := exec.Command("go", "build", "-o", file, "github.com/soypat/kui/bindings/multi/examples/multiplatform")
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(file)
}

// onlyHere refuses requests to a host with a name other than localhost. Any page that the user visits could
// have its own name mean this computer, and then read the files as if they were of its server.
func onlyHere(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "localhost" && net.ParseIP(strings.Trim(host, "[]")) == nil {
			http.Error(w, "use localhost or the IP address", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
