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
	nextID       int
	windows      []*miniWin
	launcherWin  *mygo.Window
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
	ratioID := cfg.MiniWinDefaultRatio
	if ratioOverride != "" {
		ratioID = miniRatioPresetByID(ratioOverride).ID
	}
	sizeTier := cfg.MiniWinDefaultSize
	uaMode := cfg.MiniWinDefaultUAMode
	targetURL := normalizeMiniURL(rawInput, cfg.MiniWinSearchEngine)

	// Place new mini-window on the display near the cursor (or primary), staggered slightly for multiple windows.
	cur := mygo.Screen.CursorScreenPoint()
	wa := displayWorkAreaForPoint(cur.X, cur.Y)
	cardW, cardH := calcMiniWinCardSize(ratioID, sizeTier, wa)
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

	card          miniRect
	savedCard     miniRect
	lastWinBounds mygo.Rectangle
	lastInputRect mygo.Rectangle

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
	cornerResizing    bool
	cornerActive      miniCorner
	cornerAnchorX     float64
	cornerAnchorY     float64
	cornerLockedRatio float64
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
	if mw.mgr != nil && mw.mgr.app != nil {
		engine = mw.mgr.app.cfg.MiniWinSearchEngine
	}
	target := normalizeMiniURL(mw.urlDraft, engine)
	mw.url = target
	mw.urlDraft = target
	mw.cardOpen = false
	if mw.webView != nil && !mw.webView.IsDestroyed() && mw.webView.Page() != nil {
		_ = mw.webView.Page().LoadURL(target)
		mw.webView.Focus()
	}
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Invalidate()
	}
}

func (mw *miniWin) destroyImmediate() {
	mw.stopBoundsAnim()
	mw.cancelCornerResize()
	mw.stopDragWatch()
	if mw.webView != nil && !mw.webView.IsDestroyed() {
		mw.webView.Destroy()
	}
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Destroy()
	}
}

// --- Handle Drag & Corner Long-Press Tracking ---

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
}

