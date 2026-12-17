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
)

// secretRunes are in the texts written for passwords only, so wherever else one is, it leaked.
const secretRunes = "QЖΩ😈"

// secretTexts are written for passwords, which hold loginMax bytes, and plainFills for the rest.
var (
	secretTexts = []string{
		"", "Q", "Ω", "😈", "Q Ω Ж", "Q\tΩ\n", "\x00Q", "\xff\xfeQ\xc3", "\xce", strings.Repeat("Q", loginMax-1), strings.Repeat("Ω", loginMax/2),
		strings.Repeat("Q", loginMax+1), strings.Repeat("😈", loginMax/4) + "Q", strings.Repeat("Q", loginMax-1) + "😈", strings.Repeat("Ж ", 200),
	}
	plainFills = []string{"", "a", "ñ", "two words", "gopher", "\x01a\n", "\xffb", strings.Repeat("x", 16), strings.Repeat("ñ", 9), strings.Repeat("y", 300)}
)

// hostileCuts are values of the DX of text events, which tells how much the host cut.
var hostileCuts = []float32{0, 0, 0, 1, 9, -1, -1000, 1e30, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))}

// zSource is a [TextSource] that has text for any event: all of it is z.
type zSource struct{}

func (zSource) DrainTextEvent(dst []byte, e *kui.Event) int {
	return copy(dst, strings.Repeat("z", int(e.Len)))
}

const numCredOps = 14

// credFuzz drives a login UI as hosts and programs could, right or wrong, with ops decoded from
// bytes.
type credFuzz struct {
	*login
	label    string
	nodes    []kui.Handle // Every handle there was, removed or not, and others that never were.
	popup    kui.Handle
	isSecret map[kui.Handle]bool // Those made as passwords.
	trace    []string
	accepted int // Fills accepted and refused, for tests to know that both happen.
	refused  int
}

func newCredFuzz(t testing.TB, label string) *credFuzz {
	u := &credFuzz{login: newLogin(t, widgetFont, 0), label: label}
	u.paint.Reset(make([]kui.DrawCmd, 0, 512), make([]byte, 0, 1<<14))
	u.queue.Reset(make([]kui.Event, 16), make([]byte, 1<<12))
	root := u.k.Root()
	button := u.w.Button(root, "button")
	u.popup = u.w.Popup(button)
	inPopup := u.w.Credential(u.popup, kui.PurposeOneTimeCode, "", 16)
	signUp := u.w.Credential(root, kui.PurposeNewPassword, "", loginMax)
	slider := u.w.Slider(root, 0.5, 0)
	if err := u.w.Err(); err != nil {
		t.Fatal(err)
	}
	u.isSecret = map[kui.Handle]bool{u.password: true, signUp: true}
	u.nodes = []kui.Handle{
		u.password, u.user, u.search, signUp, inPopup, u.box, button, u.popup, slider, root,
		0, math.MaxUint32, kui.MakeHandle(0, 1), kui.MakeHandle(u.password.Index(), 2), kui.MakeHandle(16, 1), kui.MakeHandle(kui.MaxHandleIndex, 255),
	}
	u.login.step(t)
	return u
}

func (u *credFuzz) fatalf(t testing.TB, format string, args ...any) {
	t.Helper()
	ops := u.trace[max(len(u.trace)-24, 0):]
	t.Fatalf("%s: %s\nops:\n  %s", u.label, fmt.Sprintf(format, args...), strings.Join(ops, "\n  "))
}

// textFor returns a text to write for node n.
func (u *credFuzz) textFor(n kui.Handle, b byte) string {
	if u.isSecret[n] {
		return secretTexts[int(b)%len(secretTexts)]
	}
	return plainFills[int(b)%len(plainFills)]
}

// typeable returns s as entries take it: without control characters.
func typeable(s string) string {
	b := []byte(s)
	return string(slices.DeleteFunc(b, func(c byte) bool { return c < 0x20 || c == 0x7f }))
}

// told reports whether hosts are told of credential n.
func (u *credFuzz) told(n kui.Handle) bool {
	var dst [16]kui.TextInput
	return slices.ContainsFunc(dst[:u.w.Credentials(dst[:])], func(in kui.TextInput) bool { return in.Node == n })
}

