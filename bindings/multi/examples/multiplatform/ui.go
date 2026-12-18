package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/kui/kui2go/kuiscene"
)

const (
	maxTasks   = 100
	maxTaskLen = 64 // In bytes.
	maxSaved   = maxTasks * (maxTaskLen + len("- \n"))
	maxPath    = 1024 // Of files, in bytes.
	maxFiles   = 10000
	maxPreview = 4 << 10 // Bytes of a file shown.
	maxLines   = 200     // Of those.
	maxNodes   = maxTasks + 32

	margin   = 16
	maxWidth = 640 // Of the UI, in a window wider than is comfortable to read.

	// All sizes of text.
	titleSize = 22
	textSize  = 16
	smallSize = 12

	previewStill = 0 // Identifier of the only still.
)

// Paths of the server.
const (
	serverFiles = "/files"
	serverName  = "/name"
)

// app is the UI: a list of tasks, that it keeps as a setting, and two filesystems, that of a server and
// that of the user, seen with the same widget. Call step after each [Platform.Wait], and show what paint
// returns.
type app struct {
	p       *Platform
	queue   kui.EventReader
	events  [256]kui.Event
	engine  kui2go.LayoutBasic
	scene   kuiscene.Scene
	widgets kuiscene.WidgetBuilder
	list    kui.DrawList

	view   view
	column kui.Handle // Has all the others.
	title  kui.Handle
	tabs   [3]kui.Handle // Buttons, by view.

	tasksView    kui.Handle
	entry, add   kui.Handle
	tasks        kui.Handle // Its children are the tasks, check boxes.
	count, clear kui.Handle
	saved        []byte // Tasks as kept.
	saving       []byte // Tasks as they are. Memory of save.
	saveErr      error
	lost         bool // The tasks kept could not be read, so they are not replaced.

	filesView kui.Handle
	files     Files
	browser   kuiscene.FileBrowser
	choosing  task[userFiles]
	asked     uint32 // Key of the request of the server's name. Zero if there is none.
	name      [256]byte

	server string // What the server says of its files.

	// The file selected.
	info    kui.Handle // What is known of it.
	scroll  kui.Handle // Has text.
	text    kui.Handle
	image   kui.Handle
	about   string
	path    []byte // Of kui.DirLister.
	reading bool   // Its beginning, for text.
	chunk   [maxPreview]byte
}

// view is what the tabs choose.
type view uint8

const (
	viewTasks view = iota
	viewServer
	viewUser
)

// userFiles is what [Platform.UserFiles] returns.
type userFiles struct {
	fsys  fs.FS
	start string
}

// theme styles the app.
func theme() kuiscene.Theme {
	t := kuiscene.DefaultTheme()
	t.Text.Size = textSize
	t.Padding = 10
	t.Gap = 10
	t.CheckSize = 20 // Enough for a finger.
	return t
}

