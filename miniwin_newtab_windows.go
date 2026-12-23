//go:build windows

package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// openNewTab spawns a new floating mini-window starting on our pure native New Tab page
// (zero WebView2 startup latency; WebView2 is created lazily on the first navigation).
func (m *miniWinManager) openNewTab() {
	if m == nil || m.app == nil {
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
	ratioID := miniRatioPresetByID(cfg.MiniWinDefaultRatio).ID
	sizeTier := cfg.MiniWinDefaultSize
	uaMode := cfg.MiniWinDefaultUAMode
	engine := cfg.MiniWinSearchEngine
	if !containsStr(allMiniSearchEngineNames(cfg.MiniWinCustomEngines), engine) {
		engine = miniSearchEngines[0]
	}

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
		isNewTab:    true,
		ntpEngine:   engine,
		title:       "新标签页",
		ratioID:     ratioID,
		sizeTier:    sizeTier,
		uaMode:      uaMode,
		alwaysOnTop: cfg.MiniWinDefaultTopmost,
		card:        card,
		savedCard:   card,
		visState:    miniVisEntering,
	}

	wb := cardToWindowBounds(card)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         "WinIslandPlus 新标签页",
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

func (m *miniWinManager) invalidateNewTabs() {
	if m == nil {
		return
	}
	for _, mw := range m.snapshot() {
		if mw != nil && mw.isNewTab && mw.win != nil && !mw.win.IsDestroyed() {
			w := mw.win
			w.Update(func() {
				if !w.IsDestroyed() {
					w.Invalidate()
				}
			})
		}
	}
}

// ensureWebView lazily creates the embedded WebView2 inside this mini-window when leaving
// the native New Tab page for a live website.
func (mw *miniWin) ensureWebView(targetURL string) bool {
	if mw.webView != nil && !mw.webView.IsDestroyed() {
		return true
	}
	if mw.win == nil || mw.win.IsDestroyed() || mw.mgr == nil {
		return false
	}
	if !mygo.WebViewAvailable() {
		mw.showToast("未检测到 WebView2 Runtime")
		return false
	}
	mw.mgr.ensureWebViewProxyEnv()

	initialMobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	initialUA := ""
	if initialMobile {
		initialUA = miniMobileUserAgent
	}
	initialZoom := calcMiniAdaptiveZoom(mw.card.W, initialMobile)
	mw.appliedZoom = initialZoom

	wv, err := mw.win.NewWebView(mygo.WebViewOptions{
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
			Session:          mw.mgr.session,
			UserAgent:        initialUA,
			PreloadScript:    miniThinScrollbarScript,
			PreloadAllFrames: true,
		},
	})
	if err != nil {
		mw.showToast("页面初始化失败: " + sanitizeSummary(err.Error(), 24))
		return false
	}
	mw.webView = wv
	mw.bindPageEvents(wv.Page())
	return true
}

func (mw *miniWin) navigateToURL(targetURL string, applyRememberedSize bool) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return
	}
	wasNewTab := mw.isNewTab
	mw.cardOpen = false

	// If navigating from an unresized New Tab to a site with remembered dimensions,
	// smoothly spring-morph to that site's saved ratio & size!
	var morphTarget *miniRect
	if wasNewTab && applyRememberedSize && !mw.ntpUserResized && mw.mgr != nil && mw.mgr.app != nil {
		cfg := mw.mgr.app.cfg
		key := miniSiteSizeKey(targetURL)
		if saved, ok := cfg.MiniWinSiteSizes[key]; ok && saved.W >= miniMinContentW && saved.H >= miniMinContentH {
			wa := displayWorkAreaForCard(mw.card)
			savedRatio := miniRatioPresetByID(saved.RatioID)
			cw, ch := clampContentSize(float64(saved.W), savedRatio.ratio(), wa)
			newW, newH := cw, ch+miniHeaderH
			cx := mw.card.X + mw.card.W/2
			cy := mw.card.Y + mw.card.H/2
			r := clampMiniCardToWorkArea(miniRect{X: cx - newW/2, Y: cy - newH/2, W: newW, H: newH}, wa)
			mw.ratioID = savedRatio.ID
			mw.sizeTier = closestMiniSizeTier(savedRatio.ID, newW)
			morphTarget = &r
		}
	}

	needCreate := mw.webView == nil || mw.webView.IsDestroyed()
	if needCreate {
		if !mw.ensureWebView(targetURL) {
			return
		}
	}
	mw.isNewTab = false
	mw.url = targetURL
	mw.urlDraft = targetURL
	mw.title = shortMiniDomain(targetURL)
	mw.loading = true
	mw.loadStart = time.Now()

	if !needCreate && mw.webView != nil && !mw.webView.IsDestroyed() && mw.webView.Page() != nil {
		_ = mw.webView.Page().LoadURL(targetURL)
	}
	if morphTarget != nil && *morphTarget != mw.card {
		mw.syncAdaptiveZoomForWidth(morphTarget.W)
		mw.animateToCard(*morphTarget, springMorph, false, 0, 0, func() {
			mw.syncAdaptiveZoom()
		})
	}
	if mw.webView != nil && !mw.webView.IsDestroyed() {
		mw.webView.Focus()
	}
	if mw.win != nil && !mw.win.IsDestroyed() {
		mw.win.Invalidate()
	}
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

