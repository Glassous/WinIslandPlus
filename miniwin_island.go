package main

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	miniWinCardWidth float32 = 368
)

type miniWinActionHit struct {
	kind string
	id   int
	url  string
	rect ui.Rect
}

func (a *app) shouldShowMiniWin(cfg config) bool {
	if cfg.MiniWinEnabled {
		return true
	}
	return a.miniWins != nil && a.miniWins.count() > 0
}

func (a *app) miniWinPillWidth(pillH float32) float32 {
	if pillH < 30 {
		pillH = 34
	}
	if a.miniWins != nil && a.miniWins.count() > 0 {
		return pillH + 22
	}
	return pillH
}

func (a *app) miniWinCardHeight() float32 {
	n := 0
	if a.miniWins != nil {
		n = a.miniWins.count()
	}
	if n == 0 {
		return 134
	}
	visRows := min(n, miniMaxWindows)
	rowStep := 34
	if visRows > 4 {
		rowStep = 30
	}
	// header (40) + quick row (34) + list rows + footer (34) + padding (14)
	return float32(40 + 34 + visRows*rowStep + 34 + 14)
}

func (a *app) miniWinBtnBg(key string, base float32) float32 {
	if a.miniWinHover == key {
		return base + 0.08
	}
	return base
}

func miniWinHitKey(h miniWinActionHit) string {
	switch h.kind {
	case "focus", "toggle_vis", "pin", "browser", "close":
		return fmt.Sprintf("%s|%d", h.kind, h.id)
	case "quick":
		return "quick|" + h.url
	default:
		return h.kind
	}
}

// drawMiniWinGlyph draws a crisp vector Android-style freeform mini-window icon.
func drawMiniWinGlyph(p *ui.Painter, cx, cy, s float32, col ui.Color) {
	w := s * 1.15
	h := s * 0.88
	outer := rect(cx-w/2, cy-h/2, w, h)
	p.Stroke(outer, col, 3.2, 1.45)
	// Tiny centered handle pill near the top edge.
	hw := w * 0.36
	p.Fill(rect(cx-hw/2, outer.Y+2.4, hw, 1.5), col.Alpha(0.95), 0.75)
	// Subtle inner PiP accent block in bottom-right.
	iw := w * 0.36
	ih := h * 0.36
	p.Fill(rect(outer.X+outer.W-iw-2.4, outer.Y+outer.H-ih-2.4, iw, ih), col.Alpha(0.45), 1.6)
}

