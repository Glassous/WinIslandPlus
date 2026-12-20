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
	if a.track.title == "" {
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
		return baseX + 100
	case 2:
		return baseX + 168
	default:
		return baseX + 236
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
	if over {
		for i, r := range a.agentRects {
			if i < len(a.sources) && a.sources[i] != nil && r.W > 0 && r.Contains(px, py) {
				hitAgent = a.sources[i].Source
				break
			}
		}
	}
	onAgent := hitAgent != ""
	x := px - a.frame.X
	y := py - a.frame.Y
	pressed, clicked, right := box.Pressed(), box.Clicked(), box.RightClicked()
	if inside || onAgent {
		a.lastAction = time.Now()
	}
	if a.expanded && inside {
		a.hoverBtn = hitCtrl(x, y)
		if pressed {
			a.pressBtn = a.hoverBtn
		} else {
			a.pressBtn = 0
		}
	} else {
		a.hoverBtn = 0
		a.pressBtn = 0
	}
	// Block right-click inside any island; never open settings on right-click.
	if right && (inside || onAgent) {
		return
	}
	if a.seeking || pressed && inside && a.expanded && y >= 86 && y < 115 && a.track.duration > 0 {
		a.seekPos = int64(max(0, min(1, (x-54)/228)) * float32(a.track.duration))
		if a.seeking && !pressed {
			a.action(seek)
		}
		a.seeking = pressed
		return
	}
	if a.dragIsland(pressed, inside || onAgent) {
		return
	}
	if clicked && onAgent {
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

func (a *app) island(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	box := ui.Box(c).Fill()
	a.input(box)
	cfg := a.layout()
	t := a.track
	playing := a.isPlaying()

	// Prompt idle auto-collapse even when paused or when no media events arrive.
	if a.cfg.IdleCollapse && (a.expanded || a.openSource != "") && !a.lastAction.IsZero() && !a.seeking && a.drag == nil {
		if time.Since(a.lastAction).Seconds() > a.cfg.IdleSeconds {
			a.setExpanded(false, "")
		} else {
			c.After(150 * time.Millisecond)
		}
	}

	pos := t.position(time.Now())
	if a.seeking {
		pos = a.seekPos
	}
	if playing && (a.expanded || cfg.Style == styles[0]) {
		c.After(time.Second / 24)
	}
	if time.Since(a.prevClick) < 260*time.Millisecond || time.Since(a.nextClick) < 260*time.Millisecond {
		c.After(time.Second / 60)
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
	lyricPillW := base
	if cfg.Style == styles[0] {
		lyricPillW = max(base, min(438, textWidth+base/2+20))
	}

	sources := a.sources
	agentWidths := make([]float32, len(sources))
	measureCtx := func(s string, sz float32) float32 {
		w, _ := c.MeasureText(8192, ui.Span{Text: s, Size: sz})
		return w
	}
	for i, s := range sources {
		agentWidths[i] = measureAgentPillWidth(cfg.AgentMode, s, a.agentIcon(s.Source) != nil, measureCtx)
	}
	tgt := a.computeTargetsMultiSized(cfg, base, lyricPillW, a.expanded, a.openSource, sources, agentWidths)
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
	playAnim := box.Animate("playState", playTarget, 240*time.Millisecond)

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

	mediaRect := rect(mx, my, mw, mh)
	a.applyShapes(mediaRect, mr, agentRects, agentRads)

	box.Draw(func(p *ui.Painter, _ ui.Rect) {
		for i, s := range sources {
			a.drawAgent(p, s, agentRects[i], agentRads[i], agentMorphs[i], cfg.AgentMode)
		}
		if mediaRect.W <= 1 || mediaRect.H <= 1 {
			return
		}
		if playing && !a.expanded && cfg.Style == styles[1] && mediaRect.W > base*0.7 {
			p.AnimationFrameRate(24)
		}
		rad := min(mediaRect.H/2, mr)
		p.Fill(mediaRect, black, rad)
		p.Clip(mediaRect, rad, func() {
			x, y, w := mediaRect.X, mediaRect.Y, mediaRect.W
			pillH := base / 2
			circleLike := w < pillH+12 && mm < 0.25
			side := pillH - 10 + (73-pillH)*mm
			cx := x + 6 + 12*mm
			if circleLike {
				cx = x + (w-side)/2
			}
			cy := y + 5 + 12*mm
			if circleLike {
				cy = y + (mediaRect.H-side)/2
			}
			r := rect(cx, cy, side, side)
			if !(circleLike && t.art == nil) {
				p.Clip(r, 6+5*mm, func() { p.Image(a.cover, r, ui.Cover) })
			} else {
				bars(p, x+w/2-9, y+mediaRect.H/2, playing)
			}
			// Pill layer
			if mm < 0.65 && !circleLike && w > pillH+14 {
				switch cfg.Style {
				case styles[1]:
					bars(p, x+w-29, y+mediaRect.H/2, playing)
				case styles[2]:
					ring(p, x+w-18, y+mediaRect.H/2, pos, t.duration)
				default:
					line(p, rect(x+pillH+5, y+mediaRect.H/2-size*.7, w-pillH-15, size*1.6), size, label, v, clock, end, a.cfg.Highlight, 1)
				}
			}
			// Expanded card layer
			if mm > 0.35 {
				cardAlpha := max(0, min(1, (mm-0.35)/0.45))
				a.card(p, x, y, pos, v, clock, end, cardAlpha, playing, playAnim, btnHover, btnScale)
			}
		})
	})
}

func measure(p *ui.Painter, s string, size float32) float32 {
	w, _ := p.MeasureText(8192, ui.Span{Text: s, Size: size})
	return w
}

func line(p *ui.Painter, r ui.Rect, size float32, s string, v verse, clock, end int64, words bool, alpha float32) {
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
		p.Text(start, r.Y, s, size, dim.Alpha(alpha))
		if fill > 0 {
			p.Clip(rect(start, r.Y, fill+0.3, r.H), 0, func() { p.Text(start, r.Y, s, size, white.Alpha(alpha)) })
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

func (a *app) card(p *ui.Painter, x, y float32, pos int64, v verse, clock, end int64, alpha float32, playing bool, playAnim float32, btnHover, btnScale [3]float32) {
	t := a.track
	title, artist := t.title, t.artist
	if title == "" {
		title = "WinIslandPlus"
		artist = "点击托盘图标打开设置"
	}
	p.Clip(rect(x+94, y+12, 196, 43), 0, func() {
		p.Text(x+94, y+13, title, 16, white.Alpha(alpha))
		p.Text(x+94, y+35, artist, 12, dim.Alpha(alpha))
	})
	bars(p, x+298, y+29, playing)
	hasMsg := time.Now().Before(a.expires)
	lyric := v.Text
	if lyric == "" {
		lyric = a.lyrics.Source
	}
	if hasMsg {
		lyric = a.message
		v = verse{}
	}
	// Two-line lyrics: current line full + next line partial peek + bottom feathering.
	if !hasMsg && v.Text != "" {
		n, _ := a.lyrics.current(end)
		if n.At > v.At {
			p.Clip(rect(x+94, y+53, 224, 24), 0, func() {
				line(p, rect(x+94, y+53, 224, 17), 12.5, lyric, v, clock, end, a.cfg.Highlight, alpha)
				p.Text(x+94, y+69, n.Text, 12.5, lyricNext.Alpha(alpha))
				p.FillGradient(rect(x+94, y+64, 224, 13), ui.LinearGradient{
					From:  black.Alpha(0),
					To:    black.Alpha(alpha),
					Angle: 180,
				}, 0)
			})
		} else {
			line(p, rect(x+94, y+53, 224, 18), 12.5, lyric, v, clock, end, a.cfg.Highlight, alpha)
		}
	} else {
		line(p, rect(x+94, y+53, 224, 18), 12.5, lyric, v, clock, end, a.cfg.Highlight, alpha)
	}

	p.Text(x+17, y+93, stamp(pos), 11, dim.Alpha(alpha))
	p.Text(x+288, y+93, "−"+stamp(max(0, t.duration-pos)), 11, dim.Alpha(alpha))
	p.Fill(rect(x+54, y+99, 228, 4), ui.Hex("#414146").Alpha(alpha), 2)
	if t.duration > 0 {
		w := 228 * float32(pos) / float32(t.duration)
		p.Fill(rect(x+54, y+99, w, 4), white.Alpha(alpha), 2)
		if a.seeking {
			p.Fill(rect(x+49+w, y+96, 10, 10), white.Alpha(alpha), 5)
		}
	}

	cy := y + 138
	for i := 0; i < 3; i++ {
		cx := ctrlCenter(x, i+1)
		sc := btnScale[i]
		bgAlpha := btnHover[i] * 0.11 * alpha
		p.Transform(ui.Scaling(sc, sc), cx, cy, func() {
			if bgAlpha > 0.004 {
				p.Fill(rect(cx-34, cy-21, 68, 42), white.Alpha(bgAlpha), 13)
			}
			switch i {
			case 0: // Previous
				nx := cx + nudgeOffset(a.prevClick, -1)
				vectorTriangle(p, nx-4.5, cy, -1, 4.5, 6.5, white.Alpha(alpha))
				vectorTriangle(p, nx+4.5, cy, -1, 4.5, 6.5, white.Alpha(alpha))
			case 1: // Play / Pause smooth crossfade + rotate + scale
				playO := max(0, min(1, 1-playAnim)) * alpha
				if playO > 0.01 {
					ps := 0.5 + 0.5*(1-playAnim)
					pr := 60 * playAnim
					p.Transform(ui.Scaling(ps, ps).Then(ui.Rotation(pr)), cx, cy, func() {
						vectorTriangle(p, cx+1.5, cy, 1, 8, 9.5, white.Alpha(playO))
					})
				}
				pauseO := max(0, min(1, playAnim)) * alpha
				if pauseO > 0.01 {
					ps := 0.5 + 0.5*playAnim
					pr := -60 * (1 - playAnim)
					p.Transform(ui.Scaling(ps, ps).Then(ui.Rotation(pr)), cx, cy, func() {
						p.Fill(rect(cx-8, cy-9.5, 5.5, 19), white.Alpha(pauseO), 2)
						p.Fill(rect(cx+2.5, cy-9.5, 5.5, 19), white.Alpha(pauseO), 2)
					})
				}
			case 2: // Next
				nx := cx + nudgeOffset(a.nextClick, 1)
				vectorTriangle(p, nx-4.5, cy, 1, 4.5, 6.5, white.Alpha(alpha))
				vectorTriangle(p, nx+4.5, cy, 1, 4.5, 6.5, white.Alpha(alpha))
			}
		})
	}
}
