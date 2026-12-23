package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

var (
	white     = ui.Hex("#fafafa")
	dim       = ui.Hex("#99999f")
	lyricNext = ui.Hex("#7c7c86")
	mint      = ui.Hex("#96efd2")
	black     = ui.Hex("#09090b")
)

func rect(x, y, w, h float32) ui.Rect { return ui.Rect{X: x, Y: y, W: w, H: h} }
func (a *app) action(slot int) {
	if a.track.title == "" && !a.track.playing {
		return
	}
	select {
	case a.actions <- command{slot, a.seekPos, a.track.key()}:
	default:
	}
}

func ctrlCenter(baseX float32, idx int) float32 {
	switch idx {
	case 1:
		return baseX + 106
	case 2:
		return baseX + 174
	default:
		return baseX + 242
	}
}

func hitCtrl(x, y float32) int {
	if y < 115 || y >= 161 {
		return 0
	}
	for i := 1; i <= 3; i++ {
		cx := ctrlCenter(0, i)
		if x >= cx-34 && x <= cx+34 {
			return i
		}
	}
	return 0
}

func (a *app) input(box ui.Element) {
	px, py, over := box.PointerPosition()
	inside := over && a.frame.W > 0 && a.frame.Contains(px, py)
	hitAgent := ""
	hitStack := false
	if over {
		if a.stackActive && a.stackBounds.W > 0 && a.stackBounds.Contains(px, py) {
			hitStack = true
		} else {
			for i, r := range a.agentRects {
				if i < len(a.sources) && a.sources[i] != nil && r.W > 0 && r.Contains(px, py) {
					hitAgent = a.sources[i].Source
					break
				}
			}
		}
	}
	onAgent := hitAgent != "" || hitStack
	onCaption := over && a.captionRect.W > 0 && a.captionRect.Contains(px, py)
	onMiniWin := over && a.miniWinRect.W > 0 && a.miniWinRect.Contains(px, py)
	x := px - a.frame.X
	y := py - a.frame.Y
	pressed, clicked, right := box.Pressed(), box.Clicked(), box.RightClicked()
	if inside || onAgent || onCaption || onMiniWin {
		a.lastAction = time.Now()
	}
	if a.expanded && inside {
		a.hoverBtn = hitCtrl(x, y)
		a.hoverSeek = y >= 86 && y < 115 && a.track.duration > 0
		if pressed {
			a.pressBtn = a.hoverBtn
		} else {
			a.pressBtn = 0
		}
	} else {
		a.hoverBtn = 0
		a.hoverSeek = false
		a.pressBtn = 0
	}

	// Hit-test interactive buttons inside the expanded AI card.
	var hitAction *agentActionHit
	if over && a.openSource != "" {
		for i := range a.agentHits {
			if a.agentHits[i].rect.Contains(px, py) {
				hitAction = &a.agentHits[i]
				break
			}
		}
	}
	if hitAction != nil {
		if hitAction.kind == "select_session" || hitAction.kind == "allow" || hitAction.kind == "deny" || hitAction.kind == "fallback" {
			a.hoverHit = hitAction.kind + "|" + hitAction.id
		} else {
			a.hoverHit = hitAction.kind + "|" + hitAction.source
		}
	} else {
		a.hoverHit = ""
	}
	// Hit-test interactive buttons inside the expanded caption card.
	var hitCapKind string
	if over && a.captionOpen {
		for _, h := range a.captionHits {
			if h.rect.Contains(px, py) {
				hitCapKind = h.kind
				break
			}
		}
	}
	a.captionHover = hitCapKind
	// Hit-test interactive buttons inside the expanded mini-window control card.
	var hitMiniWin *miniWinActionHit
	if over && a.miniWinOpen {
		for i := range a.miniWinHits {
			if a.miniWinHits[i].rect.Contains(px, py) {
				hitMiniWin = &a.miniWinHits[i]
				break
			}
		}
	}
	if hitMiniWin != nil {
		a.miniWinHover = miniWinHitKey(*hitMiniWin)
	} else {
		a.miniWinHover = ""
	}
	// Block right-click inside any island; never open settings on right-click.
	if right && (inside || onAgent || onCaption || onMiniWin) {
		return
	}
	if a.seeking || pressed && inside && a.expanded && y >= 86 && y < 115 && a.track.duration > 0 {
		a.seekPos = int64(max(0, min(1, (x-55)/232)) * float32(a.track.duration))
		if a.seeking && !pressed {
			a.action(seek)
		}
		a.seeking = pressed
		return
	}
	if a.dragIsland(pressed, inside || onAgent || onCaption || onMiniWin || (over && a.fpsRect.W > 0 && a.fpsRect.Contains(px, py))) {
		return
	}
	if a.handleMiniWinTilePointer(px, py, over, pressed, hitMiniWin) {
		return
	}
	if clicked && hitAction != nil {
		a.handleAgentAction(*hitAction)
		return
	}
	if clicked && hitCapKind != "" {
		a.handleCaptionAction(hitCapKind)
		return
	}
	if clicked && hitMiniWin != nil {
		a.handleMiniWinAction(*hitMiniWin)
		return
	}
	if clicked && onCaption {
		a.setCaptionExpanded(!a.captionOpen)
		return
	}
	if clicked && onMiniWin {
		if time.Now().Before(a.miniTileSuppressClickUntil) {
			return
		}
		a.setMiniWinExpanded(!a.miniWinOpen)
		return
	}
	if clicked && hitStack {
		a.stackOpen = true
		a.lastAction = time.Now()
		a.startOutsideWatch()
		a.win.Invalidate()
		return
	}
	if clicked && onAgent {
		if a.alerts != nil {
			a.alerts.clearAutoOpen()
		}
		if a.openSource == hitAgent {
			a.setExpanded(false, "")
		} else {
			a.setExpanded(false, hitAgent)
		}
		return
	}
	if !inside || !clicked {
		return
	}
	// Swallow clicks in the seekbar band so near-misses don't collapse the island.
	if a.expanded && y >= 86 && y < 115 {
		return
	}
	// Swallow clicks in the control band and dispatch hit button.
	if a.expanded && y >= 115 && y < 165 {
		if a.track.title == "" && !a.track.playing {
			return
		}
		switch hitCtrl(x, y) {
		case 1:
			a.prevClick = time.Now()
			a.action(previous)
		case 2:
			a.optimisticPlaying = !a.isPlaying()
			a.optimisticUntil = time.Now().Add(1200 * time.Millisecond)
			a.action(toggle)
		case 3:
			a.nextClick = time.Now()
			a.action(next)
		}
		return
	}
	a.setExpanded(!a.expanded, "")
}

