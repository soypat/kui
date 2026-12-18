//go:build js

package main

import (
	"syscall/js"
	"testing"
	"testing/fstest"
	"time"
)

// startServer returns no address: that of a page is its own.
func startServer(t *testing.T) string { return "" }

// TestBlobs checks the files of the user. TestBrowser cannot choose a directory, so it makes them.
func TestBlobs(t *testing.T) {
	p, _ := newSystem(t, time.Second)
	want := testFiles()
	names := small(want)
	var files []treeFile
	for _, name := range names {
		u := p.sys.uint8Array.New(len(want[name].Data))
		js.CopyBytesToJS(u, want[name].Data)
		f := p.sys.window.Get("File").New([]any{u}, name)
		files = append(files, treeFile{path: name, size: int64(f.Get("size").Int()), mod: want[name].ModTime, content: blob{&p.sys, f}})
	}
	if err := fstest.TestFS(newTreeFS(files), names...); err != nil {
		t.Error(err)
	}
}
