package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"math"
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
	return mygo.Rectangle{X: int(r.X), Y: int(r.Y), Width: int(r.W + 1), Height: int(r.H + 1)}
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
	media       ui.Rect
	mediaRad    float32
	mediaMorph  float32
	mediaCircle bool
	agents      []ui.Rect
	agentRads   []float32
	agentMorphs []float32
}

func isBottomAnchored(cfg config) bool {
	if cfg.Placement == placements[3] {
		return true
	}
	if cfg.Placement == placements[4] {
		return cfg.AnchorY > 0.5
	}
	return false
}

func anchorCenterX(cfg config, groupW float32) float32 {
	center := float32(width) / 2
	switch cfg.Placement {
	case placements[1]:
		return 15 + groupW/2
	case placements[2]:
		return width - 15 - groupW/2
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

func (a *app) computeTargetsMulti(cfg config, base, lyricPillW float32, expanded bool, openSource string, sources []*harness) islandTargets {
	return a.computeTargetsMultiSized(cfg, base, lyricPillW, expanded, openSource, sources, nil)
}

func (a *app) computeTargetsMultiSized(cfg config, base, lyricPillW float32, expanded bool, openSource string, sources []*harness, agentWidths []float32) islandTargets {
	pillH := base / 2
	pillR := pillH / 2
	bottom := isBottomAnchored(cfg)
	hasMedia := a.showMedia()
	nAgents := len(sources)
	anyOpen := (expanded && hasMedia) || openSource != ""

	pillY := edgeMargin
	cardY := pillY + pillH + rowGap
	if bottom {
		pillY = height - pillH - edgeMargin
		cardY = pillY - rowGap - cardHeight
	}

	mediaPillW := base
	if cfg.Style == styles[0] && lyricPillW > mediaPillW {
		mediaPillW = lyricPillW
	}

	// Calculate collapsed pill widths for all active agents.
	pillWidths := make([]float32, nAgents)
	openIdx := -1
	for i, s := range sources {
		var w float32
		if i < len(agentWidths) && agentWidths[i] > 0 {
			w = agentWidths[i]
		} else {
			w = agentPillWidth(cfg.AgentMode, s)
		}
		pillWidths[i] = w
		if openSource != "" && s != nil && s.Source == openSource {
			openIdx = i
		}
	}

	// Determine the pill-row items (all collapsed islands stay on the pill row).
	mediaAsCircle := hasMedia && nAgents > 0 && cfg.AgentMode != agentModes[3]
	rowMediaW := mediaPillW
	if mediaAsCircle {
		rowMediaW = pillH
	}
	pillRowAgentsW := float32(0)
	pillRowCount := 0
	for i := range sources {
		if i == openIdx {
			continue
		}
		pillRowAgentsW += pillWidths[i]
		pillRowCount++
	}
	if pillRowCount > 1 {
		pillRowAgentsW += pillGap * float32(pillRowCount-1)
	}
	pillRowW := pillRowAgentsW
	if hasMedia && !expanded {
		if pillRowW > 0 {
			pillRowW += pillGap
		}
		pillRowW += rowMediaW
	}

	// Keep every source clickable when many agents are running. Reduce the
	// least active pills first, preserving the original left-to-right order.
	const iconWidth = 48
	for pillRowW > width-2*edgeMargin {
		idx := -1
		for i, h := range sources {
			if i == openIdx || pillWidths[i] <= iconWidth {
				continue
			}
			if idx < 0 || stageRank(h.Stage) < stageRank(sources[idx].Stage) ||
				(stageRank(h.Stage) == stageRank(sources[idx].Stage) && h.UpdatedAtMs < sources[idx].UpdatedAtMs) {
				idx = i
			}
		}
		if idx < 0 {
			break
		}
		pillRowW -= pillWidths[idx] - iconWidth
		pillWidths[idx] = iconWidth
	}

	refW := pillRowW
	if anyOpen {
		refW = max(refW, cardWidth)
	}
	center := anchorCenterX(cfg, refW)
	clampX := func(x, w float32) float32 {
		return max(0, min(width-w, x))
	}

	out := islandTargets{
		agents:      make([]ui.Rect, nAgents),
		agentRads:   make([]float32, nAgents),
		agentMorphs: make([]float32, nAgents),
	}

	// Place pill row items left-to-right: non-expanded agents, then non-expanded media.
	curX := clampX(center-pillRowW/2, pillRowW)
	for i := range sources {
		if i == openIdx {
			continue
		}
		out.agents[i] = rect(curX, pillY, pillWidths[i], pillH)
		out.agentRads[i] = pillR
		out.agentMorphs[i] = 0
		curX += pillWidths[i] + pillGap
	}
	if hasMedia && !expanded {
		out.media = rect(curX, pillY, rowMediaW, pillH)
		out.mediaRad = pillR
		out.mediaMorph = 0
		out.mediaCircle = mediaAsCircle
	}

	// Place expanded media card.
	if expanded && hasMedia {
		mx := clampX(center-cardWidth/2, cardWidth)
		out.media = rect(mx, cardY, cardWidth, cardHeight)
		out.mediaRad = 28
		out.mediaMorph = 1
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
		dy := cardY
		if bottom {
			dy = max(4, pillY-rowGap-h)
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

func (a *app) applyShapes(mediaRect ui.Rect, mediaR float32, agentRects []ui.Rect, agentRads []float32) {
	a.frame = mediaRect
	a.agentRects = agentRects
	hit := boxRegion(mediaRect)
	mr := float32(math.Round(float64(mediaR)))
	regs := make([]mygo.Rectangle, len(agentRects))
	rads := make([]float32, len(agentRects))
	changed := hit != a.region || mr != a.regionRadius || len(regs) != len(a.agentRegions)
	for i, r := range agentRects {
		regs[i] = boxRegion(r)
		rads[i] = float32(math.Round(float64(agentRads[i])))
		if !changed && (regs[i] != a.agentRegions[i] || rads[i] != a.agentRadii[i]) {
			changed = true
		}
	}
	if changed && a.win != nil {
		a.region = hit
		a.regionRadius = mr
		a.agentRegions = regs
		a.agentRadii = rads
		a.shape()
	}
}
