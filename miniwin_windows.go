//go:build windows

package main

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type miniVisState int

const (
	miniVisEntering miniVisState = iota
	miniVisShown
	miniVisHiding
	miniVisHidden
	miniVisClosing
)

type miniWinManager struct {
	app          *app
	mu           sync.Mutex
	session      *mygo.Session
	proxyEnvOnce sync.Once
	nextID        int
	windows       []*miniWin
	launcherWin   *mygo.Window
	siteEditorWin *mygo.Window
}

func detectSystemProxy() miniSystemProxy {
	if key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE); err == nil {
		defer key.Close()
		enabled, _, _ := key.GetIntegerValue("ProxyEnable")
		server, _, _ := key.GetStringValue("ProxyServer")
		bypass, _, _ := key.GetStringValue("ProxyOverride")
		pac, _, _ := key.GetStringValue("AutoConfigURL")
		server = strings.TrimSpace(server)
		bypass = strings.TrimSpace(bypass)
		pac = strings.TrimSpace(pac)
		if enabled != 0 && server != "" {
			return miniSystemProxy{Server: server, Bypass: bypass, Source: "系统代理"}
		}
		if pac != "" {
			return miniSystemProxy{PacURL: pac, Source: "系统 PAC"}
		}
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			bypass := strings.TrimSpace(os.Getenv("NO_PROXY"))
			if bypass == "" {
				bypass = strings.TrimSpace(os.Getenv("no_proxy"))
			}
			bypass = strings.ReplaceAll(bypass, ",", ";")
			if bypass == "" {
				bypass = "localhost;127.*;<local>"
			}
			return miniSystemProxy{Server: v, Bypass: bypass, Source: "环境变量"}
		}
	}
	return miniSystemProxy{}
}

// ensureWebViewProxyEnv configures WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS once right before
// WebView2 creates its browser environment so mini-windows pick up the Windows system proxy.
func (m *miniWinManager) ensureWebViewProxyEnv() {
	m.proxyEnvOnce.Do(func() {
		existing := strings.TrimSpace(os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"))
		low := strings.ToLower(existing)
		if strings.Contains(low, "--proxy-server") || strings.Contains(low, "--proxy-pac-url") || strings.Contains(low, "--no-proxy-server") {
			return
		}
		useSys := true
		if m != nil && m.app != nil {
			useSys = m.app.cfg.MiniWinUseSystemProxy
		}
		var proxyArgs string
		if useSys {
			proxyArgs = buildMiniProxyBrowserArgs(detectSystemProxy())
		} else {
			proxyArgs = "--no-proxy-server"
		}
		if proxyArgs == "" {
			return
		}
		if existing != "" {
			_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", existing+" "+proxyArgs)
		} else {
			_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", proxyArgs)
		}
	})
}

func newMiniWinManager(a *app) *miniWinManager {
	return &miniWinManager{
		app:     a,
		session: mygo.NewSession("miniwin"),
	}
}

func (m *miniWinManager) notifyIsland() {
	if m == nil || m.app == nil || m.app.win == nil {
		return
	}
	m.app.win.Update(func() {
		m.app.visibility()
		m.app.win.Invalidate()
	})
}

func (m *miniWinManager) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.windows)
}

func (m *miniWinManager) snapshot() []*miniWin {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*miniWin, len(m.windows))
	copy(out, m.windows)
	return out
}

func (m *miniWinManager) anyVisible() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.windows {
		if !w.hidden && !w.closing {
			return true
		}
	}
	return false
}

func (m *miniWinManager) anyAudible() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.windows {
		if w.audible && !w.muted && !w.closing {
			return true
		}
	}
	return false
}

func (m *miniWinManager) findByID(id int) *miniWin {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.windows {
		if w.id == id {
			return w
		}
	}
	return nil
}