// run performs an op of three bytes and checks what must hold after any.
func (u *credFuzz) run(t testing.TB, op, a, b byte) {
	k, w := u.k, u.w
	n := u.nodes[int(a)%len(u.nodes)]
	before := make(map[kui.Handle]string)
	for _, h := range u.nodes {
		before[h] = strings.Clone(k.Text(h))
	}
	focus := k.Focus()
	want := func(h kui.Handle, s string) {
		t.Helper()
		if got := k.Text(h); got != s {
			u.fatalf(t, "node %x has %q, want %q", h, got, s)
		}
	}
	src := TextSource(&u.queue)
	step := func(evs ...kui.Event) []NodeEvent {
		t.Helper()
		u.now += 1000 * ms
		for i := range evs {
			evs[i].Time = u.now
		}
		if err := k.Step(u.now, evs, src); err != nil {
			u.fatalf(t, "step: %v", err)
		}
		u.check(t)
		return k.Events()
	}
	drain := func() []kui.Event {
		evs := make([]kui.Event, 16)
		return evs[:u.queue.DrainEvents(evs)]
	}
	log := func(format string, args ...any) { u.trace = append(u.trace, fmt.Sprintf(format, args...)) }
	op %= numCredOps
	switch op {
	case 0, 1: // Text for a node: it has it whole or is as it was, and nothing else changes.
		if n == 0 {
			n = u.password // Text for none is typed.
		}
		s, cut := u.textFor(n, b), hostileCuts[int(b>>4)%len(hostileCuts)]
		log("fill %x with %q, cut %v", n, s, cut)
		if err := u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText, Node: n, DX: cut}, []byte(s)); err != nil {
			t.Fatal(err)
		}
		told, fits := u.told(n), len(s) <= k.TextCap(n) && !(cut > 0)
		evs := step(drain()...)
		_, changed := hasEvent(evs, n, EventChanged)
		failed := slices.ContainsFunc(k.Errors(), func(e ErrorEvent) bool {
			return e.Kind == ErrTextRefused && e.Node == n && (int(e.Need) > k.TextCap(n) || cut > 0)
		})
		if changed != (told && fits) || failed != (told && !fits) {
			u.fatalf(t, "told of it %v, it fits %v: changed %v, refused %v", told, fits, changed, failed)
		}
		if changed {
			u.accepted++
			before[n] = typeable(s)
		} else if failed {
			u.refused++
		}
		if k.Focus() != focus {
			u.fatalf(t, "the focus went from %x to %x", focus, k.Focus())
		}
		for h, s := range before {
			want(h, s)
		}
	case 2, 3: // A selection in a node and the text that replaces it, in one step or two.
		s, split := u.textFor(n, b), b&0x40 != 0
		start, size := int(a>>4), int(b>>4)
		log("select [%d,+%d) of %x, replacing it with %q, in two steps %v, other focus between %v", start, size, n, s, split, b&0x80 != 0)
		ev := events.Select(start, start+size)
		ev.Node = n
		u.queue.Push(ev)
		if err := u.queue.WriteTextEvent(kui.Event{Kind: kui.EventText}, []byte(s)); err != nil {
			t.Fatal(err)
		}
		evs := drain()
		if split {
			step(evs[0])
			if b&0x80 != 0 { // The program, meanwhile.
				k.SetFocus(u.nodes[int(a>>3)%len(u.nodes)])
			}
			evs = evs[1:]
		}
		if n == 0 {
			n = k.Focus() // That of none is for the focused one.
		}
		step(evs...)
		for h, s := range before {
			if h != n {
				want(h, s)
			}
		}
		if got := k.Text(n); u.isSecret[n] && got != before[n] && !strings.Contains(got, typeable(s)) {
			u.fatalf(t, "password %x went from %q to %q, without all of %q", n, before[n], got, s)
		}
	case 4:
		key, mods := opKeys[a&15], opMods[b&7]
		log("key %s%v", modsString(mods), key)
		step(withMods(mods, events.KeyDown(key)))
	case 5:
		s := u.textFor(n, b)
		c := k.TextCap(n)
		err := w.SetEntryText(n, s)
		log("set entry %x to %q: %v", n, s, err)
		if u.isSecret[n] && k.Valid(n) {
			if (err == ErrTextRefused) != (len(s) > c) {
				u.fatalf(t, "setting a password of %d bytes in %d: %v", len(s), c, err)
			} else if err == nil {
				before[n] = s
			}
			want(n, before[n])
		}
		step()
	case 6:
		f := []Flags{0, FlagHidden, FlagDisabled, FlagFocusable, FlagFocusable | FlagHidden, FlagFocusable | FlagDisabled, FlagFocusable | FlagScrollable, FlagFocusable}[b&7]
		if n == u.popup {
			f |= FlagModal
		}
		if b >= 64 {
			n, f = u.nodes[int(a)%6], FlagFocusable // Mostly back to normal, or little can be typed in.
		}
		if n != k.Root() {
			k.SetFlags(n, f)
		}
		log("flags %x: %b", n, f)
		step()
	case 7:
		if b < 24 { // Rarely, or there is nothing left.
			k.RemoveNode(n)
			log("remove %x", n)
		}
		step()
	case 8:
		p := kui.TextPurpose(b % 8)
		s := ""
		if b&0x80 != 0 {
			s = "Q"
			if !p.Secret() {
				s = "a"
			}
		}
		h := w.Credential(n, p, s, []int{0, 1, 16, loginMax, -1, 1 << 30, 64, 3}[b>>4&7])
		log("credential %v under %x: %x, %v", p, n, h, w.Err())
		w.b().ClearErr()
		if h != 0 {
			if len(u.nodes) < 64 {
				u.nodes = append(u.nodes, h)
			} else {
				u.nodes[32+int(a)%32] = h
			}
			u.isSecret[h], before[h] = p.Secret(), strings.Clone(k.Text(h)) // May be a handle of nodes that never was.
		}
		step()
	case 9:
		err := k.SetFocus(n)
		log("focus %x: %v", n, err)
		step()
	case 10:
		x, y := float32(a)*200/255, float32(b)*300/255
		log("drag from %v,%v", x, y)
		step(events.PointerDown(x, y, kui.ButtonPrimary), events.PointerMove(x+float32(int8(b)), y, 0), events.PointerUp(x, y, kui.ButtonPrimary))
	case 11: // Events no host should write, and text it does not have.
		ev := kui.Event{
			Kind: []kui.EventKind{kui.EventText, kui.EventPreedit, kui.EventSelect, EventFill, EventChanged, EventTimer, kui.EventFocus, kui.EventBlur}[b&7],
			Code: []uint32{0, 1, 'a', 0xd800, math.MaxInt32, math.MaxUint32, math.MaxUint32 - 3, 0x110000}[b>>3&7],
			Len:  []uint16{0, 1, 5, math.MaxUint16}[b>>6], DX: hostileCuts[int(a>>4)%len(hostileCuts)], Node: n,
		}
		if a&1 != 0 {
			ev.Node = 0
		}
		src = []TextSource{nil, zSource{}}[a>>1&1]
		log("event %+v with text of %T", ev, src)
		step(ev)
		// What is not text must not be taken for an empty one: passwords stay.
		if ev.Kind == kui.EventText && (ev.Len > 0 && src == nil || ev.Len == 0 && !utf8.ValidRune(rune(ev.Code))) {
			for h, s := range before {
				if u.isSecret[h] {
					want(h, s)
				}
			}
		}
	case 12:
		k.SetState(n, uint32(b)<<(a&15))
		log("state %x: %b", n, uint32(b)<<(a&15))
		step()
	case 13:
		if b&1 != 0 {
			show := b&0xe == 0xe // Seldom, since nothing else gets input.
			w.ShowPopup(u.popup, show)
			log("popup %v", show)
		} else {
			style := k.Style(k.Root())
			style.ClipY, style.Scroll.Y = true, -max(float32(b)-128, 0)*3
			k.SetStyle(k.Root(), &style)
			log("scroll to %v", -style.Scroll.Y)
		}
		step()
	}
	// Passwords do not grow but with text, above.
	for h, s := range before {
		if got := k.Text(h); op > 3 && op != 11 && u.isSecret[h] && len(got) > len(s) {
			u.fatalf(t, "password %x went from %q to %q", h, s, got)
		}
	}
}

