package kuiscene

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
)

// login is a UI to log in with, and a search entry that is no credential.
type login struct {
	k              *Scene
	w              *WidgetBuilder
	box            kui.Handle // Parent of the credentials.
	user, password kui.Handle
	search         kui.Handle
	queue          kui2go.EventSPSC
	paint          kui.DrawList
	now            int64
}

const loginMax = 200 // Bytes of the password. More than masks there are, and of those that can be copied.

func newLogin(t testing.TB, font kui.FontMeasurer, mask rune) *login {
	t.Helper()
	theme := DefaultTheme()
	theme.Mask = mask
	eng := new(kui2go.LayoutBasic)
	u := &login{k: new(Scene), w: new(WidgetBuilder)}
	err := eng.Configure(kui2go.LayoutBasicConfig{MaxNodes: 16, FontMeasurer: font})
	if err == nil {
		err = u.k.Configure(Config{
			Memory:    NewMemory(MemoryConfig{MaxNodes: 15, TextBytes: 1024, MaxEvents: 32, RequestTextBytes: 100}),
			Engine:    eng,
			Viewport:  kui.Size{W: 200, H: 300},
			RootStyle: kui.LayoutStyle{Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0)},
		})
	}
	if err == nil {
		err = u.w.Configure(u.k, WidgetConfig{FontMeasurer: font, Theme: theme})
	}
	if err == nil {
		err = u.queue.Reset(make([]kui.Event, 16), make([]byte, 1024))
	}
	if err != nil {
		t.Fatal(err)
	}
	u.search = u.w.Entry(u.k.Root(), "", 16)
	u.box = u.w.VBox(u.k.Root())
	u.user = u.w.Credential(u.box, kui.PurposeUsername, "", 16)
	u.password = u.w.Credential(u.box, kui.PurposePassword, "", loginMax)
	if err := u.w.Err(); err != nil {
		t.Fatal(err)
	}
	u.paint.Reset(make([]kui.DrawCmd, 0, 64), make([]byte, 0, 1024))
	u.step(t)
	return u
}

// step steps the UI with evs, after what is queued, and paints it.
func (u *login) step(t testing.TB, evs ...kui.Event) []NodeEvent {
	t.Helper()
	u.now += 1000 * ms // Slower than a double tap.
	var buf [16]kui.Event
	all := append(buf[:u.queue.DrainEvents(buf[:])], evs...)
	for i := range all {
		all[i].Time = u.now
	}
	if err := u.k.Step(u.now, all, &u.queue); err != nil {
		t.Fatal(err)
	}
	u.paint.Clear()
	if err := u.k.Paint(&u.paint); err != nil {
		t.Fatal(err)
	}
	return u.k.Events()
}

// write queues s as text for node n, or for the focused one if it is zero.
func (u *login) write(t testing.TB, n kui.Handle, s string) {
	t.Helper()
	if err := u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText, Node: n}, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

// painted returns the texts painted for node n, and where.
func (u *login) painted(n kui.Handle) (s string, at []kui.Rect) {
	for i := range u.paint.Cmds() {
		if c := &u.paint.Cmds()[i]; c.Node == n && c.Op == kui.DrawText {
			s += string(u.paint.TextOf(c))
			at = append(at, c.Rect)
		}
	}
	return s, at
}