func (m *miniWinManager) remove(target *miniWin) {
	m.mu.Lock()
	for i, w := range m.windows {
		if w == target {
			m.windows = append(m.windows[:i], m.windows[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
	m.notifyIsland()
}

func (m *miniWinManager) toggleAllVisibility() {
	list := m.snapshot()
	if len(list) == 0 {
		return
	}
	hideAll := m.anyVisible()
	for _, mw := range list {
		if hideAll {
			mw.minimizeToIsland()
		} else {
			mw.restoreFromIsland()
		}
	}
}

func (m *miniWinManager) closeAllAnimated() {
	list := m.snapshot()
	for _, mw := range list {
		mw.closeAnimated()
	}
}

func (m *miniWinManager) closeAllImmediate() {
	if m == nil {
		return
	}
	if m.launcherWin != nil && !m.launcherWin.IsDestroyed() {
		m.launcherWin.Close()
		m.launcherWin = nil
	}
	if m.siteEditorWin != nil && !m.siteEditorWin.IsDestroyed() {
		m.siteEditorWin.Close()
		m.siteEditorWin = nil
	}
	list := m.snapshot()
	for _, mw := range list {
		mw.destroyImmediate()
	}
}

func (m *miniWinManager) clearBrowsingData(cb func(error)) {
	if m == nil || m.session == nil {
		if cb != nil {
			cb(nil)
		}
		return
	}
	go func() {
		err := m.session.ClearData(mygo.SiteDataAll)
		if cb != nil {
			cb(err)
		}
	}()
}

// openURL spawns a new floating web mini-window for rawInput (URL or search keyword).
func (m *miniWinManager) openURL(rawInput, ratioOverride string) {
	if m == nil || m.app == nil {
		return
	}
	if !mygo.WebViewAvailable() {
		m.app.showAgentToast("未检测到 WebView2 Runtime")
		return
	}
	m.mu.Lock()
	if len(m.windows) >= miniMaxWindows {
		m.mu.Unlock()
		m.app.showAgentToast(fmt.Sprintf("最多同时打开 %d 个小窗", miniMaxWindows))
		return
	}
	m.nextID++
	id := m.nextID
	idx := len(m.windows)
	m.mu.Unlock()

	cfg := m.app.cfg
	uaMode := cfg.MiniWinDefaultUAMode
	targetURL := normalizeMiniURLWithEngines(rawInput, cfg.MiniWinSearchEngine, cfg.MiniWinCustomEngines)

	// Place new mini-window on the display near the cursor (or primary), staggered slightly for multiple windows.
	cur := mygo.Screen.CursorScreenPoint()
	wa := displayWorkAreaForPoint(cur.X, cur.Y)
	ratioID, cardW, cardH := resolveMiniWinOpenSize(
		targetURL,
		ratioOverride,
		cfg.MiniWinDefaultRatio,
		cfg.MiniWinDefaultSize,
		cfg.MiniWinSiteSizes,
		wa,
	)
	sizeTier := closestMiniSizeTier(ratioID, cardW)
	avoidTop := !m.app.isBottomAnchoredNow(m.app.layout())
	baseSlot := calcMiniWinSlotCard(slotCenter, cardW, cardH, wa, avoidTop)
	stagger := (idx % 4) * 26
	card := clampMiniCardToWorkArea(miniRect{
		X: baseSlot.X + stagger - 26,
		Y: baseSlot.Y + stagger - 14,
		W: cardW,
		H: cardH,
	}, wa)

	mw := &miniWin{
		id:          id,
		mgr:         m,
		url:         targetURL,
		urlDraft:    targetURL,
		title:       shortMiniDomain(targetURL),
		ratioID:     ratioID,
		sizeTier:    sizeTier,
		uaMode:      uaMode,
		alwaysOnTop: cfg.MiniWinDefaultTopmost,
		card:        card,
		savedCard:   card,
		visState:    miniVisEntering,
		loading:     true,
		loadStart:   time.Now(),
	}

	wb := cardToWindowBounds(card)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         "WinIslandPlus 小窗",
		X:             wb.X,
		Y:             wb.Y,
		Width:         wb.Width,
		Height:        wb.Height,
		Hidden:        true,
		Frameless:     true,
		Transparent:   true,
		DisableShadow: true,
		DisableResize: true,
		AlwaysOnTop:   mw.alwaysOnTop,
		SkipTaskbar:   true,
		Content:       ui.View(mw.render),
	})
	mw.win = win
	mw.lastWinBounds = wb
	prepareMiniWindow(win.NativeHandle())
	mw.syncInputRegion()

	// Configure Windows system proxy before WebView2 initializes its browser environment.
	m.ensureWebViewProxyEnv()

	initialMobile := effectiveMiniMobileUA(uaMode, ratioID)
	initialUA := ""
	if initialMobile {
		initialUA = miniMobileUserAgent
	}
	initialZoom := calcMiniAdaptiveZoom(card.W, initialMobile)
	mw.appliedZoom = initialZoom
	wv, err := win.NewWebView(mygo.WebViewOptions{
		URL:             targetURL,
		BackgroundColor: "light-dark(#ffffff, #141418)",
		Page: mygo.PageOptions{
			Untrusted:        true,
			DevTools:         mygo.DevToolsDisabled,
			SwipeNavigation:  true,
			PinchZoom:        true,
			ZoomControl:      true,
			ZoomFactor:       initialZoom,
			PictureInPicture: true,
			Session:          m.session,
			UserAgent:        initialUA,
			PreloadScript:    miniThinScrollbarScript,
			PreloadAllFrames: true,
		},
	})
	if err != nil {
		win.Destroy()
		m.app.showAgentToast("小窗创建失败: " + sanitizeSummary(err.Error(), 28))
		return
	}
	mw.webView = wv
	mw.bindPageEvents(wv.Page())

	win.OnClosed(func() {
		mw.stopBoundsAnim()
		mw.cancelCornerResize()
		mw.stopDragWatch()
		mw.stopCompactWatch()
		m.remove(mw)
	})

	m.mu.Lock()
	m.windows = append(m.windows, mw)
	m.mu.Unlock()

	// Subtle spring entrance from slightly higher position toward target.
	startCard := miniRect{X: card.X, Y: card.Y - 16, W: card.W, H: card.H}
	mw.applyCardBounds(startCard)
	win.Show()
	win.Focus()
	win.Invalidate()
	mw.animateToCard(card, springMove, false, 0, 0, nil)
	time.AfterFunc(24*time.Millisecond, func() {
		if win.IsDestroyed() {
			return
		}
		win.Update(func() {
			if mw.visState == miniVisEntering {
				mw.visState = miniVisShown
				win.Invalidate()
			}
		})
	})

	m.notifyIsland()
}

// prepareMiniWindow removes Win32 frame/caption/DWM borders cleanly while preserving keyboard
// activation (unlike the main island, no WS_EX_NOACTIVATE) so users can log in and type normally.
func prepareMiniWindow(h uintptr) {
	if h == 0 {
		return
	}
	base, _, _ := getStyle.Call(h, gwlStyle)
	setStyle.Call(h, gwlStyle, (base&^islandFrameStyles)|wsPopup)
	const exstyle = ^uintptr(19)
	style, _, _ := getStyle.Call(h, exstyle)
	// WS_EX_TOOLWINDOW keeps floating mini-windows out of Alt+Tab/taskbar clutter.
	setStyle.Call(h, exstyle, style|0x00000080)
	disabled := uint32(1) // DWMNCRP_DISABLED
	windows.DwmSetWindowAttribute(windows.HWND(h), windows.DWMWA_NCRENDERING_POLICY, unsafe.Pointer(&disabled), 4)
	const swpFrameChanged, swpNoZOrder = 0x0020, 0x0004
	setWindowPos.Call(h, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoAct|swpFrameChanged)
}

type miniWin struct {
	id  int
	mgr *miniWinManager

	win     *mygo.Window
	webView *mygo.WebView

	isNewTab       bool
	ntpInput       string
	ntpEngine      string
	ntpEngineOpen  bool
	ntpUserResized bool

	url           string
	urlDraft      string
	title         string
	desktopUA     string
	ratioID       string
	sizeTier      string
	uaMode        string
	alwaysOnTop   bool
	hidden        bool
	closing       bool
	loading       bool
	loadStart     time.Time
	audible       bool
	muted         bool
	hasThemeColor bool
	themeColor    ui.Color
	zoomOffset    float64
	appliedZoom   float64

	card             miniRect
	savedCard        miniRect
	preCompactCard   miniRect
	lastWinBounds    mygo.Rectangle
	lastInputRect    mygo.Rectangle
	lastInputCompact bool

	compact          bool
	compactHovered   bool
	compactPressed   bool
	compactDragging  bool
	compactWatchStop context.CancelFunc

	visState     miniVisState
	cardOpen     bool
	pulseAt      time.Time
	ratioMorphAt time.Time
	toastMsg     string
	toastUntil   time.Time

	// 60fps window bounds spring animator
	spring       boundsSpring
	animCancel   context.CancelFunc
	animLastTick time.Time
	animOnDone   func()

	// Handle drag state
	handlePressed  bool
	dragging       bool
	dragStartCur   mygo.Point
	dragStartCard  miniRect
	dragPrevCur    mygo.Point
	dragPrevAt     time.Time
	dragVelX       float64
	dragVelY       float64
	dragWatchStop  context.CancelFunc

	// Four-corner long-press resize state
	cornerPending     miniCorner
	cornerPressAt     time.Time
	cornerStartCur    mygo.Point
	cornerStartCard   miniRect
	cornerResizing    bool
	cornerActive      miniCorner
	cornerAnchorX     float64
	cornerAnchorY     float64
	cornerLockedRatio float64
	cornerRubberBand  bool
	cornerSnapCompact bool
	cornerSnapTarget  miniRect
	cornerWatchStop   context.CancelFunc
}

func (mw *miniWin) showToast(msg string) {
	mw.toastMsg = sanitizeSummary(msg, 40)
	mw.toastUntil = time.Now().Add(2400 * time.Millisecond)
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Invalidate()
	}
}

// miniThinScrollbarScript forces a clean 5px rounded overlay-style scrollbar on all frames,
// replacing Windows WebView2's bulky classic scrollbar while staying lightweight and CSP-safe.
const miniThinScrollbarScript = `(() => {
  try {
    const ID = '__winisland_mini_scrollbar__';
    const CSS = ` + "`" + `
      html, body { scrollbar-width: auto; }
      ::-webkit-scrollbar { width: 5px !important; height: 5px !important; background: transparent !important; }
      ::-webkit-scrollbar-track, ::-webkit-scrollbar-corner { background: transparent !important; }
      ::-webkit-scrollbar-button { display: none !important; width: 0 !important; height: 0 !important; }
      ::-webkit-scrollbar-thumb {
        background: rgba(132, 134, 146, 0.36) !important;
        border-radius: 999px !important;
        border: 1px solid transparent !important;
        background-clip: content-box !important;
      }
      ::-webkit-scrollbar-thumb:hover { background: rgba(132, 134, 146, 0.68) !important; }
      ::-webkit-scrollbar-thumb:active { background: rgba(132, 134, 146, 0.85) !important; }
    ` + "`" + `;
    const inject = () => {
      try {
        if (document.getElementById(ID)) return;
        const parent = document.head || document.documentElement;
        if (!parent) return;
        const st = document.createElement('style');
        st.id = ID;
        st.textContent = CSS;
        parent.appendChild(st);
      } catch (_) {}
    };
    inject();
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', inject, { once: true });
    }
  } catch (_) {}
})();`

func (mw *miniWin) effectiveZoomForWidth(contentW int) float64 {
	mobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	if mw.compact || mw.cornerSnapCompact {
		return calcMiniCompactZoom(contentW, mobile)
	}
	base := calcMiniAdaptiveZoom(contentW, mobile)
	z := math.Round((base+mw.zoomOffset)*100) / 100
	if z < 0.35 {
		z = 0.35
	}
	if z > 2.0 {
		z = 2.0
	}
	return z
}

func (mw *miniWin) syncAdaptiveZoomForWidth(contentW int) {
	if mw.webView == nil || mw.webView.IsDestroyed() || mw.webView.Page() == nil {
		return
	}
	z := mw.effectiveZoomForWidth(contentW)
	if math.Abs(z-mw.appliedZoom) < 0.005 {
		return
	}
	mw.appliedZoom = z
	mw.webView.Page().SetZoomFactor(z)
}

func (mw *miniWin) syncAdaptiveZoom() {
	mw.syncAdaptiveZoomForWidth(mw.card.W)
}

func (mw *miniWin) forceApplyZoom() {
	if mw.webView == nil || mw.webView.IsDestroyed() || mw.webView.Page() == nil {
		return
	}
	z := mw.effectiveZoomForWidth(mw.card.W)
	mw.appliedZoom = z
	mw.webView.Page().SetZoomFactor(z)
}

func (mw *miniWin) adjustZoomOffset(delta float64) {
	if delta == 0 {
		mw.zoomOffset = 0
	} else {
		mw.zoomOffset = math.Round((mw.zoomOffset+delta)*100) / 100
	}
	mw.forceApplyZoom()
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Invalidate()
	}
}

