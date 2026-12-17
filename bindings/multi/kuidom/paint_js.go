package kuidom

import (
	"syscall/js"

	"github.com/soypat/kui"
)

// PainterConfig configures a [Painter].
type PainterConfig struct {
	// Fonts draw the text of fonts, indexed by font. Use the same to measure text for layouts.
	Fonts Fonts
	// Images resolves image commands. May be nil. An image is read the first time it is drawn:
	// call [Painter.InvalidateImage] when its pixels change.
	Images kui.ImageSource
	// Custom, if set, returns the element to show for a custom command, i.e. a <video>, or
	// undefined for none. It is put in a box of the size of the command, which the element must
	// fill, i.e. with the CSS width:100%;height:100%. Custom is called when a node's command
	// first appears and when its data changes, not when it moves. An element can be at one
	// command at a time.
	Custom func(c *kui.DrawCmd) js.Value
}

// Painter paints kui draw lists with HTML elements, one for each command that paints something.
// Elements last while their node goes on drawing the same kind of command, and only those that
// changed are written, so a <video> goes on playing. Configure it with Configure.
type Painter struct {
	host   js.Value
	cfg    PainterConfig
	scale  float64   // Pixels of the screen per CSS pixel elements were last styled for.
	shown  []element // Elements of the last list, in its order.
	next   []element // Those of the list being painted, then the memory of the next.
	stack  []parent  // Clips being painted.
	css    []byte
	row    []byte // A row of a tinted image.
	styled int    // Elements written by the last Paint.
}

// element is the HTML element of a draw command.
type element struct {
	el, style js.Value
	parent    js.Value
	cmd       kui.DrawCmd // As styled, with zero A for text: where it was in its list. Zero if new.
	text      string
	x, y      float32  // Corner of parent.
	z         int      // Place within parent, from 1. Zero to be styled again.
	child     js.Value // Element of a custom command.
	image     *image
	claimed   bool // Moved to the next list.
}

// image is what the <canvas> of an image command shows.
type image struct {
	ctx, data, bytes js.Value // bytes is the memory of data, an ImageData.
	w, h             int
	id               uint32
	tint             kui.Color // Multiplied into the pixels, not its A.
	read             bool      // The canvas has the pixels of id.
}

type parent struct {
	el   js.Value
	x, y float32
	z    int // Commands so far.
}

// Configure makes p paint inside of host, an HTML element such as a <div>, whose other children it
// leaves alone. Removes what p painted before, if anything.
func (p *Painter) Configure(host js.Value, cfg PainterConfig) error {
	if !host.Truthy() {
		return kui.ErrInvalidConfig
	}
	for i := range p.shown {
		p.shown[i].el.Call("remove")
	}
	*p = Painter{host: host, cfg: cfg}
	contain(host)
	style := host.Get("style")
	style.Set("isolation", "isolate") // The order of elements is theirs.
	style.Set("overflow", "hidden")
	style.Set("overflow", "clip") // Better where there is, since nothing can scroll it.
	style.Set("userSelect", "none")
	style.Set("webkitUserSelect", "none")
	style.Set("webkitTextSizeAdjust", "100%") // Phones enlarge text otherwise.
	return nil
}

// contain makes positions of children of el relative to it.
func contain(el js.Value) {
	if p := js.Global().Call("getComputedStyle", el).Get("position").String(); p == "static" || p == "" {
		el.Get("style").Set("position", "relative")
	}
}

// InvalidateImage makes the next Paint read the pixels of image id again.
func (p *Painter) InvalidateImage(id uint32) {
	for i := range p.shown {
		if m := p.shown[i].image; m != nil && m.id == id {
			m.read = false
		}
	}
}

// Paint makes the host show l. It allocates for the elements that are new or changed.
func (p *Painter) Paint(l *kui.DrawList) {
	p.styled = 0
	if s := js.Global().Get("devicePixelRatio").Float(); s != p.scale {
		p.scale = s // Browsers round to pixels of the screen, so text moves.
		for i := range p.cfg.Fonts {
			for j := range p.cfg.Fonts[i].sizes {
				p.cfg.Fonts[i].sizes[j].placed = false
			}
		}
		for i := range p.shown {
			p.shown[i].z = 0
		}
	}
	p.next = p.next[:0]
	p.stack = append(p.stack[:0], parent{el: p.host})
	cmds, at := l.Cmds(), 0
	for i := range cmds {
		c := &cmds[i]
		if c.Op == kui.DrawClipPop {
			if len(p.stack) > 1 {
				p.stack = p.stack[:len(p.stack)-1]
			}
			continue
		}
		in := &p.stack[len(p.stack)-1]
		in.z++
		if !p.cfg.Fonts.visible(c) {
			continue
		}
		at = p.claim(c, at)
		e := &p.next[len(p.next)-1]
		p.update(e, c, l.TextOf(c), in)
		if c.Op == kui.DrawClipPush {
			p.stack = append(p.stack, parent{el: e.el, x: c.Rect.X, y: c.Rect.Y})
		}
	}
	for i := range p.shown {
		if e := &p.shown[i]; !e.claimed {
			e.el.Call("remove")
		}
	}
	clear(p.shown) // Lets go of the elements removed.
	p.shown, p.next = p.next, p.shown
}

