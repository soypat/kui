package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/bindings/multi/examples/multiplatform/remotefs"
	"github.com/soypat/lefevre"
)

var (
	errPath    = errors.New("invalid path: need a '/' and then printable ASCII without spaces")
	errMethod  = errors.New("invalid method, or one that cannot have a body")
	errStill   = errors.New("image too large")
	errNotJPEG = errors.New("not a JPEG image")
	errNoFiles = errors.New("no directory chosen")
	errSetting = errors.New("invalid setting: names are of a-z, 0-9 and '-', values of UTF-8")
)

// Limits of the file of a still, so what a server sends cannot take all memory.
const (
	maxStillBytes = 16 << 20
	maxStillSide  = 8192 // In pixels.
)

// Platform is what the program runs on: the screen that shows its UI, the input of its user, the
// fonts, files, its server and its settings. Two types implement the behavior documented here, defined
// in files chosen by build tags:
//   - platform, along with platformName, is the screen: a hal-<platform>.go file each.
//   - system is the rest: sys-go.go for programs with an operating system and sys-web.go for pages.
//
// Use it from the goroutine of main only, but for ServerFiles, UserFiles and what they return. Those may
// block, and the others do not, except for Wait.
type Platform struct {
	_plat   platform
	sys     system
	ctx     context.Context // Of all goroutines.
	stop    context.CancelFunc
	timeout time.Duration
	slots   []slot // Of requests.
	seq     uint32 // Of the last request.
	stills  []still
	sizes   []uint16

	mu     sync.Mutex // Of wake, since there may be no window to wake after Close.
	wakeUp func()     // Nil once closed.
}

// PlatformConfig configures a [Platform]. All fields are required, but for those that say otherwise.
type PlatformConfig struct {
	Title string
	// Width and Height are the initial size of the UI in logical pixels, where the program chooses it.
	Width, Height int
	Font          []byte   // TrueType file of font 0, the only one.
	FontSizes     []uint16 // All sizes of text, in logical pixels.
	// Events receives the user's input and the size of the UI, the first time during Init.
	Events   kui.EventWriter
	Nanotime func() int64 // Clock of Events and of the deadlines of Wait.

	// App names the program where the platform keeps its settings, of a-z, 0-9 and '-'.
	App string
	// Server is where requests and stills go, i.e. "http://localhost:8080". Web pages have it
	// be the one they came from instead, the only one browsers let them use.
	Server   string
	Requests int           // Most requests at a time of [Platform.Start], up to 256. Zero for none.
	Stills   int           // Number of stills. Zero for none.
	Timeout  time.Duration // Most time a request may take, also those of files.
}

// Init shows the platform's window, if it has them. Must be called first.
func (p *Platform) Init(cfg PlatformConfig) error {
	font := new(lefevre.Font)
	if err := font.LoadBytes(cfg.Font, 0); err != nil {
		return err
	}
	if err := p.initSystem(&cfg, p._plat.wake); err != nil {
		return err
	}
	p.sizes = slices.Clone(cfg.FontSizes)
	return p._plat.init(&cfg, font, &p.sys)
}

// initSystem is the part of Init that needs no screen. wake, safe to call from any goroutine, makes
// Wait return.
func (p *Platform) initSystem(cfg *PlatformConfig, wake func()) error {
	if cfg.Requests < 0 || cfg.Requests > 256 || cfg.Stills < 0 || cfg.Timeout <= 0 || !validName(cfg.App) {
		return kui.ErrInvalidConfig
	}
	p.slots = make([]slot, cfg.Requests)
	p.stills = make([]still, cfg.Stills)
	p.timeout, p.wakeUp = cfg.Timeout, wake
	p.ctx, p.stop = context.WithCancel(context.Background())
	return p.sys.init(cfg)
}

// Close releases what Init acquired. Call it only if Init succeeded. The memory of requests that were
// not popped stays the platform's.
func (p *Platform) Close() {
	p.closeSystem()
	p._plat.close()
}