func (mw *miniWin) bindPageEvents(p *mygo.Page) {
	if p == nil {
		return
	}
	// Allow standard cross-origin http(s) navigation even though PageOptions.Untrusted isolates Go bindings.
	p.OnWillNavigate(func(e *mygo.NavigateEvent) {
		low := strings.ToLower(strings.TrimSpace(e.URL))
		if low != "" && !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "about:") && !strings.HasPrefix(low, "blob:") && !strings.HasPrefix(low, "data:") {
			e.PreventDefault()
		}
	})
	p.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		if t := strings.TrimSpace(e.Title); t != "" {
			mw.title = t
			if mw.mgr != nil {
				mw.mgr.notifyIsland()
			}
		}
	})
	p.OnDidNavigate(func(rawURL string) {
		if rawURL != "" {
			mw.url = rawURL
			if !mw.cardOpen {
				mw.urlDraft = rawURL
			}
			if mw.title == "" {
				mw.title = shortMiniDomain(rawURL)
			}
		}
		mw.loading = true
		mw.loadStart = time.Now()
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Invalidate()
		}
		if mw.mgr != nil {
			mw.mgr.notifyIsland()
		}
	})
	p.OnDOMReady(func() {
		if mw.desktopUA == "" && !effectiveMiniMobileUA(mw.uaMode, mw.ratioID) {
			if ua := p.UserAgent(); ua != "" && ua != miniMobileUserAgent {
				mw.desktopUA = ua
			}
		}
		mw.forceApplyZoom()
		mw.loading = false
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Invalidate()
		}
	})
	p.OnDidFinishLoad(func() {
		mw.loading = false
		mw.forceApplyZoom()
		if u := p.URL(); u != "" {
			mw.url = u
			if !mw.cardOpen {
				mw.urlDraft = u
			}
		}
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Invalidate()
		}
		if mw.mgr != nil {
			mw.mgr.notifyIsland()
		}
	})
	p.OnDidFailLoad(func(err *mygo.LoadError) {
		mw.loading = false
		if err != nil && err.Description != "" && !strings.Contains(strings.ToLower(err.Description), "cancel") && !strings.Contains(strings.ToLower(err.Description), "abort") {
			mw.showToast("加载失败: " + err.Description)
		}
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Invalidate()
		}
	})
	p.OnThemeColorChanged(func(c color.NRGBA, ok bool) {
		mw.hasThemeColor = ok && c.A > 200
		if mw.hasThemeColor {
			mw.themeColor = ui.RGB(c.R, c.G, c.B)
		}
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Invalidate()
		}
	})
	p.OnAudibleChanged(func(audible bool) {
		mw.audible = audible
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Invalidate()
		}
		if mw.mgr != nil {
			mw.mgr.notifyIsland()
		}
	})
	p.OnWillDownload(func(e *mygo.DownloadEvent) {
		name := e.SuggestedName
		if name == "" && e.Path != "" {
			name = filepath.Base(e.Path)
		}
		if name != "" {
			mw.showToast("开始下载: " + name)
		}
	})
	p.OnDownloadDone(func(d *mygo.Download) {
		if d == nil {
			return
		}
		if d.Err != nil {
			mw.showToast("下载失败: " + d.Err.Error())
		} else if d.Path != "" {
			mw.showToast("已下载: " + filepath.Base(d.Path))
		}
	})
	p.SetPermissionHandler(func(req mygo.PermissionRequest) bool {
		// Grant common safe interactive permissions (notifications/media/geo only if needed).
		for _, perm := range req.Permissions {
			switch perm {
			case mygo.PermissionCamera, mygo.PermissionMicrophone:
				return true
			case mygo.PermissionNotifications, mygo.PermissionGeolocation:
				return false
			}
		}
		return true
	})
	p.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if req.URL == "" {
			return nil
		}
		// Allow OAuth/login popups with shared persistent session so SSO logins complete seamlessly.
		if (req.Width > 0 && req.Height > 0) || isOAuthOrPopupURL(req.URL) {
			pw := req.Width
			ph := req.Height
			if pw < 380 || pw > 900 {
				pw = 480
			}
			if ph < 420 || ph > 860 {
				ph = 640
			}
			return &mygo.WindowOptions{
				Title:       "登录授权 - WinIslandPlus",
				Width:       pw,
				Height:      ph,
				AlwaysOnTop: mw.alwaysOnTop,
				Page: mygo.PageOptions{
					Untrusted: true,
					DevTools:  mygo.DevToolsDisabled,
					Session:   mw.mgr.session,
				},
			}
		}
		// Regular target="_blank" links stay inside this mini-window (dispatched async to avoid WebView2 COM re-entrancy).
		if req.UserInitiated {
			go func(u string) {
				_ = p.LoadURL(u)
			}(req.URL)
		}
		return nil
	})
	p.OnRenderProcessGone(func(reason string) {
		mw.showToast("页面进程已重启")
		go p.Reload()
	})
}

func (mw *miniWin) applyEffectiveUA(reload bool) {
	if mw.webView == nil || mw.webView.IsDestroyed() {
		return
	}
	p := mw.webView.Page()
	if p == nil {
		return
	}
	wantMobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	if wantMobile {
		if mw.desktopUA == "" {
			if cur := p.UserAgent(); cur != "" && cur != miniMobileUserAgent {
				mw.desktopUA = cur
			}
		}
		p.SetUserAgent(miniMobileUserAgent)
	} else {
		p.SetUserAgent(mw.desktopUA)
	}
	if reload {
		p.Reload()
	}
}

func (mw *miniWin) toggleAlwaysOnTop() {
	mw.alwaysOnTop = !mw.alwaysOnTop
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.SetAlwaysOnTop(mw.alwaysOnTop)
		mw.win.Invalidate()
	}
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

func (mw *miniWin) cycleUAMode() {
	oldMobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	nextIdx := 0
	for i, m := range miniUAModes {
		if m == mw.uaMode {
			nextIdx = (i + 1) % len(miniUAModes)
			break
		}
	}
	mw.uaMode = miniUAModes[nextIdx]
	newMobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	mw.applyEffectiveUA(newMobile != oldMobile)
	mw.forceApplyZoom()
	mw.showToast("视图模式: " + mw.uaMode)
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Invalidate()
	}
}

func (mw *miniWin) openInDefaultBrowser() {
	u := mw.url
	if mw.webView != nil && !mw.webView.IsDestroyed() && mw.webView.Page() != nil {
		if cur := mw.webView.Page().URL(); cur != "" {
			u = cur
		}
	}
	if strings.TrimSpace(u) == "" {
		return
	}
	go func() {
		_ = mygo.Shell.OpenExternal(u)
	}()
	mw.showToast("已在默认浏览器打开")
}

func (mw *miniWin) navigateFromDraft() {
	engine := miniSearchEngines[0]
	var custom []miniSearchEngine
	if mw.mgr != nil && mw.mgr.app != nil {
		engine = mw.mgr.app.cfg.MiniWinSearchEngine
		custom = mw.mgr.app.cfg.MiniWinCustomEngines
	}
	if mw.isNewTab && mw.ntpEngine != "" {
		engine = mw.ntpEngine
	}
	target := normalizeMiniURLWithEngines(mw.urlDraft, engine, custom)
	mw.navigateToURL(target, false)
}

func (mw *miniWin) rememberSize(ratioID string, w, h int) {
	if mw == nil || mw.mgr == nil || mw.mgr.app == nil {
		return
	}
	u := mw.url
	if mw.webView != nil && !mw.webView.IsDestroyed() && mw.webView.Page() != nil {
		if cur := strings.TrimSpace(mw.webView.Page().URL()); cur != "" {
			u = cur
		}
	}
	mw.mgr.rememberSiteSize(u, ratioID, w, h)
}

func (mw *miniWin) rememberCurrentSize() {
	if mw == nil {
		return
	}
	r := mw.card
	if mw.compact && mw.preCompactCard.W >= miniMinContentW && mw.preCompactCard.H >= miniMinContentH {
		r = mw.preCompactCard
	}
	mw.rememberSize(mw.ratioID, r.W, r.H)
}

func (m *miniWinManager) rememberSiteSize(rawURL, ratioID string, w, h int) {
	if m == nil || m.app == nil || w < miniMinContentW || h < miniMinContentH {
		return
	}
	key := miniSiteSizeKey(rawURL)
	if key == "" {
		return
	}
	entry := miniWinSiteSize{
		RatioID: miniRatioPresetByID(ratioID).ID,
		W:       w,
		H:       h,
	}
	apply := func() {
		if m.app.cfg.MiniWinSiteSizes == nil {
			m.app.cfg.MiniWinSiteSizes = map[string]miniWinSiteSize{}
		}
		if prev, ok := m.app.cfg.MiniWinSiteSizes[key]; ok && prev == entry {
			return
		}
		m.app.cfg.MiniWinSiteSizes[key] = entry
		if m.app.draft != nil {
			if m.app.draft.cfg.MiniWinSiteSizes == nil {
				m.app.draft.cfg.MiniWinSiteSizes = map[string]miniWinSiteSize{}
			}
			m.app.draft.cfg.MiniWinSiteSizes[key] = entry
		}
		m.app.saveMiniWinQuickSitesAsync()
	}
	if m.app.win != nil && !m.app.win.IsDestroyed() {
		m.app.win.Update(apply)
	} else {
		apply()
	}
}

func (mw *miniWin) destroyImmediate() {
	mw.rememberCurrentSize()
	mw.stopBoundsAnim()
	mw.cancelCornerResize()
	mw.stopDragWatch()
	mw.stopCompactWatch()
	if mw.webView != nil && !mw.webView.IsDestroyed() {
		mw.webView.Destroy()
	}
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Destroy()
	}
}

// --- Handle Drag, Compact Drag/Expand & Corner Long-Press Tracking ---

func (mw *miniWin) stopCompactWatch() {
	if mw.compactWatchStop != nil {
		mw.compactWatchStop()
		mw.compactWatchStop = nil
	}
	mw.compactPressed = false
	mw.compactDragging = false
}

