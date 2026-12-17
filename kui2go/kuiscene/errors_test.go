package kuiscene

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
)

// TestErrors makes a scene run out of each thing it has a limit of, outside and inside of Step,
// checking what it reports. The fixture's scene has 256 bytes of text, 256 of request text, 8
// requests and 8 timers.
func TestErrors(t *testing.T) {
	const used = 42 // Bytes of text of the fixture's nodes.
	long := strings.Repeat("x", 300)
	for _, c := range []struct {
		kind ErrorKind
		need uint32
		do   func(f *fixture, n kui.Handle) error // Fails at node n, then at others.
	}{
		{ErrTextBytes, used + 300, func(f *fixture, n kui.Handle) error {
			err := f.k.SetText(n, long)
			f.k.SetText(f.items[0], long+"x")
			return err
		}},
		{ErrTextBytes, used + 400, func(f *fixture, n kui.Handle) error { return f.k.ReserveText(n, 400) }},
		{ErrRequestText, 306, func(f *fixture, n kui.Handle) error {
			f.k.Request(kui.Request{Kind: kui.RequestClipboardWrite, Node: n}, "copied")
			return f.k.Request(kui.Request{Kind: kui.RequestClipboardWrite, Node: n}, long)
		}},
		{ErrMaxRequests, 0, func(f *fixture, n kui.Handle) error {
			for range 8 {
				if err := f.k.Request(kui.Request{Kind: kui.RequestCursor}, ""); err != nil {
					return err
				}
			}
			err := f.k.Request(kui.Request{Kind: kui.RequestClipboardRead, Node: n}, "")
			f.k.Request(kui.Request{Kind: kui.RequestCursor}, "")
			return err
		}},
		{ErrMaxTimers, 0, func(f *fixture, n kui.Handle) error {
			for code := range uint32(8) {
				if err := f.k.SetTimer(f.items[0], code, 1e15); err != nil {
					return err
				}
			}
			return f.k.SetTimer(n, 0, 1e15)
		}},
		{ErrMaxEvents, 0, func(f *fixture, n kui.Handle) error {
			for len(f.k.mem.events) < cap(f.k.mem.events) {
				f.k.Emit(NodeEvent{Node: f.items[0], Kind: EventExt0 + 1})
			}
			f.k.Emit(NodeEvent{Node: n, Kind: EventExt0 + 1})
			f.k.Emit(NodeEvent{Node: f.items[0], Kind: EventExt0 + 1})
			return ErrMaxEvents
		}},
	} {
		t.Run(c.kind.String(), func(t *testing.T) {
			f := newFixture(t)
			check := func(when string, want ...ErrorEvent) {
				t.Helper()
				if got := f.k.Errors(); !slices.Equal(got, want) {
					t.Fatalf("%s: errors %+v, want %+v", when, got, want)
				}
			}
			want := ErrorEvent{Node: f.other, Need: c.need, Kind: c.kind}
			if err := c.do(f, f.other); err != c.kind {
				t.Fatalf("returned %v, want %v", err, c.kind)
			}
			check("before Step")
			f.step(t, 1)
			check("failed outside Step", want)
			f.step(t, 2)
			check("the Step after")

			// Inside Step, from a kind's Update: what was already delivered must stay readable.
			f = newFixture(t)
			var err error
			kind, kerr := f.k.RegisterKind(KindSpec{Update: func(k *Scene, n kui.Handle, e *NodeEvent) {
				if e.Kind == EventExt0 {
					err = c.do(f, n)
				}
			}})
			n := f.k.Builder().Node(f.k.Root(), kind, &kui.LayoutStyle{}, &Visual{})
			if kerr != nil || n == 0 {
				t.Fatal(kerr, f.k.Builder().Err())
			}
			want.Node = n
			f.k.Emit(NodeEvent{Node: n, Kind: EventExt0})
			f.step(t, 1)
			if err != c.kind {
				t.Fatalf("returned %v inside Step, want %v", err, c.kind)
			}
			check("failed inside Step", want)
			f.k.fail(ErrTextCut, f.button, 7)
			f.k.fail(ErrTextCut, f.other, 8)
			check("after failing outside Step", want)
			f.step(t, 2)
			check("the Step after", ErrorEvent{Node: f.button, Need: 7, Kind: ErrTextCut})
		})
	}
}

// TestErrorNeed checks a buffer of [ErrorEvent.Need] bytes is enough and one byte less is not.
func TestErrorNeed(t *testing.T) {
	try := func(cfg MemoryConfig) []ErrorEvent {
		k := new(Scene)
		cfg.MaxNodes, cfg.MaxEvents = 4, 4
		if err := k.Configure(Config{Memory: NewMemory(cfg), Engine: new(kui2go.LayoutBasic)}); err != nil {
			t.Fatal(err)
		}
		b := k.Builder()
		n := b.Box(k.Root(), &kui.LayoutStyle{}, &Visual{})
		for _, size := range []int{5, 40, 100} {
			k.SetText(b.Box(k.Root(), &kui.LayoutStyle{}, &Visual{}), "other")
			k.SetText(n, strings.Repeat("x", size))
			k.Request(kui.Request{Kind: kui.RequestClipboardWrite, Node: n}, strings.Repeat("y", size))
		}
		k.Step(1, nil, nil)
		return slices.Clone(k.Errors())
	}
	for _, c := range []struct {
		kind ErrorKind
		cfg  func(size int) MemoryConfig
	}{
		{ErrTextBytes, func(size int) MemoryConfig { return MemoryConfig{TextBytes: size, RequestTextBytes: 1000} }},
		{ErrRequestText, func(size int) MemoryConfig { return MemoryConfig{TextBytes: 1000, RequestTextBytes: size} }},
	} {
		size := 60 // Only the last text does not fit.
		errs := try(c.cfg(size))
		if len(errs) != 1 || errs[0].Kind != c.kind || int(errs[0].Need) <= size {
			t.Fatalf("%v: %d bytes: errors %+v", c.kind, size, errs)
		}
		need := int(errs[0].Need)
		if errs := try(c.cfg(need)); len(errs) != 0 {
			t.Errorf("%v: %d bytes, what was needed: errors %+v", c.kind, need, errs)
		}
		if errs := try(c.cfg(need - 1)); len(errs) != 1 {
			t.Errorf("%v: %d bytes, less than needed: no error", c.kind, need-1)
		}
	}
}

// TestErrorsAll checks there is room for every kind of failure, twice: those delivered and those
// to deliver, and that failing does not allocate.
func TestErrorsAll(t *testing.T) {
	f := newFixture(t)
	failAll := func() {
		for range 3 {
			for kind := ErrorKind(1); kind < numErrors; kind++ {
				if err := f.k.fail(kind, f.other, 1); !errors.Is(err, kind) || err.Error() == "" {
					t.Fatal(err)
				}
			}
		}
	}
	run := func() {
		failAll()
		f.step(t, 1)
		failAll()
		for i, e := range f.k.Errors() {
			if e.Kind != ErrorKind(i+1) {
				t.Fatalf("error %d is %v", i, e.Kind)
			}
		}
		if n := len(f.k.Errors()); n != int(numErrors-1) {
			t.Fatalf("%d errors, want %d", n, numErrors-1)
		}
	}
	if allocs := testing.AllocsPerRun(10, run); allocs != 0 {
		t.Fatal("allocations:", allocs)
	}
}