func (p *Platform) closeSystem() {
	p.stop()
	p.mu.Lock()
	p.wakeUp = nil
	p.mu.Unlock()
}

// Go runs f in a goroutine, where it may block, and has Wait return after.
func (p *Platform) Go(f func()) {
	go func() {
		f()
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.wakeUp != nil {
			p.wakeUp()
		}
	}()
}

// Name returns what paints the UI, to show the user.
func (p *Platform) Name() string { return platformName }

// FontMeasurer returns the measurer of text as Paint draws it, for layouts.
func (p *Platform) FontMeasurer() kui.FontMeasurer { return p._plat.fontMeasurer() }

// Wait sleeps until there is input, a request or what [Platform.Go] runs ends, a still loads or, if ok,
// until deadline. It returns false if the user closed the UI, for the program to end.
func (p *Platform) Wait(deadline int64, ok bool) (running bool) {
	running = p._plat.wait(deadline, ok)
	p.takeStills()
	return running
}

// Apply carries out what a step of the UI asks for: cursor shapes and the clipboard. The text of
// request r is text[r.Text.Start:r.Text.End()].
func (p *Platform) Apply(reqs []kui.Request, text []byte) { p._plat.apply(reqs, text) }

// Edit tells which text the user is editing, after each step of the UI. No-op if the platform has no
// text editing of its own, i.e. the keyboard of a phone.
func (p *Platform) Edit(t kui.TextInput) { p._plat.edit(t) }

// Frame reports whether to call Paint now. changed is whether the UI differs from what was painted.
// The platform may want it painted again if not, or later if so: then Wait returns in time for it.
func (p *Platform) Frame(changed bool) bool { return p._plat.frame(changed) }

// Paint shows l, whose custom commands are stills, see [Platform.ShowStill]. It may change them, so
// make the list again for the next Paint. After an error Frame asks to paint again, unless the error
// is that text has a size not in [PlatformConfig.FontSizes], which some platforms do not show.
func (p *Platform) Paint(l *kui.DrawList) error {
	if err := p._plat.paint(l); err != nil {
		return err
	}
	cmds := l.Cmds()
	for i := range cmds {
		if cmds[i].Op != kui.DrawText {
			continue
		} else if _, size, _, _ := cmds[i].TextStyle(); !slices.Contains(p.sizes, size) {
			return fmt.Errorf("text of size %d, which is not in PlatformConfig.FontSizes", size)
		}
	}
	return nil
}

// Request is a HTTP request to the server, for [Platform.Start].
type Request struct {
	Method string // GET if empty.
	Path   []byte // With the query, if any, i.e. "/v1/streams?label=door". Already escaped.
	Body   []byte // Nil for none, as GET and HEAD need.
	Dst    []byte // Receives the body of the response. Nil drops it.
}

// Result is how a [Request] ended.
type Result struct {
	Status int // Of HTTP, i.e. 404, which is no error here. Zero if there was no response.
	N      int // Bytes written to Dst.
	// Err is [kui.ErrShortBuffer] if the response did not fit in Dst, [context.DeadlineExceeded]
	// after [PlatformConfig.Timeout] and [context.Canceled] after [Platform.Abort].
	Err error
}

// slot is the place of a request. A goroutine has it from Start until done, and that of main the rest of
// the time.
type slot struct {
	key    uint32 // Zero if free.
	req    Request
	res    Result
	cancel context.CancelFunc
	done   atomic.Bool
}