func (a *app) drawMiniWinIsland(p *ui.Painter, r ui.Rect, rad, mm float32, cfg config, now time.Time) []miniWinActionHit {
	if r.W <= 1 || r.H <= 1 {
		return nil
	}
	th := a.islandTheme(cfg)
	surf := a.islandSurfaceColor(cfg)
	p.Fill(r, surf, rad)
	if ((a.isTaskbarModeNow(cfg) && cfg.TaskbarBgMatch) || th.light) && mm < 0.35 {
		p.Stroke(r, th.border, rad, 1)
	} else if mm > 0.35 {
		p.Stroke(r, th.cardBorder.Alpha(mm), rad, 1)
	}

	var list []*miniWin
	audible := false
	anyVis := false
	if a.miniWins != nil {
		list = a.miniWins.snapshot()
		audible = a.miniWins.anyAudible()
		anyVis = a.miniWins.anyVisible()
	}
	cnt := len(list)

	var hits []miniWinActionHit
	p.Clip(r, rad, func() {
		// Collapsed pill view.
		if mm < 0.55 {
			alpha := clamp32(1-mm/0.55, 0, 1)
			cy := r.Y + r.H/2
			if cnt == 0 || r.W < r.H+12 {
				cx := r.X + r.W/2
				col := th.text.Alpha(0.86 * alpha)
				if cnt > 0 {
					col = th.text.Alpha(alpha)
				}
				drawMiniWinGlyph(p, cx, cy, 13.5, col)
				if cnt > 0 {
					// Tiny count dot at top-right when narrowed to icon width.
					p.Fill(rect(cx+6, cy-8, 5, 5), th.text.Alpha(0.92*alpha), 2.5)
				}
				return
			}
			// Icon on left + crisp count badge on right.
			iconCX := r.X + 17
			drawMiniWinGlyph(p, iconCX, cy, 13.5, th.text.Alpha(0.94*alpha))
			cntStr := fmt.Sprintf("%d", cnt)
			bw := max(float32(18), measure(p, cntStr, 11)+10)
			bh := float32(18)
			bx := r.X + r.W - bw - 8
			by := cy - bh/2
			badgeBg := th.tint.Alpha(0.18 * alpha)
			badgeFg := th.text.Alpha(0.95 * alpha)
			if !anyVis {
				badgeBg = th.tint.Alpha(0.10 * alpha)
				badgeFg = th.text.Alpha(0.68 * alpha)
			}
			p.Fill(rect(bx, by, bw, bh), badgeBg, 9)
			tw := measure(p, cntStr, 11)
			p.Text(bx+(bw-tw)/2, by+2.2, cntStr, 11, badgeFg)
			if audible {
				pulse := float32(0.5 + 0.5*math.Sin(float64(now.UnixNano())/1e9*5.4))
				p.Fill(rect(iconCX+6, cy-8, 4.5, 4.5), ui.Hex("#60a5fa").Alpha(pulse*alpha), 2.25)
			}
			return
		}

		// Expanded control card view.
		alpha := clamp32((mm-0.35)/0.45, 0, 1)
		x, y, w, h := r.X, r.Y, r.W, r.H

		// Header row.
		drawMiniWinGlyph(p, x+22, y+21, 13, th.text.Alpha(0.92*alpha))
		p.Text(x+35, y+13.5, "网页小窗", 12.5, th.text.Alpha(0.94*alpha))
		cntLbl := fmt.Sprintf("%d / %d", cnt, miniMaxWindows)
		cw := measure(p, cntLbl, 10.5) + 12
		badgeX := x + 35 + measure(p, "网页小窗", 12.5) + 8
		p.Fill(rect(badgeX, y+13, cw, 17), th.tint.Alpha(0.09*alpha), 8.5)
		p.Text(badgeX+6, y+15, cntLbl, 10.5, th.textSub.Alpha(0.9*alpha))

		// Right header action buttons: "+ 新建" and optional "全藏/全显".
		rightX := x + w - 14
		newLbl := "+ 新建"
		newW := measure(p, newLbl, 11) + 18
		newR := rect(rightX-newW, y+10, newW, 23)
		p.Fill(newR, th.tint.Alpha(a.miniWinBtnBg("new", 0.16)*alpha), 11.5)
		p.Stroke(newR, th.tint.Alpha(0.28*alpha), 11.5, 1)
		p.Text(newR.X+(newR.W-measure(p, newLbl, 11))/2, newR.Y+4.5, newLbl, 11, th.text.Alpha(0.95*alpha))
		hits = append(hits, miniWinActionHit{kind: "new", rect: newR})
		rightX = newR.X - 6

		if cnt > 0 {
			visLbl := "全藏"
			if !anyVis {
				visLbl = "全显"
			}
			visW := measure(p, visLbl, 11) + 16
			visR := rect(rightX-visW, y+10, visW, 23)
			p.Fill(visR, th.tint.Alpha(a.miniWinBtnBg("toggle_all", 0.09)*alpha), 11.5)
			p.Text(visR.X+(visR.W-measure(p, visLbl, 11))/2, visR.Y+4.5, visLbl, 11, th.text.Alpha(0.88*alpha))
			hits = append(hits, miniWinActionHit{kind: "toggle_all", rect: visR})
		}

		// Quick-launch site chips row.
		sites := cfg.MiniWinQuickSites
		if len(sites) == 0 {
			sites = defaultMiniWinSites()
		}
		qY := y + 40
		qX := x + 14
		maxChips := min(len(sites), 4)
		chipGap := float32(6)
		chipW := (w - 28 - chipGap*float32(max(0, maxChips-1))) / float32(max(1, maxChips))
		for i := 0; i < maxChips; i++ {
			site := sites[i]
			cr := rect(qX+float32(i)*(chipW+chipGap), qY, chipW, 24)
			key := "quick|" + site.URL
			p.Fill(cr, th.tint.Alpha(a.miniWinBtnBg(key, 0.07)*alpha), 9)
			lbl := sanitizeSummary(site.Name, 8)
			lw := measure(p, lbl, 11)
			p.Text(cr.X+(cr.W-lw)/2, cr.Y+5, lbl, 11, th.text.Alpha(0.84*alpha))
			hits = append(hits, miniWinActionHit{kind: "quick", url: site.URL, rect: cr})
		}

		// Active mini-windows list or empty state.
		listTop := y + 72
		if cnt == 0 {
			hint := "点击「+ 新建」或快捷站点开启圆角小窗"
			hw := measure(p, hint, 11)
			p.Text(x+(w-hw)/2, listTop+10, hint, 11, th.textSub.Alpha(0.72*alpha))
		} else {
			maxRows := min(cnt, miniMaxWindows)
			rowStep := float32(34)
			rowH := float32(30)
			if maxRows > 4 {
				rowStep = 30
				rowH = 26
			}
			for i := 0; i < maxRows; i++ {
				mw := list[i]
				rowY := listTop + float32(i)*rowStep
				rowR := rect(x+14, rowY, w-28, rowH)
				focusKey := fmt.Sprintf("focus|%d", mw.id)
				bgA := a.miniWinBtnBg(focusKey, 0.06)
				p.Fill(rowR, th.tint.Alpha(bgA*alpha), 9)

				// Status dot.
				dotCol := th.text.Alpha(0.85)
				if mw.hidden {
					dotCol = th.textSub.Alpha(0.6)
				} else if mw.audible && !mw.muted {
					dotCol = ui.Hex("#60a5fa")
				}
				p.Fill(rect(rowR.X+9, rowR.Y+(rowR.H-6)/2, 6, 6), dotCol.Alpha(alpha), 3)

				// Small action buttons on row right: close, browser, pin, hide/show.
				btnS := float32(22)
				btnY := rowR.Y + (rowR.H-btnS)/2
				bx := rowR.X + rowR.W - btnS - 4

				drawRowBtn := func(kind, glyph string, active, danger bool) {
					br := rect(bx, btnY, btnS, btnS)
					k := fmt.Sprintf("%s|%d", kind, mw.id)
					bg := th.tint.Alpha(a.miniWinBtnBg(k, 0.08) * alpha)
					fg := th.text.Alpha(0.84 * alpha)
					if active {
						bg = th.tint.Alpha(a.miniWinBtnBg(k, 0.22) * alpha)
						fg = th.text.Alpha(alpha)
					} else if danger {
						bg = th.err.Alpha(a.miniWinBtnBg(k, 0.14) * alpha)
						fg = th.err.Alpha(alpha)
					}
					p.Fill(br, bg, 6)
					gw := measure(p, glyph, 10.5)
					p.Text(br.X+(br.W-gw)/2, br.Y+4, glyph, 10.5, fg)
					hits = append(hits, miniWinActionHit{kind: kind, id: mw.id, rect: br})
					bx -= btnS + 4
				}

				drawRowBtn("close", "×", false, true)
				drawRowBtn("browser", "↗", false, false)
				drawRowBtn("pin", "顶", mw.alwaysOnTop, false)
				visGlyph := "藏"
				if mw.hidden {
					visGlyph = "显"
				}
				drawRowBtn("toggle_vis", visGlyph, mw.hidden, false)

				// Clickable main title/domain region on the left.
				mainW := max(20, bx-rowR.X+4)
				title := mw.title
				if title == "" {
					title = shortMiniDomain(mw.url)
				}
				meta := mw.ratioID
				if mw.hidden {
					meta += " · 已收起"
				}
				labelText := sanitizeSummary(title, 16)
				p.Clip(rect(rowR.X+20, rowR.Y, mainW-20, rowR.H), 0, func() {
					p.Text(rowR.X+20, rowR.Y+7.5, labelText, 11.5, th.text.Alpha(0.92*alpha))
					tw := measure(p, labelText, 11.5)
					if rowR.X+26+tw < rowR.X+mainW-28 {
						p.Text(rowR.X+26+tw, rowR.Y+8.5, meta, 10, th.textSub.Alpha(0.75*alpha))
					}
				})
				hits = append(hits, miniWinActionHit{kind: "focus", id: mw.id, rect: rect(rowR.X, rowR.Y, mainW, rowR.H)})
			}
		}

		// Footer bar.
		footY := y + h - 32
		p.Fill(rect(x+14, footY-5, w-28, 1), th.tint.Alpha(0.08*alpha), 0)

		setLbl := "小窗设置"
		setW := measure(p, setLbl, 10.5) + 16
		setR := rect(x+14, footY, setW, 22)
		p.Fill(setR, th.tint.Alpha(a.miniWinBtnBg("settings", 0.08)*alpha), 9)
		p.Text(setR.X+8, setR.Y+4.5, setLbl, 10.5, th.text.Alpha(0.84*alpha))
		hits = append(hits, miniWinActionHit{kind: "settings", rect: setR})

		if cnt > 0 {
			closeAllLbl := "全部关闭"
			caW := measure(p, closeAllLbl, 10.5) + 16
			caR := rect(x+w-14-caW, footY, caW, 22)
			p.Fill(caR, th.err.Alpha(a.miniWinBtnBg("close_all", 0.14)*alpha), 9)
			p.Text(caR.X+8, caR.Y+4.5, closeAllLbl, 10.5, th.err.Alpha(alpha))
			hits = append(hits, miniWinActionHit{kind: "close_all", rect: caR})
		}
	})
	return hits
}