// configure makes the UI, for p, which writes the user's input to queue.
func (a *app) configure(queue kui.EventReader, p *Platform) error {
	a.p, a.queue = p, queue
	fonts := p.FontMeasurer()
	a.list.Reset(make([]kui.DrawCmd, 0, 2048), make([]byte, 0, 32<<10))
	if err := a.engine.Configure(kui2go.LayoutBasicConfig{MaxNodes: maxNodes + 1, FontMeasurer: fonts}); err != nil {
		return err
	}
	theme := theme()
	k, w := &a.scene, &a.widgets
	err := k.Configure(kuiscene.Config{
		Memory: kuiscene.NewMemory(kuiscene.MemoryConfig{
			MaxNodes: maxNodes, TextBytes: (maxTasks+1)*maxTaskLen + 2*(maxPath+maxPreview) + 4096, MaxEvents: 128, MaxLines: 2 * maxLines,
			RequestTextBytes: maxPath,
		}),
		Engine: &a.engine,
		RootStyle: kui.LayoutStyle{
			Direction: kui.TopToBottom, Width: kui.Grow(0, 0), Height: kui.Grow(0, 0),
			Padding: kui.InsetsAll(margin), AlignX: kui.AlignCenter,
		},
		RootVisual: kuiscene.Visual{Background: theme.Background},
	})
	if err != nil {
		return err
	}
	if err := w.Configure(k, kuiscene.WidgetConfig{Theme: theme, FontMeasurer: fonts}); err != nil {
		return err
	}

	a.column = a.fill(w.VBox(k.Root()))
	a.title = a.label(a.column, "", titleSize)
	row := w.HBox(a.column)
	a.tabs = [...]kui.Handle{viewTasks: w.Button(row, "Tasks"), viewServer: w.Button(row, "Server files"), viewUser: w.Button(row, "My files")}

	a.tasksView = a.fill(w.VBox(a.column))
	row = w.HBox(a.tasksView)
	a.entry = w.Entry(row, "", maxTaskLen)
	a.add = w.Button(row, "Add")
	a.tasks = w.Scroll(a.tasksView, kui.TopToBottom)
	style := k.Style(a.tasks)
	style.Padding.Left, style.Padding.Top, style.Padding.Bottom = 2, 2, 2 // For the focus ring of tasks to show whole.
	k.SetStyle(a.tasks, &style)
	row = w.HBox(a.tasksView)
	a.clear = w.Button(row, "Clear done")
	a.count = w.Label(row, "")

	a.filesView = a.fill(w.VBox(a.column))
	err = a.browser.Configure(w, a.filesView, kuiscene.FileBrowserConfig{
		Lister:  &a.files,
		Listing: kui2go.DirListingConfig{Path: make([]byte, 2*maxPath), NamesArena: make([]byte, 32*maxFiles), MaxEntries: maxFiles},
	})
	if err != nil {
		return err
	}
	a.info = a.label(a.filesView, "", smallSize)
	a.scroll = w.Scroll(a.filesView, kui.TopToBottom)
	a.text = a.label(a.scroll, "", smallSize)
	kind, err := k.RegisterKind(kuiscene.KindSpec{Paint: func(k *kuiscene.Scene, n kui.Handle, l *kui.DrawList) {
		l.Custom(n, k.Bounds(n), previewStill, 0)
	}})
	if err != nil {
		return err
	}
	a.image = k.Builder().Node(a.filesView, kind, &kui.LayoutStyle{Width: kui.Grow(0, 0)}, &kuiscene.Visual{})
	for _, n := range [...]kui.Handle{a.scroll, a.image} {
		style := k.Style(n)
		style.Height = kui.Fixed(200)
		k.SetStyle(n, &style)
	}
	if err := w.Err(); err != nil {
		return err
	}
	a.load()
	a.show(viewServer)
	a.fit()
	a.showCount()
	return nil
}

// fill makes n as high as there is room for.
func (a *app) fill(n kui.Handle) kui.Handle {
	style := a.scene.Style(n)
	style.Height = kui.Grow(0, 0)
	a.scene.SetStyle(n, &style)
	return n
}

func (a *app) label(parent kui.Handle, s string, size uint16) kui.Handle {
	text := a.widgets.Theme().Text
	text.Size = size
	return a.scene.Builder().Text(parent, &kui.LayoutStyle{}, &kuiscene.Visual{Text: text}, s)
}

// step handles the input in the queue at time now, of the clock of its events. It returns what the UI
// asks of the platform, see [kuiscene.Scene.Requests].
func (a *app) step(now int64) (reqs []kui.Request, text []byte) {
	n := a.queue.DrainEvents(a.events[:])
	if err := a.scene.Step(now, a.events[:n], a.queue); err != nil {
		log.Println("step:", err)
	}
	for _, e := range a.scene.Events() {
		switch {
		case e.Kind == kuiscene.EventActivate && (e.Node == a.entry || e.Node == a.add):
			a.addTask()
		case e.Kind == kuiscene.EventActivate && e.Node == a.clear:
			a.clearDone()
		case e.Kind == kuiscene.EventActivate && e.Node == a.tabs[viewTasks]:
			a.show(viewTasks)
		case e.Kind == kuiscene.EventActivate && e.Node == a.tabs[viewServer]:
			a.show(viewServer)
		case e.Kind == kuiscene.EventActivate && e.Node == a.tabs[viewUser]:
			a.choosing.start(a.p, "", func(ctx context.Context) (u userFiles, err error) {
				u.fsys, u.start, err = a.p.UserFiles(ctx)
				return u, err
			})
		case (e.Kind == kuiscene.EventChanged || e.Kind == kuiscene.EventNavigate) && e.Node == a.browser.Node():
			a.choose(a.browser.Selected())
		}
	}
	a.hear()
	for more := true; more; { // Ends, since files never has many entries ready.
		status, _ := a.browser.Poll() // The browser shows the error.
		more = status == kui2go.PollMore
	}
	a.preview()
	a.save()
	a.fit()
	a.showCount()
	return a.scene.Requests()
}