// Start sends r. The memory of r is the platform's until [Platform.Pop] says that the request of the
// key returned, never zero, is done. It returns [kui.ErrCapacity] if there are
// [PlatformConfig.Requests] that were not popped.
func (p *Platform) Start(r Request) (key uint32, err error) {
	switch r.Method {
	case "":
		r.Method = "GET"
		fallthrough
	case "GET", "HEAD":
		if r.Body != nil {
			return 0, errMethod
		}
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return 0, errMethod
	}
	if !validPath(r.Path) {
		return 0, errPath
	}
	for i := range p.slots {
		s := &p.slots[i]
		if s.key != 0 {
			continue
		}
		p.seq = max((p.seq+1)<<8>>8, 1)
		s.key, s.req = p.seq<<8|uint32(i), r
		s.done.Store(false)
		var ctx context.Context
		ctx, s.cancel = context.WithCancel(p.ctx)
		p.Go(func() {
			s.res = p.do(ctx, &s.req)
			s.done.Store(true)
		})
		return s.key, nil
	}
	return 0, kui.ErrCapacity
}

func (p *Platform) do(ctx context.Context, r *Request) (res Result) {
	limit := len(r.Dst)
	if r.Dst == nil {
		limit = -1
	}
	var b []byte
	res.Status, b, res.Err = p.fetch(ctx, r.Method, string(r.Path), r.Body, -1, r.Dst[:0], limit)
	res.N = len(b)
	return res
}

// fetch makes a request and returns dst with the body of the response appended. If it is longer than
// limit the error is [kui.ErrShortBuffer], unless limit is negative, to drop it. If off is not negative it
// asks for limit bytes from there on. It blocks. Safe to call from any goroutine.
func (p *Platform) fetch(ctx context.Context, method, path string, body []byte, off int64, dst []byte, limit int) (status int, b []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.sys.fetch(ctx, method, path, body, off, dst, limit)
}

// Pop returns the result of a request if it is done, and makes room for another. Its key is of no use
// after that: the error is then [kui.ErrInvalidHandle].
func (p *Platform) Pop(key uint32) (res Result, done bool) {
	i := int(key & 0xff)
	if key == 0 || i >= len(p.slots) || p.slots[i].key != key {
		return Result{Err: kui.ErrInvalidHandle}, true
	}
	s := &p.slots[i]
	if !s.done.Load() {
		return Result{}, false
	}
	s.cancel()
	s.key, s.req = 0, Request{}
	return s.res, true
}

// Abort makes a request end early, if it did not yet. Pop it as any other. No-op for other keys.
func (p *Platform) Abort(key uint32) {
	if i := int(key & 0xff); key != 0 && i < len(p.slots) && p.slots[i].key == key {
		p.slots[i].cancel()
	}
}

// ServerFiles returns the files that the server shares at path with [remotefs.Handler].
func (p *Platform) ServerFiles(path string) *remotefs.FS {
	get := func(ctx context.Context, path string, off int64, dst []byte, limit int) (int, []byte, error) {
		if !validPath([]byte(path)) {
			return 0, dst, errPath
		}
		return p.fetch(ctx, "GET", path, nil, off, dst, limit)
	}
	return remotefs.New(get, path).WithContext(p.ctx).(*remotefs.FS)
}

// UserFiles returns files of the user, to read, and the path of the directory to show first, as those of
// [kui.DirLister]. In an operating system they are all of the disk. In a browser they are those of a
// directory that the user chooses now: UserFiles blocks until they do, and returns an error if they
// do not want to. Browsers let pages ask only just after the user pressed something.
func (p *Platform) UserFiles(ctx context.Context) (fsys fs.FS, start string, err error) {
	return p.sys.userFiles(ctx)
}

// Still is what [Platform.Still] tells of a still.
type Still struct {
	Width, Height int   // In pixels, of the one that shows. Zero if there is none.
	Loads         int   // Times the file was loaded.
	Loading       bool  // It is being loaded.
	Err           error // Why the last load failed. What showed before goes on showing.
}

// still is the state of a still. One load runs at a time: that of another file waits for it to end.
type still struct {
	fsys fs.FS // Nil if there is nothing to show.
	name string
	info Still

	busy   bool // A load runs.
	stale  bool // It is not of name any more.
	cancel context.CancelFunc
	done   atomic.Bool
	err    error // Of the goroutine that loads, until done.
}

