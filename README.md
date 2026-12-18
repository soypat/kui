# kui

An ecosystem for building UI frameworks that can run anywhere.

kui has minimal logic, instead needing the user to plug in interfaces that are needed for UI frameworks to work like:

- [Font](./text.go): typeface metrics in font units: character map and glyph advances.
- [FontFace](./text.go): font rasterizing for CPU drawing, yields glyph alpha masks, line metrics and the advances of a text's glyphs in one call.
- [FontMeasurer](./text.go): text measuring so layout can size text before it is drawn, whole or up to each of its runes to place carets.
- [LayoutEngine](./layout.go): computes node geometry of a [Tree](./layout.go) within a viewport.
- [EventWriter](./events.go): producer end of an event queue, written to by platform input drivers.
- [EventReader](./events.go): consumer end of an event queue, drained by the UI to process input [Events](./events.go).
- [EventBuilder](./events.go): Not an interface per-se, but it is the contact point with devices such as keyboards, touch pads and mice.
- [DirLister](./dir.go): lists directories one at a time for file browsers, without allocating: entries are read in batches as values, with names packed into a caller arena and trimmed to a caller limit.

Example below all use local kuiscene implementation for style and theme.

## multiplatform example
One program, a list of tasks, that runs in a window painted with WebGPU and in a web page. What it needs of a
platform is in [hal.go](./bindings/multi/examples/multiplatform/hal.go), implemented once for each, which could be implemented for an arbitrary system i.e microcontroller running on spi touchscreen:
```sh
cd bindings
go run ./multi/examples/multiplatform        # Runs on desktop.
go run ./multi/examples/multiplatform/serve  # Runs in browser.
```

## webgpu example
GLFW window and events, WebGPU painting, lefevre text shaping:
```
cd bindings
go run ./paint/kuiwgpu/examples/window
```
![kuiscene on webgpu](./bindings/paint/kuiwgpu/examples/window/image.png)

## cogent-core example
```
cd bindings/multi/kuicogent/examples/window
go run .
```

## web page example
A page to sign up and log in, painted with HTML elements, that password managers fill and save:
```
cd bindings
go run ./multi/kuidom/examples/login
```



## kui2go

Package [`kui2go`](./kui2go/) contains implementations that are simple and straightforward enough to be provided inside of kui.
- [kui2go.EventSPSC](./kui2go/event-spsc.go): Single-Producer/Single-Consumer event queue, implements EventWriter and EventReader.
- [kui2go.TextFaces](./kui2go/text-faces.go): FontMeasurer over FontFaces indexed by font, measuring with the advances painters draw with.
- [kuiscene.Scene](./kui2go/kuiscene/scene.go): retained node tree with layout, hit testing, gesture routing, focus, timers, scrolling, text editing and painting.
- [kui2go.DirListing](./kui2go/dir-listing.go): lists and navigates directories through a DirLister into fixed memory, doing I/O only when polled.
- [kui2go.FSLister](./kui2go/dir-fs.go): DirLister over an `io/fs.FS` such as `os.DirFS`. Allocates, as io/fs does.
- [kui2go.AsyncLister](./kui2go/dir-async.go): DirLister that never blocks over several that do, i.e. of a network or a slow disk. The host says how they run, i.e. in goroutines.
- [kuiscene.FileBrowser](./kui2go/kuiscene/widget-files.go): directory navigator widget over a DirListing, painting only the entries in view.
- [kuibatch.Encoder](./kui2go/kuibatch/encode.go): batches draw lists into instanced quads and a glyph atlas for GPU painters, whatever their graphics API.
- [kui2go.LayoutBasic](./kui2go/layout-basic.go): A minimal layout engine that has been fuzzed against glay, which itself has been fuzzed against clayui. Has minor differences in layout with glay.

## bindings

Module [`bindings`](./bindings/) adapts third party libraries to kui's interfaces, depending only on kui. See README in directory.

## gesture
Package [`gesture`](./gesture/) contains gesture processing logic. Omitted from `kui` since its processing is

## Fuzzing
```
go test ./kui2go/kuiscene -run TestWidgetLaws -states 20000 -seed 7
go test ./kui2go -run TestLayoutBasicRandom -trees 50000
go test ./kui2go/kuiscene -fuzz FuzzWidgets -fuzztime 60s
```