// check checks what the scene tells hosts and that it tells no password.
func (u *credFuzz) check(t testing.TB) {
	t.Helper()
	k, w := u.k, u.w
	u.paint.Clear()
	if err := k.Paint(&u.paint); err != nil {
		u.fatalf(t, "paint: %v", err)
	}
	for i := range u.paint.Cmds() {
		c := &u.paint.Cmds()[i]
		if s := string(u.paint.TextOf(c)); strings.ContainsAny(s, secretRunes) || u.isSecret[c.Node] && strings.Trim(s, "*") != "" {
			u.fatalf(t, "painted %q for node %x", s, c.Node)
		}
	}
	reqs, text := k.Requests()
	if strings.ContainsAny(string(text), secretRunes) {
		u.fatalf(t, "requests %v have %q", reqs, text)
	}
	for _, h := range u.nodes {
		s := k.Text(h)
		if secret := w.isSecret(h); k.Valid(h) && secret != u.isSecret[h] {
			u.fatalf(t, "node %x is a password: %v", h, secret)
		} else if !secret && strings.ContainsAny(s, secretRunes) {
			u.fatalf(t, "node %x, not a password, has %q", h, s)
		}
	}
	in := func(what string, in kui.TextInput) {
		t.Helper()
		if !k.Valid(in.Node) || k.Kind(in.Node) != w.kinds.Entry {
			u.fatalf(t, "%s: %+v is of no entry", what, in)
		}
		if in.Purpose.Secret() != u.isSecret[in.Node] || in.Purpose > kui.PurposeOneTimeCode {
			u.fatalf(t, "%s: %+v is for %v", what, in, in.Purpose)
		}
		if in.Text != k.Text(in.Node) || in.Max != k.TextCap(in.Node) || len(in.Text) > in.Max || in.Start < 0 || in.End < in.Start || in.End > len(in.Text) ||
			utf8.ValidString(in.Text) && (!runeBoundary(in.Text, in.Start) || !runeBoundary(in.Text, in.End)) {
			u.fatalf(t, "%s: %+v", what, in)
		}
	}
	edited := w.TextInput()
	if edited.Node != 0 {
		in("edited", edited)
		if edited.Node != k.Focus() {
			u.fatalf(t, "edits %x with the focus at %x", edited.Node, k.Focus())
		}
	}
	var dst [16]kui.TextInput
	creds := dst[:w.Credentials(dst[:])]
	for i, c := range creds {
		in("credential", c)
		if c.Purpose == kui.PurposeText || slices.ContainsFunc(creds[:i], func(o kui.TextInput) bool { return o.Node == c.Node }) {
			u.fatalf(t, "credential %+v of %v", c, creds)
		}
	}
	if f := k.Focus(); f != 0 && (!k.Valid(f) || k.Flags(f)&FlagFocusable == 0) {
		u.fatalf(t, "the focus is at %x", f)
	}
}