// TestPasswordHidden checks that neither what is painted nor requested of the host tells a password.
func TestPasswordHidden(t *testing.T) {
	for _, secret := range []string{"hunter2", "two words", "contraseña 世界 😀", strings.Repeat("long ", 30)} {
		u := newLogin(t, wideFont{}, 0)
		u.write(t, u.password, secret)
		u.step(t)
		u.k.SetFocus(u.password)
		u.step(t)
		ctrl := func(key kui.Key) kui.Event { return withMods(kui.KeyModCtrl, events.KeyDown(key)) }
		masked := strings.Repeat("*", utf8.RuneCountInString(secret))
		mask, _ := wideFont{}.Measure("*", &u.k.Visual(u.password).Text)
		for _, evs := range [][]kui.Event{{}, {ctrl(kui.KeyA)}, {ctrl(kui.KeyC)}, {ctrl(kui.KeyX)}, {withMods(kui.KeyModSuper, events.KeyDown(kui.KeyC))}} {
			u.step(t, evs...)
			got, at := u.painted(u.password)
			if got != masked {
				t.Fatalf("%q painted as %q", secret, got)
			}
			for i := 1; i < len(at); i++ {
				if at[i].X != at[i-1].X+at[i-1].W {
					t.Fatalf("%q painted at %v", secret, at)
				}
			}
			for _, c := range u.paint.Cmds() { // Selections and carets.
				if x := c.Rect.X - at[0].X; c.Node == u.password && c.Op == kui.DrawRect && c.Color != u.w.theme.Field && (x/mask != float32(int(x/mask)) || c.Rect.W != 1 && c.Rect.W != mask*float32(len(masked))) {
					t.Errorf("%q: %v is not at a mask, of width %v", secret, c.Rect, mask)
				}
			}
			if reqs, _ := u.k.Requests(); slices.ContainsFunc(reqs, func(r kui.Request) bool { return r.Kind == kui.RequestClipboardWrite }) {
				t.Errorf("%q can be copied", secret)
			}
			if u.k.Text(u.password) != secret {
				t.Fatalf("%q cut to %q", secret, u.k.Text(u.password))
			}
		}
		// Words are not told.
		for _, c := range []struct {
			evs   []kui.Event
			caret int
		}{
			{[]kui.Event{events.KeyDown(kui.KeyEnd), ctrl(kui.KeyArrowLeft)}, 0},
			{[]kui.Event{events.KeyDown(kui.KeyArrowRight), ctrl(kui.KeyArrowRight)}, len(secret)},
		} {
			u.step(t, c.evs...)
			if lo, hi := u.w.Selection(u.password); lo != c.caret || hi != c.caret {
				t.Errorf("%q: caret at [%d,%d), want %d", secret, lo, hi, c.caret)
			}
		}
		b := u.k.Bounds(u.password)
		down, up := events.PointerDown(b.X+20, b.Y+b.H/2, kui.ButtonPrimary), events.PointerUp(b.X+20, b.Y+b.H/2, kui.ButtonPrimary)
		u.step(t, down, up, down, up)
		if lo, hi := u.w.Selection(u.password); lo != 0 || hi != len(secret) {
			t.Errorf("%q: double click selects [%d,%d)", secret, lo, hi)
		}
		// The program cannot show it by mistake.
		u.k.SetState(u.password, 0)
		u.k.SetFlags(u.password, FlagFocusable)
		u.step(t)
		if got, _ := u.painted(u.password); got != masked || !u.w.TextInput().Purpose.Secret() {
			t.Errorf("%q painted as %q after changing its state", secret, got)
		}
		if err := u.w.SetEntryText(u.password, "x"); err != nil {
			t.Fatal(err)
		}
		u.step(t)
		if got, _ := u.painted(u.password); got != "*" {
			t.Errorf("password of a letter painted as %q", got)
		}
	}
}

