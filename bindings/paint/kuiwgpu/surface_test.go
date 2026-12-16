package kuiwgpu

import (
	"errors"
	"testing"

	"github.com/oliverbestmann/webgpu/wgpu"
	"github.com/soypat/kui"
)

func TestSurfacePicks(t *testing.T) {
	srgb, unorm := wgpu.TextureFormatBGRA8UnormSrgb, wgpu.TextureFormatRGBA8Unorm
	if f := pickFormat([]wgpu.TextureFormat{srgb, unorm}); f != unorm {
		t.Errorf("format %v, want %v", f, unorm)
	}
	if f := pickFormat([]wgpu.TextureFormat{srgb}); f != srgb {
		t.Errorf("only format %v, want %v", f, srgb)
	}
	fifo, mailbox, immediate := wgpu.PresentModeFifo, wgpu.PresentModeMailbox, wgpu.PresentModeImmediate
	if m := pickPresentMode([]wgpu.PresentMode{fifo, immediate, mailbox}); m != mailbox {
		t.Errorf("present mode %v, want %v", m, mailbox)
	}
	if m := pickPresentMode([]wgpu.PresentMode{immediate}); m != fifo {
		t.Errorf("present mode without mailbox %v, want %v", m, fifo)
	}
	var s Surface
	if err := s.Configure(SurfaceConfig{}); !errors.Is(err, kui.ErrInvalidConfig) {
		t.Errorf("empty config: %v", err)
	}
	if err := s.Present(nil, nil, 1, 1, 1); !errors.Is(err, kui.ErrInvalidConfig) {
		t.Errorf("present unconfigured: %v", err)
	}
}
