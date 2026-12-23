package main

import (
	"math"
	"slices"
	"sort"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type dragState struct {
	start mygo.Point
	moved bool
}

func (a *app) dragIsland(pressed, inside bool) bool {
	if a.draft == nil {
		return false
	}
	if !pressed {
		moved := a.drag != nil && a.drag.moved
		a.drag = nil
		return moved
	}
	if a.drag == nil && !inside {
		return false
	}
	cursor := mygo.Screen.CursorScreenPoint()
	if a.drag == nil {
		a.drag = &dragState{start: cursor}
	}
	if !a.drag.moved && math.Hypot(float64(cursor.X-a.drag.start.X), float64(cursor.Y-a.drag.start.Y)) < 5 {
		return false
	}
	a.drag.moved = true
	for _, screen := range mygo.Screen.Displays() {
		b := screen.WorkArea
		if cursor.X < b.X || cursor.Y < b.Y || cursor.X >= b.X+b.Width || cursor.Y >= b.Y+b.Height {
			continue
		}
		cfg := &a.draft.cfg
		cfg.Placement = placements[4]
		cfg.Monitor = screen.ID
		cfg.AnchorX = float64(cursor.X-b.X) / float64(b.Width)
		cfg.AnchorY = float64(cursor.Y-b.Y) / float64(b.Height)
		a.place()
		a.settings.Invalidate()
		break
	}
	return true
}

func boxRegion(r ui.Rect) mygo.Rectangle {
	if r.W <= 0 {
		return mygo.Rectangle{}
	}
	return mygo.Rectangle{
		X:      int(math.Round(float64(r.X))),
		Y:      int(math.Round(float64(r.Y))),
		Width:  int(math.Round(float64(r.W))) + 1,
		Height: int(math.Round(float64(r.H))) + 1,
	}
}

const (
	rowGap         float32 = 8
	pillGap        float32 = 8
	cardWidth      float32 = 348
	agentCardWidth float32 = 384
	cardHeight     float32 = 170
	dshCardH       float32 = 141
	edgeMargin     float32 = 11
)

type islandTargets struct {
	media         ui.Rect
	mediaRad      float32
	mediaMorph    float32
	mediaCircle   bool
	agents        []ui.Rect
	agentRads     []float32
	agentMorphs   []float32
	fps           ui.Rect
	caption       ui.Rect
	captionRad    float32
	captionMorph  float32
	captionShow   bool
	miniWin       ui.Rect
	miniWinRad    float32
	miniWinMorph  float32
	miniWinShow   bool
	stacked       bool
	stackOrder    []int // back-to-front draw order
	stackOverflow int
	stackBounds   ui.Rect
	stackFrontIdx int
}

func isBottomAnchored(cfg config) bool {
	if cfg.Placement == placements[3] || cfg.Placement == placements[5] {
		return true
	}
	if cfg.Placement == placements[4] {
		return cfg.AnchorY > 0.5
	}
	return false
}

func (a *app) isBottomAnchoredNow(cfg config) bool {
	if a.fsInfo.Active && cfg.FullscreenCustomEnabled {
		return cfg.FullscreenAnchorY > 0.5
	}
	if a.isTaskbarModeNow(cfg) {
		return !a.taskbar.Top
	}
	return isBottomAnchored(cfg)
}

func (a *app) isTaskbarModeNow(cfg config) bool {
	return cfg.Placement == placements[5] && !(a.fsInfo.Active && cfg.FullscreenCustomEnabled)
}

func anchorCenterX(cfg config, groupW float32) float32 {
	center := float32(width) / 2
	switch cfg.Placement {
	case placements[1]:
		return 15 + groupW/2
	case placements[2]:
		return width - 15 - groupW/2
	case placements[5]: // 任务栏模式: left-aligned in the taskbar slot
		return 6 + groupW/2
	case placements[4]:
		b := mygo.Screen.PrimaryDisplay().WorkArea
		for _, screen := range mygo.Screen.Displays() {
			if screen.ID == cfg.Monitor {
				b = screen.WorkArea
				break
			}
		}
		offset := float32(cfg.AnchorX*float64(b.Width)) - width/2
		minX := max(0, float32(0)-offset)
		maxX := min(width-groupW, float32(b.Width)-groupW-offset)
		x := max(minX, min(maxX, center-groupW/2))
		return x + groupW/2
	default:
		return center
	}
}

func (a *app) effectiveAnchorCenterX(cfg config, groupW float32) float32 {
	if a.fsInfo.Active && cfg.FullscreenCustomEnabled {
		b := a.fsInfo.Monitor.Bounds
		if b.Width <= 0 {
			b = mygo.Screen.PrimaryDisplay().Bounds
		}
		center := float32(width) / 2
		offset := float32(cfg.FullscreenAnchorX*float64(b.Width)) - width/2
		minX := max(0, float32(0)-offset)
		maxX := min(width-groupW, float32(b.Width)-groupW-offset)
		x := max(minX, min(maxX, center-groupW/2))
		return x + groupW/2
	}
	return anchorCenterX(cfg, groupW)
}

func stackSortBackToFront(sources []*harness) []int {
	order := make([]int, len(sources))
	for i := range sources {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		hi, hj := sources[order[i]], sources[order[j]]
		if hi == nil {
			return true
		}
		if hj == nil {
			return false
		}
		ri, rj := stageRank(hi.Stage), stageRank(hj.Stage)
		if ri != rj {
			return ri < rj // lower rank drawn first (behind)
		}
		return hi.UpdatedAtMs < hj.UpdatedAtMs
	})
	return order
}

