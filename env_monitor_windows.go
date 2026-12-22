package main

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	setWinEventHook = user32.NewProc("SetWinEventHook")
	unhookWinEvent  = user32.NewProc("UnhookWinEvent")
	getMessageW     = user32.NewProc("GetMessageW")
	postThreadMsgW  = user32.NewProc("PostThreadMessageW")
	getCurrentTID   = kernel32.NewProc("GetCurrentThreadId")
)

const (
	eventSystemForeground = 0x0003
	eventSystemMinimizeEnd = 0x0017
	eventSystemDesktopSw  = 0x0020
	eventObjectReorder    = 0x8004
	winEventOutOfContext  = 0x0000
	winEventSkipOwnProc   = 0x0002
	wmQuit                = 0x0012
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
			// Immediately lift back above Shell_TrayWnd before the next DWM compose pass!
			ensureTopmostAboveTaskbar(mainHWND)
			if fn := hookWakeFn.Load(); fn != nil {
				(*fn)()
			}
			return 0
		})
	})
	return winEventCBPtr
}

// envMonitor centralizes debounced fullscreen detection, FPS sampling, and
// event-driven Z-order lock for taskbar mode (zero flicker on Alt+Tab).
type envMonitor struct {
	app      *app
	cancel   context.CancelFunc
	wakeCh   chan struct{}
	hookCh   chan struct{}
	hookMu   sync.Mutex
	hookTID  uint32

	stableFS     fullscreenInfo
	pendingFS    fullscreenInfo
	pendingCount int
}