func (mw *miniWin) beginCompactPress() {
	if !mw.compact || mw.compactPressed || mw.closing {
		return
	}
	mw.stopBoundsAnim()
	cur := mygo.Screen.CursorScreenPoint()
	mw.compactPressed = true
	mw.compactDragging = false
	mw.dragStartCur = cur
	mw.dragStartCard = mw.card
	mw.dragPrevCur = cur
	mw.dragPrevAt = time.Now()
	mw.dragVelX, mw.dragVelY = 0, 0

	ctx, cancel := context.WithCancel(context.Background())
	mw.compactWatchStop = cancel
	go func() {
		ticker := time.NewTicker(12 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mw.win == nil || mw.win.IsDestroyed() {
					return
				}
				held := leftMouseDown()
				cur := mygo.Screen.CursorScreenPoint()
				mw.win.Update(func() {
					if ctx.Err() != nil || !mw.compactPressed {
						return
					}
					if !held {
						wasDragging := mw.compactDragging
						vx, vy := mw.dragVelX, mw.dragVelY
						mw.stopCompactWatch()
						if wasDragging {
							mw.settleAfterDrag(vx, vy)
						} else {
							// Clean click on compact mini-window expands it smoothly back to full size.
							mw.expandFromCompactMode()
						}
						mw.win.Invalidate()
						return
					}
					dx := cur.X - mw.dragStartCur.X
					dy := cur.Y - mw.dragStartCur.Y
					if !mw.compactDragging && math.Hypot(float64(dx), float64(dy)) >= miniDragThreshold {
						mw.compactDragging = true
					}
					if mw.compactDragging {
						now := time.Now()
						if dt := now.Sub(mw.dragPrevAt).Seconds(); dt > 0.002 {
							instVX := float64(cur.X-mw.dragPrevCur.X) / dt
							instVY := float64(cur.Y-mw.dragPrevCur.Y) / dt
							mw.dragVelX = mw.dragVelX*0.55 + instVX*0.45
							mw.dragVelY = mw.dragVelY*0.55 + instVY*0.45
							mw.dragPrevCur = cur
							mw.dragPrevAt = now
						}
						next := miniRect{
							X: mw.dragStartCard.X + dx,
							Y: mw.dragStartCard.Y + dy,
							W: mw.dragStartCard.W,
							H: mw.dragStartCard.H,
						}
						mw.applyCardBounds(next)
						mw.win.Invalidate()
					}
				})
			}
		}
	}()
}

func (mw *miniWin) stopDragWatch() {
	if mw.dragWatchStop != nil {
		mw.dragWatchStop()
		mw.dragWatchStop = nil
	}
	mw.handlePressed = false
	mw.dragging = false
}

func (mw *miniWin) beginHandlePress() {
	if mw.handlePressed || mw.cornerResizing {
		return
	}
	mw.stopBoundsAnim()
	cur := mygo.Screen.CursorScreenPoint()
	mw.handlePressed = true
	mw.dragging = false
	mw.dragStartCur = cur
	mw.dragStartCard = mw.card
	mw.dragPrevCur = cur
	mw.dragPrevAt = time.Now()
	mw.dragVelX, mw.dragVelY = 0, 0

	ctx, cancel := context.WithCancel(context.Background())
	mw.dragWatchStop = cancel
	go func() {
		ticker := time.NewTicker(12 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mw.win == nil || mw.win.IsDestroyed() {
					return
				}
				held := leftMouseDown()
				cur := mygo.Screen.CursorScreenPoint()
				mw.win.Update(func() {
					if ctx.Err() != nil || !mw.handlePressed {
						return
					}
					if !held {
						wasDragging := mw.dragging
						vx, vy := mw.dragVelX, mw.dragVelY
						mw.stopDragWatch()
						if wasDragging {
							mw.settleAfterDrag(vx, vy)
						} else {
							// Clean click on handle toggles the Handle Control Card!
							mw.cardOpen = !mw.cardOpen
							if mw.cardOpen {
								mw.urlDraft = mw.url
								if mw.webView != nil && !mw.webView.IsDestroyed() && mw.webView.Page() != nil {
									if u := mw.webView.Page().URL(); u != "" {
										mw.url = u
										mw.urlDraft = u
									}
								}
							}
						}
						mw.win.Invalidate()
						return
					}
					dx := cur.X - mw.dragStartCur.X
					dy := cur.Y - mw.dragStartCur.Y
					if !mw.dragging && math.Hypot(float64(dx), float64(dy)) >= miniDragThreshold {
						mw.dragging = true
						mw.cardOpen = false
					}
					if mw.dragging {
						now := time.Now()
						if dt := now.Sub(mw.dragPrevAt).Seconds(); dt > 0.002 {
							instVX := float64(cur.X-mw.dragPrevCur.X) / dt
							instVY := float64(cur.Y-mw.dragPrevCur.Y) / dt
							// Exponential smoothing for buttery flick velocity.
							mw.dragVelX = mw.dragVelX*0.55 + instVX*0.45
							mw.dragVelY = mw.dragVelY*0.55 + instVY*0.45
							mw.dragPrevCur = cur
							mw.dragPrevAt = now
						}
						next := miniRect{
							X: mw.dragStartCard.X + dx,
							Y: mw.dragStartCard.Y + dy,
							W: mw.dragStartCard.W,
							H: mw.dragStartCard.H,
						}
						mw.applyCardBounds(next)
						mw.win.Invalidate()
					}
				})
			}
		}
	}()
}

func (mw *miniWin) cancelCornerResize() {
	if mw.cornerWatchStop != nil {
		mw.cornerWatchStop()
		mw.cornerWatchStop = nil
	}
	mw.cornerPending = cornerNone
	mw.cornerResizing = false
	mw.cornerActive = cornerNone
	mw.cornerRubberBand = false
	mw.cornerSnapCompact = false
}

func (mw *miniWin) beginCornerPress(c miniCorner) {
	if c == cornerNone || mw.compact || mw.cornerPending != cornerNone || mw.cornerResizing || mw.dragging {
		return
	}
	mw.stopBoundsAnim()
	mw.cardOpen = false
	mw.cornerPending = c
	mw.cornerPressAt = time.Now()
	mw.cornerStartCur = mygo.Screen.CursorScreenPoint()
	mw.cornerResizing = false
	mw.cornerActive = cornerNone
	mw.cornerRubberBand = false
	mw.cornerSnapCompact = false

	ctx, cancel := context.WithCancel(context.Background())
	mw.cornerWatchStop = cancel
	go func() {
		ticker := time.NewTicker(14 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mw.win == nil || mw.win.IsDestroyed() {
					return
				}
				held := leftMouseDown()
				cur := mygo.Screen.CursorScreenPoint()
				mw.win.Update(func() {
					if ctx.Err() != nil {
						return
					}
					if !held {
						wasResizing := mw.cornerResizing
						wasSnapped := mw.cornerSnapCompact
						wasRubber := mw.cornerRubberBand
						activeCorner := mw.cornerActive
						anchorX, anchorY := mw.cornerAnchorX, mw.cornerAnchorY
						lockedRatio := mw.cornerLockedRatio
						startCard := mw.cornerStartCard
						snapTarget := mw.cornerSnapTarget
						mw.cancelCornerResize()
						if wasResizing && wasSnapped {
							// Auto-snap into compact mode while remembering pre-resize size for expansion!
							mw.preCompactCard = startCard
							mw.enterCompactMode(true, &snapTarget)
							return
						}
						if wasResizing {
							if mw.isNewTab {
								mw.ntpUserResized = true
							}
							if wasRubber {
								// Gently rebound from rubber-band compression back to clean minimum size.
								wa := displayWorkAreaForCard(mw.card)
								minTarget := solveCornerResize(activeCorner, anchorX, anchorY, anchorX, anchorY, lockedRatio, wa)
								if minTarget.W > 0 && minTarget.H > 0 {
									mw.sizeTier = closestMiniSizeTier(mw.ratioID, minTarget.W)
									mw.savedCard = minTarget
									mw.rememberSize(mw.ratioID, minTarget.W, minTarget.H)
									mw.animateToCard(minTarget, springSnap, false, 0, 0, func() {
										mw.forceApplyZoom()
									})
								}
							} else {
								mw.sizeTier = closestMiniSizeTier(mw.ratioID, mw.card.W)
								mw.savedCard = mw.card
								mw.rememberSize(mw.ratioID, mw.card.W, mw.card.H)
								mw.forceApplyZoom()
							}
							if mw.mgr != nil {
								mw.mgr.notifyIsland()
							}
						}
						mw.win.Invalidate()
						return
					}
					if !mw.cornerResizing {
						// Cancel pending long-press if user moved away before 260ms hold completed.
						if math.Hypot(float64(cur.X-mw.cornerStartCur.X), float64(cur.Y-mw.cornerStartCur.Y)) > 14 {
							mw.cancelCornerResize()
							mw.win.Invalidate()
							return
						}
						if time.Since(mw.cornerPressAt) >= time.Duration(miniCornerLongMs)*time.Millisecond {
							mw.cornerResizing = true
							mw.cornerActive = mw.cornerPending
							mw.cornerStartCard = mw.card
							mw.cornerAnchorX, mw.cornerAnchorY = cornerAnchor(mw.card, mw.cornerActive)
							mw.cornerLockedRatio = miniRatioPresetByID(mw.ratioID).ratio()
							mw.win.Invalidate()
						} else {
							mw.win.Invalidate() // drive corner progress arc animation
						}
						return
					}
					wa := displayWorkAreaForCard(mw.card)
					next, rubberBand, snapCompact := solveCornerResizeWithCompact(
						mw.cornerActive,
						mw.cornerAnchorX, mw.cornerAnchorY,
						float64(cur.X), float64(cur.Y),
						mw.ratioID,
						wa,
						mw.cornerSnapCompact,
					)
					if next.W <= 0 || next.H <= 0 {
						return
					}
					if snapCompact != mw.cornerSnapCompact {
						mw.cornerSnapCompact = snapCompact
						mw.cornerRubberBand = rubberBand
						if snapCompact {
							// Magnetic detent: spring smoothly down to the compact preview size!
							mw.cornerSnapTarget = next
							mw.syncAdaptiveZoomForWidth(next.W)
							mw.animateToCard(next, springSnap, false, 0, 0, nil)
						} else {
							// Dragged back out past hysteresis threshold: seamlessly resume live resize.
							mw.stopBoundsAnim()
							mw.applyCardBounds(next)
							mw.syncAdaptiveZoomForWidth(next.W)
						}
						mw.win.Invalidate()
						return
					}
					mw.cornerRubberBand = rubberBand
					if !snapCompact {
						mw.applyCardBounds(next)
						mw.syncAdaptiveZoomForWidth(next.W)
						mw.win.Invalidate()
					}
				})
			}
		}
	}()
}

