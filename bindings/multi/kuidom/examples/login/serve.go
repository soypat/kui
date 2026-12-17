//go:build !js

// Command login shows a page to sign up and log in, made of kui widgets with kuidom, to try it with
// password managers: they should offer to make a password when signing up, to save it once the server
// accepts it, and to fill it when logging in.
//
// Run: go run ./multi/kuidom/examples/login (from the bindings directory), and open what it prints.
//
// Built for js/wasm this command is the page, see main_js.go. Otherwise it is the server, which builds
// the page when it starts and forgets the accounts when it ends. Browsers have password managers work
// in pages of localhost or served with HTTPS only, so trying it from a phone needs the latter.
package main

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	page = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>kui login</title>
<body>
<div id="ui"></div>
<script src="wasm_exec.js"></script>
<script src="load.js"></script>
`
	load = `const go = new Go();
WebAssembly.instantiateStreaming(fetch("main.wasm"), go.importObject).then(r => go.run(r.instance));
`
	// policy lets no script but ours read what password managers fill, nor other sites show the page
	// in theirs, where they could trick the user into filling it.
	policy = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

func main() {
	addr := flag.String("http", "localhost:8080", "address to serve at")
	flag.Parse()
	wasm, err := build()
	check(err)
	root, err := exec.Command("go", "env", "GOROOT").Output()
	check(err)
	support, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(root)), "lib", "wasm", "wasm_exec.js"))
	check(err)

	start := time.Now()
	mux := http.NewServeMux()
	for name, content := range map[string][]byte{"index.html": []byte(page), "load.js": []byte(load), "wasm_exec.js": support, "main.wasm": wasm} {
		path := "/" + name
		if name == "index.html" {
			path = "/{$}"
		}
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", policy)
			http.ServeContent(w, r, name, start, bytes.NewReader(content))
		})
	}
	var db accounts
	mux.HandleFunc("POST /signup", db.handle(db.signUp))
	mux.HandleFunc("POST /login", db.handle(db.logIn))
	log.Printf("serving at http://%s", *addr)
	check(http.ListenAndServe(*addr, http.NewCrossOriginProtection().Handler(mux)))
}

// build returns this command built for browsers.
func build() ([]byte, error) {
	dir, err := os.MkdirTemp("", "kuilogin")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "main.wasm")
	cmd := exec.Command("go", "build", "-o", file, "github.com/soypat/kui/bindings/multi/kuidom/examples/login")
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(file)
}

// accounts are the users who signed up, by name.
type accounts struct {
	mu    sync.Mutex
	users map[string]account
}

type account struct{ salt, hash []byte }

// handle serves requests of a [credentials] with f, which returns what is wrong with them, if anything.
func (db *accounts) handle(f func(c credentials) (problem string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var c credentials
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil || c.Username == "" || c.Password == "" {
			http.Error(w, "Bad request", http.StatusBadRequest)
		} else if problem := f(c); problem != "" {
			http.Error(w, problem, http.StatusForbidden)
		}
	}
}

func (db *accounts) signUp(c credentials) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	a := account{salt: salt, hash: hash(c.Password, salt)}
	db.mu.Lock()
	defer db.mu.Unlock()
	if _, taken := db.users[c.Username]; taken {
		return "That username is taken"
	}
	if db.users == nil {
		db.users = make(map[string]account)
	}
	db.users[c.Username] = a
	return ""
}

func (db *accounts) logIn(c credentials) string {
	db.mu.Lock()
	a := db.users[c.Username]
	db.mu.Unlock()
	if subtle.ConstantTimeCompare(hash(c.Password, a.salt), a.hash) == 0 {
		return "Wrong username or password"
	}
	return ""
}

func hash(password string, salt []byte) []byte {
	h, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	check(err)
	return h
}