func (a *app) findSource(src string) *harness {
	for _, s := range a.sources {
		if s != nil && s.Source == src {
			return s
		}
	}
	return nil
}

func (a *app) showAgentToast(msg string) {
	a.toastMsg = msg
	a.toastUntil = time.Now().Add(2 * time.Second)
	a.win.Invalidate()
}

func (a *app) handleAgentAction(hit agentActionHit) {
	h := a.findSource(hit.source)
	switch hit.kind {
	case "focus":
		if focusOrLaunchAgent(h, a.cfg.PreferDeepLink) {
			a.showAgentToast("已切换窗口")
		} else {
			a.showAgentToast("未找到窗口")
		}
	case "folder":
		if h != nil && openAgentFolder(h.Cwd) {
			a.showAgentToast("已打开目录")
		}
	case "copy":
		if h != nil {
			copyAgentText(formatAgentSummary(h))
			a.copiedUntil = time.Now().Add(1500 * time.Millisecond)
			a.win.Invalidate()
		}
	case "refresh":
		a.requestQuotaRefresh(hit.source)
		a.showAgentToast("正在刷新额度")
	case "prompt":
		a.openQuickPrompt(h)
	case "sessions":
		if a.sessionsMenuOpen == hit.source {
			a.sessionsMenuOpen = ""
		} else {
			a.sessionsMenuOpen = hit.source
		}
		a.win.Invalidate()
	case "select_session":
		a.prefMu.Lock()
		if a.preferredSessions == nil {
			a.preferredSessions = make(map[string]string)
		}
		a.preferredSessions[hit.source] = hit.id
		a.prefMu.Unlock()
		a.sessionsMenuOpen = ""
		a.pingMonitor()
		a.showAgentToast("已切换会话")
	case "dismiss":
		if a.alerts != nil {
			a.alerts.dismiss(h)
		}
		a.setExpanded(false, "")
	case "allow", "deny", "fallback":
		if a.bridge != nil && a.bridge.resolve(hit.id, hit.kind) {
			if a.stats != nil {
				a.stats.recordApproval(hit.source)
			}
			switch hit.kind {
			case "allow":
				a.showAgentToast("已允许")
			case "deny":
				a.showAgentToast("已拒绝")
			default:
				a.showAgentToast("已交回原窗口")
				_ = focusOrLaunchAgent(h, a.cfg.PreferDeepLink)
			}
			if a.alerts != nil {
				a.alerts.clearAutoOpen()
			}
			if hit.kind != "fallback" {
				a.setExpanded(false, "")
			}
		}
	}
}