func (a *app) computeTargetsMulti(cfg config, base, lyricPillW float32, expanded bool, openSource string, sources []*harness) islandTargets {
	return a.computeTargetsMultiSized(cfg, base, lyricPillW, expanded, openSource, sources, nil)
}

func (a *app) computeTargetsMultiSized(cfg config, base, lyricPillW float32, expanded bool, openSource string, sources []*harness, agentWidths []float32) islandTargets {
	return a.computeTargetsMultiFull(cfg, base, lyricPillW, expanded, openSource, sources, agentWidths, 0)
}

func (a *app) computeTargetsMultiFull(cfg config, base, lyricPillW float32, expanded bool, openSource string, sources []*harness, agentWidths []float32, fpsPillW float32) islandTargets {
	return a.computeTargetsMultiWithCaption(cfg, base, lyricPillW, expanded, openSource, sources, agentWidths, fpsPillW, false, 0, false, false)
}

func (a *app) computeTargetsMultiWithCaption(
	cfg config,
	base, lyricPillW float32,
	expanded bool,
	openSource string,
	sources []*harness,
	agentWidths []float32,
	fpsPillW float32,
	showCaption bool,
	captionPillW float32,
	captionOpen bool,
	forceCoverOnly bool,
) islandTargets {
	return a.computeTargetsAll(cfg, base, lyricPillW, expanded, openSource, sources, agentWidths, fpsPillW, showCaption, captionPillW, captionOpen, forceCoverOnly, false, 0, false)
}

