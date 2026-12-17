package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"syscall/js"
	"time"

	"github.com/soypat/kui"
	"github.com/soypat/kui/bindings/multi/kuidom"
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/kui/kui2go/kuiscene"
	"github.com/soypat/lefevre"
	"golang.org/x/image/font/gofont/goregular"
)

// form is a view of the UI with credentials to send to the server.
type form struct {
	path           string // Of the server.
	box            kui.Handle
	user, password kui.Handle
	submit, other  kui.Handle // Buttons. The other one goes to the other form.
}

// reply is what the server said of the credentials sent.
type reply struct {
	from *form
	sent credentials
	err  error
}

func main() {
	// An element of its own, and not the page's body, where password managers put their menus: the UI
	// would get the presses of those.
	host := js.Global().Get("document").Call("getElementById", "ui")
	host.Get("style").Set("cssText", "position:fixed;inset:0")

	start := time.Now()
	nanotime := func() int64 { return int64(time.Since(start)) }
	var queue kui2go.EventSPSC
	check(queue.Reset(make([]kui.Event, 256), make([]byte, 4096)))
	var in kuidom.Input
	check(in.Configure(host, kuidom.InputConfig{Events: &queue, Nanotime: nanotime}))

	theme := kuiscene.DefaultTheme()
	theme.Text.Size = 16
	theme.Padding = 10
	theme.Mask = '•'
	font := new(lefevre.Font)
	check(font.LoadBytes(goregular.TTF, 0))
	fonts := make(kuidom.Fonts, 1)
	check(fonts[0].Configure(kuidom.FontConfig{Font: font, Data: goregular.TTF, Name: "go-regular"}))
	var painter kuidom.Painter
	check(painter.Configure(host, kuidom.PainterConfig{Fonts: fonts}))

	// The UI.
	var eng kui2go.LayoutBasic
	check(eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 64, FontMeasurer: fonts}))
	var k kuiscene.Scene
	check(k.Configure(kuiscene.Config{
		Memory: kuiscene.NewMemory(kuiscene.MemoryConfig{MaxNodes: 63, TextBytes: 4096, MaxEvents: 128}),
		Engine: &eng,
		RootStyle: kui.LayoutStyle{
			Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0),
			Padding: kui.InsetsAll(24), Gap: 12, AlignX: kui.AlignCenter, AlignY: kui.AlignMiddle,
		},
		RootVisual: kuiscene.Visual{Background: theme.Background},
	}))
	var w kuiscene.WidgetBuilder
	check(w.Configure(&k, kuiscene.WidgetConfig{Theme: theme, FontMeasurer: fonts}))

	const maxLen = 128
	view := func() kui.Handle {
		box := w.VBox(k.Root())
		style := k.Style(box)
		style.Width = kui.Grow(0, 320)
		k.SetStyle(box, &style)
		return box
	}
	newForm := func(path, title, other string, password kui.TextPurpose) *form {
		f := &form{path: path, box: view()}
		w.Label(f.box, title)
		w.Label(f.box, "Username")
		f.user = w.Credential(f.box, kui.PurposeUsername, "", maxLen)
		w.Label(f.box, "Password")
		f.password = w.Credential(f.box, password, "", maxLen)
		row := w.HBox(f.box)
		f.submit = w.Button(row, title)
		f.other = w.Button(row, other)
		return f
	}
	logIn := newForm("/login", "Log in", "Sign up instead", kui.PurposePassword)
	signUp := newForm("/signup", "Sign up", "Log in instead", kui.PurposeNewPassword)
	account := view()
	hello := w.Label(account, "")
	logOut := w.Button(account, "Log out")
	status := w.Label(k.Root(), "")
	check(w.Err())
	views := [...]kui.Handle{logIn.box, signUp.box, account}
	// show shows one view only, and tells s under it.
	show := func(view kui.Handle, s string) {
		for _, v := range views {
			flags := k.Flags(v) | kuiscene.FlagHidden
			if v == view {
				flags &^= kuiscene.FlagHidden
			}
			k.SetFlags(v, flags)
		}
		k.SetText(status, s)
	}
	show(logIn.box, "")

	replies := make(chan reply, 1)
	waiting := false
	submit := func(f *form) {
		c := credentials{Username: strings.Clone(k.Text(f.user)), Password: strings.Clone(k.Text(f.password))}
		if waiting {
			return
		} else if c.Username == "" || c.Password == "" {
			k.SetText(status, "Both are needed")
			return
		}
		body, err := json.Marshal(c)
		check(err)
		waiting = true
		k.SetText(status, "Asking the server...")
		go func() {
			replies <- reply{from: f, sent: c, err: post(f.path, body)}
			in.Wake()
		}()
	}

	var list kui.DrawList
	list.Reset(make([]kui.DrawCmd, 0, 256), make([]byte, 0, 4096))
	evs := make([]kui.Event, 256)
	var shown [4]kui.TextInput
	for {
		select {
		case r := <-replies:
			waiting = false
			if r.err != nil {
				k.SetText(status, r.err.Error())
				break
			}
			in.Submitted(r.sent.Username, r.sent.Password) // Before hiding them.
			w.SetEntryText(r.from.password, "")
			k.SetText(hello, "Hello, "+r.sent.Username)
			show(account, "")
		default:
		}
		n := queue.DrainEvents(evs)
		if err := k.Step(nanotime(), evs[:n], &queue); err != nil {
			k.SetText(status, err.Error())
		}
		in.Apply(k.Requests())
		for _, e := range k.Events() {
			if e.Kind != kuiscene.EventActivate {
				continue
			}
			switch e.Node {
			case logIn.user, logIn.password, logIn.submit:
				submit(logIn)
			case signUp.user, signUp.password, signUp.submit:
				submit(signUp)
			case logIn.other:
				show(signUp.box, "")
			case signUp.other, logOut:
				show(logIn.box, "")
			}
		}
		for _, e := range k.Errors() {
			if e.Kind == kuiscene.ErrTextRefused || e.Kind == kuiscene.ErrTextCut {
				k.SetText(status, "Too long")
			}
		}
		in.Mirror(w.TextInput(), shown[:w.Credentials(shown[:])])
		if k.NeedsPaint() && in.Frame() {
			list.Clear()
			check(k.Paint(&list))
			painter.Paint(&list)
		}
		in.Wait(k.NextDeadline())
	}
}

// post sends body to the server, returning what it says is wrong, if anything.
func post(path string, body []byte) error {
	origin := js.Global().Get("location").Get("origin").String()
	resp, err := http.Post(origin+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return errors.New("The server does not answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	problem, _ := io.ReadAll(resp.Body)
	return errors.New(strings.TrimSpace(string(problem)))
}