// TestPasswordEditing checks that a password is edited as an entry is, but for words, at random: with
// a font whose letters are all as wide, carets and selections show in the same places.
func TestPasswordEditing(t *testing.T) {
	u, plain := newLogin(t, widgetFont, '•'), newLogin(t, widgetFont, 0)
	entry := plain.w.Entry(plain.k.Root(), "", 100)
	password := u.w.Credential(u.k.Root(), kui.PurposeNewPassword, "", 100)
	u.k.RemoveNode(u.box)
	plain.k.RemoveNode(plain.box)
	u.step(t)
	plain.step(t)
	if u.k.Bounds(password) != plain.k.Bounds(entry) {
		t.Fatal("not at the same place:", u.k.Bounds(password), plain.k.Bounds(entry))
	}
	rng := rand.New(rand.NewPCG(1, 2))
	texts := []string{"a", "ñ", "世界", " ", "two words", "x😀y"}
	keys := []kui.Key{kui.KeyArrowLeft, kui.KeyArrowRight, kui.KeyHome, kui.KeyEnd, kui.KeyBackspace, kui.KeyDelete}
	b := u.k.Bounds(password)
	for i := range 20000 {
		var evs []kui.Event
		switch op := rng.IntN(10); {
		case op < 3:
			s := texts[rng.IntN(len(texts))]
			lo, hi := plain.w.Selection(entry)
			if len(plain.k.Text(entry))-(hi-lo)+len(s) > 100 {
				continue // Refused, not cut.
			}
			u.write(t, 0, s)
			plain.write(t, 0, s)
		case op < 8:
			e := events.KeyDown(keys[rng.IntN(len(keys))])
			if rng.IntN(3) == 0 {
				e.KeyMods = kui.KeyModShift
			}
			evs = append(evs, e)
		default:
			x, y := b.X+b.W*rng.Float32(), b.Y+b.H/2
			to := b.X + b.W*rng.Float32()
			evs = append(evs, events.PointerDown(x, y, kui.ButtonPrimary), events.PointerMove(to, y, 0), events.PointerUp(to, y, kui.ButtonPrimary))
		}
		u.step(t, evs...)
		plain.step(t, evs...)
		lo, hi := u.w.Selection(password)
		wlo, whi := plain.w.Selection(entry)
		if got, want := u.k.Text(password), plain.k.Text(entry); got != want || lo != wlo || hi != whi {
			t.Fatalf("edit %d: %q [%d,%d), want %q [%d,%d)", i, got, lo, hi, want, wlo, whi)
		}
		rects := func(u *login, n kui.Handle) (r []kui.Rect) {
			for _, c := range u.paint.Cmds() {
				if c.Node == n && c.Op != kui.DrawText {
					r = append(r, c.Rect)
				}
			}
			return r
		}
		if got, want := rects(u, password), rects(plain, entry); !slices.Equal(got, want) {
			t.Fatalf("edit %d of %q: painted %v, want %v", i, u.k.Text(password), got, want)
		}
		_, at := u.painted(password)
		if _, want := plain.painted(entry); len(at) > 0 && (at[0].X != want[0].X || at[0].Y+at[0].H/2 != want[0].Y+want[0].H/2) {
			t.Fatalf("edit %d of %q: text at %v, want %v", i, u.k.Text(password), at, want)
		}
	}
}

// TestPasswordRefused checks that no password is cut.
func TestPasswordRefused(t *testing.T) {
	u := newLogin(t, widgetFont, 0)
	u.k.SetFocus(u.password)
	u.step(t)
	long := strings.Repeat("x", loginMax+1)
	for _, c := range []struct {
		name string
		do   func()
		need uint32
	}{
		{"pasted", func() { u.write(t, 0, long) }, 6 + loginMax + 1},
		{"pasted, cut by the host", func() { u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText, DX: 9}, []byte("x")) }, 6 + 1 + 9},
		{"filled", func() { u.write(t, u.password, long) }, loginMax + 1},
		{"filled, cut by the host", func() { u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText, Node: u.password, DX: 9}, []byte("x")) }, 1 + 9},
		{"set", func() {
			if err := u.w.SetEntryText(u.password, long); err != ErrTextRefused {
				t.Error("setting it:", err)
			}
		}, loginMax + 1},
	} {
		u.w.SetEntryText(u.password, "")
		u.write(t, u.password, "before")
		u.step(t)
		c.do()
		evs := u.step(t)
		if got := u.k.Text(u.password); got != "before" {
			t.Errorf("%s: %q", c.name, got)
		}
		if _, changed := hasEvent(evs, u.password, EventChanged); changed {
			t.Errorf("%s: changed", c.name)
		}
		if want := []ErrorEvent{{Node: u.password, Need: c.need, Kind: ErrTextRefused}}; !slices.Equal(u.k.Errors(), want) {
			t.Errorf("%s: errors %v, want %v", c.name, u.k.Errors(), want)
		}
	}
	u.write(t, u.password, long[1:])
	if u.step(t); u.k.Text(u.password) != long[1:] || len(u.k.Errors()) != 0 {
		t.Errorf("the longest: %d bytes, errors %v", len(u.k.Text(u.password)), u.k.Errors())
	}
	if u.w.Credential(u.k.Root(), kui.PurposePassword, "four", 3) == 0 || u.w.Err() != ErrTextRefused {
		t.Error("created with too long a password:", u.w.Err())
	}
	u.w.b().ClearErr()
	if u.w.Credential(u.k.Root(), kui.PurposeOneTimeCode+1, "", 3) != 0 || u.w.Err() != kui.ErrInvalidConfig {
		t.Error("created for an unknown purpose:", u.w.Err())
	}
}

