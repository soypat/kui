package kuiwgpu

import (
	"fmt"
	"slices"

	"github.com/oliverbestmann/webgpu/wgpu"
	"github.com/soypat/kui"
)

// SurfaceConfig configures a [Surface].
type SurfaceConfig struct {
	// Surface is the window's surface, i.e. from the wgpuglfw package. Required. The caller
	// releases it.
	Surface *wgpu.Surface
	// Adapter tells the formats and present modes Surface supports. Required.
	Adapter *wgpu.Adapter
	// Device is the one of the [Painter] that paints the surface. Required.
	Device *wgpu.Device
}

// Surface presents draw lists on a window's surface, following the window's size.
//
// The newest frame replaces those not shown yet (mailbox) where supported. Presenting in order
// (FIFO) instead makes resized windows lag: each size takes new textures, so presenting does not
// wait for the screen, and compositors replay every size queued long after the user let go.
// Mailbox does not wait either: loops should limit their frames, i.e. with kuiglfw's Input.Wait.
type Surface struct {
	surface *wgpu.Surface
	device  *wgpu.Device
	cfg     wgpu.SurfaceConfiguration
}

// Configure chooses the format and present mode of the surface. The first [Surface.Present]
// sizes it.
func (s *Surface) Configure(cfg SurfaceConfig) error {
	if cfg.Surface == nil || cfg.Adapter == nil || cfg.Device == nil {
		return kui.ErrInvalidConfig
	}
	caps := cfg.Surface.GetCapabilities(cfg.Adapter)
	if len(caps.Formats) == 0 || len(caps.AlphaModes) == 0 {
		return kui.ErrInvalidConfig // The adapter cannot present to the surface.
	}
	*s = Surface{surface: cfg.Surface, device: cfg.Device, cfg: wgpu.SurfaceConfiguration{
		Usage:       wgpu.TextureUsageRenderAttachment,
		Format:      pickFormat(caps.Formats),
		PresentMode: pickPresentMode(caps.PresentModes),
		AlphaMode:   caps.AlphaModes[0],
	}}
	return nil
}

// Format returns the format of the surface's textures, for [Config.Format].
func (s *Surface) Format() wgpu.TextureFormat { return s.cfg.Format }

// Present paints l with p on the surface's next texture, over black, and shows it. The window's
// framebuffer is width by height pixels, with scale pixels per logical pixel of l. Nothing is
// done for a minimized window, of zero size. After an error, i.e. of a surface outdated or
// lost, the surface is configured again: paint again next frame.
func (s *Surface) Present(p *Painter, l *kui.DrawList, width, height int, scale float32) error {
	if s.surface == nil {
		return kui.ErrInvalidConfig
	}
	if width <= 0 || height <= 0 {
		return nil
	}
	if s.cfg.Width != uint32(width) || s.cfg.Height != uint32(height) {
		s.cfg.Width, s.cfg.Height = uint32(width), uint32(height)
		s.surface.Configure(s.device, &s.cfg)
	}
	err := s.present(p, l, width, height, scale)
	if err != nil {
		s.surface.Configure(s.device, &s.cfg)
	}
	return err
}

func (s *Surface) present(p *Painter, l *kui.DrawList, width, height int, scale float32) error {
	st, err := s.surface.TryGetCurrentTexture()
	if err != nil {
		return err
	}
	tex, ok := st.Get()
	if !ok {
		if tex != nil {
			tex.Release()
		}
		return fmt.Errorf("surface texture status %v", st.Status)
	}
	defer tex.Release() // After Present.
	view, err := tex.TryCreateView(nil)
	if err != nil {
		return err
	}
	defer view.Release()
	p.Clear(kui.RGB(0, 0, 0))
	if err := p.Paint(view, l, width, height, scale); err != nil {
		return err
	}
	s.surface.Present()
	return nil
}

// pickFormat returns a surface format storing kui's colors as they are, if there is one: sRGB
// formats blend in linear light.
func pickFormat(formats []wgpu.TextureFormat) wgpu.TextureFormat {
	for _, f := range formats {
		if f == wgpu.TextureFormatBGRA8Unorm || f == wgpu.TextureFormatRGBA8Unorm {
			return f
		}
	}
	return formats[0]
}

// pickPresentMode returns mailbox if supported, else FIFO, which every surface supports.
func pickPresentMode(modes []wgpu.PresentMode) wgpu.PresentMode {
	if slices.Contains(modes, wgpu.PresentModeMailbox) {
		return wgpu.PresentModeMailbox
	}
	return wgpu.PresentModeFifo
}