func (a *app) handleMiniWinAction(hit miniWinActionHit) {
	if a.miniWins == nil {
		return
	}
	switch hit.kind {
	case "new":
		a.setMiniWinExpanded(false)
		a.miniWins.openNewLauncher()
	case "quick":
		a.setMiniWinExpanded(false)
		a.miniWins.openURL(hit.url, "")
	case "toggle_all":
		a.miniWins.toggleAllVisibility()
	case "close_all":
		a.miniWins.closeAllAnimated()
		a.setMiniWinExpanded(false)
	case "settings":
		a.setMiniWinExpanded(false)
		a.openSettingsPage("miniwin")
	case "focus":
		if mw := a.miniWins.findByID(hit.id); mw != nil {
			a.setMiniWinExpanded(false)
			mw.restoreFromIsland()
		}
	case "toggle_vis":
		if mw := a.miniWins.findByID(hit.id); mw != nil {
			if mw.hidden {
				mw.restoreFromIsland()
			} else {
				mw.minimizeToIsland()
			}
		}
	case "pin":
		if mw := a.miniWins.findByID(hit.id); mw != nil {
			mw.toggleAlwaysOnTop()
		}
	case "browser":
		if mw := a.miniWins.findByID(hit.id); mw != nil {
			mw.openInDefaultBrowser()
		}
	case "close":
		if mw := a.miniWins.findByID(hit.id); mw != nil {
			mw.closeAnimated()
		}
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}