func (mw *miniWin) submitNewTabInput() {
	var custom []miniSearchEngine
	engine := mw.ntpEngine
	if mw.mgr != nil && mw.mgr.app != nil {
		custom = mw.mgr.app.cfg.MiniWinCustomEngines
		if engine == "" {
			engine = mw.mgr.app.cfg.MiniWinSearchEngine
		}
	}
	target := normalizeMiniURLWithEngines(mw.ntpInput, engine, custom)
	mw.navigateToURL(target, true)
}

// --- Bold Vector Icons for the Native New Tab Page ---

func drawNTPIconGo(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	dx := 1.8 * anim
	var shaft, head ui.Path
	shaft.MoveTo(cx-4.2+dx*0.5, cy).LineTo(cx+4.0+dx, cy)
	shaft.Cap(ui.RoundCap)
	head.MoveTo(cx+0.8+dx, cy-3.6).LineTo(cx+4.3+dx, cy).LineTo(cx+0.8+dx, cy+3.6)
	head.Cap(ui.RoundCap)
	p.StrokePath(&shaft, 2.0, col)
	p.StrokePath(&head, 2.0, col)
}

func drawNTPChevron(p *ui.Painter, cx, cy float32, col ui.Color, openAnim float32) {
	p.Transform(ui.Rotation(180*openAnim), cx, cy, func() {
		var chev ui.Path
		chev.MoveTo(cx-2.6, cy-1.2).LineTo(cx, cy+1.5).LineTo(cx+2.6, cy-1.2)
		chev.Cap(ui.RoundCap)
		p.StrokePath(&chev, 1.55, col)
	})
}

func drawNTPCheck(p *ui.Painter, cx, cy float32, col ui.Color) {
	var chk ui.Path
	chk.MoveTo(cx-3.4, cy+0.2).LineTo(cx-0.9, cy+2.8).LineTo(cx+3.6, cy-2.6)
	chk.Cap(ui.RoundCap)
	p.StrokePath(&chk, 1.85, col)
}

