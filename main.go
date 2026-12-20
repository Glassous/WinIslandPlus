package main

import (
	"bytes"
	"context"
	_ "embed"
	"flag"
	"fmt"
	"image"
	"log"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

//go:embed assets/icon.png
var icon []byte

const width = 800
const height = 202

type app struct {
	dsh         *harness
	stopHarness context.CancelFunc
	dshOpen     bool
	dshRect     ui.Rect
	sideRegion  mygo.Rectangle
	draft       *draft
	drag        *dragState

	win, settings             *mygo.Window
	cfg                       config
	loadErr                   error
	track                     track
	cover, logo               *ui.Bitmap
	actions                   chan command
	lyrics                    lyrics
	cancel                    context.CancelFunc
	generation                int
	message                   string
	expires                   time.Time
	expanded, hidden, seeking bool
	lastAction                time.Time
	frame                     ui.Rect
	region                    mygo.Rectangle
	seekPos                   int64
}

func (a *app) showMedia() bool { return a.track.title != "" || a.cfg.Persistent || a.draft != nil }
func (a *app) layout() config {
	if a.draft != nil {
		return a.draft.cfg
	}
	return a.cfg
}
func (a *app) visibility() {
	hidden := !a.showMedia() && a.dsh == nil
	if hidden == a.hidden {
		return
	}
	a.hidden = hidden
	if hidden {
		a.win.Hide()
	} else {
		a.win.ShowInactive()
	}
}
func (a *app) place() {
	cfg := a.layout()
	b := mygo.Screen.PrimaryDisplay().WorkArea
	x, y := b.X+(b.Width-width)/2, b.Y
	switch cfg.Placement {
	case placements[1]:
		x = b.X
	case placements[2]:
		x = b.X + b.Width - width
	case placements[3]:
		y += b.Height - height
	case placements[4]:
		for _, screen := range mygo.Screen.Displays() {
			if screen.ID == cfg.Monitor {
				b = screen.WorkArea
				break
			}
		}
		x = b.X + int(cfg.AnchorX*float64(b.Width)) - width/2
		y = b.Y + int(cfg.AnchorY*float64(b.Height)) - 28
		if cfg.AnchorY > 0.5 {
			y -= height - 56
		}
	}
	a.win.SetPosition(x, y)
}
func (a *app) lookup(refresh bool) {
	if a.cancel != nil {
		a.cancel()
	}
	a.generation++
	gen := a.generation
	t := a.track
	a.lyrics = lyrics{}
	if t.title == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.lyrics.Source = "正在匹配歌词…"
	go resolve(ctx, t, a.cfg.Online, refresh, func(l lyrics) {
		a.win.Update(func() {
			if a.generation == gen {
				a.lyrics = l
			}
		})
	})
}
func (a *app) receive(t track, status string) {
	a.win.Update(func() {
		old := a.track
		changed := t.key() != old.key()
		if old.playing && !t.playing && a.cfg.PauseCollapse {
			a.expanded = false
		}
		a.track = t
		if changed || old.art != t.art {
			a.cover = a.logo
			if t.art != nil {
				a.cover = ui.NewBitmap(t.art)
			}
		}
		a.visibility()
		if changed || old.duration <= 0 && t.duration > 0 {
			a.seeking = false
			a.message = ""
			a.lookup(false)
			if a.settings != nil {
				a.settings.Invalidate()
			}
		}
		if status != "" {
			a.message = status
			a.expires = time.Now().Add(2 * time.Second)
		}
		if a.cfg.IdleCollapse && time.Since(a.lastAction).Seconds() > a.cfg.IdleSeconds && !a.seeking {
			a.expanded = false
			a.dshOpen = false
		}
	})
}
func (a *app) tray() error {
	item := func(label string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(_ *mygo.MenuItem, _ *mygo.Window) { fn() }}
	}
	tray, e := mygo.NewTray(mygo.TrayOptions{ID: appName, Icon: icon, ToolTip: "WinIslandPlus · MyGo", Menu: mygo.NewMenu([]*mygo.MenuItem{
		item("打开设置", a.openSettings), item("刷新歌词", func() { a.lookup(true) }), item("退出 WinIslandPlus", func() { mygo.App.Quit() }),
	})})
	if e == nil {
		tray.OnClick(a.openSettings)
	}
	return e
}
func main() {
	check := flag.Bool("check", false, "check Windows native UI and SMTC without playback commands")
	auto := flag.Bool("autostart", false, "launched by Windows")
	prefs := flag.Bool("settings", false, "show preferences")
	flag.Parse()
	a := &app{actions: make(chan command, 4)}
	var event windows.Handle
	if !*check {
		name, _ := windows.UTF16PtrFromString(`Local\WinIslandPlus-Native-Show`)
		var err error
		event, err = windows.CreateEvent(nil, 0, 0, name)
		if event == 0 {
			log.Fatal(err)
		}
		defer windows.CloseHandle(event)
		if err == windows.ERROR_ALREADY_EXISTS {
			if !*auto {
				windows.SetEvent(event)
			}
			return
		}
	}
	a.cfg, a.loadErr = load()
	logo, _, _ := image.Decode(bytes.NewReader(icon))
	a.logo = ui.NewBitmap(logo)
	a.cover = a.logo
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{Title: appName, Width: width, Height: height, Hidden: true, Frameless: true, Transparent: true, AlwaysOnTop: true, SkipTaskbar: true, DisableResize: true, Content: ui.View(a.island)})
		if a.win.NativeHandle() == 0 || a.win.Page() != nil {
			log.Fatal("expected native HWND without WebView")
		}
		if *check {
			go func() {
				t, ok := checkMedia()
				if !ok {
					log.Fatal("SMTC unavailable")
				}
				fmt.Printf("native HWND, Page=nil, SMTC available, media=%v, duration=%v, artwork=%v\n", t.title != "", t.duration > 0, t.art != nil)
				a.win.Update(func() { mygo.App.Quit() })
			}()
			return
		}
		go func() {
			for {
				res, _ := windows.WaitForSingleObject(event, windows.INFINITE)
				if res != windows.WAIT_OBJECT_0 {
					return
				}
				a.win.Update(a.openSettings)
			}
		}()
		a.prepare()
		a.place()
		a.win.ShowInactive()
		a.region = mygo.Rectangle{}
		a.win.Invalidate()
		if e := a.tray(); e != nil {
			a.loadErr = e
			a.openSettings()
		}
		a.monitorHarness()
		if *prefs {
			a.openSettings()
		}
		go mediaLoop(a.actions, a.receive)
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
