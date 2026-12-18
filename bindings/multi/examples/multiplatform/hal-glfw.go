//go:build !js

package main

import (
	"math"
	"runtime"
	"slices"

	"github.com/go-gl/glfw/v3.4/glfw"
	"github.com/oliverbestmann/webgpu/wgpu"
	"github.com/oliverbestmann/webgpu/wgpuglfw"
	"github.com/soypat/kui"
	"github.com/soypat/kui/bindings/events/kuiglfw"
	"github.com/soypat/kui/bindings/fonts/kuilefevre"
	"github.com/soypat/kui/bindings/paint/kuiwgpu"
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/lefevre"
)

const platformName = "GLFW and WebGPU"

// GLFW must be used from the main OS thread.
func init() { runtime.LockOSThread() }

// platform is a GLFW window painted with WebGPU.
type platform struct {
	win *glfw.Window
	in  kuiglfw.Input
	sys *system // Has the stills.

	instance *wgpu.Instance
	surface  *wgpu.Surface // Of win.
	adapter  *wgpu.Adapter
	device   *wgpu.Device
	queue    *wgpu.Queue
	screen   kuiwgpu.Surface
	painter  kuiwgpu.Painter

	font  *lefevre.Font
	sizes []uint16 // Of the font, in logical pixels.
	face  kuilefevre.Face
	scale float32 // Pixels per logical pixel face has glyphs for.
	stale bool    // The last paint failed.
}

func (p *platform) init(cfg *PlatformConfig, font *lefevre.Font, sys *system) (err error) {
	p.sys = sys
	if err = glfw.Init(); err != nil {
		return err
	}
	glfw.WindowHint(glfw.ClientAPI, glfw.NoAPI) // WebGPU, not GL, draws the window.
	p.win, err = glfw.CreateWindow(cfg.Width, cfg.Height, cfg.Title, nil, nil)
	if err != nil {
		return err
	}
	err = p.in.Configure(p.win, kuiglfw.Config{Events: cfg.Events, Nanotime: cfg.Nanotime})
	if err != nil {
		return err
	}

	p.instance = wgpu.CreateInstance(nil)
	p.surface = p.instance.CreateSurface(wgpuglfw.GetSurfaceDescriptor(p.win))
	p.adapter, err = p.instance.RequestAdapter(&wgpu.RequestAdapterOptions{CompatibleSurface: p.surface})
	if err != nil {
		return err
	}
	p.device, err = p.adapter.RequestDevice(nil)
	if err != nil {
		return err
	}
	p.queue = p.device.GetQueue()
	err = p.screen.Configure(kuiwgpu.SurfaceConfig{Surface: p.surface, Adapter: p.adapter, Device: p.device})
	if err != nil {
		return err
	}

	p.font, p.sizes = font, slices.Clone(cfg.FontSizes)
	if err = p.rasterize(); err != nil {
		return err
	}
	return p.painter.Configure(kuiwgpu.Config{
		Device: p.device, Queue: p.queue, Format: p.screen.Format(), Faces: []kui.FontFace{&p.face},
		Images: sys, MaxImages: max(cfg.Stills, 1),
	})
}

func (p *platform) close() {
	p.painter.Close()
	p.queue.Release()
	p.device.Release()
	p.adapter.Release()
	p.surface.Release()
	p.instance.Release()
	p.win.Destroy()
	glfw.Terminate()
}

func (p *platform) fontMeasurer() kui.FontMeasurer { return kui2go.TextFaces{&p.face} }

func (p *platform) wait(deadline int64, ok bool) (running bool) {
	p.in.Wait(deadline, ok)
	p.in.Flush()
	return !p.win.ShouldClose()
}

func (p *platform) wake() { glfw.PostEmptyEvent() }

func (p *platform) apply(reqs []kui.Request, text []byte) { p.in.Apply(reqs, text) }

// GLFW only tells which keys are pressed and what they write: the UI does the editing.
func (p *platform) edit(t kui.TextInput) {}

func (p *platform) frame(changed bool) bool {
	return changed || p.stale || p.scale != p.in.Scale() || p.sys.changed
}

func (p *platform) paint(l *kui.DrawList) error {
	err := p.rasterize()
	if err == nil {
		p.sys.drawStills(l, p.scale, p.painter.InvalidateImage)
		width, height := p.in.FramebufferSize()
		err = p.screen.Present(&p.painter, l, width, height, p.scale)
	}
	p.stale = err != nil
	return err
}

// rasterize prepares the glyphs of the font for the scale of the window, which changes when it
// moves to another monitor.
func (p *platform) rasterize() error {
	scale := p.in.Scale()
	if scale == p.scale {
		return nil
	}
	p.scale = scale
	sizes := slices.Clone(p.sizes) // To measure text. The rest are to draw it.
	for _, size := range p.sizes {
		sizes = append(sizes, uint16(math.Round(float64(size)*float64(scale))))
	}
	return p.face.Configure(kuilefevre.Config{Font: p.font, Runes: latin1(), Sizes: sizes})
}

// latin1 returns the printable runes of Latin-1, and that of names cut short. Browsers draw any, but a face only
// those it was configured with.
func latin1() string {
	var runes []rune
	for r := ' '; r <= 'ÿ'; r++ {
		if r <= '~' || r >= '\u00a0' {
			runes = append(runes, r)
		}
	}
	return string(append(runes, '…'))
}