// drawSearchEngineLogo draws a crisp instant vector logo for built-in engines (Google, Bing, Baidu)
// and fetches the real website favicon (with clean monogram fallback) for custom engines.
func drawSearchEngineLogo(p *ui.Painter, cx, cy, size float32, eng miniSearchEngine, favCache *miniFaviconCache, appRef *app, custom []miniSearchEngine, dark bool, txtMain ui.Color) {
	name := strings.ToLower(strings.TrimSpace(eng.Name))
	switch name {
	case "google":
		r := size * 0.37
		sw := size * 0.165
		strokeArc(p, cx, cy, r, -142, 102, sw, ui.Hex("#EA4335")) // red top
		strokeArc(p, cx, cy, r, 146, 72, sw, ui.Hex("#FBBC05"))   // yellow left
		strokeArc(p, cx, cy, r, 42, 104, sw, ui.Hex("#34A853"))   // green bottom
		strokeArc(p, cx, cy, r, -6, 50, sw, ui.Hex("#4285F4"))    // blue right
		var bar ui.Path
		bar.MoveTo(cx+0.2, cy).LineTo(cx+r+sw*0.22, cy)
		bar.Cap(ui.RoundCap)
		p.StrokePath(&bar, sw, ui.Hex("#4285F4"))
	case "bing":
		s := size * 0.44
		// Sculpted Bing teal geometric ribbon "b".
		var stem ui.Path
		stem.MoveTo(cx-s*0.55, cy-s*0.95).
			LineTo(cx-s*0.10, cy-s*0.72).
			LineTo(cx-s*0.10, cy+s*0.38).
			LineTo(cx-s*0.55, cy+s*0.78).
			Close()
		p.FillPath(&stem, ui.Hex("#00A499"))
		var fold ui.Path
		fold.MoveTo(cx-s*0.02, cy-s*0.12).
			LineTo(cx+s*0.78, cy+s*0.20).
			LineTo(cx+s*0.58, cy+s*0.60).
			LineTo(cx-s*0.55, cy+s*0.92).
			LineTo(cx-s*0.55, cy+s*0.44).
			LineTo(cx+s*0.18, cy+s*0.24).
			Close()
		p.FillPath(&fold, ui.Hex("#25C7B8"))
	case "百度", "baidu":
		col := ui.Hex("#4E6EF2")
		if !dark {
			col = ui.Hex("#2932E1")
		}
		s := size * 0.44
		// 4 crisp paw toes + main palm pad.
		p.Fill(rect(cx-s*0.78, cy-s*0.28, s*0.34, s*0.44), col, s*0.17)
		p.Fill(rect(cx-s*0.36, cy-s*0.72, s*0.34, s*0.46), col, s*0.17)
		p.Fill(rect(cx+s*0.08, cy-s*0.72, s*0.34, s*0.46), col, s*0.17)
		p.Fill(rect(cx+s*0.48, cy-s*0.28, s*0.34, s*0.44), col, s*0.17)
		p.Fill(rect(cx-s*0.52, cy+s*0.02, s*1.04, s*0.74), col, s*0.36)
	default:
		home := searchEngineHomeWithEngines(eng.Name, custom)
		var bmp *ui.Bitmap
		if favCache != nil && home != "" {
			bmp = favCache.getOrFetch(appRef, home)
		}
		ir := rect(cx-size/2, cy-size/2, size, size)
		if bmp != nil {
			plate := ui.RGBA(255, 255, 255, 0.92)
			if !dark {
				plate = ui.RGBA(255, 255, 255, 0.98)
			}
			p.Fill(ir, plate, size*0.28)
			pad := max(float32(2.0), size*0.13)
			cr := rect(ir.X+pad, ir.Y+pad, ir.W-pad*2, ir.H-pad*2)
			p.Clip(cr, size*0.18, func() {
				p.Image(bmp, cr, ui.Contain)
			})
			return
		}
		p.Fill(ir, txtMain.Alpha(0.14), size*0.28)
		mono := miniSiteMonogram(eng.Name, home)
		fs := size * 0.56
		mw := measure(p, mono, fs)
		p.Text(cx-mw/2, cy-fs*0.62, mono, fs, txtMain.Alpha(0.92))
	}
}

