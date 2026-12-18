// Command multiplatform is one kui program for the desktop and the browser: a list of tasks and the files
// of a server and of the user.
//   - main.go and ui.go are the program. They do not know where it runs.
//   - hal.go is all the program needs of a platform. The hal-*.go files implement the screen:
//     hal-glfw.go for windows and hal-dom.go for web pages. The sys-*.go files implement the files,
//     network and settings: sys-go.go for operating systems and sys-web.go for browsers. Build tags
//     choose one of each.
//   - files.go has the UI use any fs.FS without waiting for it, and package remotefs is that of a server.
//
// Run, from the bindings directory, first the server, which also has the web page, and then the
// program in a window:
//
//	go run ./multi/examples/multiplatform/serve
//	go run ./multi/examples/multiplatform
package main

import (
	"flag"
	"log"
	"time"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
	"golang.org/x/image/font/gofont/goregular"
)

func main() {
	server := flag.String("server", "http://localhost:8080", "address of the server. Web pages use their own")
	flag.Parse()
	start := time.Now()
	nanotime := func() int64 { return int64(time.Since(start)) }
	var queue kui2go.EventSPSC // Input, from the platform to the UI.
	check(queue.Reset(make([]kui.Event, 256), make([]byte, 4096)))

	var p Platform
	check(p.Init(PlatformConfig{
		Title: "kui multiplatform", Width: 560, Height: 720,
		Font: goregular.TTF, FontSizes: []uint16{titleSize, textSize, smallSize},
		Events: &queue, Nanotime: nanotime,
		App: "kui-multiplatform", Server: *server, Requests: 1, Stills: 1, Timeout: 10 * time.Second,
	}))
	defer p.Close()
	var ui app
	check(ui.configure(&queue, &p))

	for running := true; running; running = p.Wait(ui.scene.NextDeadline()) {
		p.Apply(ui.step(nanotime()))
		p.Edit(ui.widgets.TextInput())
		if p.Frame(ui.scene.NeedsPaint()) {
			if err := p.Paint(ui.paint()); err != nil {
				log.Println("paint:", err)
			}
		}
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