func (u *credFuzz) runAll(t testing.TB, data []byte) {
	for ; len(data) >= 3; data = data[3:] {
		u.run(t, data[0], data[1], data[2])
	}
}

// TestCredentialsHostile runs what FuzzCredentials does with random ops.
func TestCredentialsHostile(t *testing.T) {
	accepted, refused := 0, 0
	for i := range *flagN {
		seed := *flagSeed + uint64(i)
		r := rand.New(rand.NewPCG(seed, 1))
		data := make([]byte, 3*r.IntN(200))
		for j := range data {
			data[j] = byte(r.Uint32())
		}
		u := newCredFuzz(t, fmt.Sprintf("seed %d", seed))
		u.runAll(t, data)
		accepted, refused = accepted+u.accepted, refused+u.refused
	}
	if accepted < *flagN/2 || refused < *flagN/2 {
		t.Errorf("only %d texts accepted and %d refused", accepted, refused)
	}
}

// FuzzCredentials has hosts and programs do anything to credentials: write text for nodes that were
// removed, hidden or never were, tell wrong what they cut, change the state of nodes... No password may
// be cut, nor be anywhere but in its entry.
func FuzzCredentials(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0, 1, 4, 4, 13, 2})
	f.Add([]byte{9, 2, 0, 6, 0, 1, 2, 0, 1})
	f.Add([]byte{9, 0, 0, 2, 0, 0xc1, 7, 0, 0, 8, 5, 2, 0, 16, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		newCredFuzz(t, "fuzz").runAll(t, data[:min(len(data), 3*300)])
	})
}