// renderNewTabPage draws our ultra-minimalist, divider-free native New Tab page inside a mini-window.
func (mw *miniWin) renderNewTabPage(c *ui.Context, cardW, cardH float32, dark bool, accent ui.Color) {
	c.After(15 * time.Second) // keep subtle clock fresh

	bg := ui.Hex("#131317")
	surface := ui.RGBA(255, 255, 255, 0.055)
	surfaceHover := ui.RGBA(255, 255, 255, 0.11)
	surfaceActive := ui.RGBA(255, 255, 255, 0.15)
	barBg := ui.RGBA(255, 255, 255, 0.075)
	barStroke := ui.RGBA(255, 255, 255, 0.13)
	activeStroke := ui.RGBA(255, 255, 255, 0.28)
	txtMain := ui.Hex("#f4f4f6")
	txtMuted := ui.RGBA(255, 255, 255, 0.50)
	glowCenter := ui.RGBA(255, 255, 255, 0.045)
	if !dark {
		bg = ui.Hex("#f9f9fb")
		surface = ui.RGBA(0, 0, 0, 0.042)
		surfaceHover = ui.RGBA(0, 0, 0, 0.085)
		surfaceActive = ui.RGBA(0, 0, 0, 0.115)
		barBg = ui.RGBA(255, 255, 255, 0.94)
		barStroke = ui.RGBA(0, 0, 0, 0.10)
		activeStroke = ui.RGBA(0, 0, 0, 0.24)
		txtMain = ui.Hex("#18181b")
		txtMuted = ui.RGBA(0, 0, 0, 0.46)
		glowCenter = ui.RGBA(0, 0, 0, 0.028)
	}

	var sites []miniWinSite
	var customEngines []miniSearchEngine
	var favCache *miniFaviconCache
	var appRef *app
	if mw.mgr != nil && mw.mgr.app != nil {
		appRef = mw.mgr.app
		sites = appRef.miniWinQuickSitesList(appRef.layout())
		customEngines = appRef.layout().MiniWinCustomEngines
		favCache = appRef.miniFavicons
	}
	if len(sites) == 0 {
		sites = defaultMiniWinSites()
	}
	engines := allMiniSearchEngines(customEngines)
	activeEngine := engines[0]
	for _, e := range engines {
		if strings.EqualFold(mw.ntpEngine, e.Name) {
			activeEngine = e
			break
		}
	}
	mw.ntpEngine = activeEngine.Name

	// Subtle ambient backdrop without any divider lines.
	canvas := ui.Box(c).Fill().Background(bg)
	canvas.Draw(func(p *ui.Painter, bounds ui.Rect) {
		p.FillRadialGradient(bounds, ui.RadialGradient{
			Center: ui.Point{X: 0.5, Y: 0.34},
			Radius: max(bounds.W, bounds.H) * 0.65,
			Stops: []ui.GradientStop{
				{Color: glowCenter, At: 0.0},
				{Color: ui.Transparent, At: 1.0},
			},
		}, 0)
	})

	contentW := min(cardW-44, float32(436))
	if contentW < 210 {
		contentW = max(160, cardW-20)
	}
	showClock := cardH >= 285
	compactH := cardH < 245

	gap := float32(18)
	if compactH {
		gap = 12
	}

	cols := 4
	if contentW < 230 {
		cols = 2
	} else if contentW < 310 {
		cols = 3
	}
	maxCards := len(sites)
	if compactH && maxCards > cols {
		maxCards = cols // keep single crisp row on very short mini-windows
	}
	cardTileH := float32(68)
	if compactH {
		cardTileH = 58
	}
	cardRows := (maxCards + cols - 1) / cols
	if cardRows < 1 {
		cardRows = 1
	}

	iconSpring := ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.24}}
	engMenuTarget := float32(0)
	if mw.ntpEngineOpen {
		engMenuTarget = 1
	}
	engMenuAnim := canvas.AnimateTo("ntpEngMenu", engMenuTarget, ui.Animation{
		Spring: ui.SpringOptions{Duration: 230 * time.Millisecond, Bounce: 0.16},
	})

	// Compute search bar anchor coordinates so the engine switcher card opens directly beneath the logo button.
	const barH float32 = 42
	clockBlockH := float32(0)
	if showClock {
		clockBlockH = 38 + gap
	}
	gridH := float32(cardRows)*cardTileH + float32(max(0, cardRows-1))*8
	totalStackH := clockBlockH + barH + gap + gridH
	barLeftX := (cardW - contentW) / 2
	barTopY := (cardH-totalStackH)/2 + clockBlockH

	canvas.Children(func() {
		ui.Column(c).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(16, 20).Gap(gap).Children(func() {
			// 1. Minimalist ambient clock (omitted automatically on very compact heights).
			if showClock {
				ui.Text(c, time.Now().Format("15:04")).
					FontSize(30).
					TextColor(txtMain.Alpha(0.88))
			}

			// 2. Unified Search & Address Bar with integrated Search Engine Logo Switcher on the left.
			bar := ui.Row(c).Width(contentW).Height(barH).AlignItems(ui.Center).Gap(8).
				Padding(6, 7).Radius(14).
				Background(barBg).Border(1, barStroke).
				Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.14))
			bar.Children(func() {
				// Clickable Engine Logo button replacing the old magnifying glass.
				engBtn := ui.Box(c.Key("ntp_eng_btn")).Size(38, 30).Radius(9).Cursor(ui.CursorPointer)
				engHov := engBtn.Hovered()
				switch {
				case mw.ntpEngineOpen:
					engBtn.Background(surfaceActive).Border(1, activeStroke)
				case engHov:
					engBtn.Background(surfaceHover)
				default:
					engBtn.Background(surface)
				}
				engBtn.Draw(func(p *ui.Painter, r ui.Rect) {
					drawSearchEngineLogo(p, r.X+14.5, r.Y+r.H/2, 17, activeEngine, favCache, appRef, customEngines, dark, txtMain)
					drawNTPChevron(p, r.X+r.W-7.5, r.Y+r.H/2+0.5, txtMuted, engMenuAnim)
				})
				if engBtn.Clicked() {
					mw.ntpEngineOpen = !mw.ntpEngineOpen
					if mw.win != nil {
						mw.win.Invalidate()
					}
				}

				placeholder := fmt.Sprintf("使用 %s 搜索，或输入网址…", mw.ntpEngine)
				if contentW < 270 {
					placeholder = mw.ntpEngine + " 搜索 / 网址…"
				}
				in := ui.TextInput(c, &mw.ntpInput).Grow(1).Placeholder(placeholder)
				if in.Submitted() {
					mw.ntpEngineOpen = false
					mw.submitNewTabInput()
				}

				goBtn := ui.Box(c.Key("ntp_go")).Size(30, 30).Radius(9).Cursor(ui.CursorPointer)
				goHov := goBtn.Hovered()
				goT := float32(0)
				if goHov {
					goT = 1
				}
				goAnim := goBtn.AnimateTo("hov", goT, iconSpring)
				if goHov || strings.TrimSpace(mw.ntpInput) != "" {
					goBtn.Background(surfaceActive)
				} else {
					goBtn.Background(surface)
				}
				goBtn.Draw(func(p *ui.Painter, r ui.Rect) {
					drawNTPIconGo(p, r.X+r.W/2, r.Y+r.H/2, txtMain.Alpha(0.84+0.14*goAnim), goAnim)
				})
				if goBtn.Clicked() {
					mw.ntpEngineOpen = false
					mw.submitNewTabInput()
				}
			})

			// 3. Shortcut Cards Grid (pure whitespace separation, zero divider lines).
			ui.Column(c).Width(contentW).Gap(8).Children(func() {
				for start := 0; start < maxCards; start += cols {
					end := min(start+cols, maxCards)
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						for i := start; i < end; i++ {
							site := sites[i]
							tile := ui.Box(c.Key(fmt.Sprintf("ntp_tile_%d_%s", i, site.URL))).
								Grow(1).Height(cardTileH).Radius(13).Cursor(ui.CursorPointer)
							hov := tile.Hovered()
							hovT := float32(0)
							if hov {
								hovT = 1
							}
							hAnim := tile.AnimateTo("hov", hovT, iconSpring)
							sc := 1.0 + 0.03*hAnim
							tile.Scale(sc, sc)
							if hov {
								tile.Background(surfaceHover).Border(1, activeStroke.Alpha(0.55))
							} else {
								tile.Background(surface)
							}
							tile.Draw(func(p *ui.Painter, r ui.Rect) {
								const iconS float32 = 26
								iconY := r.Y + 10
								if compactH {
									iconY = r.Y + 7
								}
								ir := rect(r.X+(r.W-iconS)/2, iconY, iconS, iconS)
								var bmp *ui.Bitmap
								if favCache != nil {
									bmp = favCache.getOrFetch(appRef, site.URL)
								}
								if bmp != nil {
									plate := ui.RGBA(255, 255, 255, 0.92)
									if !dark {
										plate = ui.RGBA(255, 255, 255, 0.98)
									}
									p.Fill(ir, plate, 7.5)
									const pad float32 = 3.5
									cr := rect(ir.X+pad, ir.Y+pad, ir.W-pad*2, ir.H-pad*2)
									p.Clip(cr, 5, func() {
										p.Image(bmp, cr, ui.Contain)
									})
								} else {
									p.Fill(ir, surfaceActive, 7.5)
									mono := miniSiteMonogram(site.Name, site.URL)
									mwTxt := measure(p, mono, 13)
									p.Text(ir.X+(ir.W-mwTxt)/2, ir.Y+5, mono, 13, txtMain.Alpha(0.90))
								}

								lbl := sanitizeSummary(site.Name, 8)
								if lbl == "" {
									lbl = sanitizeSummary(shortMiniDomain(site.URL), 8)
								}
								lw := measure(p, lbl, 11)
								ly := iconY + iconS + 6
								p.Clip(rect(r.X+4, ly-1, r.W-8, 17), 0, func() {
									tx := r.X + (r.W-lw)/2
									if tx < r.X+4 {
										tx = r.X + 4
									}
									p.Text(tx, ly, lbl, 11, txtMain.Alpha(0.84+0.12*hAnim))
								})
							})
							if tile.Clicked() {
								mw.navigateToURL(site.URL, true)
							}
						}
						// Fill trailing grid columns invisibly so last row cards keep identical width.
						for pad := end - start; pad < cols; pad++ {
							ui.Box(c).Grow(1).Height(cardTileH).PassThrough()
						}
					})
				}
			})
		})

		// 4. Floating Search Engine Switcher Card anchored directly beneath the left logo button.
		if mw.ntpEngineOpen || engMenuAnim > 0.01 {
			dismiss := ui.Box(c).Absolute().Fill()
			if !mw.ntpEngineOpen {
				dismiss.PassThrough()
			} else if dismiss.Clicked() {
				mw.ntpEngineOpen = false
				if mw.win != nil {
					mw.win.Invalidate()
				}
			}

			menuW := min(contentW, float32(176))
			if menuW < 144 {
				menuW = max(128, contentW)
			}
			const rowH float32 = 34
			estMenuH := float32(12) + float32(len(engines))*rowH + float32(max(0, len(engines)-1))*4
			menuX := clamp32(barLeftX, 10, max(10, cardW-menuW-10))
			menuY := barTopY + barH + 7
			if menuY+estMenuH > cardH-10 {
				menuY = max(10, barTopY-estMenuH-7)
			}

			menuBg := ui.RGBA(24, 24, 30, 0.97)
			menuStroke := ui.RGBA(255, 255, 255, 0.13)
			if !dark {
				menuBg = ui.RGBA(254, 254, 255, 0.98)
				menuStroke = ui.RGBA(0, 0, 0, 0.11)
			}
			sc := 0.92 + 0.08*engMenuAnim
			ty := -8 * (1 - engMenuAnim)

			menu := ui.Column(c).Absolute().
				Left(menuX).Top(menuY).Width(menuW).
				Radius(14).
				Background(menuBg).
				Border(1, menuStroke).
				Shadow(0, 10, 26, 0, ui.RGBA(0, 0, 0, 0.34*engMenuAnim)).
				Padding(6, 6).Gap(4).
				Translate(0, ty).
				Scale(sc, sc).
				Opacity(engMenuAnim)
			if !mw.ntpEngineOpen {
				menu.PassThrough()
			}
			menu.Children(func() {
				for _, eng := range engines {
					e := eng
					selected := strings.EqualFold(mw.ntpEngine, e.Name)
					row := ui.Row(c.Key("ntp_menu_"+e.Name)).
						FillWidth().Height(rowH).Radius(9).
						Padding(0, 8).AlignItems(ui.Center).Gap(8).
						Cursor(ui.CursorPointer)
					hov := row.Hovered()
					switch {
					case selected:
						row.Background(surfaceActive)
					case hov:
						row.Background(surfaceHover)
					}
					row.Children(func() {
						logoBox := ui.Box(c).Size(20, 20)
						logoBox.Draw(func(p *ui.Painter, r ui.Rect) {
							drawSearchEngineLogo(p, r.X+r.W/2, r.Y+r.H/2, 17, e, favCache, appRef, customEngines, dark, txtMain)
						})
						col := txtMain.Alpha(0.84)
						if selected || hov {
							col = txtMain
						}
						lbl := ui.Text(c, sanitizeSummary(e.Name, 12)).FontSize(12).TextColor(col)
						if selected {
							lbl.Bold()
						}
						ui.Spacer(c)
						if selected {
							chk := ui.Box(c).Size(16, 16)
							chk.Draw(func(p *ui.Painter, r ui.Rect) {
								drawNTPCheck(p, r.X+r.W/2, r.Y+r.H/2, txtMain.Alpha(0.92))
							})
						}
					})
					if row.Clicked() {
						mw.ntpEngine = e.Name
						mw.ntpEngineOpen = false
						if mw.win != nil {
							mw.win.Invalidate()
						}
					}
				}
			})
		}
	})
}