func (a *app) island(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	box := ui.Box(c).Fill()
	a.input(box)
	cfg := a.layout()
	t := a.track
	playing := a.isPlaying()
	now := time.Now()
	pal, fadeT, fading := a.samplePalette(now)

	// Prompt idle auto-collapse even when paused or when no media events arrive.
	hasPending := a.bridge != nil && a.openSource != "" && a.bridge.pendingFor(a.openSource) != nil
	if a.cfg.IdleCollapse && (a.expanded || a.openSource != "" || a.captionOpen || a.miniWinOpen) && !a.lastAction.IsZero() && !a.seeking && a.drag == nil && !a.miniTileDragging && !a.miniTilePressActive && !hasPending {
		if time.Since(a.lastAction).Seconds() > a.cfg.IdleSeconds {
			a.setExpanded(false, "")
		} else {
			c.After(150 * time.Millisecond)
		}
	}

	pos := t.position(now)
	if a.seeking {
		pos = a.seekPos
	}
	clock := pos + int64(a.cfg.playerOffset(t)+a.cfg.songOffset(t))
	v, end := a.lyrics.current(clock)
	label := v.Text
	if label == "" {
		label = t.title
	}
	if t.title == "" {
		label = a.mediaLabel()
		if label == "" {
			label = "等待播放"
		}
	}
	base := float32(cfg.PillWidth)
	size := 14 * base / 68
	textWidth, _ := c.MeasureText(8192, ui.Span{Text: label, Size: size})
	lyricPillW := base
	if cfg.Style == styles[0] {
		lyricPillW = max(base, min(438, textWidth+base/2+20))
	}

	sources := a.sources
	effectiveMode := cfg.AgentMode
	if cfg.AgentMode == agentModes[5] {
		effectiveMode = cfg.StackExpandMode
		if effectiveMode == "" {
			effectiveMode = agentModes[0]
		}
	}
	agentWidths := make([]float32, len(sources))
	measureCtx := func(s string, sz float32) float32 {
		w, _ := c.MeasureText(8192, ui.Span{Text: s, Size: sz})
		return w
	}
	for i, s := range sources {
		agentWidths[i] = measureAgentPillWidthCfg(cfg, effectiveMode, s, a.agentIcon(s.Source) != nil, measureCtx)
	}
	fpsPillW, fpsLabel := fpsPill(cfg, a.fsInfo.Active, a.fpsSnap)
	showCaption := a.shouldShowCaption(cfg)
	forceCover := a.forceMediaCoverOnly(cfg)
	var capPillW float32
	if showCaption {
		capText, _, _, _ := a.captionPillDisplay(cfg)
		cw, _ := c.MeasureText(8192, ui.Span{Text: capText, Size: 12.5})
		capPillW = max(captionPillMinW, min(float32(cfg.CaptionMaxWidth), cw+28))
	}
	showMiniWin := a.shouldShowMiniWin(cfg)
	var miniWinPillW float32
	if showMiniWin {
		miniWinPillW = a.miniWinPillWidth(base / 2)
	}
	tgt := a.computeTargetsAll(cfg, base, lyricPillW, a.expanded, a.openSource, sources, agentWidths, fpsPillW, showCaption, capPillW, a.captionOpen, forceCover, showMiniWin, miniWinPillW, a.miniWinOpen)
	a.stackActive = tgt.stacked
	a.stackBounds = tgt.stackBounds
	const morphDur = 260 * time.Millisecond

	mx := box.Animate("mx", tgt.media.X, morphDur)
	my := box.Animate("my", tgt.media.Y, morphDur)
	mw := box.Animate("mw", tgt.media.W, morphDur)
	mh := box.Animate("mh", tgt.media.H, morphDur)
	mr := box.Animate("mr", tgt.mediaRad, morphDur)
	mm := box.Animate("mm", tgt.mediaMorph, morphDur)

	nAgents := len(sources)
	agentRects := make([]ui.Rect, nAgents)
	agentRads := make([]float32, nAgents)
	agentMorphs := make([]float32, nAgents)
	for i, s := range sources {
		k := s.Source
		ax := box.Animate("ax-"+k, tgt.agents[i].X, morphDur)
		ay := box.Animate("ay-"+k, tgt.agents[i].Y, morphDur)
		aw := box.Animate("aw-"+k, tgt.agents[i].W, morphDur)
		ah := box.Animate("ah-"+k, tgt.agents[i].H, morphDur)
		ar := box.Animate("ar-"+k, tgt.agentRads[i], morphDur)
		am := box.Animate("am-"+k, tgt.agentMorphs[i], morphDur)
		agentRects[i] = rect(ax, ay, aw, ah)
		agentRads[i] = ar
		agentMorphs[i] = am
	}

	var playTarget float32
	if playing {
		playTarget = 1
	}
	playAnim := box.Animate("playState", playTarget, 300*time.Millisecond)

	var seekTarget float32
	if a.seeking {
		seekTarget = 1
	} else if a.hoverSeek {
		seekTarget = 0.62
	}
	seekAnim := box.Animate("seekThumb", seekTarget, 140*time.Millisecond)

	var btnHover [3]float32
	var btnScale [3]float32
	for i := 0; i < 3; i++ {
		var ht float32
		if a.hoverBtn == i+1 {
			ht = 1
		}
		st := float32(1)
		if a.pressBtn == i+1 {
			st = 0.90
		} else if a.hoverBtn == i+1 {
			st = 1.06
		}
		btnHover[i] = box.Animate(fmt.Sprintf("bh%d", i), ht, 120*time.Millisecond)
		btnScale[i] = box.Animate(fmt.Sprintf("bs%d", i), st, 130*time.Millisecond)
	}

	glowActive := pal.hasMedia && pal.artMix > 0.005
	a.advanceGlow(now, playing, a.expanded, glowActive)

	anyAgentPulse := hasPending || now.Before(a.toastUntil) || now.Before(a.copiedUntil)
	if !anyAgentPulse {
		for _, s := range sources {
			if s != nil && (s.Stage == "waiting" || s.Stage == "error" || s.Stage == "retrying") {
				anyAgentPulse = true
				break
			}
		}
	}
	if showCaption && a.captionOpen {
		_, _, _, wantCapPulse := a.captionPillDisplay(cfg)
		if wantCapPulse {
			anyAgentPulse = true
		}
	}
	if showMiniWin && ((a.miniWins != nil && a.miniWins.anyAudible()) || a.miniIconAnimating || (a.miniWinOpen && (a.miniTilePressActive || a.miniTileDragging || a.miniTileAnimating))) {
		anyAgentPulse = true
	}
	animGlow := a.expanded && glowActive && (playing || (playAnim > 0.01 && playAnim < 0.99))
	if (playing && (a.expanded || cfg.Style == styles[0])) || fading || animGlow || anyAgentPulse ||
		time.Since(a.prevClick) < 260*time.Millisecond || time.Since(a.nextClick) < 260*time.Millisecond {
		c.After(time.Second / 60)
	}

	// Move with the rest of the row, never animate size or visibility.
	fpsRect := tgt.fps
	if fpsRect.W > 0 {
		fpsRect.X = box.Animate("fx", tgt.fps.X, morphDur)
		fpsRect.Y = box.Animate("fy", tgt.fps.Y, morphDur)
	}

	var capRect ui.Rect
	var capRad, capMorph float32
	if showCaption {
		cx := box.Animate("capx", tgt.caption.X, morphDur)
		cy := box.Animate("capy", tgt.caption.Y, morphDur)
		cw := box.Animate("capw", tgt.caption.W, morphDur)
		ch := box.Animate("caph", tgt.caption.H, morphDur)
		capRad = box.Animate("capr", tgt.captionRad, morphDur)
		capMorph = box.Animate("capm", tgt.captionMorph, morphDur)
		capRect = rect(cx, cy, cw, ch)
	}

	var mwRect ui.Rect
	var mwRad, mwMorph float32
	if showMiniWin {
		mwx := box.Animate("mwx", tgt.miniWin.X, morphDur)
		mwy := box.Animate("mwy", tgt.miniWin.Y, morphDur)
		mww := box.Animate("mww", tgt.miniWin.W, morphDur)
		mwh := box.Animate("mwh", tgt.miniWin.H, morphDur)
		mwRad = box.Animate("mwr", tgt.miniWinRad, morphDur)
		mwMorph = box.Animate("mwm", tgt.miniWinMorph, morphDur)
		mwRect = rect(mwx, mwy, mww, mwh)
	}

	mediaRect := rect(mx, my, mw, mh)
	rad := min(mediaRect.H/2, mr)
	a.applyShapes(mediaRect, agentRects, fpsRect, capRect, mwRect)

	hasMsg := now.Before(a.expires)
	lyric := v.Text
	lyricVerse := v
	if lyric == "" {
		lyric = a.lyrics.Source
	}
	if hasMsg {
		lyric = a.message
		lyricVerse = verse{}
	}
	var nextVerse verse
	if !hasMsg && v.Text != "" {
		n, _ := a.lyrics.current(end)
		if n.At > v.At {
			nextVerse = n
		}
	}
	cardAlpha := max(0, min(1, (mm-0.35)/0.45))
	hasTwoLine := cfg.TwoLineLyrics && mm > 0.35 && nextVerse.At > lyricVerse.At && lyricVerse.Text != "" && !hasMsg
	glowScale := float32(0)
	if cfg.AmbientGlow {
		glowScale = clamp32(float32(cfg.GlowIntensity), 0.2, 1.0)
	}
	eff := pal.artMix * clamp32((mm-0.04)/0.60, 0, 1) * glowScale
	energy := clamp32(playAnim, 0, 1)

	box.Draw(func(p *ui.Painter, _ ui.Rect) {
		th := a.islandTheme(cfg)
		var allHits []agentActionHit
		if tgt.stacked {
			anyAlert := false
			alertCol := th.warn
			pulse := float32(0.5 + 0.5*math.Sin(float64(now.UnixNano())/1e9*5.2))
			for _, s := range sources {
				if s == nil {
					continue
				}
				var pend *pendingApproval
				if a.bridge != nil {
					pend = a.bridge.pendingFor(s.Source)
				}
				if pend != nil || ((s.Stage == "waiting" || s.Stage == "error" || s.Stage == "retrying") && (a.alerts == nil || !a.alerts.isDismissed(s))) {
					anyAlert = true
					alertCol = stageColorFor(s.Stage, th)
					if s.Stage == "waiting" || pend != nil {
						alertCol = th.warn
						break
					}
				}
			}
			n := len(tgt.stackOrder)
			for pos, idx := range tgt.stackOrder {
				s := sources[idx]
				depth := n - 1 - pos
				isFront := pos == n-1
				ov := 0
				if isFront {
					ov = tgt.stackOverflow
				}
				a.drawStackedCard(p, s, a.agentIconThemed(s.Source, th.light), agentRects[idx], agentRads[idx], depth, isFront, anyAlert, alertCol, ov, pulse, cfg)
			}
		} else {
			for i, s := range sources {
				if h := a.drawAgent(p, s, agentRects[i], agentRads[i], agentMorphs[i], agentWidths[i], effectiveMode); len(h) > 0 {
					allHits = append(allHits, h...)
				}
			}
		}
		a.agentHits = allHits
		if fpsRect.W > 8 && fpsRect.H > 8 && fpsLabel != "" {
			fRad := fpsRect.H / 2
			p.Fill(fpsRect, a.islandSurfaceColor(cfg), fRad)
			if (a.isTaskbarModeNow(cfg) && cfg.TaskbarBgMatch) || th.light {
				p.Stroke(fpsRect, th.border, fRad, 1)
			}
			fc := th.mint
			if !a.fpsSnap.Active {
				fc = th.textSub
			} else if float64(a.fpsSnap.Value) < cfg.FPSWarnLow {
				fc = th.quotaErr
			} else if float64(a.fpsSnap.Value) < cfg.FPSWarnMid {
				fc = th.warn
			}
			lw := measure(p, fpsLabel, 11.5)
			p.Text(fpsRect.X+(fpsRect.W-lw)/2, fpsRect.Y+(fpsRect.H-15)/2, fpsLabel, 11.5, fc)
		}
		if showCaption && capRect.W > 8 && capRect.H > 8 {
			a.captionHits = a.drawCaption(p, capRect, min(capRect.H/2, capRad), capMorph, cfg, now)
		} else {
			a.captionHits = nil
		}
		if showMiniWin && mwRect.W > 8 && mwRect.H > 8 {
			a.miniWinHits = a.drawMiniWinIsland(p, mwRect, min(mwRect.H/2, mwRad), mwMorph, cfg, now)
		} else {
			a.miniWinHits = nil
		}
		if mediaRect.W <= 1 || mediaRect.H <= 1 {
			return
		}
		if ((playing || playAnim > 0.01) && (a.expanded || cfg.Style == styles[1] || t.art == nil)) || fading || animGlow {
			p.AnimationFrameRate(60)
		}
		surf := a.islandSurfaceColor(cfg)
		baseMix := max(pal.artMix*0.45*glowScale, eff*0.92)
		if th.light {
			baseMix = eff * 0.96
		}
		useLightMedia := th.light && eff <= 0.005
		mediaPal := pal
		if useLightMedia {
			mediaPal = lightSongPalette(pal, surf, th)
		}
		p.Fill(mediaRect, surf.MixOklab(pal.cardBase.Alpha(float32(surf.A)/255), baseMix), rad)
		if (a.isTaskbarModeNow(cfg) && cfg.TaskbarBgMatch && mm < 0.35) || (th.light && mm < 0.35) || (showCaption && forceCover && mm < 0.35) {
			strokeCol := white.Alpha(0.18)
			if th.light {
				strokeCol = th.border
			}
			p.Stroke(mediaRect, strokeCol, rad, 1)
		}
		p.Clip(mediaRect, rad, func() {
			if eff > 0.005 {
				a.drawAmbientLight(p, mediaRect, pal, eff, energy, fadeT, fading)
			}
			x, y, w := mediaRect.X, mediaRect.Y, mediaRect.W
			pillH := base / 2
			circleLike := w < pillH+12 && mm < 0.25
			const collapsedPad float32 = 14
			side := (pillH - collapsedPad) + (63-(pillH-collapsedPad))*mm
			cx := x + collapsedPad/2 + (18-collapsedPad/2)*mm
			if circleLike {
				cx = x + (w-side)/2
			}
			cy := y + collapsedPad/2 + (17-collapsedPad/2)*mm
			if circleLike {
				cy = y + (mediaRect.H-side)/2
			}
			r := rect(cx, cy, side, side)
			covRad := 5 + 6*mm
			if !(circleLike && t.art == nil) {
				if mm > 0.08 && pal.hasMedia {
					p.Shadow(r, covRad, 0, 5, 11, 0, ui.RGBA(0, 0, 0, 0.48*mm))
					if eff > 0.01 {
						p.Shadow(r, covRad, 0, 3, 15, 0, pal.glowA.Alpha((0.36+0.18*energy)*eff))
					}
				}
				p.Clip(r, covRad, func() { p.Image(a.cover, r, ui.Cover) })
				if mm > 0.10 {
					p.Stroke(r, th.tint.Alpha(0.16*mm), covRad, 1)
				}
			} else {
				bars(p, x+w/2-9.5, y+mediaRect.H/2, playAnim, mediaPal, 1)
			}
			// Pill layer
			if mm < 0.65 && !circleLike && w > pillH+14 {
				switch cfg.Style {
				case styles[1]:
					bars(p, x+w-30, y+mediaRect.H/2, playAnim, mediaPal, 1)
				case styles[2]:
					ring(p, x+w-18, y+mediaRect.H/2, pos, t.duration, mediaPal)
				default:
					line(p, rect(x+pillH+5, y+mediaRect.H/2-size*.7, w-pillH-15, size*1.6), size, label, v, clock, end, a.cfg.Highlight, mediaPal, 1)
				}
			}
			// Expanded card layer
			if mm > 0.35 {
				a.card(p, x, y, pos, lyric, lyricVerse, clock, end, cardAlpha, playAnim, seekAnim, mediaPal, btnHover, btnScale, hasTwoLine)
			}
		})
		if eff <= 0.005 {
			if pal.hasArt && pal.artMix > 0.01 && mm <= 0.35 {
				if th.light {
					p.Stroke(mediaRect, th.border, rad, 1)
				} else {
					p.Stroke(mediaRect, pal.rimLight.Alpha(0.16*pal.artMix), rad, 1)
				}
			} else if mm > 0.35 {
				p.Stroke(mediaRect, th.cardBorder.Alpha(cardAlpha), rad, 1)
			}
		}
	})

	if mediaRect.W > 1 && mediaRect.H > 1 && (eff > 0.005 || hasTwoLine) {
		box.Children(func() {
			// Pixel-perfect squircle conic rim light + soft inner edge glow when expanded with album art.
			if eff > 0.005 {
				rimAlpha := (0.36 + 0.28*energy) * eff
				angle := float32(math.Mod(a.glowPhase*26, 360))
				ui.Box(c).Absolute().Left(mediaRect.X).Top(mediaRect.Y).Size(mediaRect.W, mediaRect.H).Radius(rad).
					InsetShadow(0, 1, 20, -4, pal.glowA.Alpha((0.18+0.14*energy)*eff)).
					Border(1.25, ui.Color{}).
					BorderConicGradient(ui.ConicGradient{
						Angle: angle,
						Oklab: true,
						Stops: []ui.GradientStop{
							{Color: pal.rimLight.Alpha(0.74 * rimAlpha), At: 0.0},
							{Color: pal.accent.Alpha(0.48 * rimAlpha), At: 0.14},
							{Color: pal.glowB.Alpha(0.14 * rimAlpha), At: 0.33},
							{Color: pal.accent2.Alpha(0.56 * rimAlpha), At: 0.50},
							{Color: pal.glowA.Alpha(0.14 * rimAlpha), At: 0.68},
							{Color: pal.glowC.Alpha(0.32 * rimAlpha), At: 0.85},
							{Color: pal.rimLight.Alpha(0.74 * rimAlpha), At: 1.0},
						},
					}).PassThrough()
			}
			// True alpha-masked two-line lyric peek so the next line fades cleanly into the ambient lighting.
			if hasTwoLine {
				peekPal := pal
				if a.isLightTheme(cfg) && eff <= 0.005 {
					peekPal = lightSongPalette(pal, a.islandSurfaceColor(cfg), a.islandTheme(cfg))
				}
				ui.Box(c).Absolute().Left(mediaRect.X).Top(mediaRect.Y).Size(mediaRect.W, mediaRect.H).Radius(rad).Clip().PassThrough().Children(func() {
					ui.Box(c).Absolute().Left(94).Top(52).Size(234, 32).
						MaskLinearGradient(ui.LinearGradient{
							Angle: 180,
							Stops: []ui.GradientStop{
								{Color: black, At: 0.0},
								{Color: black, At: 0.66},
								{Color: ui.Transparent, At: 1.0},
							},
						}).PassThrough().Draw(func(p *ui.Painter, lr ui.Rect) {
						line(p, rect(lr.X, lr.Y+1, lr.W, 17), 12.5, lyric, lyricVerse, clock, end, a.cfg.Highlight, peekPal, cardAlpha)
						p.Text(lr.X, lr.Y+18, nextVerse.Text, 12.5, peekPal.lyricNext.Alpha(cardAlpha*0.92))
					})
				})
			}
		})
	}
}

