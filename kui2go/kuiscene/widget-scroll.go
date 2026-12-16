package kuiscene

import (
	"github.com/soypat/kui"
	"github.com/soypat/kui/gesture"
)

// Scroll adds a container filling its parent that lays out its children along dir and
// scrolls them when they overflow it: with the mouse wheel, by dragging its content (a drag
// starting on a child that does not take drags itself, like a button) or by dragging its scroll
// bar. Add children to the returned node.
func (w *WidgetBuilder) Scroll(parent kui.Handle, dir kui.Direction) kui.Handle {
	style := kui.LayoutStyle{Direction: dir, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0), Gap: w.theme.Gap}
	// Leave room for the scroll bar so it does not cover content.
	if dir == kui.TopToBottom {
		style.ClipY = true
		style.Padding.Right = w.theme.ScrollBarSize
	} else {
		style.ClipX = true
		style.Padding.Bottom = w.theme.ScrollBarSize
	}
	b := w.b()
	h := b.Node(parent, w.kinds.Scroll, &style, &Visual{})
	b.SetFlags(h, FlagScrollable)
	return h
}

// ScrollView sets whether the whole view scrolls once the viewport is too small for it, instead of
// being cropped, see [FlagScrollable]. Call it at any time. Scrolling works as in containers added
// with [WidgetBuilder.Scroll], along both axes. The scroll bars go over the root's right and bottom
// padding: make it at least [Theme].ScrollBarSize so they do not cover content. It sets the root's
// kind and ClipX and ClipY of its style. Off, the default, scrolls back to the top left.
func (w *WidgetBuilder) ScrollView(on bool) {
	k := w.scene
	kind, flags, style := KindBox, k.Flags(k.Root())&^FlagScrollable, &k.mem.style[k.root]
	if on {
		kind, flags = w.kinds.Scroll, flags|FlagScrollable
	} else {
		style.Scroll = kui.Point{}
	}
	style.ClipX, style.ClipY = on, on
	k.mem.kind[k.root] = kind
	k.SetState(k.Root(), 0)
	k.SetFlags(k.Root(), flags)
}

// scrollThumb returns the thumb of a scroll bar of scroll container n and how many pixels of
// content moving it by one pixel scrolls. ok is false if the content does not overflow along the
// bar's axis or n does not scroll along it.
func (w *WidgetBuilder) scrollThumb(n kui.Handle, horizontal bool) (thumb kui.Rect, scale float32, ok bool) {
	k := w.scene
	i, err := k.resolve(n)
	if err != nil {
		return kui.Rect{}, 0, false
	}
	box, content, scroll := k.mem.box[i], k.mem.tree.Content[i], k.mem.style[i].Scroll
	x, y := k.overflows(i)
	size := w.theme.ScrollBarSize
	// Work along the scroll axis: length is the box's, extent the content's, offset the scroll.
	length, extent, offset, overflows := box.H, content.H, -scroll.Y, y
	if horizontal {
		length, extent, offset, overflows = box.W, content.W, -scroll.X, x
	}
	overflow := extent - length
	if !overflows || length <= 0 {
		return kui.Rect{}, 0, false
	}
	thumbLen := min(max(length*length/extent, 2*size), length)
	travel := length - thumbLen
	pos := offset / overflow * travel
	if horizontal {
		thumb = kui.Rect{X: box.X + pos, Y: box.Y + box.H - size, W: thumbLen, H: size}
	} else {
		thumb = kui.Rect{X: box.X + box.W - size, Y: box.Y + pos, W: size, H: thumbLen}
	}
	return thumb, overflow / max(travel, 1), true
}

func (w *WidgetBuilder) updateScroll(k *Scene, n kui.Handle, e *NodeEvent) {
	st := k.State(n)
	switch e.Kind {
	case gesture.Press:
		box := k.Bounds(n)
		p := kui.Point{X: box.X + e.X, Y: box.Y + e.Y}
		if thumb, _, ok := w.scrollThumb(n, false); ok && thumb.Contains(p) {
			st |= stateThumbY
		} else if thumb, _, ok := w.scrollThumb(n, true); ok && thumb.Contains(p) {
			st |= stateThumbX
		}
	case gesture.DragStart, gesture.Drag:
		if st&(stateThumbX|stateThumbY) == 0 {
			k.ScrollBy(n, -e.DX, -e.DY) // Pan: content follows the pointer.
		} else if _, scale, ok := w.scrollThumb(n, st&stateThumbX != 0); !ok {
			break
		} else if st&stateThumbX != 0 {
			k.ScrollBy(n, e.DX*scale, 0)
		} else {
			k.ScrollBy(n, 0, e.DY*scale)
		}
	case gesture.DragEnd, gesture.Release:
		st &^= stateThumbX | stateThumbY
	}
	k.SetState(n, st)
}

func (w *WidgetBuilder) paintScrollBar(k *Scene, n kui.Handle, l *kui.DrawList) {
	for _, horizontal := range [...]bool{false, true} {
		if thumb, _, ok := w.scrollThumb(n, horizontal); ok {
			l.Rect(n, thumb, w.theme.ScrollBar, kui.Radius(uint16(w.theme.ScrollBarSize/2)))
		}
	}
}
