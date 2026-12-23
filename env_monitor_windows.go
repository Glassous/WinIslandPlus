package main

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
)

var (
	setWinEventHook = user32.NewProc("SetWinEventHook")
	unhookWinEvent  = user32.NewProc("UnhookWinEvent")
	getMessageW     = user32.NewProc("GetMessageW")
	postThreadMsgW  = user32.NewProc("PostThreadMessageW")
	getCurrentTID   = kernel32.NewProc("GetCurrentThreadId")
)

const (
	eventSystemForeground  = 0x0003
	eventSystemMinimizeEnd = 0x0017
	eventSystemDesktopSw   = 0x0020
	eventObjectReorder     = 0x8004
	winEventOutOfContext   = 0x0000
	winEventSkipOwnProc    = 0x0002
	wmQuit                 = 0x0012
)

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

var (
	hookTargetHWND  atomic.Uintptr
	hookTaskbarMode atomic.Bool
	hookWakeFn      atomic.Pointer[func()]
	winEventCBOnce  sync.Once
	winEventCBPtr   uintptr
)

func getWinEventCB() uintptr {
	winEventCBOnce.Do(func() {
		winEventCBPtr = syscall.NewCallback(func(hook uintptr, event uint32, hwnd uintptr, idObject, idChild int32, thread, eventTime uint32) uintptr {
			mainHWND := hookTargetHWND.Load()
			if mainHWND == 0 || !hookTaskbarMode.Load() {
				return 0
			}
			// Never run a Z-order walk or schedule timers for every child reorder.
			if event == eventObjectReorder && (idObject != 0 || idChild != 0) {
				return 0
			}
			if fn := hookWakeFn.Load(); fn != nil {
				(*fn)()
			}
			return 0
		})
	})
	return winEventCBPtr
}

type envMonitor struct {
	app     *app
	cancel  context.CancelFunc
	wakeCh  chan struct{}
	hookCh  chan struct{}
	hookMu  sync.Mutex
	hookTID uint32

	stableFS     fullscreenInfo
	pendingFS    fullscreenInfo
	pendingCount int
	pendingSince time.Time
}

func newEnvMonitor(a *app) *envMonitor {
	return &envMonitor{
		app:    a,
		wakeCh: make(chan struct{}, 1),
		hookCh: make(chan struct{}, 1),
	}
}

func (em *envMonitor) wake() {
	if em == nil || em.wakeCh == nil {
		return
	}
	select {
	case em.wakeCh <- struct{}{}:
	default:
	}
}

func (em *envMonitor) signalHook() {
	if em == nil || em.hookCh == nil {
		return
	}
	select {
	case em.hookCh <- struct{}{}:
	default:
	}
}

func (em *envMonitor) stop() {
	if em.cancel != nil {
		em.cancel()
		em.cancel = nil
	}
	em.hookMu.Lock()
	tid := em.hookTID
	em.hookTID = 0
	em.hookMu.Unlock()
	if tid != 0 {
		postThreadMsgW.Call(uintptr(tid), wmQuit, 0, 0)
	}
}

func (em *envMonitor) runWinEventPump(ctx context.Context) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	tid, _, _ := getCurrentTID.Call()
	em.hookMu.Lock()
	if ctx.Err() != nil {
		em.hookMu.Unlock()
		return
	}
	em.hookTID = uint32(tid)
	em.hookMu.Unlock()

	cb := getWinEventCB()
	flags := uintptr(winEventOutOfContext | winEventSkipOwnProc)
	h1, _, _ := setWinEventHook.Call(eventSystemForeground, eventSystemForeground, 0, cb, 0, 0, flags)
	h2, _, _ := setWinEventHook.Call(eventObjectReorder, eventObjectReorder, 0, cb, 0, 0, flags)
	h3, _, _ := setWinEventHook.Call(eventSystemMinimizeEnd, eventSystemDesktopSw, 0, cb, 0, 0, flags)
	defer func() {
		if h1 != 0 {
			unhookWinEvent.Call(h1)
		}
		if h2 != 0 {
			unhookWinEvent.Call(h2)
		}
		if h3 != 0 {
			unhookWinEvent.Call(h3)
		}
	}()

	var msg winMsg
	for {
		ret, _, _ := getMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 || ctx.Err() != nil {
			break
		}
	}
}

// Enter on two observations, but allow a short focus loss without unloading
// the FPS sampler, changing click-through or moving the window.
func (em *envMonitor) debounceFS(obs fullscreenInfo, transient bool) (fullscreenInfo, bool) {
	return em.observeFullscreen(obs, transient, time.Now())
}