func leftMouseDown() bool {
	l, _, _ := getAsyncKeyState.Call(0x01)
	return (l & 0x8000) != 0
}

// --- Native UI Rendering (DirectComposition Frame + Overlays) ---

func (mw *miniWin) render(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	dark := c.Theme().Dark
	if c.Shortcut(0, ui.KeyEscape) {
		if mw.cardOpen {
			mw.cardOpen = false
			mw.win.Invalidate()
		} else if mw.ntpEngineOpen {
			mw.ntpEngineOpen = false
			mw.win.Invalidate()
		}
	}

	root := ui.Box(c).Fill()

	// Entrance / Minimize / Close smooth GPU scale & opacity choreography.
	targetScale := float32(1.0)
	targetOpacity := float32(1.0)
	switch mw.visState {
	case miniVisEntering:
		targetScale = 0.88
		targetOpacity = 0.0
	case miniVisHiding:
		targetScale = 0.82
		targetOpacity = 0.0
	case miniVisClosing:
		targetScale = 0.88
		targetOpacity = 0.0
	}
	visAnim := ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.14}}
	if mw.visState == miniVisHiding || mw.visState == miniVisClosing {
		visAnim = ui.Animation{Duration: 185 * time.Millisecond, Ease: ui.EaseOut}
	}
	visScale := root.AnimateTo("visScale", targetScale, visAnim)
	visAlpha := root.AnimateTo("visAlpha", targetOpacity, visAnim)
	if mw.visState == miniVisEntering {
		mw.visState = miniVisShown
		c.Invalidate()
	}

	// Control card spring progress (0 = closed, 1 = open).
	cardTarget := float32(0)
	if mw.cardOpen {
		cardTarget = 1
	}
	cardAnim := root.AnimateTo("ctrlCard", cardTarget, ui.Animation{
		Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.16},
	})

	// Resize HUD spring progress.
	hudTarget := float32(0)
	if mw.cornerResizing {
		hudTarget = 1
	}
	hudAnim := root.AnimateTo("resizeHud", hudTarget, ui.Snappy)

	// Compact (Android-style tiny floating window) spring animations.
	compactTarget := float32(0)
	handleTarget := float32(1)
	if mw.compact {
		compactTarget = 1
		handleTarget = 0
	}
	compactAnim := root.AnimateTo("compactMode", compactTarget, ui.Animation{
		Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.14},
	})
	handleVis := root.AnimateTo("handleVis", handleTarget, ui.Animation{
		Duration: 180 * time.Millisecond,
		Ease:     ui.EaseOut,
	})

	// Compact hover micro-expand (GPU transform inside shadow padding, zero WebView reflow).
	compactScaleTarget := float32(1.0)
	compactHintTarget := float32(0.0)
	if mw.compact {
		if mw.compactDragging {
			compactScaleTarget = 1.04
			compactHintTarget = 0.0
		} else if mw.compactPressed {
			compactScaleTarget = 1.03
			compactHintTarget = 0.85
		} else if mw.compactHovered {
			compactScaleTarget = 1.07
			compactHintTarget = 1.0
		}
	}
	compactScale := root.AnimateTo("compactScale", compactScaleTarget, ui.Animation{
		Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.24},
	})
	compactHint := root.AnimateTo("compactHint", compactHintTarget, ui.Animation{
		Spring: ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 0.14},
	})

	accent := ui.Hex("#f4f4f6")
	if !dark {
		accent = ui.Hex("#18181b")
	}

	// Subtle pulse glow when focused from the island.
	pulseMix := float32(0)
	if !mw.pulseAt.IsZero() {
		elapsed := time.Since(mw.pulseAt).Seconds()
		if elapsed < 0.52 {
			pulseMix = float32(math.Sin(elapsed / 0.52 * math.Pi))
			c.After(16 * time.Millisecond)
		} else {
			mw.pulseAt = time.Time{}
		}
	}
	if mw.loading || !mw.toastUntil.IsZero() && time.Now().Before(mw.toastUntil) {
		c.After(16 * time.Millisecond)
	}

	// Main rounded card shell positioned cleanly below the external floating handle gutter.
	cardW := float32(mw.card.W)
	cardH := float32(mw.card.H)
	cardRadius := float32(miniCornerRadius)*(1-compactAnim) + float32(miniCompactRadius)*compactAnim
	cardBg := ui.Hex("#141418")
	if !dark {
		cardBg = ui.Hex("#ffffff")
	}

	shadowAlpha := float32(0.38)
	shadowBlur := float32(16)
	shadowY := float32(5)
	if mw.compact {
		shadowAlpha = 0.34 + 0.12*compactHint
		shadowBlur = 13 + 5*compactHint
		shadowY = 4 + 3*compactHint
		if mw.compactDragging {
			shadowAlpha = 0.46
			shadowBlur = 18
			shadowY = 7
		}
	} else if mw.dragging || mw.cornerResizing {
		shadowAlpha = 0.48
		shadowBlur = 22
		shadowY = 8
	} else if !c.WindowActive() {
		shadowAlpha = 0.24
		shadowBlur = 12
		shadowY = 3
	}

	totalScale := visScale * compactScale

	root.Children(func() {
		// 1. External floating handle capsule centered OUTSIDE above the top edge of the card.
		// Smoothly fades out and becomes non-interactive in compact mode.
		if !mw.compact || handleVis > 0.01 {
			handleW := float32(miniHandleHitW)
			handleH := float32(miniHandleHitH)
			handleX := float32(miniShadowPad) + (cardW-handleW)/2
			handleY := float32(miniTopGutter-miniHandleHitH) - 4 + 6*(1-handleVis)
			hdr := ui.Box(c).Absolute().
				Left(handleX).Top(handleY).Size(handleW, handleH).
				Opacity(visAlpha * handleVis)
			if mw.compact {
				hdr.PassThrough()
			} else {
				hdr.Cursor(ui.CursorGrab)
				if mw.dragging {
					hdr.Cursor(ui.CursorGrabbing)
				}
				if hdr.Pressed() && !mw.handlePressed {
					mw.beginHandlePress()
				}
			}
			hdrHot := float32(0)
			if !mw.compact && (hdr.Hovered() || mw.handlePressed || mw.cardOpen) {
				hdrHot = 1
			}
			pillAnim := hdr.AnimateTo("pillHot", hdrHot, ui.Snappy)
			hdr.Draw(func(p *ui.Painter, r ui.Rect) {
				// Single minimalist borderless floating grabber pill above the window.
				bw := 44 + 16*pillAnim
				bh := 5.0 + 1.5*pillAnim
				bx := r.X + (r.W-bw)/2
				by := r.Y + (r.H-bh)/2 + 2
				barR := rect(bx, by, bw, bh)
				p.Shadow(barR, bh/2, 0, 1.5, 6, 0, ui.RGBA(0, 0, 0, 0.28+0.12*pillAnim))
				barCol := ui.RGBA(235, 236, 244, 0.46+0.40*pillAnim)
				if !dark {
					barCol = ui.RGBA(28, 28, 34, 0.36+0.36*pillAnim)
				}
				if mw.cardOpen {
					barCol = accent.Alpha(0.94)
				}
				p.Fill(barR, barCol, bh/2)
				if mw.loading {
					el := time.Since(mw.loadStart).Seconds()
					frac := float32(1 - math.Exp(-el*1.8))
					if frac < 0.15 {
						frac = 0.15
					}
					if frac > 0.92 {
						frac = 0.92
					}
					p.Fill(rect(bx, by, bw*frac, bh), accent.Alpha(0.95), bh/2)
				}
			})
		}

		// 2. Completely borderless rounded webpage card (no top bar, no border, no green dot).
		shell := ui.Box(c).Absolute().
			Left(miniShadowPad).Top(miniTopGutter).
			Size(cardW, cardH).
			Radius(cardRadius).
			Scale(totalScale, totalScale).
			Opacity(visAlpha).
			Shadow(0, shadowY, shadowBlur, 0, ui.RGBA(0, 0, 0, shadowAlpha))

		shell.Children(func() {
			inner := ui.Box(c).Fill().Radius(cardRadius).Clip().Background(cardBg)
			switch {
			case mw.cornerResizing:
				bAlpha := float32(0.85)
				if mw.cornerSnapCompact {
					bAlpha = 0.96
				}
				inner.Border(1.5, accent.Alpha(bAlpha))
			case pulseMix > 0.01:
				inner.Border(1.5, accent.Alpha(pulseMix*0.85))
			case compactAnim > 0.01:
				rimAlpha := 0.16*compactAnim + 0.32*compactHint
				inner.Border(1.2, accent.Alpha(rimAlpha))
			}
			inner.Children(func() {
				if mw.isNewTab {
					mw.renderNewTabPage(c, cardW, cardH, dark, accent)
				} else if mw.webView != nil && !mw.webView.IsDestroyed() {
					ui.WebView(c, mw.webView).Fill().Radius(cardRadius)
				} else {
					ui.Box(c).Fill().Background(cardBg)
				}
			})

			// 2b. Compact mode interaction shield + hover micro-expand hint + click-to-expand / free drag.
			if mw.compact || compactHint > 0.01 {
				cover := ui.Box(c).Absolute().Fill().Radius(cardRadius)
				if !mw.compact {
					cover.PassThrough()
				} else {
					if mw.compactDragging {
						cover.Cursor(ui.CursorGrabbing)
					} else {
						cover.Cursor(ui.CursorPointer)
					}
					hov := cover.Hovered()
					if hov != mw.compactHovered {
						mw.compactHovered = hov
						c.Invalidate()
					}
					if cover.Pressed() && !mw.compactPressed {
						mw.beginCompactPress()
					}
				}
				cover.Draw(func(p *ui.Painter, bounds ui.Rect) {
					if compactHint > 0.01 {
						// Gentle frosted scrim + centered expand-arrows badge signaling click to expand.
						p.Fill(bounds, ui.RGBA(0, 0, 0, 0.16*compactHint), cardRadius)
						badgeSize := float32(34)
						bx := bounds.X + (bounds.W-badgeSize)/2
						by := bounds.Y + (bounds.H-badgeSize)/2
						sc := 0.76 + 0.24*compactHint
						p.Transform(ui.Scaling(sc, sc), bx+badgeSize/2, by+badgeSize/2, func() {
							br := rect(bx, by, badgeSize, badgeSize)
							p.Shadow(br, badgeSize/2, 0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.32*compactHint))
							badgeBg := ui.RGBA(20, 20, 24, 0.86*compactHint)
							badgeStroke := ui.RGBA(255, 255, 255, 0.24*compactHint)
							iconCol := ui.RGBA(248, 248, 252, 0.96*compactHint)
							if !dark {
								badgeBg = ui.RGBA(252, 252, 254, 0.90*compactHint)
								badgeStroke = ui.RGBA(0, 0, 0, 0.14*compactHint)
								iconCol = ui.RGBA(24, 24, 27, 0.94*compactHint)
							}
							p.Fill(br, badgeBg, badgeSize/2)
							p.Stroke(br, badgeStroke, badgeSize/2, 1)
							drawMiniIconExpand(p, bx+badgeSize/2, by+badgeSize/2, iconCol, compactHint)
						})
					}
				})
			}

			// 3. Four-corner long-press resize hit zones & smooth arc progress overlay (disabled in compact mode).
			if !mw.compact {
				mw.renderCornerOverlays(c, cardW, cardH, accent, hudAnim)
			}

			// 4. Floating Handle Control Card overlay (rendered directly over WebView2 with spring animation).
			if !mw.compact && (mw.cardOpen || cardAnim > 0.01) {
				mw.renderControlCardOverlay(c, cardW, cardH, cardAnim, dark, accent)
			}

			// 5. Non-intrusive bottom toast banner (downloads, UA switch, browser opened, etc.).
			if mw.toastMsg != "" && time.Now().Before(mw.toastUntil) {
				rem := time.Until(mw.toastUntil).Seconds()
				ta := float32(1.0)
				if rem < 0.35 {
					ta = clamp32(float32(rem/0.35), 0, 1)
				}
				ui.Row(c).Absolute().Left(16).Right(16).Bottom(14).Justify(ui.Center).PassThrough().Children(func() {
					ui.Row(c).Padding(6, 12).Radius(14).Background(ui.RGBA(18, 18, 22, 0.88*ta)).
						Border(1, ui.RGBA(255, 255, 255, 0.14*ta)).Children(func() {
						ui.Text(c, mw.toastMsg).FontSize(11.5).TextColor(ui.RGBA(250, 250, 252, ta))
					})
				})
			}
		})
	})
}