// ShowStill loads the JPEG file name of fsys and shows it in the rectangle of the custom command whose
// identifier is id, as large as it fits whole. Only one command can show it at a time. id is below
// [PlatformConfig.Stills]. What the still showed is removed at once. A nil fsys shows nothing.
func (p *Platform) ShowStill(id uint32, fsys fs.FS, name string) error {
	if uint64(id) >= uint64(len(p.stills)) {
		return kui.ErrOutOfRange
	}
	s := &p.stills[id]
	s.fsys, s.name, s.info = fsys, name, Still{}
	p.sys.removeStill(int(id))
	if s.busy {
		s.stale = true
		s.cancel()
	}
	return p.RefreshStill(id)
}

// RefreshStill loads the file of a still again, i.e. that of a camera. What shows goes on showing
// meanwhile. No-op if it is still loading, or if there is none.
func (p *Platform) RefreshStill(id uint32) error {
	if uint64(id) >= uint64(len(p.stills)) {
		return kui.ErrOutOfRange
	}
	s := &p.stills[id]
	if s.fsys == nil {
		return nil
	}
	s.info.Loading = true
	if !s.busy {
		p.loadStill(int(id))
	}
	return nil
}

func (p *Platform) loadStill(i int) {
	s := &p.stills[i]
	s.busy, s.stale = true, false
	s.done.Store(false)
	var ctx context.Context
	ctx, s.cancel = context.WithCancel(p.ctx)
	fsys, name := withContext(ctx, s.fsys), s.name
	load := p.sys.stillLoader(i)
	p.Go(func() {
		b, err := readFile(fsys, name, maxStillBytes)
		if err == nil && !bytes.HasPrefix(b, []byte("\xff\xd8")) {
			err = errNotJPEG // Browsers would show other formats.
		} else if err == nil {
			err = load(b)
		}
		s.err = err
		s.done.Store(true)
	})
}

// Still tells of still id, zero if there is no such.
func (p *Platform) Still(id uint32) Still {
	if uint64(id) >= uint64(len(p.stills)) {
		return Still{}
	}
	return p.stills[id].info
}

// takeStills shows the stills that loaded.
func (p *Platform) takeStills() {
	for i := range p.stills {
		s := &p.stills[i]
		if !s.busy || !s.done.Load() {
			continue
		}
		s.cancel()
		s.busy = false
		if s.stale {
			p.sys.takeStill(i, false)
			if s.fsys != nil {
				p.loadStill(i)
			}
			continue
		}
		s.info.Loading, s.info.Err = false, s.err
		w, h := p.sys.takeStill(i, s.err == nil)
		if s.err == nil {
			s.info.Width, s.info.Height = w, h
			s.info.Loads++
		}
	}
}

// Load copies to dst the setting that Save kept under name, and returns its length. The error is
// [io/fs.ErrNotExist] if there is none and [kui.ErrShortBuffer] if it is longer than dst.
func (p *Platform) Load(dst []byte, name string) (n int, err error) {
	if !validName(name) {
		return 0, errSetting
	}
	return p.sys.load(dst, name)
}

// Save keeps value, UTF-8 text, for the next time the program runs, replacing that of name if any.
// Settings are the user's, of this computer and of this server if in a browser, where other pages
// of the server can read them: no place for what opens doors, i.e. passwords. They are to be small.
func (p *Platform) Save(name string, value []byte) error {
	if !validName(name) || !utf8.Valid(value) {
		return errSetting
	}
	return p.sys.save(name, value)
}

// validName reports whether s is safe as the name of a file.
func validName(s string) bool {
	for i := range len(s) {
		if c := s[i]; c != '-' && (c < '0' || c > '9') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return len(s) > 0 && len(s) <= 64
}

// validPath reports whether an URL of the server's address and then path goes to the server.
func validPath(path []byte) bool {
	for _, c := range path {
		if c <= ' ' || c >= 0x7f || c == '\\' || c == '#' {
			return false
		}
	}
	return len(path) > 0 && path[0] == '/'
}