func (a *app) drawAmbientLight(p *ui.Painter, r ui.Rect, pal songPalette, eff, energy, fadeT float32, fading bool) {
	phase := a.glowPhase
	// Layer 1: heavily blurred album artwork texture with slow breathing drift while playing.
	ambAlpha := (0.24 + 0.15*energy) * eff
	zoom := float32(1.24 + 0.04*math.Sin(phase*0.41))
	panX := float32(math.Sin(phase*0.29)) * 18
	panY := float32(math.Cos(phase*0.23)) * 11
	aw := r.W * zoom
	ah := aw
	dst := rect(r.X+(r.W-aw)/2+panX, r.Y+(r.H-ah)/2+panY, aw, ah)
	if fading && a.ambientPrev != nil && a.ambient != nil {
		p.ImageRegion(a.ambientPrev, ui.Rect{}, dst, ui.ImageOptions{Tint: white.Alpha(ambAlpha * (1 - fadeT))})
		p.ImageRegion(a.ambient, ui.Rect{}, dst, ui.ImageOptions{Tint: white.Alpha(ambAlpha * fadeT)})
	} else if a.ambient != nil {
		p.ImageRegion(a.ambient, ui.Rect{}, dst, ui.ImageOptions{Tint: white.Alpha(ambAlpha)})
	} else if fading && a.ambientPrev != nil {
		p.ImageRegion(a.ambientPrev, ui.Rect{}, dst, ui.ImageOptions{Tint: white.Alpha(ambAlpha * (1 - fadeT))})
	}

	// Layer 2: multi-tone Oklab radial light orbs (static when paused, orbiting when playing).
	orbStops := func(c ui.Color, peak float32) []ui.GradientStop {
		return []ui.GradientStop{
			{Color: c.Alpha(peak), At: 0.0},
			{Color: c.Alpha(peak * 0.56), At: 0.36},
			{Color: c.Alpha(peak * 0.18), At: 0.68},
			{Color: ui.Transparent, At: 1.0},
		}
	}
	// Key light anchoring behind the album artwork.
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{
			X: 0.20 + 0.07*float32(math.Sin(phase*0.47)),
			Y: 0.34 + 0.09*float32(math.Cos(phase*0.39)),
		},
		Radius: 215 + 18*float32(math.Sin(phase*0.83)),
		Oklab:  true,
		Stops:  orbStops(pal.glowA, (0.34+0.18*energy)*eff),
	}, 0)
	// Counter-light illuminating the lyrics and waveform side.
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{
			X: 0.80 + 0.09*float32(math.Cos(phase*0.41+1.4)),
			Y: 0.60 + 0.14*float32(math.Sin(phase*0.34+0.8)),
		},
		Radius: 230 + 22*float32(math.Cos(phase*0.71)),
		Oklab:  true,
		Stops:  orbStops(pal.glowB, (0.25+0.15*energy)*eff),
	}, 0)
	// Tertiary harmonic aura weaving beneath the progress bar and transport controls.
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{
			X: 0.50 + 0.19*float32(math.Sin(phase*0.31+2.5)),
			Y: 0.88 + 0.08*float32(math.Cos(phase*0.53)),
		},
		Radius: 165 + 16*float32(math.Sin(phase*1.12)),
		Oklab:  true,
		Stops:  orbStops(pal.glowC, (0.14+0.13*energy)*eff),
	}, 0)

	// Layer 3: contrast-protecting vertical depth scrim so text stays sharp on bright covers.
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Oklab: true,
		Stops: []ui.GradientStop{
			{Color: pal.cardBase.Alpha(0.14 * eff), At: 0.0},
			{Color: pal.cardBase.Alpha(0.28 * eff), At: 0.50},
			{Color: pal.cardBase.Alpha(0.48 * eff), At: 1.0},
		},
	}, 0)

	// Layer 4: subtle glass specular top edge and slow diagonal caustic sheen.
	sweep := float32(0.5 + 0.32*math.Sin(phase*0.48))
	sheenA := (0.045 + 0.045*energy) * eff
	p.FillGradient(r, ui.LinearGradient{
		Angle: 118,
		Oklab: true,
		Stops: []ui.GradientStop{
			{Color: ui.Transparent, At: max(0, sweep-0.28)},
			{Color: pal.rimLight.Alpha(sheenA), At: sweep},
			{Color: ui.Transparent, At: min(1, sweep+0.28)},
		},
	}, 0)
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: white.Alpha((0.08 + 0.04*energy) * eff), At: 0.0},
			{Color: pal.accent.Alpha(0.03 * eff), At: 0.18},
			{Color: ui.Transparent, At: 0.44},
		},
	}, 0)
}

