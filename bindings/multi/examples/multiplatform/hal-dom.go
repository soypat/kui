//go:build js

package main

import (
	"syscall/js"

	"github.com/soypat/kui"
	"github.com/soypat/kui/bindings/multi/kuidom"
	"github.com/soypat/lefevre"
)

const platformName = "HTML elements"

// platform is a web page with an element of id "ui", see serve/main.go. The UI fills the page.
type platform struct {
	in      kuidom.Input
	fonts   kuidom.Fonts
	painter kuidom.Painter
}

func (p *platform) init(cfg *PlatformConfig, font *lefevre.Font, sys *system) error {
	doc := js.Global().Get("document")
	doc.Set("title", cfg.Title)
	host := doc.Call("getElementById", "ui")
	if !host.Truthy() {
		return kui.ErrInvalidConfig
	}
	host.Get("style").Set("cssText", "position:fixed;inset:0")
	err := p.in.Configure(host, kuidom.InputConfig{Events: cfg.Events, Nanotime: cfg.Nanotime})
	if err != nil {
		return err
	}
	p.fonts = make(kuidom.Fonts, 1)
	err = p.fonts[0].Configure(kuidom.FontConfig{Font: font, Data: cfg.Font, Name: "ui"})
	if err != nil {
		return err
	}
	return p.painter.Configure(host, kuidom.PainterConfig{Fonts: p.fonts, Custom: sys.element})
}

func (p *platform) close() { p.in.Close() }

func (p *platform) fontMeasurer() kui.FontMeasurer { return p.fonts }

// The program ends with the page.
func (p *platform) wait(deadline int64, ok bool) (running bool) {
	p.in.Wait(deadline, ok)
	return true
}

func (p *platform) wake() { p.in.Wake() }

func (p *platform) apply(reqs []kui.Request, text []byte) { p.in.Apply(reqs, text) }

func (p *platform) edit(t kui.TextInput) { p.in.Mirror(t, nil) }

func (p *platform) frame(changed bool) bool { return changed && p.in.Frame() }

func (p *platform) paint(l *kui.DrawList) error {
	p.painter.Paint(l)
	return nil
}