// TestFill fills entries as password managers do, in all the states they can be.
func TestFill(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(u *login)
		want  bool
	}{
		{"nothing focused", func(u *login) {}, true},
		{"another focused", func(u *login) { u.k.SetFocus(u.search) }, true},
		{"username focused", func(u *login) { u.k.SetFocus(u.user) }, true},
		{"password focused", func(u *login) { u.k.SetFocus(u.password) }, true},
		{"had text", func(u *login) { u.w.SetEntryText(u.user, "old"); u.w.SetEntryText(u.password, "longer than the new") }, true},
		{"hidden", func(u *login) { u.k.SetFlags(u.box, FlagHidden) }, false},
		{"disabled", func(u *login) { u.k.SetFlags(u.box, FlagDisabled) }, false},
		{"removed", func(u *login) { u.k.RemoveNode(u.box) }, false},
		{"under a popup", func(u *login) { u.w.ShowPopup(u.w.Popup(u.search), true) }, false},
		{"scrolled out of view", func(u *login) {
			style := u.k.Style(u.k.Root())
			style.ClipY, style.Scroll.Y = true, -500
			u.k.SetStyle(u.k.Root(), &style)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newLogin(t, widgetFont, 0)
			c.setup(u)
			u.step(t)
			focus, user, password := u.k.Focus(), strings.Clone(u.k.Text(u.user)), strings.Clone(u.k.Text(u.password))
			var creds [4]kui.TextInput
			n := u.w.Credentials(creds[:])
			if (n == 2) != c.want || n != 0 && n != 2 {
				t.Fatalf("%d credentials", n)
			}
			u.write(t, u.user, "gopher")
			u.write(t, u.password, "hunter 2")
			u.write(t, u.search, "gopher")
			evs := u.step(t)
			if c.want {
				user, password = "gopher", "hunter 2"
			}
			_, userChanged := hasEvent(evs, u.user, EventChanged)
			_, passwordChanged := hasEvent(evs, u.password, EventChanged)
			if got, gotp := u.k.Text(u.user), u.k.Text(u.password); got != user || gotp != password || userChanged != c.want || passwordChanged != c.want {
				t.Errorf("filled %q %v, %q %v", got, userChanged, gotp, passwordChanged)
			}
			if u.k.Focus() != focus || u.k.Text(u.search) != "" {
				t.Errorf("focus went from %v to %v, and the search is %q", focus, u.k.Focus(), u.k.Text(u.search))
			}
			if in := u.w.TextInput(); in.Purpose != kui.PurposeText && (in.Start != len(in.Text) || in.End != len(in.Text)) {
				t.Errorf("caret is not after what was filled: %+v", in)
			}
			n = u.w.Credentials(creds[:])
			for i, want := range []kui.TextInput{
				{Node: u.user, Text: user, Purpose: kui.PurposeUsername, Max: 16},
				{Node: u.password, Text: password, Purpose: kui.PurposePassword, Max: loginMax},
			} {
				if got := creds[i]; i < n && (got.Node != want.Node || got.Text != want.Text || got.Purpose != want.Purpose || got.Max != want.Max || got.Box.Empty()) {
					t.Errorf("credential %d: %+v, want %+v", i, got, want)
				}
			}
			u.write(t, u.password, "") // Emptied.
			u.step(t)
			if c.want && u.k.Text(u.password) != "" {
				t.Errorf("emptied, has %q", u.k.Text(u.password))
			}
			if got := u.w.Credentials(creds[:1]); got != min(n, 1) {
				t.Errorf("%d credentials with room for one", got)
			}
		})
	}
	u := newLogin(t, widgetFont, 0)
	u.k.SetFocus(u.password)
	var creds [2]kui.TextInput
	if allocs := testing.AllocsPerRun(100, func() {
		u.write(t, u.user, "gopher")
		u.write(t, u.password, "hunter 2")
		u.step(t)
		u.w.Credentials(creds[:])
	}); allocs != 0 {
		t.Error("allocations:", allocs)
	}
}