func measure(p *ui.Painter, s string, size float32) float32 {
	w, _ := p.MeasureText(8192, ui.Span{Text: s, Size: size})
	return w
}

func line(p *ui.Painter, r ui.Rect, size float32, s string, v verse, clock, end int64, words bool, pal songPalette, alpha float32) {
	total := measure(p, s, size)
	fill := total
	if v.Text != "" {
		fill = total * min(1, max(0, float32(clock-v.At)/float32(max(1, end-v.At))))
		if words && len(v.Words) > 0 {
			var done strings.Builder
			fill = 0
			for _, w := range v.Words {
				if clock >= w.At+w.Length {
					done.WriteString(w.Text)
					continue
				}
				fill = measure(p, w.Text, size) * min(1, max(0, float32(clock-w.At)/float32(max(1, w.Length))))
				break
			}
			fill += measure(p, done.String(), size)
		}
	}
	start := r.X
	if total > r.W && v.Text != "" {
		start -= min(total-r.W, max(0, fill-r.W*.62))
	}
	p.Clip(r, 0, func() {
		p.Text(start, r.Y, s, size, pal.lyricDim.Alpha(alpha))
		if fill > 0 {
			p.Clip(rect(start, r.Y, fill+0.3, r.H), 0, func() {
				p.Text(start, r.Y, s, size, pal.lyricLit.Alpha(alpha))
			})
		}
	})
}