func (mw *miniWin) renderCornerOverlays(c *ui.Context, cardW, cardH float32, accent ui.Color, hudAnim float32) {
	type cornerSpec struct {
		id     miniCorner
		left   float32
		top    float32
		cx, cy float32
		start  float32 // arc start angle in degrees
		cursor ui.Cursor
	}
	const s = float32(miniCornerHitSize)
	const r = float32(miniCornerRadius)
	corners := []cornerSpec{
		{cornerTL, 0, 0, r, r, 180, ui.CursorResizeNWSE},
		{cornerTR, cardW - s, 0, cardW - r, r, 270, ui.CursorResizeNESW},
		{cornerBL, 0, cardH - s, r, cardH - r, 90, ui.CursorResizeNESW},
		{cornerBR, cardW - s, cardH - s, cardW - r, cardH - r, 0, ui.CursorResizeNWSE},
	}

	hoveredCorner := cornerNone
	for _, cs := range corners {
		box := ui.Box(c.Key(cs.id)).Absolute().Left(cs.left).Top(cs.top).Size(s, s).Cursor(cs.cursor)
		if box.Hovered() {
			hoveredCorner = cs.id
		}
		if box.Pressed() && mw.cornerPending == cornerNone && !mw.cornerResizing && !mw.cardOpen {
			mw.beginCornerPress(cs.id)
		}
	}

	// Paint corner glow arcs, long-press 260ms radial progress arc, and live size HUD.
	showArcs := hoveredCorner != cornerNone || mw.cornerPending != cornerNone || mw.cornerResizing || hudAnim > 0.01
	if !showArcs {
		return
	}
	overlay := ui.Box(c).Absolute().Fill().PassThrough()
	overlay.Draw(func(p *ui.Painter, bounds ui.Rect) {
		for _, cs := range corners {
			cx, cy := bounds.X+cs.cx, bounds.Y+cs.cy
			arcR := r - 2.0
			switch {
			case mw.cornerResizing:
				col := accent.Alpha(0.45 * hudAnim)
				w := float32(2.6)
				if mw.cornerActive == cs.id {
					col = accent.Alpha(0.95 * hudAnim)
					w = 3.6
				}
				strokeArc(p, cx, cy, arcR, cs.start+4, 82, w, col)
			case mw.cornerPending == cs.id:
				frac := clamp32(float32(time.Since(mw.cornerPressAt).Milliseconds())/float32(miniCornerLongMs), 0, 1)
				strokeArc(p, cx, cy, arcR, cs.start+4, 82, 2.2, accent.Alpha(0.22))
				strokeArc(p, cx, cy, arcR, cs.start+4, 82*frac, 3.4, accent.Alpha(0.92))
			case hoveredCorner == cs.id && !mw.cardOpen:
				strokeArc(p, cx, cy, arcR, cs.start+10, 70, 2.2, accent.Alpha(0.42))
			}
		}

		// Floating centered live dimension, rubber-band, or compact auto-snap HUD during corner resize.
		if hudAnim > 0.02 {
			cw := mw.card.W
			ch := max(1, mw.card.H-miniHeaderH)
			txt := fmt.Sprintf("%d × %d  ·  %s", cw, ch, mw.ratioID)
			fontSize := float32(12.5)
			if mw.cornerSnapCompact {
				if bounds.W < 155 {
					txt = "松手进入迷你"
				} else {
					txt = "迷你小窗 · 松手完成"
				}
				fontSize = 11.5
			} else if mw.cornerRubberBand {
				if bounds.W < 175 {
					txt = "继续缩小吸附"
				} else {
					txt = "继续缩小进入迷你小窗"
				}
				fontSize = 11.5
			}
			tw := measure(p, txt, fontSize)
			hw := min(bounds.W-16, tw+24)
			if hw < 72 {
				hw = max(48, bounds.W-12)
			}
			hh := float32(29)
			hx := bounds.X + (bounds.W-hw)/2
			hy := bounds.Y + (bounds.H-hh)/2
			sc := 0.86 + 0.14*hudAnim
			p.Transform(ui.Scaling(sc, sc), hx+hw/2, hy+hh/2, func() {
				hudR := rect(hx, hy, hw, hh)
				p.Shadow(hudR, 14.5, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.35*hudAnim))
				p.Fill(hudR, ui.RGBA(16, 16, 20, 0.90*hudAnim), 14.5)
				strokeAlpha := float32(0.55)
				if mw.cornerSnapCompact {
					strokeAlpha = 0.88
				}
				p.Stroke(hudR, accent.Alpha(strokeAlpha*hudAnim), 14.5, 1)
				p.Clip(hudR, 14.5, func() {
					tx := hx + (hw-tw)/2
					if tx < hx+8 {
						tx = hx + 8
					}
					p.Text(tx, hy+7, txt, fontSize, ui.RGBA(250, 250, 252, hudAnim))
				})
			})
		}
	})
}

// --- Bold, Refined, Animated Vector Icons for Control Card ---

func drawMiniIconBack(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	dx := -2.0 * anim
	var path ui.Path
	path.MoveTo(cx+2.2+dx, cy-4.8).LineTo(cx-2.6+dx, cy).LineTo(cx+2.2+dx, cy+4.8)
	path.Cap(ui.RoundCap)
	p.StrokePath(&path, 2.15, col)
}

