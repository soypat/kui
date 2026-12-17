package kuidom

import (
	"strconv"
	"syscall/js"

	"github.com/soypat/kui"
)

// Configure gives the browser the font of cfg and waits for it to be ready, so it must not be
// called by a callback of JavaScript. It returns the browser's error if it does not take the
// font's file.
func (f *Font) Configure(cfg FontConfig) error {
	if cfg.Font == nil || cfg.Font.UnitsPerEm() <= 0 || len(cfg.Data) == 0 || cfg.Name == "" {
		return kui.ErrInvalidConfig
	}
	for _, r := range cfg.Name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return kui.ErrInvalidConfig
		}
	}
	data := js.Global().Get("Uint8Array").New(len(cfg.Data))
	js.CopyBytesToJS(data, cfg.Data)
	face := js.Global().Get("FontFace").New(cfg.Name, data)
	if err := await(face.Call("load")); err != nil {
		return err
	}
	if f.close != nil {
		f.close()
	}
	doc := js.Global().Get("document")
	doc.Get("fonts").Call("add", face)
	ctx := doc.Call("createElement", "canvas").Call("getContext", "2d")
	*f = Font{src: cfg.Font, name: "'" + cfg.Name + "'"}
	f.close = func() { doc.Get("fonts").Call("delete", face) }
	f.width = func(size uint16, s string) float64 {
		ctx.Set("font", strconv.Itoa(int(size))+"px "+f.name)
		ctx.Set("fontKerning", "none")
		return ctx.Call("measureText", s).Get("width").Float()
	}
	f.baseline = func(size uint16, line int) float64 {
		// The bottom of a box in a line is at its baseline.
		div, mark := doc.Call("createElement", "div"), doc.Call("createElement", "span")
		css := append([]byte(nil), "position:absolute;left:0;top:0;padding:0;border:0;visibility:hidden;"...)
		div.Get("style").Set("cssText", string(f.font(css, size, line)))
		mark.Get("style").Set("cssText", "display:inline-block;width:1px;height:0")
		div.Call("appendChild", mark)
		doc.Get("body").Call("appendChild", div)
		y := mark.Call("getBoundingClientRect").Get("bottom").Float() - div.Call("getBoundingClientRect").Get("top").Float()
		div.Call("remove")
		return y
	}
	return nil
}

// await waits for a promise to be fulfilled, and returns its error if it is rejected.
func await(promise js.Value) error {
	done := make(chan error, 1)
	fulfilled := js.FuncOf(func(js.Value, []js.Value) any { done <- nil; return nil })
	rejected := js.FuncOf(func(_ js.Value, a []js.Value) any { done <- js.Error{Value: a[0]}; return nil })
	defer fulfilled.Release()
	defer rejected.Release()
	promise.Call("then", fulfilled, rejected)
	return <-done
}