func bars(p *ui.Painter, x, y, playAnim float32, pal songPalette, alpha float32) {
	t := float64(time.Now().UnixNano()) / 1e9
	freqs := [4]float64{5.2, 6.8, 5.9, 7.4}
	phases := [4]float64{0.0, 1.7, 3.1, 4.6}
	maxExtra := [4]float64{10.5, 12.5, 11.5, 9.0}
	rest := [4]float32{4.5, 8.0, 6.0, 4.5}
	for i := 0; i < 4; i++ {
		w1 := 0.5 + 0.5*math.Sin(t*freqs[i]+phases[i])
		w2 := 0.5 + 0.5*math.Sin(t*freqs[i]*0.57+phases[i]*1.9+1.1)
		amp := w1*0.65 + w2*0.35
		amp = amp * amp * (3 - 2*amp)
		h := rest[i] + float32(amp*maxExtra[i])*playAnim
		barRect := rect(x+5.5*float32(i), y-h/2, 3, h)
		baseCol := pal.accent.MixOklab(pal.accent2, float32(i)/3)
		topCol := baseCol.MixOklab(white, 0.24)
		if pal.hasArt && playAnim > 0.05 {
			p.Shadow(barRect, 1.5, 0, 0, 5, 0, baseCol.Alpha(0.34*playAnim*alpha))
		}
		p.FillGradient(barRect, ui.LinearGradient{
			From:  topCol.Alpha(alpha),
			To:    baseCol.Alpha(alpha),
			Angle: 180,
			Oklab: true,
		}, 1.5)
	}
}

