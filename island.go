package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

var (
	white = ui.Hex("#fafafa")
	dim   = ui.Hex("#99999f")
	mint  = ui.Hex("#96efd2")
	black = ui.Hex("#09090b")
)

func rect(x, y, w, h float32) ui.Rect { return ui.Rect{X: x, Y: y, W: w, H: h} }
func (a *app) action(slot int) {
	if a.track.title == "" {
		return
	}
	select {
	case a.actions <- command{slot, a.seekPos, a.track.key()}:
	default:
	}
}
func (a *app) input(box ui.Element) {
	x, y, over := box.PointerPosition()
	inside := over && a.frame.Contains(x, y)
	onDsh := over && a.dsh != nil && a.dshRect.Contains(x, y)
	x -= a.frame.X
	y -= a.frame.Y
	pressed, clicked, right := box.Pressed(), box.Clicked(), box.RightClicked()
	if inside || onDsh {
		a.lastAction = time.Now()
	}
	if right && (inside || onDsh) {
		a.win.Update(a.openSettings)
		return
	}
	if a.seeking || pressed && inside && a.expanded && y >= 86 && y < 117 && a.track.duration > 0 {
		a.seekPos = int64(max(0, min(1, (x-54)/228)) * float32(a.track.duration))
		if a.seeking && !pressed {
			a.action(seek)
		}
		a.seeking = pressed
		return
	}
	if a.dragIsland(pressed, inside || onDsh) {
		return
	}
	if clicked && onDsh {
		a.dshOpen = !a.dshOpen
		a.expanded = false
		return
	}
	if !inside || !clicked {
		return
	}
	if a.expanded && y >= 117 && y < 165 && x > 79 && x < 257 {
		switch {
		case x < 138:
			a.action(previous)
		case x > 198:
			a.action(next)
		default:
			a.action(toggle)
		}
		return
	}
	a.dshOpen = false
	a.expanded = !a.expanded
}
func (a *app) island(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	box := ui.Box(c).Fill()
	a.input(box)
	var target float32
	if a.expanded {
		target = 1
	}
	progress := box.Animate("expand", target, 240*time.Millisecond)
	t := a.track
	pos := t.position(time.Now())
	if a.seeking {
		pos = a.seekPos
	}
	cfg := a.layout()
	if t.playing && (a.expanded || cfg.Style == styles[0]) {
		c.After(time.Second / 24)
	}
	clock := pos + int64(a.cfg.playerOffset(t)+a.cfg.songOffset(t))
	v, end := a.lyrics.current(clock)
	label := v.Text
	if label == "" {
		label = t.title
	}
	if t.title == "" {
		label = "等待播放"
	}
	base := float32(cfg.PillWidth)
	size := 14 * base / 68
	textWidth, _ := c.MeasureText(8192, ui.Span{Text: label, Size: size})
	pill := base
	if cfg.Style == styles[0] {
		pill = max(pill, min(438, textWidth+base/2+20))
	}
	w := box.Animate("width", pill, 200*time.Millisecond)
	w += (336 - w) * progress
	h := base/2 + (170-base/2)*progress
	a.layoutFrames(cfg, w, h)
	frame := a.frame
	x, y := frame.X, frame.Y
	box.Draw(func(p *ui.Painter, _ ui.Rect) {
		a.drawHarness(p)
		if frame.W <= 0 {
			return
		}
		if t.playing && !a.expanded && cfg.Style == styles[1] {
			p.AnimationFrameRate(24)
		}
		radius := base/4 + (28-base/4)*progress
		p.Fill(frame, black, radius)
		p.Clip(frame, radius, func() {
			side := base/2 - 10 + (73-base/2)*progress
			r := rect(x+6+12*progress, y+5+12*progress, side, side)
			p.Clip(r, 6+5*progress, func() { p.Image(a.cover, r, ui.Cover) })
			if progress < 0.70 {
				switch cfg.Style {
				case styles[1]:
					bars(p, x+w-29, y+base/4, t.playing)
				case styles[2]:
					ring(p, x+w-18, y+base/4, pos, t.duration)
				default:
					line(p, rect(x+base/2+5, y+base/4-size*.7, w-base/2-15, size*1.6), size, label, v, clock, end, a.cfg.Highlight)
				}
				return
			}
			a.card(p, x, y, pos, v, clock, end)
		})
	})
}
func measure(p *ui.Painter, s string, size float32) float32 {
	w, _ := p.MeasureText(8192, ui.Span{Text: s, Size: size})
	return w
}
func line(p *ui.Painter, r ui.Rect, size float32, s string, v verse, clock, end int64, words bool) {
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
		p.Text(start, r.Y, s, size, dim)
		if fill > 0 {
			p.Clip(rect(start, r.Y, fill+0.3, r.H), 0, func() { p.Text(start, r.Y, s, size, white) })
		}
	})
}
func bars(p *ui.Painter, x, y float32, playing bool) {
	now := float64(time.Now().UnixMilli()) / 1000
	for i := 0; i < 4; i++ {
		h := float32(4)
		if playing {
			h += float32(math.Abs(math.Sin(now*float64(4+i)+float64(i)*1.4)) * 13)
		}
		p.Fill(rect(x+5*float32(i), y-h/2, 3, h), mint, 1.5)
	}
}
func ring(p *ui.Painter, x, y float32, pos, duration int64) {
	p.Stroke(rect(x-8, y-8, 16, 16), dim, 8, 2)
	for i := 0; i < 60 && duration > 0 && int64(i)*duration < pos*60; i++ {
		angle := float64(i) * math.Pi / 30
		p.Fill(rect(x-1+float32(7*math.Sin(angle)), y-1-float32(7*math.Cos(angle)), 2, 2), mint, 1)
	}
}
func stamp(ms int64) string { return fmt.Sprintf("%d:%02d", ms/60000, ms/1000%60) }
func triangle(p *ui.Painter, x, y, dir, size float32) {
	for i := float32(0); i < size; i++ {
		h := (size - i) * .68
		p.Fill(rect(x+dir*(i-size/2), y-h, 1.2, h*2), white, 0.5)
	}
}
func (a *app) card(p *ui.Painter, x, y float32, pos int64, v verse, clock, end int64) {
	t := a.track
	title, artist := t.title, t.artist
	if title == "" {
		title = "WinIslandPlus"
		artist = "右键打开 MyGo 设置"
	}
	p.Clip(rect(x+94, y+12, 196, 43), 0, func() {
		p.Text(x+94, y+13, title, 16, white)
		p.Text(x+94, y+35, artist, 12, dim)
	})
	bars(p, x+298, y+29, t.playing)
	lyric := v.Text
	if lyric == "" {
		lyric = a.lyrics.Source
	}
	if time.Now().Before(a.expires) {
		lyric = a.message
		v = verse{}
	}
	line(p, rect(x+94, y+53, 224, 20), 13, lyric, v, clock, end, a.cfg.Highlight)
	if v.Text != "" {
		n, _ := a.lyrics.current(end)
		if n.At > v.At {
			p.Clip(rect(x+94, y+71, 224, 17), 0, func() { p.Text(x+94, y+71, n.Text, 11, dim) })
		}
	}
	p.Text(x+17, y+93, stamp(pos), 11, dim)
	p.Text(x+288, y+93, "−"+stamp(max(0, t.duration-pos)), 11, dim)
	p.Fill(rect(x+54, y+99, 228, 4), ui.Hex("#414146"), 2)
	if t.duration > 0 {
		w := 228 * float32(pos) / float32(t.duration)
		p.Fill(rect(x+54, y+99, w, 4), white, 2)
		if a.seeking {
			p.Fill(rect(x+49+w, y+96, 10, 10), white, 5)
		}
	}
	cy := y + 136
	for _, dir := range []float32{-1, 1} {
		center := x + 168 + dir*58
		triangle(p, center-4, cy, dir, 10)
		triangle(p, center+5, cy, dir, 10)
	}
	if t.playing {
		for _, i := range []float32{160, 170} {
			p.Fill(rect(x+i, cy-10, 6, 20), white, 2)
		}
	} else {
		triangle(p, x+169, cy, 1, 17)
	}
}