func (mw *miniWin) beginCornerPress(c miniCorner) {
	if c == cornerNone || mw.cornerPending != cornerNone || mw.cornerResizing || mw.dragging {
		return
	}
	mw.stopBoundsAnim()
	mw.cardOpen = false
	mw.cornerPending = c
	mw.cornerPressAt = time.Now()
	mw.cornerStartCur = mygo.Screen.CursorScreenPoint()
	mw.cornerResizing = false
	mw.cornerActive = cornerNone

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
						mw.cancelCornerResize()
						if wasResizing {
							mw.sizeTier = closestMiniSizeTier(mw.ratioID, mw.card.W)
							mw.savedCard = mw.card
							mw.forceApplyZoom()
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
							mw.cornerAnchorX, mw.cornerAnchorY = cornerAnchor(mw.card, mw.cornerActive)
							mw.cornerLockedRatio = miniRatioPresetByID(mw.ratioID).ratio()
							mw.win.Invalidate()
						} else {
							mw.win.Invalidate() // drive corner progress arc animation
						}
						return
					}
					wa := displayWorkAreaForCard(mw.card)
					next := solveCornerResize(
						mw.cornerActive,
						mw.cornerAnchorX, mw.cornerAnchorY,
						float64(cur.X), float64(cur.Y),
						mw.cornerLockedRatio,
						wa,
					)
					if next.W > 0 && next.H > 0 {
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
	if c.Shortcut(0, ui.KeyEscape) && mw.cardOpen {
		mw.cardOpen = false
		mw.win.Invalidate()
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
	cardBg := ui.Hex("#141418")
	if !dark {
		cardBg = ui.Hex("#ffffff")
	}

	shadowAlpha := float32(0.38)
	shadowBlur := float32(16)
	shadowY := float32(5)
	if mw.dragging || mw.cornerResizing {
		shadowAlpha = 0.48
		shadowBlur = 22
		shadowY = 8
	} else if !c.WindowActive() {
		shadowAlpha = 0.24
		shadowBlur = 12
		shadowY = 3
	}

	root.Children(func() {
		// 1. External floating handle capsule centered OUTSIDE above the top edge of the card.
		handleW := float32(miniHandleHitW)
		handleH := float32(miniHandleHitH)
		handleX := float32(miniShadowPad) + (cardW-handleW)/2
		handleY := float32(miniTopGutter-miniHandleHitH) - 4
		hdr := ui.Box(c).Absolute().
			Left(handleX).Top(handleY).Size(handleW, handleH).
			Opacity(visAlpha).
			Cursor(ui.CursorGrab)
		if mw.dragging {
			hdr.Cursor(ui.CursorGrabbing)
		}
		if hdr.Pressed() && !mw.handlePressed {
			mw.beginHandlePress()
		}
		hdrHot := float32(0)
		if hdr.Hovered() || mw.handlePressed || mw.cardOpen {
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

		// 2. Completely borderless rounded webpage card (no top bar, no border, no green dot).
		shell := ui.Box(c).Absolute().
			Left(miniShadowPad).Top(miniTopGutter).
			Size(cardW, cardH).
			Radius(miniCornerRadius).
			Scale(visScale, visScale).
			Opacity(visAlpha).
			Shadow(0, shadowY, shadowBlur, 0, ui.RGBA(0, 0, 0, shadowAlpha))

		shell.Children(func() {
			inner := ui.Box(c).Fill().Radius(miniCornerRadius).Clip().Background(cardBg)
			if mw.cornerResizing {
				inner.Border(1.5, accent.Alpha(0.85))
			} else if pulseMix > 0.01 {
				inner.Border(1.5, accent.Alpha(pulseMix*0.85))
			}
			inner.Children(func() {
				if mw.webView != nil && !mw.webView.IsDestroyed() {
					ui.WebView(c, mw.webView).Fill().Radius(miniCornerRadius)
				} else {
					ui.Box(c).Fill().Background(cardBg)
				}
			})

			// 3. Four-corner long-press resize hit zones & smooth arc progress overlay.
			mw.renderCornerOverlays(c, cardW, cardH, accent, hudAnim)

			// 4. Floating Handle Control Card overlay (rendered directly over WebView2 with spring animation).
			if mw.cardOpen || cardAnim > 0.01 {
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

		// Floating centered live dimension & ratio HUD during corner resize.
		if hudAnim > 0.02 {
			cw := mw.card.W
			ch := max(1, mw.card.H-miniHeaderH)
			txt := fmt.Sprintf("%d × %d  ·  %s", cw, ch, mw.ratioID)
			tw := measure(p, txt, 12.5)
			hw := tw + 26
			hh := float32(30)
			hx := bounds.X + (bounds.W-hw)/2
			hy := bounds.Y + (bounds.H-hh)/2
			sc := 0.86 + 0.14*hudAnim
			p.Transform(ui.Scaling(sc, sc), hx+hw/2, hy+hh/2, func() {
				hudR := rect(hx, hy, hw, hh)
				p.Shadow(hudR, 15, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.35*hudAnim))
				p.Fill(hudR, ui.RGBA(16, 16, 20, 0.90*hudAnim), 15)
				p.Stroke(hudR, accent.Alpha(0.55*hudAnim), 15, 1)
				p.Text(hx+13, hy+7.5, txt, 12.5, ui.RGBA(250, 250, 252, hudAnim))
			})
		}
	})
}

// --- Crisp Mathematically Centered Vector Icons for Control Card ---

func drawMiniIconBack(p *ui.Painter, cx, cy float32, col ui.Color) {
	var path ui.Path
	path.MoveTo(cx+2.0, cy-4.5).LineTo(cx-2.4, cy).LineTo(cx+2.0, cy+4.5)
	path.Cap(ui.RoundCap)
	p.StrokePath(&path, 1.65, col)
}

func drawMiniIconForward(p *ui.Painter, cx, cy float32, col ui.Color) {
	var path ui.Path
	path.MoveTo(cx-2.0, cy-4.5).LineTo(cx+2.4, cy).LineTo(cx-2.0, cy+4.5)
	path.Cap(ui.RoundCap)
	p.StrokePath(&path, 1.65, col)
}

func drawMiniIconReload(p *ui.Painter, cx, cy float32, col ui.Color) {
	strokeArc(p, cx, cy, 4.7, -50, 285, 1.55, col)
	var arrow ui.Path
	arrow.MoveTo(cx+1.6, cy-4.9).LineTo(cx+4.7, cy-4.4).LineTo(cx+4.2, cy-1.3)
	arrow.Cap(ui.RoundCap)
	p.StrokePath(&arrow, 1.5, col)
}

func drawMiniIconClose(p *ui.Painter, cx, cy float32, col ui.Color) {
	var a, b ui.Path
	a.MoveTo(cx-3.8, cy-3.8).LineTo(cx+3.8, cy+3.8)
	a.Cap(ui.RoundCap)
	b.MoveTo(cx+3.8, cy-3.8).LineTo(cx-3.8, cy+3.8)
	b.Cap(ui.RoundCap)
	p.StrokePath(&a, 1.6, col)
	p.StrokePath(&b, 1.6, col)
}

func drawMiniIconPin(p *ui.Painter, cx, cy float32, col ui.Color, pinned bool) {
	p.Transform(ui.Rotation(42), cx, cy, func() {
		var body ui.Path
		body.MoveTo(cx-2.6, cy-5.2).
			LineTo(cx+2.6, cy-5.2).
			LineTo(cx+2.1, cy-1.0).
			LineTo(cx+3.8, cy+1.0).
			LineTo(cx-3.8, cy+1.0).
			LineTo(cx-2.1, cy-1.0).
			Close()
		if pinned {
			p.FillPath(&body, col)
		} else {
			body.Cap(ui.RoundCap)
			p.StrokePath(&body, 1.35, col)
		}
		var needle ui.Path
		needle.MoveTo(cx, cy+1.2).LineTo(cx, cy+5.8)
		needle.Cap(ui.RoundCap)
		p.StrokePath(&needle, 1.5, col)
	})
}

func drawMiniIconExternal(p *ui.Painter, cx, cy float32, col ui.Color) {
	// Rounded box with open top-right corner.
	var box ui.Path
	box.MoveTo(cx-0.6, cy-4.4).
		LineTo(cx-3.6, cy-4.4).
		LineTo(cx-4.6, cy-3.4).
		LineTo(cx-4.6, cy+3.6).
		LineTo(cx-3.6, cy+4.6).
		LineTo(cx+3.4, cy+4.6).
		LineTo(cx+4.4, cy+3.6).
		LineTo(cx+4.4, cy+0.6)
	box.Cap(ui.RoundCap)
	p.StrokePath(&box, 1.45, col)

	// Diagonal arrow exiting top-right.
	var shaft ui.Path
	shaft.MoveTo(cx-0.6, cy+0.6).LineTo(cx+4.6, cy-4.6)
	shaft.Cap(ui.RoundCap)
	p.StrokePath(&shaft, 1.5, col)

	var head ui.Path
	head.MoveTo(cx+1.4, cy-4.6).LineTo(cx+4.6, cy-4.6).LineTo(cx+4.6, cy-1.4)
	head.Cap(ui.RoundCap)
	p.StrokePath(&head, 1.5, col)
}

func drawMiniIconMinimize(p *ui.Painter, cx, cy float32, col ui.Color) {
	// Top capsule bar (Dynamic Island cue) + upward chevron below.
	p.Fill(rect(cx-5.2, cy-4.6, 10.4, 2.2), col.Alpha(0.92), 1.1)
	var chev ui.Path
	chev.MoveTo(cx-3.4, cy+3.2).LineTo(cx, cy-0.2).LineTo(cx+3.4, cy+3.2)
	chev.Cap(ui.RoundCap)
	p.StrokePath(&chev, 1.6, col)
}

func drawMiniIconAudio(p *ui.Painter, cx, cy float32, col ui.Color, muted bool) {
	var spk ui.Path
	spk.MoveTo(cx-5.0, cy-2.0).
		LineTo(cx-2.4, cy-2.0).
		LineTo(cx+0.6, cy-4.4).
		LineTo(cx+0.6, cy+4.4).
		LineTo(cx-2.4, cy+2.0).
		LineTo(cx-5.0, cy+2.0).
		Close()
	p.FillPath(&spk, col)
	if muted {
		var s1, s2 ui.Path
		s1.MoveTo(cx+2.4, cy-2.2).LineTo(cx+5.6, cy+2.2)
		s1.Cap(ui.RoundCap)
		s2.MoveTo(cx+5.6, cy-2.2).LineTo(cx+2.4, cy+2.2)
		s2.Cap(ui.RoundCap)
		p.StrokePath(&s1, 1.45, col)
		p.StrokePath(&s2, 1.45, col)
	} else {
		strokeArc(p, cx+1.0, cy, 3.0, -45, 90, 1.4, col)
		strokeArc(p, cx+1.0, cy, 5.2, -48, 96, 1.3, col.Alpha(0.65))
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

	// Mathematically centered square vector icon button for Row 1.
	navIconBtn := func(key string, active, disabled bool, draw func(p *ui.Painter, cx, cy float32, col ui.Color)) bool {
		b := ui.Box(c.Key(key)).Size(30, 30).Radius(9)
		if !disabled {
			b.Cursor(ui.CursorPointer)
		}
		hovered := !disabled && b.Hovered()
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
			draw(p, r.X+r.W/2, r.Y+r.H/2, col)
		})
		return !disabled && b.Clicked()
	}

	// Equal-width pure vector icon button for Row 2.
	actionIconBtn := func(key string, active, danger bool, draw func(p *ui.Painter, cx, cy float32, col ui.Color)) bool {
		b := ui.Box(c.Key(key)).Grow(1).Height(34).Radius(10).Cursor(ui.CursorPointer)
		hovered := b.Hovered()
		col := txtMain.Alpha(0.80)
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
			draw(p, r.X+r.W/2, r.Y+r.H/2, col)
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
				if navIconBtn("nav_mute", mw.muted, pg == nil, func(p *ui.Painter, cx, cy float32, col ui.Color) {
					drawMiniIconAudio(p, cx, cy, col, mw.muted)
				}) && pg != nil {
					mw.muted = !mw.muted
					pg.SetAudioMuted(mw.muted)
					if mw.mgr != nil {
						mw.mgr.notifyIsland()
					}
				}
			}
		})

		// Row 2: Pin (pushpin), Open in Default Browser, Minimize to Island, Close (icon-only).
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if actionIconBtn("act_pin", mw.alwaysOnTop, false, func(p *ui.Painter, cx, cy float32, col ui.Color) {
				drawMiniIconPin(p, cx, cy, col, mw.alwaysOnTop)
			}) {
				mw.toggleAlwaysOnTop()
			}
			if actionIconBtn("act_browser", false, false, drawMiniIconExternal) {
				mw.openInDefaultBrowser()
			}
			if actionIconBtn("act_minimize", false, false, drawMiniIconMinimize) {
				mw.minimizeToIsland()
			}
			if actionIconBtn("act_close", false, true, drawMiniIconClose) {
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

// --- New Mini-Window Activatable Quick Launcher Dialog ---

type newMiniWinState struct {
	input   string
	ratioID string
}

func (m *miniWinManager) openNewLauncher() {
	if m == nil || m.app == nil {
		return
	}
	if !mygo.WebViewAvailable() {
		m.app.showAgentToast("未检测到 WebView2 Runtime")
		return
	}
	if m.launcherWin != nil && !m.launcherWin.IsDestroyed() {
		m.launcherWin.Show()
		m.launcherWin.Focus()
		return
	}
	st := &newMiniWinState{
		ratioID: m.app.cfg.MiniWinDefaultRatio,
	}
	pos := m.app.win.Bounds()
	lw, lh := 430, 152
	lx := pos.X + (width-lw)/2
	ly := pos.Y + 62
	if m.app.isBottomAnchoredNow(m.app.layout()) {
		ly = pos.Y + height - lh - 62
	}
	wa := displayWorkAreaForPoint(pos.X+width/2, pos.Y+height/2)
	clamped := clampMiniCardToWorkArea(miniRect{X: lx, Y: ly, W: lw, H: lh}, wa)

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         "新建网页小窗",
		X:             clamped.X,
		Y:             clamped.Y,
		Width:         lw,
		Height:        lh,
		Frameless:     true,
		AlwaysOnTop:   true,
		DisableResize: true,
		SkipTaskbar:   true,
		Content:       ui.View(func(c *ui.Context) { m.renderNewLauncher(c, st) }),
	})
	win.OnClosed(func() {
		if m.launcherWin == win {
			m.launcherWin = nil
		}
	})
	m.launcherWin = win
	win.Show()
	win.Focus()
}

func (m *miniWinManager) renderNewLauncher(c *ui.Context, st *newMiniWinState) {
	if c.Shortcut(0, ui.KeyEscape) && m.launcherWin != nil {
		m.launcherWin.Close()
		return
	}
	dark := c.Theme().Dark
	bg := ui.Hex("#1a1a1f")
	stroke := ui.RGBA(255, 255, 255, 0.12)
	sub := ui.Hex("#9a9aa4")
	chipBg := ui.RGBA(255, 255, 255, 0.08)
	chipHover := ui.RGBA(255, 255, 255, 0.14)
	accent := ui.Hex("#f4f4f6")
	accentSoft := ui.RGBA(255, 255, 255, 0.16)
	if !dark {
		bg = ui.Hex("#fbfbfc")
		stroke = ui.RGBA(0, 0, 0, 0.12)
		sub = ui.Hex("#666670")
		chipBg = ui.RGBA(0, 0, 0, 0.06)
		chipHover = ui.RGBA(0, 0, 0, 0.11)
		accent = ui.Hex("#18181b")
		accentSoft = ui.RGBA(0, 0, 0, 0.11)
	}
	c.Root().Background(bg)

	launch := func(raw string) {
		m.openURL(raw, st.ratioID)
		if m.launcherWin != nil && !m.launcherWin.IsDestroyed() {
			m.launcherWin.Close()
		}
	}

	ui.Column(c).Fill().Background(bg).Border(1, stroke).Radius(12).Padding(12, 14).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).DragWindow().Children(func() {
			ui.Text(c, "新建网页小窗").FontSize(12.5).Bold().TextColor(sub)
			ui.Spacer(c)
			for _, rp := range miniRatioPresets {
				active := st.ratioID == rp.ID
				b := ui.Row(c).Padding(2, 7).Radius(6).Cursor(ui.CursorPointer)
				if active {
					b.Background(accentSoft).Border(1, accent.Alpha(0.45))
				} else if b.Hovered() {
					b.Background(chipHover)
				} else {
					b.Background(chipBg)
				}
				col := sub
				if active {
					col = accent
				}
				b.Children(func() {
					ui.Text(c, rp.Label).FontSize(10.5).Bold().TextColor(col)
				})
				if b.Clicked() {
					st.ratioID = rp.ID
					if m.launcherWin != nil {
						m.launcherWin.Invalidate()
					}
				}
			}
		})

		in := ui.TextInput(c, &st.input).FillWidth().Placeholder("输入网址（如 bilibili.com）或搜索词，回车打开…")
		if in.Submitted() {
			launch(st.input)
		}

		// Quick site chips + action buttons.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			sites := m.app.cfg.MiniWinQuickSites
			for i, s := range sites {
				if i >= 4 {
					break
				}
				b := ui.Row(c).Padding(4, 9).Radius(8).Cursor(ui.CursorPointer)
				if b.Hovered() {
					b.Background(chipHover)
				} else {
					b.Background(chipBg)
				}
				b.Children(func() {
					ui.Text(c, sanitizeSummary(s.Name, 10)).FontSize(11).TextColor(sub)
				})
				if b.Clicked() {
					launch(s.URL)
				}
			}
			ui.Spacer(c)
			if ui.Button(c, "取消").Clicked() {
				if m.launcherWin != nil {
					m.launcherWin.Close()
				}
			}
			if ui.PrimaryButton(c, "打开").Clicked() {
				launch(st.input)
			}
		})
	})
}