func drawMiniIconForward(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	dx := 2.0 * anim
	var path ui.Path
	path.MoveTo(cx-2.2+dx, cy-4.8).LineTo(cx+2.6+dx, cy).LineTo(cx-2.2+dx, cy+4.8)
	path.Cap(ui.RoundCap)
	p.StrokePath(&path, 2.15, col)
}

func drawMiniIconReload(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	rot := 75 * anim
	p.Transform(ui.Rotation(rot), cx, cy, func() {
		strokeArc(p, cx, cy, 4.9, -46, 282, 2.0, col)
		var head ui.Path
		head.MoveTo(cx+1.6, cy-5.8).LineTo(cx+5.5, cy-4.5).LineTo(cx+3.6, cy-1.0).Close()
		p.FillPath(&head, col)
	})
}

func drawMiniIconClose(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	sc := 1.0 + 0.06*anim
	p.Transform(ui.Rotation(90*anim).Then(ui.Scaling(sc, sc)), cx, cy, func() {
		var a, b ui.Path
		a.MoveTo(cx-4.1, cy-4.1).LineTo(cx+4.1, cy+4.1)
		a.Cap(ui.RoundCap)
		b.MoveTo(cx+4.1, cy-4.1).LineTo(cx-4.1, cy+4.1)
		b.Cap(ui.RoundCap)
		p.StrokePath(&a, 2.1, col)
		p.StrokePath(&b, 2.1, col)
	})
}

func drawMiniIconPin(p *ui.Painter, cx, cy float32, col ui.Color, pinned bool, anim, pinAnim float32) {
	angle := 42 - 14*pinAnim - 6*anim
	dy := 0.9*pinAnim - 0.5*anim
	p.Transform(ui.Rotation(angle), cx, cy+dy, func() {
		// Top flat cap bar + sculpted tapered pin body + bold needle.
		var capBar ui.Path
		capBar.MoveTo(cx-3.1, cy+dy-5.5).LineTo(cx+3.1, cy+dy-5.5)
		capBar.Cap(ui.RoundCap)
		p.StrokePath(&capBar, 1.9, col)

		var body ui.Path
		body.MoveTo(cx-2.4, cy+dy-5.2).
			LineTo(cx+2.4, cy+dy-5.2).
			LineTo(cx+2.1, cy+dy-1.2).
			LineTo(cx+4.1, cy+dy+1.1).
			LineTo(cx-4.1, cy+dy+1.1).
			LineTo(cx-2.1, cy+dy-1.2).
			Close()
		if pinned {
			p.FillPath(&body, col)
		} else {
			body.Cap(ui.RoundCap)
			p.StrokePath(&body, 1.85, col)
		}
		var needle ui.Path
		needle.MoveTo(cx, cy+dy+1.4).LineTo(cx, cy+dy+6.0)
		needle.Cap(ui.RoundCap)
		p.StrokePath(&needle, 2.0, col)
	})
}

func drawMiniIconExternal(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	// Bold rounded frame with open top-right corner.
	var box ui.Path
	box.MoveTo(cx-0.6, cy-4.8).
		LineTo(cx-3.6, cy-4.8).
		LineTo(cx-4.9, cy-3.5).
		LineTo(cx-4.9, cy+3.6).
		LineTo(cx-3.6, cy+4.9).
		LineTo(cx+3.5, cy+4.9).
		LineTo(cx+4.8, cy+3.6).
		LineTo(cx+4.8, cy+0.6)
	box.Cap(ui.RoundCap)
	p.StrokePath(&box, 1.9, col.Alpha(0.84))

	// Bold diagonal exit arrow sliding smoothly outward on hover.
	d := 1.5 * anim
	var shaft ui.Path
	shaft.MoveTo(cx-0.8+d*0.5, cy+0.8-d*0.5).LineTo(cx+4.8+d, cy-4.8-d)
	shaft.Cap(ui.RoundCap)
	p.StrokePath(&shaft, 2.05, col)

	var head ui.Path
	head.MoveTo(cx+1.2+d, cy-4.8-d).LineTo(cx+4.8+d, cy-4.8-d).LineTo(cx+4.8+d, cy-1.2-d)
	head.Cap(ui.RoundCap)
	p.StrokePath(&head, 2.05, col)
}

func drawMiniIconMinimize(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	// Bold Dynamic Island top capsule + upward chevron gliding cleanly toward it on hover.
	capW := 11.4 + 1.4*anim
	p.Fill(rect(cx-capW/2, cy-5.2, capW, 2.7), col.Alpha(0.95), 1.35)
	dy := -1.8 * anim
	var chev ui.Path
	chev.MoveTo(cx-3.9, cy+3.6+dy).LineTo(cx, cy-0.3+dy).LineTo(cx+3.9, cy+3.6+dy)
	chev.Cap(ui.RoundCap)
	p.StrokePath(&chev, 2.1, col)
}

// drawMiniIconCompact draws a bold, animated Android PiP / miniaturized floating-window icon.
func drawMiniIconCompact(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	outer := rect(cx-6.1, cy-5.0, 12.2, 10.0)
	p.Stroke(outer, col.Alpha(0.80), 2.7, 1.85)
	// Solid miniature window block in bottom-right corner with gentle hover scale.
	sc := 1.0 + 0.10*anim
	bx, by, bw, bh := cx-0.2, cy-0.3, float32(4.7), float32(3.9)
	p.Transform(ui.Scaling(sc, sc), bx+bw/2, by+bh/2, func() {
		p.Fill(rect(bx, by, bw, bh), col, 1.35)
	})
	// Bold inward diagonal arrow gliding smoothly toward the miniature block.
	d := 1.2 * anim
	var shaft ui.Path
	shaft.MoveTo(cx-3.8+d*0.5, cy-2.8+d*0.4).LineTo(cx-1.3+d, cy-0.8+d*0.8)
	shaft.Cap(ui.RoundCap)
	p.StrokePath(&shaft, 1.85, col)
	var head ui.Path
	head.MoveTo(cx-3.2+d, cy-0.8+d*0.8).LineTo(cx-1.2+d, cy-0.8+d*0.8).LineTo(cx-1.2+d, cy-2.6+d*0.8)
	head.Cap(ui.RoundCap)
	p.StrokePath(&head, 1.75, col)
}

// drawMiniIconExpand draws bold opposite outward diagonal arrows that expand smoothly on hover.
func drawMiniIconExpand(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	d := 1.4 * anim
	var shaft1, shaft2, head1, head2 ui.Path
	shaft1.MoveTo(cx+1.0, cy-1.0).LineTo(cx+4.5+d, cy-4.5-d)
	shaft1.Cap(ui.RoundCap)
	head1.MoveTo(cx+1.3+d, cy-4.5-d).LineTo(cx+4.5+d, cy-4.5-d).LineTo(cx+4.5+d, cy-1.3-d)
	head1.Cap(ui.RoundCap)

	shaft2.MoveTo(cx-1.0, cy+1.0).LineTo(cx-4.5-d, cy+4.5+d)
	shaft2.Cap(ui.RoundCap)
	head2.MoveTo(cx-1.3-d, cy+4.5+d).LineTo(cx-4.5-d, cy+4.5+d).LineTo(cx-4.5-d, cy+1.3+d)
	head2.Cap(ui.RoundCap)

	p.StrokePath(&shaft1, 2.05, col)
	p.StrokePath(&head1, 2.05, col)
	p.StrokePath(&shaft2, 2.05, col)
	p.StrokePath(&head2, 2.05, col)
}

func drawMiniIconAudio(p *ui.Painter, cx, cy float32, col ui.Color, muted bool, anim float32) {
	var spk ui.Path
	spk.MoveTo(cx-5.4, cy-2.2).
		LineTo(cx-2.4, cy-2.2).
		LineTo(cx+0.8, cy-4.9).
		LineTo(cx+0.8, cy+4.9).
		LineTo(cx-2.4, cy+2.2).
		LineTo(cx-5.4, cy+2.2).
		Close()
	p.FillPath(&spk, col)
	if muted {
		var s1, s2 ui.Path
		s1.MoveTo(cx+2.4, cy-2.4).LineTo(cx+5.9, cy+2.4)
		s1.Cap(ui.RoundCap)
		s2.MoveTo(cx+5.9, cy-2.4).LineTo(cx+2.4, cy+2.4)
		s2.Cap(ui.RoundCap)
		p.StrokePath(&s1, 1.95, col)
		p.StrokePath(&s2, 1.95, col)
	} else {
		strokeArc(p, cx+1.0, cy, 3.1+0.5*anim, -46, 92, 1.85, col)
		strokeArc(p, cx+1.0, cy, 5.4+0.9*anim, -48, 96, 1.75, col.Alpha(0.68+0.28*anim))
	}
}

func miniRatioThumbnailSize(rp miniRatioPreset) (float32, float32) {
	const maxW = 28.0
	const maxH = 21.0
	r := rp.ratio()
	w := maxW
	h := w / r
	if h > maxH {
		h = maxH
		w = h * r
	}
	return float32(w), float32(h)
}

