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
func (a *app) layoutFrames(cfg config, w, h float32) {
	side, sh := float32(0), float32(34)
	if a.dsh != nil {
		side = 214
		if a.dshOpen {
			side = 322
			sh = 162
		}
	}
	if !a.showMedia() {
		w = 0
	}
	gap := float32(0)
	if side > 0 && w > 0 {
		gap = 8
	}
	total := w + gap + side
	x, y := (width-total)/2, float32(11)
	bottom := cfg.Placement == placements[3]
	switch cfg.Placement {
	case placements[1]:
		x = 15
	case placements[2]:
		x = width - total - 15
	case placements[4]:
		b := mygo.Screen.PrimaryDisplay().WorkArea
		for _, screen := range mygo.Screen.Displays() {
			if screen.ID == cfg.Monitor {
				b = screen.WorkArea
				break
			}
		}
		offset := float32(cfg.AnchorX*float64(b.Width)) - width/2
		x = max(0, min(width-total, max(0, min(float32(b.Width)-total, x+offset))-offset))
		bottom = cfg.AnchorY > 0.5
	}
	sy := y
	if bottom {
		y = height - h - 11
		sy = height - sh - 11
	}
	a.frame = rect(x+side+gap, y, w, h)
	a.dshRect = rect(x, sy, side, sh)
	hit, other := boxRegion(a.frame), boxRegion(a.dshRect)
	if (hit != a.region || other != a.sideRegion) && a.win != nil {
		a.region = hit
		a.sideRegion = other
		a.shape()
	}
}