// fit makes the UI as wide as the window or the screen of a phone lets it be, up to maxWidth. Layouts
// make nodes as wide as their longest word otherwise, which may be a task wider than the screen.
func (a *app) fit() {
	width := kui.Grow(0, min(max(a.scene.Viewport().W-2*margin, 1), maxWidth))
	for _, n := range [...]kui.Handle{a.column, a.tasksView, a.tasks, a.filesView, a.scroll} {
		if style := a.scene.Style(n); style.Width != width {
			style.Width = width
			a.scene.SetStyle(n, &style)
		}
	}
}

// paint returns the UI to paint, valid until the next call.
func (a *app) paint() *kui.DrawList {
	a.list.Clear()
	if err := a.scene.Paint(&a.list); err != nil {
		log.Println("paint:", err)
	}
	return &a.list
}

func (a *app) setHidden(n kui.Handle, hidden bool) {
	flags := a.scene.Flags(n) &^ kuiscene.FlagHidden
	if hidden {
		flags |= kuiscene.FlagHidden
	}
	a.scene.SetFlags(n, flags)
}

// show changes to view v. That of the user's files needs them first, see hear.
func (a *app) show(v view) {
	titles := [...]string{viewTasks: "Tasks", viewServer: "Server files", viewUser: "My files"}
	a.scene.SetText(a.title, titles[v]+", on "+a.p.Name())
	a.setHidden(a.tasksView, v != viewTasks)
	a.setHidden(a.filesView, v == viewTasks)
	if a.view = v; v == viewServer {
		a.server = "" // It may be gone.
		a.mount(a.p.ServerFiles(serverFiles), "/")
		if a.asked != 0 {
			return // It comes.
		}
		var err error
		if a.asked, err = a.p.Start(Request{Path: []byte(serverName), Dst: a.name[:]}); err != nil {
			log.Println("name:", err)
		}
	}
}

// hear shows what the user chose and what the server said.
func (a *app) hear() {
	if a.choosing.is("") {
		switch u, err := a.choosing.result(); {
		case err == nil:
			a.show(viewUser)
			a.mount(u.fsys, u.start)
		case err == kui.ErrWouldBlock:
		case a.view == viewTasks:
			a.scene.SetText(a.title, "My files: "+err.Error())
		default:
			a.tell("My files: " + err.Error())
		}
	}
	if a.asked == 0 {
		return
	}
	if res, done := a.p.Pop(a.asked); done {
		a.asked = 0
		if res.Err == nil && res.Status == 200 {
			a.server = "The server shares " + string(a.name[:res.N])
			if len(a.path) == 0 {
				a.tell(a.where())
			}
		}
	}
}

// mount has the browser show directory start of fsys.
func (a *app) mount(fsys fs.FS, start string) {
	err := a.files.Mount(a.p, fsys)
	if err == nil {
		err = a.browser.SetLister(&a.files, start)
	}
	if err != nil {
		log.Println("mount:", err)
	}
	a.choose(-1)
}

// choose shows the file of entry i of the browser, if it is one.
func (a *app) choose(i int) {
	if i >= 0 && bytes.Equal(a.browser.Listing().AppendPath(nil, i), a.path) {
		return
	}
	a.path, a.reading, a.about = a.path[:0], false, ""
	a.p.ShowStill(previewStill, nil, "")
	a.scene.SetText(a.text, "")
	a.setHidden(a.image, true)
	a.setHidden(a.scroll, false)
	e, name := a.browser.Listing().Entry(i)
	switch {
	case i < 0 || e.IsDir():
		a.tell(a.where())
		return
	case e.Flags&(kui.EntryIrregular|kui.EntryTrimmed) != 0:
		a.tell("Not a file that can be read")
		return
	}
	a.path = a.browser.Listing().AppendPath(a.path, i)
	a.about = fmt.Sprintf("%d bytes", e.Size)
	if e.ModTime != 0 {
		a.about += ", of " + time.Unix(0, e.ModTime).Format(time.DateTime)
	}
	a.tell(a.about)
	if s := strings.ToLower(string(name)); !strings.HasSuffix(s, ".jpg") && !strings.HasSuffix(s, ".jpeg") {
		a.reading = true
		return
	}
	a.setHidden(a.image, false)
	a.setHidden(a.scroll, true)
	if err := a.p.ShowStill(previewStill, a.files.fsys, kui2go.FSName(a.path)); err != nil {
		a.tell(err.Error())
	}
}

