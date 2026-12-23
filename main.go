package main

import (
	"bytes"
	"context"
	_ "embed"
	"flag"
	"fmt"
	"image"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

//go:embed assets/icon.png
var icon []byte

const width = 880
const height = 368

type app struct {
	dsh               *harness
	sources           []*harness
	openSource        string
	agentIcons        map[string]*ui.Bitmap
	agentIconsLight   map[string]*ui.Bitmap
	agentRects        []ui.Rect
	agentRegions      []mygo.Rectangle
	agentHits         []agentActionHit
	fpsRect           ui.Rect
	fpsRegion         mygo.Rectangle
	captions          *captionManager
	foregroundVideo   string
	captionSnap       captionSnapshot
	captionRect       ui.Rect
	captionRegion     mygo.Rectangle
	captionHits       []captionActionHit
	captionHover      string
	captionOpen       bool
	captionShowTrans  bool
	captionSaveError  string
	miniWins                   *miniWinManager
	miniFavicons               *miniFaviconCache
	miniWinOpen                bool
	miniWinEditMode            bool
	miniWinRect                ui.Rect
	miniWinRegion              mygo.Rectangle
	miniWinHits                []miniWinActionHit
	miniWinHover               string
	miniTileSlots              []ui.Rect
	miniTileAnimPos            map[string]ui.Point
	miniTileLastDraw           time.Time
	miniTileAnimating          bool
	miniIconAnim               map[string]float32
	miniIconLastDraw           time.Time
	miniIconAnimating          bool
	miniTilePressActive        bool
	miniTilePressIdx           int
	miniTilePressAt            time.Time
	miniTileStartX             float32
	miniTileStartY             float32
	miniTileCurX               float32
	miniTileCurY               float32
	miniTileGrabDX             float32
	miniTileGrabDY             float32
	miniTileDragging           bool
	miniTileDirty              bool
	miniTileSuppressClickUntil time.Time
	taskbar           taskbarSlot
	pendingTaskbar    taskbarSlot
	systemLight       bool
	stackOpen         bool
	stackActive       bool
	stackBounds       ui.Rect
	fsInfo            fullscreenInfo
	fps               *fpsMonitor
	fpsSnap           fpsSnapshot
	env               *envMonitor
	lastClickThrough  bool
	hoverHit          string
	sessionsMenuOpen  string
	prefMu            sync.Mutex
	preferredSessions map[string]string
	bridge            *hookBridge
	alerts            *alertEngine
	stats             *statsTracker
	quotaRefresh      chan string
	wakeMonitor       chan struct{}
	promptWin         *mygo.Window
	copiedUntil       time.Time
	toastMsg          string
	toastUntil        time.Time
	stopHarness       context.CancelFunc
	stopOutside       context.CancelFunc
	dshOpen           bool
	draft             *draft
	drag              *dragState

	win, settings             *mygo.Window
	cfg                       config
	loadErr                   error
	track                     track
	cover, logo               *ui.Bitmap
	ambient, ambientPrev      *ui.Bitmap
	paletteInit               bool
	paletteFrom, paletteTo    songPalette
	paletteAt                 time.Time
	glowPhase                 float64
	lastFrame                 time.Time
	hoverSeek                 bool
	actions                   chan command
	lyrics                    lyrics
	cancel                    context.CancelFunc
	generation                int
	lastLookupKey             string
	lookupRetries             int
	retryAt                   time.Time
	message                   string
	expires                   time.Time
	expanded, hidden, seeking bool
	optimisticPlaying         bool
	optimisticUntil           time.Time
	prevClick, nextClick      time.Time
	hoverBtn, pressBtn        int
	lastAction                time.Time
	frame                     ui.Rect
	region                    mygo.Rectangle
	seekPos                   int64
}

func needsLyricsLookup(old, cur track) bool {
	if cur.title == "" {
		return false
	}
	if cur.key() != old.key() {
		return true
	}
	if old.duration <= 0 && cur.duration > 0 {
		return true
	}
	if cur.duration > 0 && old.duration > 0 && math.Abs(float64(cur.duration-old.duration)) > 4000 {
		return true
	}
	return false
}

func (a *app) isPlaying() bool {
	if time.Now().Before(a.optimisticUntil) {
		return a.optimisticPlaying
	}
	return a.track.playing
}

func (a *app) setExpanded(mediaOpen bool, openSource string) {
	if mediaOpen && !a.showMedia() {
		mediaOpen = false
	}
	if openSource != "" {
		found := false
		for _, s := range a.sources {
			if s != nil && s.Source == openSource {
				found = true
				break
			}
		}
		if !found {
			openSource = ""
		}
	}
	if mediaOpen {
		openSource = ""
	}
	prevSource := a.openSource
	wasOpen := a.expanded || prevSource != "" || a.captionOpen || a.miniWinOpen
	nowOpen := mediaOpen || openSource != ""
	a.expanded = mediaOpen
	a.openSource = openSource
	a.dshOpen = openSource != ""
	a.captionOpen = false
	a.miniWinOpen = false
	a.miniWinEditMode = false
	a.miniTilePressActive = false
	a.miniTileDragging = false
	if !nowOpen {
		a.stackOpen = false
	}
	if nowOpen && !wasOpen {
		a.lastAction = time.Now()
		a.startOutsideWatch()
	} else if !nowOpen && wasOpen {
		a.hoverBtn = 0
		a.pressBtn = 0
		a.hoverHit = ""
		a.captionHover = ""
		a.miniWinHover = ""
		a.sessionsMenuOpen = ""
		a.stopOutsideWatch()
	} else if nowOpen {
		a.lastAction = time.Now()
		if openSource == "" || openSource != prevSource {
			a.sessionsMenuOpen = ""
		}
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *app) setCaptionExpanded(open bool) {
	if open && !a.shouldShowCaption(a.layout()) {
		open = false
	}
	wasOpen := a.expanded || a.openSource != "" || a.captionOpen || a.miniWinOpen
	if open {
		a.expanded = false
		a.openSource = ""
		a.dshOpen = false
		a.miniWinOpen = false
		a.miniWinEditMode = false
		a.miniTilePressActive = false
		a.miniTileDragging = false
		a.stackOpen = false
		a.sessionsMenuOpen = ""
	}
	a.captionOpen = open
	nowOpen := a.expanded || a.openSource != "" || a.captionOpen || a.miniWinOpen
	if nowOpen && !wasOpen {
		a.lastAction = time.Now()
		a.startOutsideWatch()
	} else if !nowOpen && wasOpen {
		a.captionHover = ""
		a.miniWinHover = ""
		a.stopOutsideWatch()
	} else if nowOpen {
		a.lastAction = time.Now()
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *app) setMiniWinExpanded(open bool) {
	if open && !a.shouldShowMiniWin(a.layout()) {
		open = false
	}
	wasOpen := a.expanded || a.openSource != "" || a.captionOpen || a.miniWinOpen
	if open {
		a.expanded = false
		a.openSource = ""
		a.dshOpen = false
		a.captionOpen = false
		a.stackOpen = false
		a.sessionsMenuOpen = ""
	}
	a.miniWinOpen = open
	if !open {
		a.miniWinEditMode = false
		a.miniTilePressActive = false
		a.miniTileDragging = false
	}
	nowOpen := a.expanded || a.openSource != "" || a.captionOpen || a.miniWinOpen
	if nowOpen && !wasOpen {
		a.lastAction = time.Now()
		a.startOutsideWatch()
	} else if !nowOpen && wasOpen {
		a.miniWinHover = ""
		a.stopOutsideWatch()
	} else if nowOpen {
		a.lastAction = time.Now()
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *app) startOutsideWatch() {
	a.stopOutsideWatch()
	ctx, cancel := context.WithCancel(context.Background())
	a.stopOutside = cancel
	go func() {
		ticker := time.NewTicker(35 * time.Millisecond)
		defer ticker.Stop()
		prevDown := mouseButtonsDown()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				down := mouseButtonsDown()
				edge := down && !prevDown
				prevDown = down
				if !edge {
					continue
				}
				a.win.Update(func() {
					if ctx.Err() != nil || (!a.expanded && a.openSource == "" && !a.stackOpen && !a.captionOpen && !a.miniWinOpen) || a.seeking || a.drag != nil || a.miniTileDragging || a.miniTilePressActive {
						return
					}
					rects := make([]mygo.Rectangle, 0, 4+len(a.agentRegions))
					rects = append(rects, a.region, a.fpsRegion, a.captionRegion, a.miniWinRegion)
					rects = append(rects, a.agentRegions...)
					if cursorOutsideRects(a.win.NativeHandle(), rects) {
						a.setExpanded(false, "")
					}
				})
			}
		}
	}()
}

func (a *app) stopOutsideWatch() {
	if a.stopOutside != nil {
		a.stopOutside()
		a.stopOutside = nil
	}
}

// The foreground hint is display-only. Never manufacture a controllable
// SMTC session from a window title or a system audio transcript.
func (a *app) showMedia() bool {
	cfg := a.layout()
	return a.track.title != "" || a.track.playing || cfg.Persistent || a.draft != nil ||
		cfg.CaptionEnabled && (a.foregroundVideo != "" || a.shouldShowCaption(cfg))
}

func (a *app) mediaLabel() string {
	if a.track.title != "" {
		return a.track.title
	}
	if a.layout().CaptionEnabled && a.foregroundVideo != "" {
		return a.foregroundVideo
	}
	if a.track.playing {
		if _, name := a.currentMediaKind(a.layout()); name != "" {
			return name
		}
		return "正在播放"
	}
	if a.shouldShowCaption(a.layout()) {
		return "系统音频"
	}
	return ""
}

func (a *app) layout() config {
	if a.draft != nil {
		return a.draft.cfg
	}
	return a.cfg
}
func (a *app) visibility() {
	if a.captionOpen && !a.shouldShowCaption(a.layout()) {
		a.setCaptionExpanded(false)
	}
	if a.miniWinOpen && !a.shouldShowMiniWin(a.layout()) {
		a.setMiniWinExpanded(false)
	}
	if a.expanded && !a.showMedia() {
		a.setExpanded(false, "")
	}
	hidden := !a.showMedia() && len(a.sources) == 0 && a.dsh == nil && !shouldShowFPS(a.layout(), a.fsInfo.Active) && !a.shouldShowMiniWin(a.layout())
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
func (a *app) updateClickThrough() {
	if a.win == nil {
		return
	}
	cfg := a.layout()
	want := a.draft == nil && a.fsInfo.Active && cfg.FullscreenClickThrough
	if want == a.lastClickThrough {
		return
	}
	a.lastClickThrough = want
	a.win.SetIgnoreMouseEvents(want)
}
func (a *app) syncFPSState() {
	if a.fps == nil {
		return
	}
	cfg := a.layout()
	if !shouldShowFPS(cfg, a.fsInfo.Active) {
		a.fpsSnap = fpsSnapshot{}
	}
	if a.env != nil {
		a.env.wake()
	}
}
func (a *app) startEnvMonitor() {
	if a.env == nil {
		a.env = newEnvMonitor(a)
	}
	a.env.start()
}
func (a *app) place() {
	cfg := a.layout()
	a.updateTaskbarHook()
	if !a.isTaskbarModeNow(cfg) {
		a.taskbar, a.pendingTaskbar = taskbarSlot{}, taskbarSlot{}
	}
	if a.fsInfo.Active && cfg.FullscreenCustomEnabled {
		b := a.fsInfo.Monitor.Bounds
		if b.Width <= 0 {
			b = mygo.Screen.PrimaryDisplay().Bounds
		}
		x := b.X + int(cfg.FullscreenAnchorX*float64(b.Width)) - width/2
		y := b.Y + int(cfg.FullscreenAnchorY*float64(b.Height)) - 28
		if cfg.FullscreenAnchorY > 0.5 {
			y -= height - 56
		}
		a.win.SetPosition(x, y)
		return
	}
	primary := mygo.Screen.PrimaryDisplay()
	b := primary.WorkArea
	x, y := b.X+(b.Width-width)/2, b.Y
	switch cfg.Placement {
	case placements[1]:
		x = b.X
	case placements[2]:
		x = b.X + b.Width - width
	case placements[3]:
		y += b.Height - height
	case placements[5]:
		a.placeTaskbar(detectTaskbarSlot(primary, cfg))
		return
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

func (a *app) updateTaskbarHook() {
	cfg := a.layout()
	hookTaskbarMode.Store(a.isTaskbarModeNow(cfg) && cfg.FullscreenKeepOnTop && !a.fsInfo.Exclusive)
}

func (a *app) placeTaskbar(slot taskbarSlot) {
	if slot.Width <= 0 || slot.Height <= 0 {
		return
	}
	a.taskbar, a.pendingTaskbar = slot, taskbarSlot{}
	x, y := slot.position()
	if cx, cy := a.win.Position(); cx != x || cy != y {
		a.win.SetPosition(x, y)
	}
	if hookTaskbarMode.Load() {
		ensureTopmostAboveTaskbar(a.win.NativeHandle())
	}
}

// Ignore transient work areas while Explorer restarts or a display changes.
func (a *app) checkTaskbar() {
	cfg := a.layout()
	if !a.isTaskbarModeNow(cfg) {
		return
	}
	slot := detectTaskbarSlot(mygo.Screen.PrimaryDisplay(), cfg)
	if slot != a.pendingTaskbar {
		a.pendingTaskbar = slot
		return
	}
	if slot.Width <= 0 {
		return
	}
	x, y := slot.position()
	cx, cy := a.win.Position()
	if slot != a.taskbar || math.Abs(float64(cx-x)) > 1 || math.Abs(float64(cy-y)) > 1 {
		a.placeTaskbar(slot)
		a.win.Invalidate()
	}
}

func (slot taskbarSlot) position() (int, int) {
	y := slot.Y
	if !slot.Top {
		y += slot.Height - height
	}
	return slot.X - 6, y
}

func (a *app) lookup(refresh bool) {
	if a.cancel != nil {
		a.cancel()
	}
	a.generation++
	gen := a.generation
	t := a.track
	a.retryAt = time.Time{}
	if refresh || t.key() != a.lastLookupKey {
		a.lastLookupKey = t.key()
		a.lookupRetries = 0
	}
	a.lyrics = lyrics{}
	if t.title == "" {
		return
	}
	if kind, _ := classifyMediaSource(t, t.browserTitle, a.cfg); kind == mediaKindVideo {
		// Video platforms (Douyin, Bilibili, YouTube, etc.) shouldn't trigger bogus lyrics lookups.
		a.lyrics.Source = ""
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.lyrics.Source = "正在匹配歌词…"
	go resolve(ctx, t, a.cfg.Online, refresh, func(l lyrics) {
		a.win.Update(func() {
			if a.generation != gen {
				return
			}
			a.lyrics = l
			// Retry briefly if an in-island track switch raced with metadata settling.
			if len(l.Lines) == 0 && l.Source == "暂无匹配歌词" && a.cfg.Online && a.lookupRetries < 2 {
				a.lookupRetries++
				a.retryAt = time.Now().Add(1500 * time.Millisecond)
			}
		})
	})
}
func (a *app) receive(t track, status string) {
	a.win.Update(func() {
		old := a.track
		changed := t.key() != old.key()
		if time.Now().Before(a.optimisticUntil) && t.playing == a.optimisticPlaying {
			a.optimisticUntil = time.Time{}
		}
		if a.expanded && old.playing && !t.playing && a.cfg.PauseCollapse && time.Since(a.lastAction) > 2*time.Second {
			a.setExpanded(false, "")
		}
		a.track = t
		hasMediaChanged := (t.title == "") != (old.title == "")
		if changed || old.art != t.art || hasMediaChanged {
			a.cover = a.logo
			if t.art != nil {
				a.cover = ui.NewBitmap(t.art)
			}
			a.updatePalette(t)
		}
		// Title and artist often arrive after the first words. Missing
		// metadata is not a track change, and key() always contains separators.
		if a.captions != nil && captionTrackChanged(old, t) {
			a.captions.clearLive()
			a.captionSnap = a.captions.snapshot()
		}
		if needsLyricsLookup(old, t) || (t.title == "" && old.title != "") || old.browserTitle != t.browserTitle {
			a.seeking = false
			a.message = ""
			a.lookup(false)
			if a.settings != nil {
				a.settings.Invalidate()
			}
		} else if !a.retryAt.IsZero() && time.Now().After(a.retryAt) && len(a.lyrics.Lines) == 0 && t.title != "" {
			a.lookup(false)
		}
		a.visibility()
		if status != "" {
			a.message = status
			a.expires = time.Now().Add(2 * time.Second)
		}
	})
}
func (a *app) syncCaptionService() {
	if a.captions == nil {
		return
	}
	a.captions.start(a.cfg)
}

func (a *app) openSettingsPage(page string) {
	a.openSettings()
	if a.draft != nil && page != "" {
		a.draft.page = page
		if a.settings != nil {
			a.settings.Invalidate()
		}
	}
}

func (a *app) tray() error {
	item := func(label string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(_ *mygo.MenuItem, _ *mygo.Window) { fn() }}
	}
	tray, e := mygo.NewTray(mygo.TrayOptions{ID: appName, Icon: icon, ToolTip: "WinIslandPlus · MyGo", Menu: mygo.NewMenu([]*mygo.MenuItem{
		item("打开设置", a.openSettings),
		item("新建网页小窗", func() {
			if a.miniWins != nil {
				a.miniWins.openNewLauncher()
			}
		}),
		item("实时字幕：开/关", func() {
			a.cfg.CaptionEnabled = !a.cfg.CaptionEnabled
			if a.draft != nil {
				a.draft.cfg.CaptionEnabled = a.cfg.CaptionEnabled
			}
			if !a.cfg.CaptionEnabled {
				a.setCaptionExpanded(false)
			}
			_ = atomicSave(filepath.Join(root, "settings-mygo.json"), a.cfg)
			a.syncCaptionService()
			a.visibility()
			a.win.Invalidate()
		}),
		item("刷新歌词", func() { a.lookup(true) }),
		item("刷新 AI 额度", func() {
			for _, src := range []string{sourceCodex, sourceAntigravity, sourceClaude, sourceGrok} {
				a.requestQuotaRefresh(src)
			}
		}),
		item("退出 WinIslandPlus", func() {
			if a.miniWins != nil {
				a.miniWins.closeAllImmediate()
			}
			if a.captions != nil {
				a.captions.stop()
			}
			if a.bridge != nil {
				a.bridge.stop()
			}
			mygo.App.Quit()
		}),
	})})
	if e == nil {
		tray.OnClick(a.openSettings)
	}
	return e
}
func (a *app) requestQuotaRefresh(source string) {
	if a.quotaRefresh != nil {
		select {
		case a.quotaRefresh <- source:
		default:
		}
	}
	a.pingMonitor()
}

func (a *app) pingMonitor() {
	if a.wakeMonitor != nil {
		select {
		case a.wakeMonitor <- struct{}{}:
		default:
		}
	}
}

func main() {
	check := flag.Bool("check", false, "check Windows native UI and SMTC without playback commands")
	auto := flag.Bool("autostart", false, "launched by Windows")
	prefs := flag.Bool("settings", false, "show preferences")
	hookRelay := flag.Bool("hook-relay", false, "internal hook relay helper")
	hookSource := flag.String("source", "", "hook source id")
	hookEvent := flag.String("event", "", "hook event name")
	flag.Parse()
	if *hookRelay {
		os.Exit(runHookRelay(*hookSource, *hookEvent))
	}
	a := &app{
		actions:           make(chan command, 4),
		quotaRefresh:      make(chan string, 8),
		wakeMonitor:       make(chan struct{}, 2),
		preferredSessions: make(map[string]string),
		alerts:            newAlertEngine(),
		stats:             newStatsTracker(),
		fps:               newFPSMonitor(),
	}
	a.bridge = newHookBridge(
		func() time.Duration {
			sec := a.cfg.ApprovalTimeoutSeconds
			if sec <= 0 {
				sec = 60
			}
			return time.Duration(sec) * time.Second
		},
		func(ev *pendingApproval, source string) {
			a.pingMonitor()
			if ev != nil && a.win != nil {
				a.win.Update(func() {
					a.setExpanded(false, source)
					if a.cfg.NotifyToast || a.cfg.NotifySound {
						fireSystemAlert(&alertAction{
							source: source,
							title:  "需要确认权限",
							body:   ev.Summary,
							kind:   "waiting",
						}, a.cfg, func() {
							a.win.Update(func() { a.setExpanded(false, source) })
						})
					}
					a.win.Invalidate()
				})
			}
		},
	)
	defer a.bridge.stop()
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
	a.systemLight = readSystemLightTheme()
	a.captionShowTrans = a.cfg.CaptionTranslateEnabled
	a.captions = newCaptionManager(a)
	defer a.captions.stop()
	a.miniWins = newMiniWinManager(a)
	a.miniFavicons = newMiniFaviconCache()
	defer a.miniWins.closeAllImmediate()
	logo, _, _ := image.Decode(bytes.NewReader(icon))
	a.logo = ui.NewBitmap(logo)
	a.cover = a.logo
	a.loadAgentIcons()
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title: appName, Width: width, Height: height, Hidden: true,
			Frameless: true, Transparent: true, DisableShadow: true,
			AlwaysOnTop: true, SkipTaskbar: true, DisableResize: true,
			Content: ui.View(a.island),
		})
		if a.win.NativeHandle() == 0 || a.win.Page() != nil {
			log.Fatal("expected native HWND without WebView")
		}
		a.prepare()
		if *check {
			if a.win.HasShadow() || !islandFrameDisabled(a.win.NativeHandle()) {
				log.Fatal("unexpected native frame on transparent island")
			}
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
		a.win.SetInputRegion([]mygo.Rectangle{})
		a.place()
		a.hidden = true
		a.visibility()
		mygo.Screen.OnDisplaysChanged(func() {
			if !a.isTaskbarModeNow(a.layout()) {
				a.place()
			}
			a.win.Invalidate()
		})
		a.win.Invalidate()
		if e := a.tray(); e != nil {
			a.loadErr = e
			a.openSettings()
		}
		if a.cfg.HookBridgeEnabled && a.bridge != nil {
			_ = a.bridge.start()
		}
		a.monitorHarness()
		a.startEnvMonitor()
		a.syncCaptionService()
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