func (a *app) computeTargetsAll(
	cfg config,
	base, lyricPillW float32,
	expanded bool,
	openSource string,
	sources []*harness,
	agentWidths []float32,
	fpsPillW float32,
	showCaption bool,
	captionPillW float32,
	captionOpen bool,
	forceCoverOnly bool,
	showMiniWin bool,
	miniWinPillW float32,
	miniWinOpen bool,
) islandTargets {
	pillH := base / 2
	pillR := pillH / 2
	gap := float32(cfg.PillGap)
	if gap <= 0 {
		gap = pillGap
	}
	bottom := a.isBottomAnchoredNow(cfg)
	taskbarMode := a.isTaskbarModeNow(cfg)
	hasMedia := a.showMedia()
	nAgents := len(sources)
	if !showCaption {
		captionOpen = false
		captionPillW = 0
	} else {
		maxCW := float32(cfg.CaptionMaxWidth)
		if maxCW < captionPillMinW {
			maxCW = 360
		}
		captionPillW = clamp32(captionPillW, captionPillMinW, maxCW)
	}
	if !showMiniWin {
		miniWinOpen = false
		miniWinPillW = 0
	} else if miniWinPillW < pillH {
		miniWinPillW = pillH
	}
	anyOpen := (expanded && hasMedia) || openSource != "" || captionOpen || miniWinOpen

	edgePad := edgeMargin
	maxRowW := float32(width) - 2*edgeMargin
	if taskbarMode {
		slot := a.taskbar
		if slot.Width == 0 {
			slot = taskbarSlot{Width: max(160, int(cfg.TaskbarMaxWidth)), Height: 48}
		}
		edgePad = max(0, (float32(slot.Height)-pillH)/2)
		maxRowW = min(maxRowW, float32(max(120, slot.Width)))
	}

	pillY := edgePad
	cardY := pillY + pillH + rowGap
	if bottom {
		pillY = height - pillH - edgePad
		cardY = pillY - rowGap - cardHeight
	}

	mediaPillW := base
	if cfg.Style == styles[0] && lyricPillW > mediaPillW {
		mediaPillW = lyricPillW
	}

	openIdx := -1
	for i, s := range sources {
		if openSource != "" && s != nil && s.Source == openSource {
			openIdx = i
			break
		}
	}

	// Stacked mode is active when collapsed and >1 agent exists.
	stacked := cfg.AgentMode == agentModes[5] && !a.stackOpen && openIdx == -1 && nAgents > 1
	effectiveMode := cfg.AgentMode
	if cfg.AgentMode == agentModes[5] {
		effectiveMode = cfg.StackExpandMode
		if effectiveMode == "" {
			effectiveMode = agentModes[0]
		}
	}

	// Calculate collapsed pill widths for all active agents.
	pillWidths := make([]float32, nAgents)
	for i, s := range sources {
		if stacked {
			pillWidths[i] = pillH
			continue
		}
		var w float32
		if i < len(agentWidths) && agentWidths[i] > 0 {
			w = agentWidths[i]
		} else {
			w = agentPillWidthCfg(cfg, effectiveMode, s)
		}
		pillWidths[i] = w
	}

	// Keep full media pill when user opts in (KeepFullMediaPill) or in simple quota mode.
	// When live captions are visible and the track has no lyrics, force cover-only circle mode.
	mediaAsCircle := hasMedia && ((showCaption && forceCoverOnly) || (nAgents > 0 && !cfg.KeepFullMediaPill && cfg.AgentMode != agentModes[3]))
	rowMediaW := mediaPillW
	if mediaAsCircle {
		rowMediaW = pillH
	}

	// Measure total pill-row width.
	order := stackSortBackToFront(sources)
	stackMax := int(cfg.StackMaxIcons)
	if stackMax < 2 {
		stackMax = 5
	}
	stackOverlap := float32(cfg.StackOverlap)
	if stackOverlap < 10 {
		stackOverlap = 14
	}
	stackVis := min(nAgents, stackMax)
	stackOverflow := 0
	stackW := float32(0)
	if stacked {
		stackOverflow = max(0, nAgents-stackVis)
		stackW = pillH + stackOverlap*float32(max(0, stackVis-1))
	}

	pillRowAgentsW := float32(0)
	pillRowCount := 0
	if stacked {
		pillRowAgentsW = stackW
		pillRowCount = 1
	} else {
		for i := range sources {
			if i == openIdx {
				continue
			}
			pillRowAgentsW += pillWidths[i]
			pillRowCount++
		}
		if pillRowCount > 1 {
			pillRowAgentsW += gap * float32(pillRowCount-1)
		}
	}

	pillRowW := pillRowAgentsW
	if hasMedia && !expanded {
		if pillRowW > 0 {
			pillRowW += gap
		}
		pillRowW += rowMediaW
	}
	if fpsPillW > 0 {
		if pillRowW > 0 {
			pillRowW += gap
		}
		pillRowW += fpsPillW
	}
	if showCaption && !captionOpen {
		if pillRowW > 0 {
			pillRowW += gap
		}
		pillRowW += captionPillW
	}
	if showMiniWin && !miniWinOpen {
		if pillRowW > 0 {
			pillRowW += gap
		}
		pillRowW += miniWinPillW
	}

	// Lyrics already scroll inside their clip. Give them the remaining width
	// before reducing any agent, so each new line keeps the same AI layout.
	shrinkMedia := func(floor float32) {
		if hasMedia && !expanded && pillRowW > maxRowW {
			cut := min(pillRowW-maxRowW, max(0, rowMediaW-floor))
			rowMediaW -= cut
			pillRowW -= cut
		}
	}
	shrinkMedia(base)
	// Prefer smaller gaps and the cover over dropping status and quota.
	gaps := pillRowCount - 1
	if hasMedia && !expanded {
		gaps++
	}
	if fpsPillW > 0 {
		gaps++
	}
	if showCaption && !captionOpen {
		gaps++
	}
	if showMiniWin && !miniWinOpen {
		gaps++
	}
	if pillRowW > maxRowW && gaps > 0 {
		reduce := min(max(0, gap-4), (pillRowW-maxRowW)/float32(gaps))
		gap -= reduce
		pillRowW -= reduce * float32(gaps)
	}
	// A dual bar can get shorter without losing either quota or the label.
	if taskbarMode && !stacked && cfg.QuotaStyle == quotaStyles[1] {
		for i, h := range sources {
			if pillRowW <= maxRowW {
				break
			}
			if i == openIdx || !effectivePillSpec(effectiveMode, cfg, h).QuotaGraph {
				continue
			}
			cut := min(max(0, quotaWidgetWidth(cfg, h)-compactBarWidth), pillRowW-maxRowW)
			pillWidths[i] -= cut
			pillRowW -= cut
		}
	}
	shrinkMedia(pillH)
	// Use stable source order for equal priorities, never activity timestamps.
	// Under severe pressure retain an icon for each source.
	const iconWidth = 48
	if !stacked {
		for pillRowW > maxRowW+0.01 {
			idx := -1
			for i, h := range sources {
				if i == openIdx || pillWidths[i] <= iconWidth {
					continue
				}
				if idx < 0 || stageRank(h.Stage) < stageRank(sources[idx].Stage) ||
					(stageRank(h.Stage) == stageRank(sources[idx].Stage) && !h.quotaSlot() && sources[idx].quotaSlot()) {
					idx = i
				}
			}
			if idx < 0 {
				break
			}
			pillRowW -= pillWidths[idx] - iconWidth
			pillWidths[idx] = iconWidth
		}
	}
	if stacked && pillRowW > maxRowW && stackVis > 1 {
		cut := min(stackW-pillH, pillRowW-maxRowW)
		stackW -= cut
		stackOverlap = (stackW - pillH) / float32(stackVis-1)
		pillRowW -= cut
	}
	if showCaption && !captionOpen && pillRowW > maxRowW {
		cut := min(pillRowW-maxRowW, max(0, captionPillW-captionPillMinW))
		captionPillW -= cut
		pillRowW -= cut
	}
	if showMiniWin && !miniWinOpen && pillRowW > maxRowW && miniWinPillW > pillH {
		cut := min(pillRowW-maxRowW, miniWinPillW-pillH)
		miniWinPillW -= cut
		pillRowW -= cut
	}

	refW := pillRowW
	if openIdx >= 0 {
		refW = max(refW, agentCardWidth)
	} else if captionOpen {
		refW = max(refW, captionCardWidth)
	} else if miniWinOpen {
		refW = max(refW, miniWinCardWidth)
	} else if anyOpen {
		refW = max(refW, cardWidth)
	}
	center := a.effectiveAnchorCenterX(cfg, refW)
	clampX := func(x, w float32) float32 {
		return max(0, min(width-w, x))
	}

	out := islandTargets{
		agents:        make([]ui.Rect, nAgents),
		agentRads:     make([]float32, nAgents),
		agentMorphs:   make([]float32, nAgents),
		captionShow:   showCaption,
		miniWinShow:   showMiniWin,
		stacked:       stacked,
		stackOrder:    order,
		stackOverflow: stackOverflow,
		stackFrontIdx: -1,
	}
	if len(order) > 0 {
		out.stackFrontIdx = order[len(order)-1]
	}

	curX := clampX(center-pillRowW/2, pillRowW)
	if taskbarMode {
		curX = 6
	}
	if fpsPillW > 0 {
		out.fps = rect(curX, pillY, fpsPillW, pillH)
		curX += fpsPillW + gap
	}
	// In very narrow slots even the icons may not fit. Spill only the
	// excess into a single row just outside the taskbar, clear of its buttons.
	rowY := pillY
	wrap := func(w float32) {
		if taskbarMode && rowY == pillY && curX+w > 6+maxRowW+0.01 {
			curX = 6
			// Leave the taskbar entirely, including its inner padding.
			rowY += pillH + rowGap + edgePad
			if bottom {
				rowY = pillY - pillH - rowGap - edgePad
			}
			cardY += rowY - pillY
		}
	}
	if stacked {
		wrap(stackW)
		startX := curX
		visStart := nAgents - stackVis
		for pos, idx := range order {
			slotIdx := pos - visStart
			if slotIdx < 0 {
				slotIdx = 0
			}
			out.agents[idx] = rect(startX+stackOverlap*float32(slotIdx), rowY, pillH, pillH)
			out.agentRads[idx] = pillR
			out.agentMorphs[idx] = 0
		}
		out.stackBounds = rect(startX, rowY, stackW, pillH)
		curX += stackW + gap
	} else {
		for i := range sources {
			if i == openIdx {
				continue
			}
			wrap(pillWidths[i])
			out.agents[i] = rect(curX, rowY, pillWidths[i], pillH)
			out.agentRads[i] = pillR
			out.agentMorphs[i] = 0
			curX += pillWidths[i] + gap
		}
	}

	if hasMedia && !expanded {
		wrap(rowMediaW)
		out.media = rect(curX, rowY, rowMediaW, pillH)
		out.mediaRad = pillR
		out.mediaMorph = 0
		out.mediaCircle = mediaAsCircle || rowMediaW == pillH
		curX += rowMediaW + gap
	}

	if showCaption && !captionOpen {
		wrap(captionPillW)
		out.caption = rect(curX, rowY, captionPillW, pillH)
		out.captionRad = pillR
		out.captionMorph = 0
		curX += captionPillW + gap
	}

	if showMiniWin && !miniWinOpen {
		wrap(miniWinPillW)
		out.miniWin = rect(curX, rowY, miniWinPillW, pillH)
		out.miniWinRad = pillR
		out.miniWinMorph = 0
	}

	// Place expanded media card.
	if expanded && hasMedia {
		mx := clampX(center-cardWidth/2, cardWidth)
		if taskbarMode {
			mx = 6
		}
		out.media = rect(mx, cardY, cardWidth, cardHeight)
		out.mediaRad = 28
		out.mediaMorph = 1
	}

	// Place expanded live captions control card.
	if showCaption && captionOpen {
		cw := captionCardWidth
		ch := captionCardHeight
		cx := clampX(center-cw/2, cw)
		if taskbarMode {
			cx = 6
		}
		cy := cardY
		if bottom {
			ch = min(ch, rowY-rowGap-4)
			cy = rowY - rowGap - ch
		} else {
			ch = min(ch, height-cy-4)
		}
		out.caption = rect(cx, cy, cw, ch)
		out.captionRad = 22
		out.captionMorph = 1
	}

	// Place expanded mini-window control card.
	if showMiniWin && miniWinOpen {
		mw := miniWinCardWidth
		mh := a.miniWinCardHeight()
		mx := clampX(center-mw/2, mw)
		if taskbarMode {
			mx = 6
		}
		my := cardY
		if bottom {
			mh = min(mh, rowY-rowGap-4)
			my = rowY - rowGap - mh
		} else {
			mh = min(mh, height-my-4)
		}
		out.miniWin = rect(mx, my, mw, mh)
		out.miniWinRad = 22
		out.miniWinMorph = 1
	}

	// Place expanded agent card.
	if openIdx >= 0 {
		hSrc := sources[openIdx]
		var pending *pendingApproval
		if a.bridge != nil && hSrc != nil {
			pending = a.bridge.pendingFor(hSrc.Source)
		}
		showSessions := hSrc != nil && a.sessionsMenuOpen == hSrc.Source
		aw := agentCardWidth
		h := agentCardHeightFor(hSrc, pending, showSessions)
		dx := clampX(center-aw/2, aw)
		if taskbarMode {
			dx = 6
		}
		dy := cardY
		if bottom {
			h = min(h, rowY-rowGap-4)
			dy = rowY - rowGap - h
		} else {
			h = min(h, height-dy-4)
		}
		out.agents[openIdx] = rect(dx, dy, aw, h)
		out.agentRads[openIdx] = 22
		out.agentMorphs[openIdx] = 1
	}

	return out
}