func (em *envMonitor) observeFullscreen(obs fullscreenInfo, transient bool, now time.Time) (fullscreenInfo, bool) {
	if transient {
		em.pendingCount = 0
		return em.stableFS, false
	}
	same := func(a, b fullscreenInfo) bool {
		return a.Active == b.Active && (!a.Active || (a.Monitor.ID == b.Monitor.ID &&
			a.Monitor.Bounds == b.Monitor.Bounds && a.Monitor.ScaleFactor == b.Monitor.ScaleFactor))
	}
	if same(obs, em.stableFS) {
		em.pendingCount = 0
		em.stableFS = obs
		return obs, false
	}
	if em.pendingCount == 0 || !same(obs, em.pendingFS) {
		em.pendingFS, em.pendingSince, em.pendingCount = obs, now, 1
		return em.stableFS, false
	}
	if !obs.Active && now.Sub(em.pendingSince) < 1500*time.Millisecond {
		return em.stableFS, false
	}
	em.stableFS, em.pendingCount = obs, 0
	return obs, true
}

func (em *envMonitor) start() {
	em.stop()
	ctx, cancel := context.WithCancel(context.Background())
	em.cancel = cancel
	a := em.app
	hwnd := a.win.NativeHandle()
	hookTargetHWND.Store(hwnd)
	sig := em.signalHook
	hookWakeFn.Store(&sig)
	go em.runWinEventPump(ctx)

	go func() {
		defer a.fps.close()
		defer hookWakeFn.Store(nil)
		defer hookTargetHWND.Store(0)
		defer hookTaskbarMode.Store(false)
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		// One trailing check covers delayed Explorer raises even during an event storm.
		recheck := time.NewTimer(time.Hour)
		recheck.Stop()
		defer recheck.Stop()
		var lastHook, lastFPS, lastTaskbar time.Time
		var snap fpsSnapshot
		var video string
		em.wake()
		for {
			select {
			case <-ctx.Done():
				return
			case <-em.hookCh:
				if hookTaskbarMode.Load() && time.Since(lastHook) >= 40*time.Millisecond {
					ensureTopmostAboveTaskbar(hwnd)
					lastHook = time.Now()
					recheck.Reset(110 * time.Millisecond)
				}
				continue
			case <-recheck.C:
				if hookTaskbarMode.Load() {
					ensureTopmostAboveTaskbar(hwnd)
				}
				continue
			case <-em.wakeCh:
			case <-ticker.C:
			}

			// Settings, draft, and window state belong to the UI thread. Sampling
			// stays on this worker, which owns the previous reading and baseline.
			var cfg config
			mygo.RunOnMain(func() { cfg = a.layout() })
			now := time.Now()
			video = foregroundVideoName(cfg, video)
			var sysLight bool
			checkTB := now.Sub(lastTaskbar) >= time.Second
			if checkTB {
				sysLight = readSystemLightTheme()
			}
			obs, transient := detectFullscreenChecked(cfg.FPSIgnoreList)
			fs, moved := em.debounceFS(obs, transient)
			if cfg.FullscreenKeepOnTop && !fs.Exclusive {
				if cfg.Placement == placements[5] && !(fs.Active && cfg.FullscreenCustomEnabled) {
					ensureTopmostAboveTaskbar(hwnd)
				}
				if fs.Active && isWindowCoveredBy(hwnd, fs.HWND) {
					raiseWindowTopMost(hwnd)
				}
			}
			if !shouldShowFPS(cfg, fs.Active) {
				if !lastFPS.IsZero() {
					a.fps.reset()
					lastFPS, snap = time.Time{}, fpsSnapshot{}
				}
			} else if !snap.Active || now.Sub(lastFPS) >= time.Duration(max(250, int(cfg.FPSIntervalMs)))*time.Millisecond {
				lastFPS = now
				if next := a.fps.sample(true, fs.PID, now); next.Active {
					snap = next
				}
			}

			mygo.RunOnMain(func() {
				if ctx.Err() != nil {
					return
				}
				cur := a.layout()
				videoChanged := a.foregroundVideo != video
				a.foregroundVideo = video
				a.fsInfo = fs
				a.updateTaskbarHook()
				if moved || videoChanged {
					if moved && cur.FullscreenCustomEnabled {
						a.place()
					}
					a.visibility()
					a.updateClickThrough()
				}
				themeChanged := false
				if checkTB {
					lastTaskbar = now
					if sysLight != a.systemLight {
						a.systemLight = sysLight
						themeChanged = true
					}
					a.checkTaskbar()
				}
				next := snap
				if !shouldShowFPS(cur, fs.Active) {
					next = fpsSnapshot{}
				}
				prev := a.fpsSnap
				a.fpsSnap = next
				if moved || videoChanged || themeChanged || prev.Active != next.Active || prev.Value != next.Value || prev.Source != next.Source ||
					(cur.FPSFormat == fpsFormats[2] && formatFPSLabel(prev, cur.FPSFormat) != formatFPSLabel(next, cur.FPSFormat)) {
					a.win.Invalidate()
					if a.settings != nil && a.draft != nil && (a.draft.page == "fps" || (videoChanged && a.draft.page == "captions") || (themeChanged && (a.draft.page == "appearance" || a.draft.page == "collapse"))) {
						a.settings.Invalidate()
					}
				}
			})
		}
	}()
}
