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
	rowGap     float32 = 8
	pillGap    float32 = 8
	cardWidth  float32 = 336
	cardHeight float32 = 170
	dshCardH   float32 = 88
	edgeMargin float32 = 11
)

type islandTargets struct {
	media, dsh           ui.Rect
	mediaRad, dshRad     float32
	mediaMorph, dshMorph float32
	mediaCircle          bool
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

func (a *app) computeTargets(cfg config, base, lyricPillW float32, expanded, dshOpen bool) islandTargets {
	pillH := base / 2
	pillR := pillH / 2
	bottom := isBottomAnchored(cfg)
	hasMedia := a.showMedia()
	hasDsh := a.dsh != nil

	pillY := edgeMargin
	cardY := pillY + pillH + rowGap
	if bottom {
		pillY = height - pillH - edgeMargin
		cardY = pillY - rowGap - cardHeight
	}

	dshPillW := float32(0)
	if hasDsh {
		dshPillW = 128
	}

	mediaPillW := base
	if cfg.Style == styles[0] && lyricPillW > mediaPillW {
		mediaPillW = lyricPillW
	}

	// Determine horizontal reference center based on placement.
	refW := cardWidth
	if !expanded && !dshOpen {
		if hasMedia && hasDsh {
			refW = dshPillW + pillGap + pillH
		} else if hasMedia {
			refW = mediaPillW
		} else if hasDsh {
			refW = dshPillW
		}
	}
	center := anchorCenterX(cfg, refW)
	clampX := func(x, w float32) float32 {
		return max(0, min(width-w, x))
	}

	var out islandTargets

	// Media default: centered pill on pill row.
	if hasMedia {
		mx := clampX(center-mediaPillW/2, mediaPillW)
		out.media = rect(mx, pillY, mediaPillW, pillH)
		out.mediaRad = pillR
		out.mediaMorph = 0
	}

	// DSH default: centered pill on pill row.
	if hasDsh {
		dx := clampX(center-dshPillW/2, dshPillW)
		out.dsh = rect(dx, pillY, dshPillW, pillH)
		out.dshRad = pillR
		out.dshMorph = 0
	}

	// Both present & collapsed: DSH pill left + media circle right on pill row.
	if hasMedia && hasDsh && !expanded && !dshOpen {
		groupW := dshPillW + pillGap + pillH
		startX := clampX(center-groupW/2, groupW)
		out.dsh = rect(startX, pillY, dshPillW, pillH)
		out.dshRad = pillR
		out.media = rect(startX+dshPillW+pillGap, pillY, pillH, pillH)
		out.mediaRad = pillR
		out.mediaCircle = true
		return out
	}

	// Media expanded: card on card row, DSH pill centered on pill row.
	if expanded && hasMedia {
		mx := clampX(center-cardWidth/2, cardWidth)
		out.media = rect(mx, cardY, cardWidth, cardHeight)
		out.mediaRad = 28
		out.mediaMorph = 1
		return out
	}

	// DSH expanded: compact card on card row, media pill centered on pill row.
	if dshOpen && hasDsh {
		dx := clampX(center-cardWidth/2, cardWidth)
		dy := cardY
		if bottom {
			dy = cardY + cardHeight - dshCardH
		}
		out.dsh = rect(dx, dy, cardWidth, dshCardH)
		out.dshRad = 24
		out.dshMorph = 1
	}

	return out
}

func (a *app) applyShape(mediaRect, dshRect ui.Rect, mediaR, dshR float32) {
	a.frame = mediaRect
	a.dshRect = dshRect
	hit, other := boxRegion(mediaRect), boxRegion(dshRect)
	mr := float32(math.Round(float64(mediaR)))
	dr := float32(math.Round(float64(dshR)))
	if (hit != a.region || other != a.sideRegion || mr != a.regionRadius || dr != a.sideRadius) && a.win != nil {
		a.region = hit
		a.sideRegion = other
		a.regionRadius = mr
		a.sideRadius = dr
		a.shape()
	}
}