// Keep single-agent wrapper for existing tests and compatibility.
func (a *app) computeTargets(cfg config, base, lyricPillW float32, expanded, dshOpen bool) islandTargets {
	var sources []*harness
	openSrc := ""
	if a.dsh != nil {
		sources = []*harness{a.dsh}
		if dshOpen {
			openSrc = a.dsh.Source
		}
	}
	return a.computeTargetsMulti(cfg, base, lyricPillW, expanded, openSrc, sources)
}

// Leave the transparent corners clickable for underlying taskbar buttons.
// Only the rounded ends need thin bands. The middle is one rectangle.
func appendPillInput(out []mygo.Rectangle, r mygo.Rectangle) []mygo.Rectangle {
	if r.Width <= 0 || r.Height <= 0 {
		return out
	}
	radius := min(22, r.Height/2, r.Width/2)
	for y := 0; y < radius; y += 2 {
		h := min(2, radius-y)
		dy := float64(radius-y) - float64(h)/2
		inset := radius - int(math.Round(math.Sqrt(float64(radius*radius)-dy*dy)))
		band := mygo.Rectangle{X: r.X + inset, Y: r.Y + y, Width: r.Width - 2*inset, Height: h}
		out = append(out, band)
		band.Y = r.Y + r.Height - y - h
		out = append(out, band)
	}
	r.Y += radius
	r.Height -= 2 * radius
	if r.Height > 0 {
		out = append(out, r)
	}
	return out
}