func newEnvMonitor(a *app) *envMonitor {
	return &envMonitor{
		app:    a,
		wakeCh: make(chan struct{}, 2),
		hookCh: make(chan struct{}, 4),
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

// debounceFS requires two consecutive observations before flipping fullscreen
// active state or switching monitors, preventing transient Alt+Tab flicker.
func (em *envMonitor) debounceFS(obs fullscreenInfo, isTransient bool) (fs fullscreenInfo, changed bool) {
	if isTransient {
		return em.stableFS, false
	}
	sameAsStable := obs.Active == em.stableFS.Active && obs.Monitor.ID == em.stableFS.Monitor.ID
	if sameAsStable {
		em.pendingCount = 0
		em.pendingFS = obs
		if obs.Active {
			em.stableFS.PID = obs.PID
			em.stableFS.HWND = obs.HWND
			em.stableFS.ExeName = obs.ExeName
			em.stableFS.Exclusive = obs.Exclusive
		}
		return em.stableFS, false
	}
	if em.pendingCount > 0 && obs.Active == em.pendingFS.Active && obs.Monitor.ID == em.pendingFS.Monitor.ID {
		em.stableFS = obs
		em.pendingCount = 0
		return em.stableFS, true
	}
	em.pendingFS = obs
	em.pendingCount = 1
	return em.stableFS, false
}

func (em *envMonitor) start() {
	em.stop()
	ctx, cancel := context.WithCancel(context.Background())
	em.cancel = cancel

	sig := func() { em.signalHook() }
	hookWakeFn.Store(&sig)
	go em.runWinEventPump(ctx)

	go func() {
		a := em.app
		defer func() {
			if a.fps != nil {
				a.fps.close()
			}
			hookTargetHWND.Store(0)
			hookTaskbarMode.Store(false)
		}()

		const tickDur = 300 * time.Millisecond
		ticker := time.NewTicker(tickDur)
		defer ticker.Stop()

		// Prime FPS baseline once at startup so the first real reading arrives on the next tick.
		var lastFPS time.Time
		if shouldShowFPS(a.cfg, false) {
			if snap := a.fps.sample(true, 0, time.Now()); snap.Active {
				lastFPS = time.Now()
				a.win.Update(func() {
					a.fpsSnap = snap
					a.win.Invalidate()
				})
			}
		}

		for {
			fromHook := false
			select {
			case <-ctx.Done():
				return
			case <-em.hookCh:
				fromHook = true
			case <-em.wakeCh:
			case <-ticker.C:
			}
			if ctx.Err() != nil {
				return
			}

			var mainHWND uintptr
			var own []uintptr
			if a.win != nil {
				mainHWND = a.win.NativeHandle()
				own = append(own, mainHWND)
			}
			if a.settings != nil {
				own = append(own, a.settings.NativeHandle())
			}
			if a.promptWin != nil {
				own = append(own, a.promptWin.NativeHandle())
			}

			cfg := a.cfg
			if a.draft != nil {
				cfg = a.draft.cfg
			}

			// Update atomic flags used by the low-latency WinEventHook callback.
			hookTargetHWND.Store(mainHWND)
			tbActive := cfg.Placement == placements[5] && !(em.stableFS.Active && cfg.FullscreenCustomEnabled)
			hookTaskbarMode.Store(tbActive)

			// When woken by a foreground/reorder hook, do an immediate + delayed Z-order check
			// so Explorer's slightly delayed taskbar raise cannot cover the island.
			if fromHook {
				if mainHWND != 0 && tbActive && !em.stableFS.Exclusive {
					ensureTopmostAboveTaskbar(mainHWND)
					time.AfterFunc(35*time.Millisecond, func() {
						if ctx.Err() == nil && hookTaskbarMode.Load() {
							ensureTopmostAboveTaskbar(mainHWND)
						}
					})
					time.AfterFunc(110*time.Millisecond, func() {
						if ctx.Err() == nil && hookTaskbarMode.Load() {
							ensureTopmostAboveTaskbar(mainHWND)
						}
					})
				}
				continue
			}

			now := time.Now()
			obs, transient := detectFullscreenChecked(own, cfg.FPSIgnoreList)
			fs, fsChanged := em.debounceFS(obs, transient)

			// Always guard taskbar Z-order in taskbar mode (even if another window is fullscreen/maximized),
			// unless an exclusive D3D fullscreen app or custom fullscreen anchor is active.
			if mainHWND != 0 {
				if cfg.Placement == placements[5] && !fs.Exclusive && !(fs.Active && cfg.FullscreenCustomEnabled) {
					ensureTopmostAboveTaskbar(mainHWND)
				} else if fs.Active && cfg.FullscreenKeepOnTop && !fs.Exclusive && fs.HWND != 0 {
					if isWindowCoveredBy(mainHWND, fs.HWND) {
						raiseWindowTopMost(mainHWND)
					}
				}
			}

			// Decide FPS sampling state without resetting in always-on mode.
			fpsOn := shouldShowFPS(cfg, fs.Active)
			interval := time.Duration(max(250, int(cfg.FPSIntervalMs))) * time.Millisecond
			var newSnap fpsSnapshot
			fpsChanged := false

			if !fpsOn {
				if a.fpsSnap.Active {
					a.fps.reset()
					newSnap = fpsSnapshot{}
					fpsChanged = true
				}
			} else if lastFPS.IsZero() || now.Sub(lastFPS) >= interval || !a.fpsSnap.Active {
				lastFPS = now
				snap := a.fps.sample(true, fs.PID, now)
				if snap.Active {
					prev := a.fpsSnap
					if !prev.Active || prev.Value != snap.Value || prev.Source != snap.Source ||
						(cfg.FPSFormat == fpsFormats[2] && int(prev.FrameMs*10) != int(snap.FrameMs*10)) {
						newSnap = snap
						fpsChanged = true
					}
				}
			}

			// Zero UI-thread churn when nothing visible changed!
			if !fpsChanged && !fsChanged {
				continue
			}

			a.win.Update(func() {
				if ctx.Err() != nil {
					return
				}
				if fsChanged {
					a.fsInfo = fs
				}
				if fpsChanged {
					a.fpsSnap = newSnap
				}
				curCfg := a.layout()
				if fsChanged {
					// Only move window when switching to/from a separate fullscreen anchor!
					// Never call a.place() on ordinary window switches in taskbar mode.
					if curCfg.FullscreenCustomEnabled {
						a.place()
					}
					a.visibility()
					a.updateClickThrough()
				}
				a.win.Invalidate()
			})
		}
	}()
}