// --- Native Quick Shortcut Card Editor Dialog (Edit existing card name/URL or add new) ---

type siteEditorState struct {
	editIdx int // >= 0 edits existing MiniWinQuickSites[editIdx]; < 0 adds a new card
	name    string
	url     string
}

func (m *miniWinManager) openSiteEditor(editIdx int) {
	if m == nil || m.app == nil {
		return
	}
	if m.siteEditorWin != nil && !m.siteEditorWin.IsDestroyed() {
		m.siteEditorWin.Close()
		m.siteEditorWin = nil
	}
	sites := m.app.miniWinQuickSitesList(m.app.cfg)
	st := &siteEditorState{editIdx: editIdx}
	if editIdx >= 0 && editIdx < len(sites) {
		st.name = sites[editIdx].Name
		st.url = sites[editIdx].URL
	} else {
		st.editIdx = -1
	}

	pos := m.app.win.Bounds()
	ew, eh := 368, 178
	ex := pos.X + (width-ew)/2
	ey := pos.Y + 62
	if m.app.isBottomAnchoredNow(m.app.layout()) {
		ey = pos.Y + height - eh - 62
	}
	wa := displayWorkAreaForPoint(pos.X+width/2, pos.Y+height/2)
	clamped := clampMiniCardToWorkArea(miniRect{X: ex, Y: ey, W: ew, H: eh}, wa)

	title := "添加快捷卡片"
	if st.editIdx >= 0 {
		title = "编辑快捷卡片"
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         title,
		X:             clamped.X,
		Y:             clamped.Y,
		Width:         ew,
		Height:        eh,
		Frameless:     true,
		AlwaysOnTop:   true,
		DisableResize: true,
		SkipTaskbar:   true,
		Content:       ui.View(func(c *ui.Context) { m.renderSiteEditor(c, st) }),
	})
	win.OnClosed(func() {
		if m.siteEditorWin == win {
			m.siteEditorWin = nil
		}
	})
	m.siteEditorWin = win
	win.Show()
	win.Focus()
}