func ring(p *ui.Painter, x, y float32, pos, duration int64, pal songPalette) {
	const rad float32 = 7.5
	const strokeW float32 = 2.0
	p.Stroke(rect(x-rad-strokeW/2, y-rad-strokeW/2, (rad+strokeW/2)*2, (rad+strokeW/2)*2), pal.trackBg, rad+strokeW/2, strokeW)
	if duration <= 0 || pos <= 0 {
		return
	}
	frac := clamp32(float32(pos)/float32(duration), 0, 1)
	strokeArc(p, x, y, rad, -90, 360*frac, strokeW, pal.accent)
	ang := float64(-90+360*frac) * math.Pi / 180
	hx := x + rad*float32(math.Cos(ang))
	hy := y + rad*float32(math.Sin(ang))
	head := rect(hx-1.5, hy-1.5, 3, 3)
	if pal.hasArt {
		p.Shadow(head, 1.5, 0, 0, 4, 0, pal.accent.Alpha(0.45))
	}
	p.Fill(head, pal.accent2.MixOklab(white, 0.35), 1.5)
}

func stamp(ms int64) string { return fmt.Sprintf("%d:%02d", ms/60000, ms/1000%60) }

func vectorTriangle(p *ui.Painter, cx, cy, dir, halfW, halfH float32, c ui.Color) {
	var path ui.Path
	path.MoveTo(cx-dir*halfW, cy-halfH).
		LineTo(cx+dir*halfW, cy).
		LineTo(cx-dir*halfW, cy+halfH).
		Close()
	p.FillPath(&path, c)
}

func nudgeOffset(at time.Time, dir float32) float32 {
	if at.IsZero() {
		return 0
	}
	d := time.Since(at).Seconds()
	if d < 0 || d > 0.24 {
		return 0
	}
	return dir * float32(math.Sin(d/0.24*math.Pi)) * 3.5
}