// Update hit testing without changing the visible HWND region. SetWindowRgn
// also clips the composited frame, which can lag a moving pill by one frame.
func (a *app) applyShapes(mediaRect ui.Rect, agentRects []ui.Rect, fpsRect, captionRect, miniWinRect ui.Rect) {
	a.frame, a.agentRects, a.fpsRect, a.captionRect, a.miniWinRect = mediaRect, agentRects, fpsRect, captionRect, miniWinRect
	hit, fps, capReg, mwReg := boxRegion(mediaRect), boxRegion(fpsRect), boxRegion(captionRect), boxRegion(miniWinRect)
	regs := make([]mygo.Rectangle, len(agentRects))
	for i, r := range agentRects {
		regs[i] = boxRegion(r)
	}
	if a.win == nil || (a.region == hit && a.fpsRegion == fps && a.captionRegion == capReg && a.miniWinRegion == mwReg && slices.Equal(regs, a.agentRegions)) {
		return
	}
	a.region, a.fpsRegion, a.captionRegion, a.miniWinRegion, a.agentRegions = hit, fps, capReg, mwReg, regs
	input := make([]mygo.Rectangle, 0, 24*(4+len(regs)))
	input = appendPillInput(input, hit)
	input = appendPillInput(input, fps)
	input = appendPillInput(input, capReg)
	input = appendPillInput(input, mwReg)
	for _, r := range regs {
		input = appendPillInput(input, r)
	}
	a.win.SetInputRegion(input)
}