// where returns what the filesystem is, to show while no file is selected.
func (a *app) where() string {
	if a.view == viewUser {
		return "Files of this computer, read by this program only"
	}
	return a.server
}

// tell shows s where there is what is known of the file selected.
func (a *app) tell(s string) { a.scene.SetText(a.info, s) }

// preview shows what came of the file selected.
func (a *app) preview() {
	switch still := a.p.Still(previewStill); {
	case still.Err != nil:
		a.tell(a.about + ": " + still.Err.Error())
	case still.Loads > 0:
		a.tell(fmt.Sprintf("%s, %d x %d", a.about, still.Width, still.Height))
	}
	if !a.reading {
		return
	}
	n, err := a.files.ReadAt(a.path, a.chunk[:], 0)
	if err == kui.ErrWouldBlock {
		return
	}
	a.reading = false
	if err != nil && err != io.EOF {
		a.tell(a.about + ": " + err.Error())
		return
	}
	a.scene.SetText(a.text, textOf(a.chunk[:n]))
	a.scene.ScrollBy(a.scroll, 0, -1e6)
}

// textOf returns the beginning of a file as text, or in hexadecimal if it is none.
func textOf(b []byte) string {
	if len(b) == maxPreview { // The last character may be cut.
		for i := 1; i < utf8.UTFMax && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return hex.Dump(b[:min(len(b), 512)])
	}
	s := strings.NewReplacer("\t", "    ", "\r", "").Replace(string(b))
	for i, lines := 0, 0; i < len(s); i++ {
		if s[i] == '\n' {
			if lines++; lines == maxLines {
				return s[:i]
			}
		}
	}
	return s[:min(len(s), 2*maxPreview)]
}

// addTask makes a task of the text of the entry, leaving it ready for another.
func (a *app) addTask() {
	a.scene.SetFocus(a.entry)
	task := strings.Join(strings.Fields(a.scene.Text(a.entry)), " ") // On a line of its own in save.
	if total, _ := a.counts(); task == "" || total == maxTasks {
		return
	}
	a.widgets.Check(a.tasks, task, false)
	a.widgets.SetEntryText(a.entry, "")
	a.scene.Layout() // Scrolling goes as far as the content laid out.
	a.scene.ScrollBy(a.tasks, 0, a.scene.ContentSize(a.tasks).H)
}

func (a *app) clearDone() {
	for t := a.scene.FirstChild(a.tasks); t != 0; {
		next := a.scene.NextSibling(t)
		if a.widgets.Checked(t) {
			a.scene.RemoveNode(t)
		}
		t = next
	}
}

func (a *app) counts() (total, done int) {
	for t := a.scene.FirstChild(a.tasks); t != 0; t = a.scene.NextSibling(t) {
		total++
		if a.widgets.Checked(t) {
			done++
		}
	}
	return total, done
}

func (a *app) showCount() {
	total, done := a.counts()
	s := fmt.Sprintf("%d of %d done", done, total)
	if total == maxTasks {
		s += ", no room for more"
	}
	if a.saveErr != nil {
		s += ", not saved: " + a.saveErr.Error()
	}
	a.scene.SetText(a.count, s)
}

// load makes the tasks of the last time the program ran.
func (a *app) load() {
	a.saved, a.saving = make([]byte, maxSaved), make([]byte, 0, maxSaved)
	n, err := a.p.Load(a.saved, "tasks")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		n = copy(a.saved, "- Run on the desktop\n- Run in the browser\n")
	case err != nil:
		a.saveErr, a.lost, n = err, true, 0
	}
	a.saved = a.saved[:n]
	for line := range strings.Lines(string(a.saved)) {
		mark, task, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		a.widgets.Check(a.tasks, task, mark == "x")
	}
}

// save keeps the tasks for the next time, if they changed.
func (a *app) save() {
	b := a.saving[:0]
	for t := a.scene.FirstChild(a.tasks); t != 0; t = a.scene.NextSibling(t) {
		mark := "- "
		if a.widgets.Checked(t) {
			mark = "x "
		}
		b = append(b, mark...)
		b = append(b, a.scene.Text(t)...)
		b = append(b, '\n')
	}
	a.saving = b
	if a.lost || bytes.Equal(b, a.saved) {
		return
	}
	a.saveErr = a.p.Save("tasks", b)
	a.saved = append(a.saved[:0], b...)
}