func (m *miniWinManager) renderSiteEditor(c *ui.Context, st *siteEditorState) {
	if c.Shortcut(0, ui.KeyEscape) && m.siteEditorWin != nil {
		m.siteEditorWin.Close()
		return
	}
	dark := c.Theme().Dark
	bg := ui.Hex("#18181d")
	stroke := ui.RGBA(255, 255, 255, 0.13)
	txt := ui.Hex("#f4f4f6")
	sub := ui.Hex("#9a9aa4")
	if !dark {
		bg = ui.Hex("#fbfbfc")
		stroke = ui.RGBA(0, 0, 0, 0.12)
		txt = ui.Hex("#18181b")
		sub = ui.Hex("#666670")
	}
	c.Root().Background(bg)

	heading := "添加快捷卡片"
	if st.editIdx >= 0 {
		heading = "编辑快捷卡片"
	}

	commit := func() {
		name := strings.TrimSpace(st.name)
		rawURL := strings.TrimSpace(st.url)
		if name == "" || rawURL == "" {
			return
		}
		normURL := normalizeMiniURLWithEngines(rawURL, m.app.cfg.MiniWinSearchEngine, m.app.cfg.MiniWinCustomEngines)
		site := miniWinSite{Name: name, URL: normURL}
		a := m.app
		apply := func() {
			if len(a.cfg.MiniWinQuickSites) == 0 {
				a.cfg.MiniWinQuickSites = defaultMiniWinSites()
			}
			if st.editIdx >= 0 && st.editIdx < len(a.cfg.MiniWinQuickSites) {
				a.cfg.MiniWinQuickSites[st.editIdx] = site
			} else if len(a.cfg.MiniWinQuickSites) < miniTileMaxCount {
				a.cfg.MiniWinQuickSites = append(a.cfg.MiniWinQuickSites, site)
			}
			if a.draft != nil {
				a.draft.cfg.MiniWinQuickSites = append([]miniWinSite(nil), a.cfg.MiniWinQuickSites...)
				if a.settings != nil {
					a.settings.Invalidate()
				}
			}
			a.saveMiniWinQuickSitesAsync()
			if a.win != nil && !a.win.IsDestroyed() {
				a.win.Invalidate()
			}
			m.invalidateNewTabs()
		}
		if a.win != nil && !a.win.IsDestroyed() {
			a.win.Update(apply)
		} else {
			apply()
		}
		if m.siteEditorWin != nil && !m.siteEditorWin.IsDestroyed() {
			m.siteEditorWin.Close()
		}
	}

	deleteSite := func() {
		a := m.app
		apply := func() {
			if len(a.cfg.MiniWinQuickSites) > 1 && st.editIdx >= 0 && st.editIdx < len(a.cfg.MiniWinQuickSites) {
				a.cfg.MiniWinQuickSites = append(a.cfg.MiniWinQuickSites[:st.editIdx], a.cfg.MiniWinQuickSites[st.editIdx+1:]...)
				if a.draft != nil {
					a.draft.cfg.MiniWinQuickSites = append([]miniWinSite(nil), a.cfg.MiniWinQuickSites...)
					if a.settings != nil {
						a.settings.Invalidate()
					}
				}
				a.saveMiniWinQuickSitesAsync()
				if a.win != nil && !a.win.IsDestroyed() {
					a.win.Invalidate()
				}
				m.invalidateNewTabs()
			}
		}
		if a.win != nil && !a.win.IsDestroyed() {
			a.win.Update(apply)
		} else {
			apply()
		}
		if m.siteEditorWin != nil && !m.siteEditorWin.IsDestroyed() {
			m.siteEditorWin.Close()
		}
	}

	canSave := strings.TrimSpace(st.name) != "" && strings.TrimSpace(st.url) != ""
	canDelete := st.editIdx >= 0 && len(m.app.cfg.MiniWinQuickSites) > 1

	ui.Column(c).Fill().Background(bg).Border(1, stroke).Radius(14).Padding(14, 16).Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Text(c, heading).FontSize(13).Bold().TextColor(txt)
			ui.Spacer(c)
			ui.Text(c, "ESC 关闭").FontSize(10.5).TextColor(sub)
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "外显名称").FontSize(12).TextColor(sub).Width(56)
			inName := ui.TextInput(c, &st.name).Grow(1).Placeholder("如 B站、GitHub")
			if inName.Submitted() && canSave {
				commit()
			}
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "目标网址").FontSize(12).TextColor(sub).Width(56)
			inURL := ui.TextInput(c, &st.url).Grow(1).Placeholder("如 https://www.bilibili.com")
			if inURL.Submitted() && canSave {
				commit()
			}
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if canDelete {
				if ui.Button(c, "删除").Clicked() {
					deleteSite()
				}
			}
			ui.Spacer(c)
			if ui.Button(c, "取消").Clicked() {
				if m.siteEditorWin != nil && !m.siteEditorWin.IsDestroyed() {
					m.siteEditorWin.Close()
				}
			}
			if ui.PrimaryButton(c, "保存").Disabled(!canSave).Clicked() {
				commit()
			}
		})
	})
}