// claim appends to p.next the element that painted the command of c in the last list, looking for it
// from element at on, or a new one. It returns where to look for that of the next command.
func (p *Painter) claim(c *kui.DrawCmd, at int) int {
	for n := range p.shown {
		i := at + n
		if i >= len(p.shown) {
			i -= len(p.shown)
		}
		if e := &p.shown[i]; !e.claimed && e.cmd.Node == c.Node && e.cmd.Op == c.Op {
			p.next = append(p.next, *e)
			e.claimed = true
			return i + 1
		}
	}
	tag := "div"
	if c.Op == kui.DrawImage {
		tag = "canvas"
	}
	el := js.Global().Get("document").Call("createElement", tag)
	p.next = append(p.next, element{el: el, style: el.Get("style")})
	return at
}

// update makes e show c, with text s, within in.
func (p *Painter) update(e *element, c *kui.DrawCmd, s []byte, in *parent) {
	if c.Op == kui.DrawImage {
		p.draw(e, c)
	} else if c.Op == kui.DrawCustom && p.cfg.Custom != nil && (e.cmd.Op == kui.DrawNone || e.cmd.A != c.A || e.cmd.B != c.B) {
		if child := p.cfg.Custom(c); !child.Equal(e.child) {
			e.child = child
			if child.Truthy() {
				e.el.Call("replaceChildren", child)
			} else {
				e.el.Call("replaceChildren")
			}
		}
	}
	cmd := *c
	if c.Op == kui.DrawText {
		cmd.A = 0
	}
	if !e.parent.Equal(in.el) {
		e.parent = in.el
		e.parent.Call("appendChild", e.el)
	} else if e.cmd == cmd && e.x == in.x && e.y == in.y && e.z == in.z && e.text == string(s) {
		return
	}
	if e.text != string(s) {
		e.text = string(s)
		e.el.Set("textContent", e.text)
	}
	e.cmd, e.x, e.y, e.z = cmd, in.x, in.y, in.z
	p.css = p.cfg.Fonts.style(p.css[:0], c, e.text, in.x, in.y, in.z)
	e.style.Set("cssText", string(p.css))
	p.styled++
}

// draw puts the pixels of image command c in the canvas of e, unless it has them.
func (p *Painter) draw(e *element, c *kui.DrawCmd) {
	m := e.image
	if m == nil {
		m = &image{ctx: e.el.Call("getContext", "2d")}
		e.image = m
	}
	tint := kui.RGB(c.Color.R, c.Color.G, c.Color.B)
	if c.Color == (kui.Color{}) {
		tint = kui.RGB(255, 255, 255)
	}
	if m.read && m.id == c.ImageID() && m.tint == tint {
		return
	}
	m.id, m.tint = c.ImageID(), tint
	var pix []byte
	var stride, w, h int
	if p.cfg.Images != nil {
		pix, stride, w, h, m.read = p.cfg.Images.Image(m.id)
	}
	if !m.read || w <= 0 || h <= 0 || stride < 4*w || len(pix) < (h-1)*stride+4*w {
		w, h, m.read = 0, 0, false // Nothing to show. Asks again in the next Paint.
	}
	if w != m.w || h != m.h {
		m.w, m.h = w, h
		e.el.Set("width", w)
		e.el.Set("height", h)
		if m.read {
			m.data = m.ctx.Call("createImageData", w, h)
			m.bytes = js.Global().Get("Uint8Array").New(m.data.Get("data").Get("buffer"))
		}
	}
	if !m.read {
		return
	}
	white := tint == kui.RGB(255, 255, 255)
	if white && stride == 4*w {
		js.CopyBytesToJS(m.bytes, pix[:4*w*h])
	} else {
		for y := range h {
			row := pix[y*stride : y*stride+4*w]
			if !white {
				p.row = append(p.row[:0], row...)
				row = p.row
				for x := 0; x < len(row); x += 4 {
					row[x] = multiply(row[x], tint.R)
					row[x+1] = multiply(row[x+1], tint.G)
					row[x+2] = multiply(row[x+2], tint.B)
				}
			}
			js.CopyBytesToJS(m.bytes.Call("subarray", 4*w*y, 4*w*(y+1)), row)
		}
	}
	m.ctx.Call("putImageData", m.data, 0, 0)
}

func multiply(a, b uint8) uint8 { return uint8((int(a)*int(b) + 127) / 255) }
