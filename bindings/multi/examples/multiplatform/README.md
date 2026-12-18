# multiplatform

One kui program that runs in a desktop window and in a web page. It browses two filesystems, with the same
code on both: the files of a server and the files of the user. It also keeps a list of tasks.

From the [`bindings`](../../../) directory:

```
go run ./multi/examples/multiplatform/serve -dir ~/Pictures  # Server, with the web page: open the address it prints.
go run ./multi/examples/multiplatform                        # Window: GLFW and WebGPU. Says so if there is no server.
```

The server shares directory `-dir`, the current one by default, to be read by whoever can connect to it: only
programs of the same computer, unless `-http` says otherwise. It has no passwords.

## Filesystems

A filesystem is a Go [`fs.FS`](https://pkg.go.dev/io/fs#FS) everywhere, and nothing writes to one.

| | Window | Web page |
|---|---|---|
| `Platform.ServerFiles` | the server's, over HTTP | the same |
| `Platform.UserFiles` | all of the disk, from the home directory on | a directory that the user chooses |

- Their methods block, so call them in goroutines, as `Platform.Go` does. In a browser too: only the goroutine
  waits for `fetch`, not the page.
- The UI cannot wait, so it uses them through `Files`, which returns `kui.ErrWouldBlock` until there is an answer.
  It is what `kuiscene.FileBrowser` lists, and it does for any other `fs.FS`, i.e. that of a zip file. Directories
  are listed by a `kui2go.AsyncLister`, with at most 4 goroutines however slow the filesystem is.
- Files are read in parts: the beginning of a file of 2 GB takes 4 KB from the server.
- Nothing of the directory chosen in a browser is sent anywhere, though Chrome asks whether to "upload" it.
  Browsers tell of files only, so directories without any do not show.

## Settings

Tasks are kept for the next time: by the window in the user's configuration directory, i.e.
`~/.config/kui-multiplatform`, and by the page in the browser's `localStorage`.

## Files

- [main.go](./main.go): setup and main loop, the same on every platform.
- [ui.go](./ui.go): widgets, layout and logic.
- [hal.go](./hal.go): `Platform`, all that the program needs of a platform.
- [hal-glfw.go](./hal-glfw.go): the screen of `Platform` for windows, with kuiglfw and kuiwgpu.
- [hal-dom.go](./hal-dom.go): the screen of `Platform` for web pages, with kuidom.
- [sys-go.go](./sys-go.go): files, requests, images and settings of `Platform` for operating systems, with Go's standard library.
- [sys-web.go](./sys-web.go): the same for browsers, with `<input type=file>`, `fetch`, `<img>` and `localStorage`.
- [files.go](./files.go): `Files`, any `fs.FS` for a UI that cannot wait: a `kui2go.AsyncLister` that also reads files.
- [treefs.go](./treefs.go): an `fs.FS` of a list of files, as browsers give them.
- [remotefs](./remotefs/): an `fs.FS` over HTTP, both the server's side and the client's.
- [serve](./serve/main.go): a server that shares a directory, builds the web page and serves it.

`go test ./multi/examples/multiplatform` runs the same tests on the desktop and, if there is one, in Chrome.

## Adding a platform

Write a `hal-<name>.go` that defines `platformName` and the type `platform`, with the methods that
[hal.go](./hal.go) calls and documents. Give it a build tag, and exclude that tag in `hal-glfw.go`, which
is built for everything but `js`. It can use `sys-go.go` as is if it has Go's `net/http` and files. Otherwise
write a `sys-<name>.go` too, which defines the type `system`.