// TestSelectFocuses checks that a selection the host makes in an entry gives it the focus, for the text
// after it to be typed there, if it can have it.
func TestSelectFocuses(t *testing.T) {
	u := newLogin(t, widgetFont, 0)
	edit := func(n kui.Handle, start, end int, s string) []NodeEvent {
		ev := events.Select(start, end)
		ev.Node = n
		u.queue.WriteEvents([]kui.Event{ev})
		u.write(t, 0, s)
		return u.step(t)
	}
	edit(u.user, 0, 0, "gopher")
	evs := edit(u.password, 0, 0, "hunter2")
	if _, out := hasEvent(evs, u.user, EventFocusOut); !out || u.k.Focus() != u.password {
		t.Error("the focus did not go to the password")
	}
	if edit(u.password, 0, 6, "x"); u.k.Text(u.user) != "gopher" || u.k.Text(u.password) != "x2" {
		t.Errorf("username %q, password %q", u.k.Text(u.user), u.k.Text(u.password))
	}
	u.k.SetFlags(u.user, FlagFocusable|FlagDisabled)
	ev := events.Select(0, 2)
	ev.Node = u.user
	if u.step(t, ev); u.k.Focus() != u.password {
		t.Error("the focus left for a disabled entry")
	}
	if lo, hi := u.w.Selection(u.password); lo != 1 || hi != 1 {
		t.Errorf("selecting in a disabled entry selects [%d,%d) of the password", lo, hi)
	}
}

// TestTextAstray checks that text the host writes after selecting in a password goes nowhere else, as
// when the program hides the password and focuses another entry between the host writing them and the
// step.
func TestTextAstray(t *testing.T) {
	for _, c := range []struct {
		name            string
		before, between func(u *login)
		want            string
	}{
		{"nothing happens", func(u *login) {}, func(u *login) {}, "hunter2"},
		{"hidden", func(u *login) { u.k.SetFlags(u.box, FlagHidden); u.k.SetFocus(u.search) }, func(u *login) {}, ""},
		{"removed", func(u *login) { u.k.RemoveNode(u.password); u.k.SetFocus(u.search) }, func(u *login) {}, ""},
		{"focus moved", func(u *login) {}, func(u *login) { u.k.SetFocus(u.search) }, ""},
		{"focus moved and hidden", func(u *login) {}, func(u *login) { u.k.SetFocus(u.search); u.k.SetFlags(u.box, FlagHidden) }, ""},
	} {
		u := newLogin(t, widgetFont, 0)
		u.k.SetFocus(u.password)
		u.step(t)
		c.before(u)
		ev := events.Select(0, 0)
		ev.Node = u.password
		u.step(t, ev)
		c.between(u)
		u.write(t, 0, "hunter")
		u.write(t, 0, "2")
		u.step(t)
		if got, search := u.k.Text(u.password), u.k.Text(u.search); got != c.want || search != "" {
			t.Errorf("%s: password %q, search %q", c.name, got, search)
		}
		// What the user does after is as ever.
		u.k.SetFocus(u.search)
		u.step(t, events.KeyDown(kui.KeyA), events.Rune('a'), events.Rune('b'))
		if got := u.k.Text(u.search); got != "ab" {
			t.Errorf("%s: typing after leaves %q", c.name, got)
		}
	}
}

// TestTextUnreadable checks that text that cannot be read, or whose length the host tells wrong, does
// not empty nor cut a password.
func TestTextUnreadable(t *testing.T) {
	const had = "hunter2"
	for _, node := range []bool{false, true} { // Typed and filled.
		u := newLogin(t, widgetFont, 0)
		u.w.SetEntryText(u.password, had)
		u.k.SetFocus(u.password)
		u.step(t, withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyA)))
		var target kui.Handle
		if node {
			target = u.password
		}
		for _, ev := range []kui.Event{{Len: 4}, {Code: 0xd800}, {Code: math.MaxUint32}} {
			ev.Kind, ev.Node = kui.EventText, target
			if err := u.k.Step(u.now, []kui.Event{ev}, nil); err != nil {
				t.Fatal(err)
			}
			if got := u.k.Text(u.password); got != had {
				t.Errorf("%+v leaves %q", ev, got)
			}
		}
		for _, cut := range []float32{-1000, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), 1e30} {
			u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText, Node: target, DX: cut}, []byte(strings.Repeat("x", loginMax+1)))
			u.step(t)
			if got := u.k.Text(u.password); got != had || len(u.k.Errors()) != 1 || u.k.Errors()[0].Need <= loginMax {
				t.Errorf("cut by %v leaves %d bytes, errors %v", cut, len(got), u.k.Errors())
			}
		}
	}
}

