# bindings

Adapters from third party libraries to kui's interfaces. Each directory is a role, named after
what its packages provide; each package binds one library and is named `kui` plus the library,
so it never clashes with the library's own package name. Bindings depend on kui only, never on
each other. All live in this module: a library is compiled only into programs importing its
binding.

- [events](./events/): input producers writing to a `kui.EventWriter`, and the platform services
  of the same library that a UI asks for with `kui.Request`s: cursor shape, clipboard, text input.
  - [kuiglfw](./events/kuiglfw/): GLFW 3.4 windows.
- [paint](./paint/): painters of `kui.DrawList`s on graphics APIs.
  - [kuigl](./paint/kuigl/): OpenGL 3.3 core, shaders written to the subset shared with OpenGL ES 3.0 and WebGL 2.
  - [kuiwgpu](./paint/kuiwgpu/): WebGPU with [oliverbestmann/webgpu](https://github.com/oliverbestmann/webgpu), the
    bindings Cogent Core uses: Vulkan, Metal, Direct3D 12 and OpenGL ES through wgpu-native, or the browser's WebGPU.
    `Surface` presents to a window, following its size. Pairs with kuiglfw: see [its example](./paint/kuiwgpu/examples/window/).

  Both GPU painters batch draw lists with [kuibatch](../kui2go/kuibatch/) and paint the same pixels.
- [layout](./layout/): `kui.LayoutEngine`s.
  - [kuiglay](./layout/kuiglay/): [glay](https://github.com/soypat/glay), a Go port of clay.
- [fonts](./fonts/): font libraries: `kui.Font` metrics, text shaping (glyph selection, advances,
  kerning) and measuring, and `kui.FontFace`s rasterizing glyphs. One role, since font libraries
  usually do all of these.
  - [kuilefevre](./fonts/kuilefevre/): outline fonts such as TrueType with [lefevre](https://github.com/soypat/lefevre).
- [image](./image/): `kui.ImageSource`s decoding image formats.
- [multi](./multi/): libraries filling several roles at once, bound by one package.
  - [kuicogent](./multi/kuicogent/): [Cogent Core](https://cogentcore.org/core): window events, painting with its painter and text measuring with its shaper. A module of its own, since Cogent Core requires Go 1.27.
  - [kuidom](./multi/kuidom/): web pages, for programs built with `GOOS=js GOARCH=wasm`: input of an HTML element, painting with HTML
    elements and text measuring, laid out as in a window. Text inputs are edited with the browser's own keyboard, input methods and
    clipboard, and credentials filled and saved by password managers: see [its example](./multi/kuidom/examples/login/). Its tests run in Chrome, if there is one.

  To write a program once for several platforms see [the multiplatform example](./multi/examples/multiplatform/), whose
  hal-*.go files adapt it to windows, with kuiglfw and kuiwgpu, and to web pages, with kuidom.