func (a *app) card(p *ui.Painter, x, y float32, pos int64, lyric string, v verse, clock, end int64, alpha, playAnim, seekAnim float32, pal songPalette, btnHover, btnScale [3]float32, skipLyrics bool) {
	t := a.track
	title, artist := a.mediaLabel(), t.artist
	if title != "" && t.title == "" {
		artist = "播放器未提供标题"
	} else if title == "" {
		title = "WinIslandPlus"
		artist = "点击托盘图标打开设置"
	}
	p.Clip(rect(x+94, y+12, 206, 43), 0, func() {
		p.Text(x+94, y+13, title, 16, pal.titleText.Alpha(alpha))
		p.Text(x+94, y+35, artist, 12, pal.subText.Alpha(alpha))
	})
	bars(p, x+309, y+29, playAnim, pal, alpha)
	if !skipLyrics {
		line(p, rect(x+94, y+53, 234, 18), 12.5, lyric, v, clock, end, a.cfg.Highlight, pal, alpha)
	}

	if t.title == "" && !t.playing {
		hint := "请在播放器中控制播放"
		p.Text(x+(cardWidth-measure(p, hint, 12))/2, y+118, hint, 12, pal.subText.Alpha(alpha))
		return
	}
	leftTime := stamp(pos)
	rightTime := "−" + stamp(max(0, t.duration-pos))
	p.Text(x+18, y+92.5, leftTime, 11, pal.subText.Alpha(0.90*alpha))
	rw := measure(p, rightTime, 11)
	p.Text(x+330-rw, y+92.5, rightTime, 11, pal.subText.Alpha(0.90*alpha))

	trackRect := rect(x+55, y+99, 232, 4)
	p.Fill(trackRect, pal.trackBg.Alpha(alpha), 2)
	if t.duration > 0 {
		frac := clamp32(float32(pos)/float32(t.duration), 0, 1)
		w := trackRect.W * frac
		if w > 0.5 {
			fillRect := rect(trackRect.X, trackRect.Y, w, 4)
			if pal.hasArt {
				energy := clamp32(playAnim, 0, 1)
				p.Shadow(fillRect, 2, 0, 0, 6+2*energy, 0, pal.accent.Alpha((0.28+0.14*energy+0.14*seekAnim)*alpha))
			}
			p.FillGradient(fillRect, ui.LinearGradient{
				From:  pal.accent2.Alpha(alpha),
				To:    pal.accent.Alpha(alpha),
				Angle: 90,
				Oklab: true,
			}, 2)
		}
		knob := 6 + 5*seekAnim
		kx := trackRect.X + w
		ky := trackRect.Y + 2
		knobRect := rect(kx-knob/2, ky-knob/2, knob, knob)
		if pal.hasArt || seekAnim > 0.05 {
			p.Shadow(knobRect, knob/2, 0, 0, 5+4*seekAnim, 0, pal.accent.Alpha((0.35+0.30*seekAnim)*alpha))
		}
		p.Fill(knobRect, pal.titleText.Alpha((0.88+0.12*seekAnim)*alpha), knob/2)
	}

	cy := y + 138
	for i := 0; i < 3; i++ {
		cx := ctrlCenter(x, i+1)
		sc := btnScale[i]
		p.Transform(ui.Scaling(sc, sc), cx, cy, func() {
			if i == 1 {
				// Center play/pause subtle glass puck so controls feel grounded over the ambient glow.
				puck := rect(cx-22, cy-22, 44, 44)
				puckBg := (0.09 + 0.09*btnHover[i]) * alpha
				p.Fill(puck, pal.btnHover.Alpha(puckBg), 22)
				p.Stroke(puck, pal.rimLight.Alpha((0.12+0.18*btnHover[i])*alpha), 22, 1)
			} else if bgAlpha := btnHover[i] * 0.15 * alpha; bgAlpha > 0.004 {
				pill := rect(cx-30, cy-20, 60, 40)
				p.Fill(pill, pal.btnHover.Alpha(bgAlpha), 14)
				p.Stroke(pill, white.Alpha(btnHover[i]*0.10*alpha), 14, 1)
			}
			glyphCol := pal.ctrlGlyph
			switch i {
			case 0: // Previous
				nx := cx + nudgeOffset(a.prevClick, -1)
				vectorTriangle(p, nx-4.5, cy, -1, 4.5, 6.5, glyphCol.Alpha(alpha))
				vectorTriangle(p, nx+4.5, cy, -1, 4.5, 6.5, glyphCol.Alpha(alpha))
			case 1: // Play / Pause smooth crossfade + rotate + scale
				playO := max(0, min(1, 1-playAnim)) * alpha
				if playO > 0.01 {
					ps := 0.5 + 0.5*(1-playAnim)
					pr := 60 * playAnim
					p.Transform(ui.Scaling(ps, ps).Then(ui.Rotation(pr)), cx, cy, func() {
						vectorTriangle(p, cx+1.5, cy, 1, 8, 9.5, glyphCol.Alpha(playO))
					})
				}
				pauseO := max(0, min(1, playAnim)) * alpha
				if pauseO > 0.01 {
					ps := 0.5 + 0.5*playAnim
					pr := -60 * (1 - playAnim)
					p.Transform(ui.Scaling(ps, ps).Then(ui.Rotation(pr)), cx, cy, func() {
						p.Fill(rect(cx-7.5, cy-9, 5, 18), glyphCol.Alpha(pauseO), 2.2)
						p.Fill(rect(cx+2.5, cy-9, 5, 18), glyphCol.Alpha(pauseO), 2.2)
					})
				}
			case 2: // Next
				nx := cx + nudgeOffset(a.nextClick, 1)
				vectorTriangle(p, nx-4.5, cy, 1, 4.5, 6.5, glyphCol.Alpha(alpha))
				vectorTriangle(p, nx+4.5, cy, 1, 4.5, 6.5, glyphCol.Alpha(alpha))
			}
		})
	}
}