// TestPurposeState checks that entries are for what they were made for whatever programs do to their
// state, also after configuring the widgets again, as to change their theme.
func TestPurposeState(t *testing.T) {
	u := newLogin(t, widgetFont, 0)
	entries := []struct {
		node    kui.Handle
		purpose kui.TextPurpose
	}{{u.search, kui.PurposeText}, {u.user, kui.PurposeUsername}, {u.password, kui.PurposePassword}}
	check := func(when string) {
		t.Helper()
		for _, e := range entries {
			u.k.SetFocus(0) // Configuring the widgets ends editing, not focus.
			u.k.SetFocus(e.node)
			u.step(t)
			if in := u.w.TextInput(); in.Node != e.node || in.Purpose != e.purpose {
				t.Errorf("%s: %+v, want node %x for %v", when, in, e.node, e.purpose)
			}
		}
		var creds [4]kui.TextInput
		if n := u.w.Credentials(creds[:]); n != 2 || creds[0].Node != u.user || creds[1].Node != u.password {
			t.Errorf("%s: credentials %+v", when, creds[:n])
		}
	}
	check("made")
	for bit := range 33 {
		state := uint32(1) << bit
		if bit == 32 {
			state = math.MaxUint32
		}
		for _, e := range entries {
			u.k.SetState(e.node, state)
		}
		check(fmt.Sprintf("with state %x", state))
	}
	u.w.SetEntryText(u.password, "hunter2")
	if err := u.w.Configure(u.k, WidgetConfig{FontMeasurer: widgetFont}); err != nil {
		t.Fatal(err)
	}
	check("configured again")
	u.k.SetFocus(u.password)
	u.step(t, withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyA)), withMods(kui.KeyModCtrl, events.KeyDown(kui.KeyC)))
	got, _ := u.painted(u.password)
	if reqs, _ := u.k.Requests(); got != "*******" || slices.ContainsFunc(reqs, func(r kui.Request) bool { return r.Kind == kui.RequestClipboardWrite }) {
		t.Errorf("configured again, paints %q and requests %v", got, reqs)
	}

	// Labels made where credentials were are none.
	used := []int{u.user.Index(), u.password.Index()}
	u.k.RemoveNode(u.box)
	for len(used) > 0 {
		n := u.w.Label(u.k.Root(), "plain")
		if n == 0 {
			t.Fatal("not made where credentials were:", used, u.w.Err())
		}
		used = slices.DeleteFunc(used, func(i int) bool { return i == n.Index() })
		u.step(t)
		if got, _ := u.painted(n); got != "plain" || u.w.purpose(n) != kui.PurposeText || u.w.Credentials(make([]kui.TextInput, 1)) != 0 {
			t.Errorf("node %x made after removing credentials paints %q and is for %v", n, got, u.w.purpose(n))
		}
	}
}

// TestCredentialsHidden checks that hosts are not told of credentials the program hides after a step,
// edited or not: without waiting for the next, which may not come until the user does something.
func TestCredentialsHidden(t *testing.T) {
	u := newLogin(t, widgetFont, 0)
	u.k.SetFocus(u.password)
	u.step(t)
	if in := u.w.TextInput(); in.Node != u.password {
		t.Fatalf("edited: %+v", in)
	}
	u.k.SetFlags(u.box, FlagHidden)
	var creds [2]kui.TextInput
	if in := u.w.TextInput(); in != (kui.TextInput{}) || u.w.Credentials(creds[:]) != 0 {
		t.Errorf("hidden: edits %+v", in)
	}
}