func (mw *miniWin) renderControlCardOverlay(c *ui.Context, cardW, cardH, anim float32, dark bool, accent ui.Color) {
	// Soft backdrop scrim over the full borderless rounded webpage card.
	scrim := ui.Box(c).Absolute().Left(0).Top(0).Size(cardW, cardH).
		Radius(miniCornerRadius).
		Background(ui.RGBA(0, 0, 0, 0.36*anim))
	if !mw.cardOpen {
		scrim.PassThrough()
	} else if scrim.Clicked() {
		mw.cardOpen = false
		mw.win.Invalidate()
	}

	// Wider, refined floating card anchored right beneath the external top handle.
	panelW := min(cardW-24, float32(436))
	if panelW < 248 {
		panelW = max(210, cardW-12)
	}
	panelX := (cardW - panelW) / 2
	panelY := float32(12)

	bg := ui.RGBA(22, 22, 26, 0.96)
	surface := ui.RGBA(255, 255, 255, 0.06)
	surfaceHover := ui.RGBA(255, 255, 255, 0.12)
	surfaceActive := ui.RGBA(255, 255, 255, 0.16)
	stroke := ui.RGBA(255, 255, 255, 0.11)
	activeStroke := ui.RGBA(255, 255, 255, 0.30)
	txtMain := ui.Hex("#f4f4f6")
	txtMuted := ui.RGBA(255, 255, 255, 0.45)
	dangerHoverBg := ui.RGBA(239, 68, 68, 0.18)
	dangerHoverFg := ui.Hex("#f87171")
	if !dark {
		bg = ui.RGBA(252, 252, 254, 0.97)
		surface = ui.RGBA(0, 0, 0, 0.045)
		surfaceHover = ui.RGBA(0, 0, 0, 0.09)
		surfaceActive = ui.RGBA(0, 0, 0, 0.12)
		stroke = ui.RGBA(0, 0, 0, 0.09)
		activeStroke = ui.RGBA(0, 0, 0, 0.24)
		txtMain = ui.Hex("#18181b")
		txtMuted = ui.RGBA(0, 0, 0, 0.40)
		dangerHoverBg = ui.RGBA(220, 38, 38, 0.12)
		dangerHoverFg = ui.Hex("#dc2626")
	}

	sc := 0.90 + 0.10*anim
	ty := -12 * (1 - anim)

	card := ui.Column(c).Absolute().
		Left(panelX).Top(panelY).Width(panelW).
		Radius(18).
		Background(bg).
		Border(1, stroke).
		Shadow(0, 12, 28, 0, ui.RGBA(0, 0, 0, 0.36*anim)).
		Padding(12, 14).Gap(10).
		Translate(0, ty).
		Scale(sc, sc).
		Opacity(anim)
	if !mw.cardOpen {
		card.PassThrough()
	}

	iconSpring := ui.Animation{Spring: ui.SpringOptions{Duration: 230 * time.Millisecond, Bounce: 0.26}}

	// Mathematically centered square animated vector icon button for Row 1.
	navIconBtn := func(key string, active, disabled bool, draw func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim float32)) bool {
		b := ui.Box(c.Key(key)).Size(30, 30).Radius(9)
		if !disabled {
			b.Cursor(ui.CursorPointer)
		}
		hovered := !disabled && b.Hovered()
		hovT := float32(0)
		if hovered {
			hovT = 1
		}
		hAnim := b.AnimateTo("hov", hovT, iconSpring)
		switch {
		case active:
			b.Background(surfaceActive).Border(1, activeStroke)
		case hovered:
			b.Background(surfaceHover)
		default:
			b.Background(surface)
		}
		col := txtMain.Alpha(0.86)
		if active {
			col = txtMain
		} else if disabled {
			col = txtMuted.Alpha(0.55)
		} else if hovered {
			col = txtMain
		}
		b.Draw(func(p *ui.Painter, r ui.Rect) {
			draw(p, r.X+r.W/2, r.Y+r.H/2, col, hAnim)
		})
		return !disabled && b.Clicked()
	}

	// Equal-width pure animated vector icon button for Row 2.
	actionIconBtn := func(key string, active, danger bool, draw func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim, aAnim float32)) bool {
		b := ui.Box(c.Key(key)).Grow(1).Height(34).Radius(10).Cursor(ui.CursorPointer)
		hovered := b.Hovered()
		hovT := float32(0)
		if hovered {
			hovT = 1
		}
		actT := float32(0)
		if active {
			actT = 1
		}
		hAnim := b.AnimateTo("hov", hovT, iconSpring)
		aAnim := b.AnimateTo("act", actT, iconSpring)
		col := txtMain.Alpha(0.82)
		switch {
		case danger && hovered:
			b.Background(dangerHoverBg)
			col = dangerHoverFg
		case active:
			b.Background(surfaceActive).Border(1, activeStroke)
			col = txtMain
		case hovered:
			b.Background(surfaceHover)
			col = txtMain
		default:
			b.Background(surface)
		}
		b.Draw(func(p *ui.Painter, r ui.Rect) {
			draw(p, r.X+r.W/2, r.Y+r.H/2, col, hAnim, aAnim)
		})
		return b.Clicked()
	}

	var pg *mygo.Page
	if mw.webView != nil && !mw.webView.IsDestroyed() {
		pg = mw.webView.Page()
	}
	canBack := pg != nil && pg.CanGoBack()
	canFwd := pg != nil && pg.CanGoForward()

	card.Children(func() {
		// Row 1: Back, Forward, Reload/Stop, Address Bar (+ Mute when audible).
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			if navIconBtn("nav_back", false, !canBack, drawMiniIconBack) && pg != nil {
				pg.GoBack()
			}
			if navIconBtn("nav_fwd", false, !canFwd, drawMiniIconForward) && pg != nil {
				pg.GoForward()
			}
			reloadDraw := drawMiniIconReload
			if mw.loading {
				reloadDraw = drawMiniIconClose
			}
			if navIconBtn("nav_reload", false, pg == nil, reloadDraw) && pg != nil {
				if mw.loading {
					pg.Stop()
					mw.loading = false
				} else {
					pg.Reload()
				}
			}
			in := ui.TextInput(c, &mw.urlDraft).Grow(1).Placeholder("输入网址或搜索词…")
			if in.Submitted() {
				mw.navigateFromDraft()
			}
			if mw.audible || mw.muted {
				if navIconBtn("nav_mute", mw.muted, pg == nil, func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim float32) {
					drawMiniIconAudio(p, cx, cy, col, mw.muted, hAnim)
				}) && pg != nil {
					mw.muted = !mw.muted
					pg.SetAudioMuted(mw.muted)
					if mw.mgr != nil {
						mw.mgr.notifyIsland()
					}
				}
			}
		})

		// Row 2: Pin (pushpin), Open in Default Browser, Compact Mini-Window, Minimize to Island, Close (icon-only).
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			if actionIconBtn("act_pin", mw.alwaysOnTop, false, func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim, aAnim float32) {
				drawMiniIconPin(p, cx, cy, col, mw.alwaysOnTop, hAnim, aAnim)
			}) {
				mw.toggleAlwaysOnTop()
			}
			if actionIconBtn("act_browser", false, false, func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim, _ float32) {
				drawMiniIconExternal(p, cx, cy, col, hAnim)
			}) {
				mw.openInDefaultBrowser()
			}
			if actionIconBtn("act_compact", false, false, func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim, _ float32) {
				drawMiniIconCompact(p, cx, cy, col, hAnim)
			}) {
				mw.enterCompactMode(false, nil)
			}
			if actionIconBtn("act_minimize", false, false, func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim, _ float32) {
				drawMiniIconMinimize(p, cx, cy, col, hAnim)
			}) {
				mw.minimizeToIsland()
			}
			if actionIconBtn("act_close", false, true, func(p *ui.Painter, cx, cy float32, col ui.Color, hAnim, _ float32) {
				drawMiniIconClose(p, cx, cy, col, hAnim)
			}) {
				mw.closeAnimated()
			}
		})

		// Row 3: 4 true-proportion wireframe ratio tiles (no label row, no numbers).
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			for _, rp := range miniRatioPresets {
				preset := rp
				active := mw.ratioID == preset.ID
				tile := ui.Box(c.Key("ratio_"+preset.ID)).Grow(1).Height(38).Radius(10).Cursor(ui.CursorPointer)
				hovered := tile.Hovered()
				switch {
				case active:
					tile.Background(surfaceActive).Border(1, activeStroke)
				case hovered:
					tile.Background(surfaceHover)
				default:
					tile.Background(surface)
				}
				tile.Draw(func(p *ui.Painter, r ui.Rect) {
					fw, fh := miniRatioThumbnailSize(preset)
					fx := r.X + (r.W-fw)/2
					fy := r.Y + (r.H-fh)/2
					fr := rect(fx, fy, fw, fh)
					if active {
						p.Fill(fr, txtMain.Alpha(0.14), 3.5)
						p.Stroke(fr, txtMain.Alpha(0.95), 3.5, 1.55)
					} else if hovered {
						p.Fill(fr, txtMain.Alpha(0.06), 3.5)
						p.Stroke(fr, txtMain.Alpha(0.76), 3.5, 1.35)
					} else {
						p.Stroke(fr, txtMain.Alpha(0.45), 3.5, 1.25)
					}
				})
				if tile.Clicked() {
					mw.switchRatioAnimated(preset.ID)
				}
			}
		})
	})
}

// openNewLauncher opens a brand-new blank mini-window with our native New Tab page.
func (m *miniWinManager) openNewLauncher() {
	m.openNewTab()
}
