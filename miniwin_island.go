package main

import (
	"fmt"
	"math"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	miniWinCardWidth    float32 = 368
	miniTileMaxCount            = 8
	miniTileCols                = 4
	miniTileHeight      float32 = 60
	miniTileGap         float32 = 8
	miniTileLongPressMs         = 240
)

type miniWinActionHit struct {
	kind  string
	id    int
	idx   int
	url   string
	title string
	rect  ui.Rect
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

func (a *app) miniWinQuickSitesList(cfg config) []miniWinSite {
	sites := cfg.MiniWinQuickSites
	if len(sites) == 0 {
		sites = defaultMiniWinSites()
	}
	if len(sites) > miniTileMaxCount {
		sites = sites[:miniTileMaxCount]
	}
	return sites
}

func (a *app) miniWinCardHeight() float32 {
	cfg := a.layout()
	sites := a.miniWinQuickSitesList(cfg)
	tileCount := len(sites)
	if a.miniWinEditMode && tileCount < miniTileMaxCount {
		tileCount++ // trailing "+" add-shortcut tile in edit mode
	}
	if tileCount < 1 {
		tileCount = 1
	}
	rows := (tileCount + miniTileCols - 1) / miniTileCols
	gridH := float32(rows)*miniTileHeight + float32(max(0, rows-1))*miniTileGap

	// Top padding (12) + Row 1 action bar (30) + gap (10) + Tile grid + bottom padding (12)
	h := 12 + 30 + 10 + gridH + 12
	if a.miniWins != nil && a.miniWins.count() > 0 {
		// Gap (10) + bottom browser tab strip (36)
		h += 10 + 36
	}
	return h
}

func miniWinHitKey(h miniWinActionHit) string {
	switch h.kind {
	case "focus", "close":
		return fmt.Sprintf("%s|%d", h.kind, h.id)
	case "quick", "delete_site":
		return fmt.Sprintf("%s|%d", h.kind, h.idx)
	default:
		return h.kind
	}
}

// --- Bold, Refined, Animated Vector Icons for the Mini-Window Control Island ---

// drawMiniWinGlyph draws a refined bold Android-style freeform mini-window icon with subtle motion.
func drawMiniWinGlyph(p *ui.Painter, cx, cy, s float32, col ui.Color, anim float32) {
	w := s * 1.18
	h := s * 0.90
	outer := rect(cx-w/2, cy-h/2, w, h)
	p.Stroke(outer, col, 3.6, 1.85)
	// Crisp bold handle pill near top edge.
	hw := w * (0.38 + 0.08*anim)
	p.Fill(rect(cx-hw/2, outer.Y+2.5, hw, 1.9), col.Alpha(0.96), 0.95)
	// Sculpted inner PiP block in bottom-right that subtly scales on hover/active.
	iw := w * 0.37
	ih := h * 0.38
	ix := outer.X + outer.W - iw - 2.3
	iy := outer.Y + outer.H - ih - 2.3
	sc := 1.0 + 0.14*anim
	p.Transform(ui.Scaling(sc, sc), ix+iw/2, iy+ih/2, func() {
		p.Fill(rect(ix, iy, iw, ih), col.Alpha(0.72+0.24*anim), 1.8)
	})
}

func drawIslandIconPlus(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	sc := 1.0 + 0.08*anim
	p.Transform(ui.Rotation(90*anim).Then(ui.Scaling(sc, sc)), cx, cy, func() {
		var h, v ui.Path
		h.MoveTo(cx-4.6, cy).LineTo(cx+4.6, cy)
		h.Cap(ui.RoundCap)
		v.MoveTo(cx, cy-4.6).LineTo(cx, cy+4.6)
		v.Cap(ui.RoundCap)
		p.StrokePath(&h, 2.15, col)
		p.StrokePath(&v, 2.15, col)
	})
}

func drawIslandIconEdit(p *ui.Painter, cx, cy float32, col ui.Color, anim, activeAnim float32) {
	// Subtle underline rule beneath the nib + bold tilted pencil that leans as if writing.
	var base ui.Path
	base.MoveTo(cx-4.8, cy+5.0).LineTo(cx+4.8, cy+5.0)
	base.Cap(ui.RoundCap)
	p.StrokePath(&base, 1.65, col.Alpha(0.45+0.40*max(anim, activeAnim)))

	rot := -12*anim - 8*activeAnim
	dy := -0.7 * anim
	p.Transform(ui.Rotation(rot), cx-3.4, cy+3.0+dy, func() {
		var body ui.Path
		body.MoveTo(cx-4.1, cy+3.2+dy).
			LineTo(cx-3.1, cy+0.2+dy).
			LineTo(cx+2.0, cy-4.9+dy).
			LineTo(cx+4.6, cy-2.3+dy).
			LineTo(cx-0.5, cy+2.8+dy).
			Close()
		body.Cap(ui.RoundCap)
		if activeAnim > 0.5 {
			p.FillPath(&body, col)
		} else {
			p.StrokePath(&body, 1.85, col)
		}
		// Solid nib tip for crisp visual weight.
		var nib ui.Path
		nib.MoveTo(cx-4.2, cy+3.3+dy).
			LineTo(cx-3.1, cy+0.8+dy).
			LineTo(cx-1.3, cy+2.6+dy).
			Close()
		p.FillPath(&nib, col)
	})
}

func drawIslandIconSettings(p *ui.Painter, cx, cy float32, col ui.Color, anim float32) {
	// Bold sculpted 6-spoke gear that smoothly rotates 60 degrees on hover.
	p.Transform(ui.Rotation(60*anim), cx, cy, func() {
		p.Stroke(rect(cx-3.2, cy-3.2, 6.4, 6.4), col, 3.2, 1.95)
		for i := 0; i < 6; i++ {
			ang := float64(i) * math.Pi / 3.0
			cosA := float32(math.Cos(ang))
			sinA := float32(math.Sin(ang))
			var tooth ui.Path
			tooth.MoveTo(cx+cosA*3.6, cy+sinA*3.6).LineTo(cx+cosA*5.5, cy+sinA*5.5)
			tooth.Cap(ui.RoundCap)
			p.StrokePath(&tooth, 2.05, col)
		}
	})
}

func drawIslandIconToggleVis(p *ui.Painter, cx, cy float32, col ui.Color, anyVis bool, anim float32) {
	// Bold Dynamic Island top capsule + bold animated chevron gliding smoothly on hover.
	capW := 10.6 + 1.4*anim
	p.Fill(rect(cx-capW/2, cy-5.0, capW, 2.5), col.Alpha(0.95), 1.25)
	var chev ui.Path
	if anyVis {
		dy := -1.8 * anim
		chev.MoveTo(cx-3.7, cy+3.5+dy).LineTo(cx, cy-0.2+dy).LineTo(cx+3.7, cy+3.5+dy)
	} else {
		dy := 1.8 * anim
		chev.MoveTo(cx-3.7, cy-0.2+dy).LineTo(cx, cy+3.5+dy).LineTo(cx+3.7, cy-0.2+dy)
	}
	chev.Cap(ui.RoundCap)
	p.StrokePath(&chev, 2.05, col)
}

func drawIslandIconTinyClose(p *ui.Painter, cx, cy, half float32, strokeW float32, col ui.Color, anim float32) {
	sc := 1.0 + 0.07*anim
	p.Transform(ui.Rotation(90*anim).Then(ui.Scaling(sc, sc)), cx, cy, func() {
		var a, b ui.Path
		a.MoveTo(cx-half, cy-half).LineTo(cx+half, cy+half)
		a.Cap(ui.RoundCap)
		b.MoveTo(cx+half, cy-half).LineTo(cx-half, cy+half)
		b.Cap(ui.RoundCap)
		p.StrokePath(&a, strokeW, col)
		p.StrokePath(&b, strokeW, col)
	})
}

func (a *app) drawSiteIconBadge(p *ui.Painter, r ui.Rect, rad float32, name, rawURL string, th islandTheme, alpha float32) {
	var bmp *ui.Bitmap
	if a.miniFavicons != nil {
		bmp = a.miniFavicons.getOrFetch(a, rawURL)
	}
	if bmp != nil {
		// Subtle light frosted plate ensures dark logos (e.g. GitHub) stay razor-sharp on dark islands.
		plate := ui.RGBA(255, 255, 255, 0.90*alpha)
		if th.light {
			plate = ui.RGBA(255, 255, 255, 0.96*alpha)
		}
		p.Fill(r, plate, rad)
		pad := max(float32(2.0), r.W*0.14)
		ir := rect(r.X+pad, r.Y+pad, r.W-pad*2, r.H-pad*2)
		p.Clip(ir, max(1.5, rad-pad*0.6), func() {
			p.Image(bmp, ir, ui.Contain)
		})
		return
	}
	// Clean monochrome monogram fallback while fetching or offline.
	p.Fill(r, th.tint.Alpha(0.12*alpha), rad)
	mono := miniSiteMonogram(name, rawURL)
	fs := r.H * 0.50
	if fs < 9.5 {
		fs = 9.5
	}
	mw := measure(p, mono, fs)
	p.Text(r.X+(r.W-mw)/2, r.Y+(r.H-fs*1.25)/2, mono, fs, th.text.Alpha(0.88*alpha))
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

	if a.miniIconAnim == nil {
		a.miniIconAnim = make(map[string]float32, 12)
	}
	iconDT := float32(1.0 / 60.0)
	if !a.miniIconLastDraw.IsZero() {
		if d := float32(now.Sub(a.miniIconLastDraw).Seconds()); d > 0 && d < 0.08 {
			iconDT = d
		}
	}
	a.miniIconLastDraw = now
	iconLerp := clamp32(iconDT*16.0, 0.16, 1.0)
	iconMoving := false
	stepIconAnim := func(key string, active bool) float32 {
		target := float32(0)
		if active {
			target = 1
		}
		cur := a.miniIconAnim[key]
		diff := target - cur
		if diff > 0.004 || diff < -0.004 {
			cur += diff * iconLerp
			iconMoving = true
		} else {
			cur = target
		}
		a.miniIconAnim[key] = cur
		return cur
	}

	var hits []miniWinActionHit
	p.Clip(r, rad, func() {
		// Collapsed pill view.
		if mm < 0.55 {
			alpha := clamp32(1-mm/0.55, 0, 1)
			cy := r.Y + r.H/2
			glyphAnim := stepIconAnim("pill_glyph", cnt > 0)
			if cnt == 0 || r.W < r.H+12 {
				cx := r.X + r.W/2
				col := th.text.Alpha(0.86 * alpha)
				if cnt > 0 {
					col = th.text.Alpha(alpha)
				}
				drawMiniWinGlyph(p, cx, cy, 13.5, col, glyphAnim)
				if cnt > 0 {
					p.Fill(rect(cx+6, cy-8, 5, 5), th.text.Alpha(0.92*alpha), 2.5)
				}
				return
			}
			iconCX := r.X + 17
			drawMiniWinGlyph(p, iconCX, cy, 13.5, th.text.Alpha(0.94*alpha), glyphAnim)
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

		// Expanded control card view — aligned with the mini-window floating control card (zero dividers!).
		alpha := clamp32((mm-0.35)/0.45, 0, 1)
		x, y, w := r.X, r.Y, r.W
		const padX float32 = 14
		const padTop float32 = 12
		const topBarH float32 = 30
		const sectionGap float32 = 10

		// Determine if user is hovering a bottom tab so Row 1 can subtly preview its title.
		hoveredTabTitle := ""
		for _, mw := range list {
			if a.miniWinHover == fmt.Sprintf("focus|%d", mw.id) || a.miniWinHover == fmt.Sprintf("close|%d", mw.id) {
				hoveredTabTitle = mw.title
				if hoveredTabTitle == "" {
					hoveredTabTitle = shortMiniDomain(mw.url)
				}
				break
			}
		}

		// --- Row 1: Unified Top Action Row (New, Edit, Toggle All, Close All, Settings) ---
		row1Y := y + padTop
		row1CY := row1Y + topBarH/2

		const btnS float32 = 30
		const btnGap float32 = 6
		bx := x + w - padX - btnS

		drawTopIconBtn := func(kind string, active, danger, primary bool, draw func(cx, cy float32, col ui.Color, hAnim, aAnim float32)) {
			br := rect(bx, row1Y, btnS, btnS)
			hov := a.miniWinHover == kind
			hAnim := stepIconAnim("btn_h_"+kind, hov)
			aAnim := stepIconAnim("btn_a_"+kind, active)
			bgA := float32(0.06)
			if primary {
				bgA = 0.11
			}
			bgA += 0.07 * hAnim
			if active {
				bgA = max(bgA, 0.17)
			}
			col := th.text.Alpha((0.84 + 0.14*max(hAnim, aAnim)) * alpha)
			switch {
			case danger && hAnim > 0.02:
				p.Fill(br, th.tint.Alpha(0.06*(1-hAnim)*alpha).MixOklab(th.err.Alpha(0.20*alpha), hAnim), 9)
				col = th.text.Alpha(0.84*alpha).MixOklab(th.err.Alpha(alpha), hAnim)
			case active:
				p.Fill(br, th.tint.Alpha(bgA*alpha), 9)
				p.Stroke(br, th.tint.Alpha(0.30*alpha), 9, 1)
				col = th.text.Alpha(alpha)
			default:
				p.Fill(br, th.tint.Alpha(bgA*alpha), 9)
			}
			draw(br.X+br.W/2, br.Y+br.H/2, col, hAnim, aAnim)
			hits = append(hits, miniWinActionHit{kind: kind, rect: br})
			bx -= btnS + btnGap
		}

		// Right-to-left placement -> visually left-to-right: [+] [✎] [⌃] [×] [⚙]
		drawTopIconBtn("settings", false, false, false, func(cx, cy float32, col ui.Color, hAnim, _ float32) {
			drawIslandIconSettings(p, cx, cy, col, hAnim)
		})
		if cnt > 0 {
			drawTopIconBtn("close_all", false, true, false, func(cx, cy float32, col ui.Color, hAnim, _ float32) {
				drawIslandIconTinyClose(p, cx, cy, 4.1, 2.05, col, hAnim)
			})
			drawTopIconBtn("toggle_all", !anyVis, false, false, func(cx, cy float32, col ui.Color, hAnim, _ float32) {
				drawIslandIconToggleVis(p, cx, cy, col, anyVis, hAnim)
			})
		}
		drawTopIconBtn("edit", a.miniWinEditMode, false, false, func(cx, cy float32, col ui.Color, hAnim, aAnim float32) {
			drawIslandIconEdit(p, cx, cy, col, hAnim, aAnim)
		})
		drawTopIconBtn("new", false, false, true, func(cx, cy float32, col ui.Color, hAnim, _ float32) {
			drawIslandIconPlus(p, cx, cy, col, hAnim)
		})

		// Left side of Row 1: minimalist bold glyph + contextual subtle badge/title (clipped cleanly before buttons).
		leftMaxW := max(24, (bx+btnS)-(x+padX)-4)
		hdrGlyphAnim := stepIconAnim("hdr_glyph", hoveredTabTitle != "" || a.miniWinEditMode)
		p.Clip(rect(x+padX, row1Y, leftMaxW, topBarH), 0, func() {
			drawMiniWinGlyph(p, x+padX+9, row1CY, 12.8, th.text.Alpha(0.88*alpha), hdrGlyphAnim)
			textX := x + padX + 23
			switch {
			case hoveredTabTitle != "":
				lbl := sanitizeSummary(hoveredTabTitle, 14)
				p.Text(textX, row1Y+7.5, lbl, 11.5, th.text.Alpha(0.86*alpha))
			case a.miniWinEditMode:
				p.Text(textX, row1Y+7.5, "点击编辑 · 拖动排序", 11.2, th.text.Alpha(0.84*alpha))
			case cnt > 0:
				cntLbl := fmt.Sprintf("%d / %d", cnt, miniMaxWindows)
				cw := measure(p, cntLbl, 10.5) + 12
				p.Fill(rect(textX, row1Y+6, cw, 18), th.tint.Alpha(0.08*alpha), 9)
				p.Text(textX+6, row1Y+8.2, cntLbl, 10.5, th.textSub.Alpha(0.92*alpha))
			default:
				p.Text(textX, row1Y+7.5, "小窗", 12, th.text.Alpha(0.86*alpha))
			}
		})

		// --- Row 2: Shortcut Tiles Grid (Long-press to lift & drag-reorder) ---
		sites := a.miniWinQuickSitesList(cfg)
		gridTop := row1Y + topBarH + sectionGap
		innerW := w - padX*2
		tileW := (innerW - float32(miniTileCols-1)*miniTileGap) / float32(miniTileCols)

		// Compute slot rectangles and store on app for drag hit-testing.
		slots := make([]ui.Rect, len(sites))
		for i := range sites {
			col := i % miniTileCols
			row := i / miniTileCols
			slots[i] = rect(
				x+padX+float32(col)*(tileW+miniTileGap),
				gridTop+float32(row)*(miniTileHeight+miniTileGap),
				tileW,
				miniTileHeight,
			)
		}
		a.miniTileSlots = slots

		if a.miniTileAnimPos == nil {
			a.miniTileAnimPos = make(map[string]ui.Point, len(sites))
		}
		tileDT := float32(1.0 / 60.0)
		if !a.miniTileLastDraw.IsZero() {
			if d := float32(now.Sub(a.miniTileLastDraw).Seconds()); d > 0 && d < 0.08 {
				tileDT = d
			}
		}
		a.miniTileLastDraw = now
		tileLerp := clamp32(tileDT*18.0, 0.15, 1.0)
		tileMoving := false

		drawTile := func(idx int, site miniWinSite, tr ui.Rect, elevated bool, holdFrac float32) {
			key := fmt.Sprintf("quick|%d", idx)
			hov := !a.miniTileDragging && a.miniWinHover == key
			bgA := float32(0.06)
			if elevated {
				bgA = 0.16
			} else if hov {
				bgA = 0.12
			}
			sc := float32(1.0)
			if elevated {
				sc = 1.06
			} else if holdFrac > 0.02 {
				sc = 1.0 - 0.035*holdFrac
			}

			paintCard := func() {
				if elevated {
					p.Shadow(tr, 12, 0, 6, 16, 0, ui.RGBA(0, 0, 0, 0.42*alpha))
				}
				p.Fill(tr, th.tint.Alpha(bgA*alpha), 12)
				switch {
				case elevated:
					p.Stroke(tr, th.tint.Alpha(0.42*alpha), 12, 1.2)
				case holdFrac > 0.02:
					p.Stroke(tr, th.tint.Alpha((0.18+0.34*holdFrac)*alpha), 12, 1.2)
				case a.miniWinEditMode:
					p.Stroke(tr, th.tint.Alpha(0.18*alpha), 12, 1)
				}

				// Centered 24x24 favicon/monogram tile icon.
				const iconS float32 = 24
				ir := rect(tr.X+(tr.W-iconS)/2, tr.Y+9, iconS, iconS)
				a.drawSiteIconBadge(p, ir, 7, site.Name, site.URL, th, alpha)

				// Centered single-line site title below icon.
				lbl := sanitizeSummary(site.Name, 7)
				if lbl == "" {
					lbl = sanitizeSummary(shortMiniDomain(site.URL), 8)
				}
				lw := measure(p, lbl, 10.5)
				p.Clip(rect(tr.X+4, tr.Y+37, tr.W-8, 18), 0, func() {
					tx := tr.X + (tr.W-lw)/2
					if tx < tr.X+4 {
						tx = tr.X + 4
					}
					p.Text(tx, tr.Y+38.5, lbl, 10.5, th.text.Alpha(0.86*alpha))
				})

				// Edit mode corner delete button (when more than 1 shortcut exists).
				if a.miniWinEditMode && !elevated && len(sites) > 1 {
					const delS float32 = 16
					dr := rect(tr.X+tr.W-delS-3, tr.Y+3, delS, delS)
					delKey := fmt.Sprintf("delete_site|%d", idx)
					delHov := a.miniWinHover == delKey
					delBg := th.tint.Alpha(0.18 * alpha)
					delFg := th.text.Alpha(0.82 * alpha)
					if delHov {
						delBg = th.err.Alpha(0.28 * alpha)
						delFg = th.err.Alpha(alpha)
					}
					p.Fill(dr, delBg, delS/2)
					delAnim := stepIconAnim("del_"+delKey, delHov)
					drawIslandIconTinyClose(p, dr.X+dr.W/2, dr.Y+dr.H/2, 2.8, 1.65, delFg, delAnim)
					// Register delete hit before tile hit so corner X wins hit-testing.
					hits = append(hits, miniWinActionHit{kind: "delete_site", idx: idx, rect: dr})
				}
			}

			if sc != 1.0 {
				p.Transform(ui.Scaling(sc, sc), tr.X+tr.W/2, tr.Y+tr.H/2, paintCard)
			} else {
				paintCard()
			}
		}

		// Draw non-dragged tiles first (with smooth slot glide animation).
		for i, site := range sites {
			slot := slots[i]
			animKey := fmt.Sprintf("%s|%s", site.URL, site.Name)
			if a.miniTileDragging && i == a.miniTilePressIdx {
				// Subtle recessed destination slot placeholder while dragging.
				p.Fill(slot, th.tint.Alpha(0.035*alpha), 12)
				p.Stroke(slot, th.tint.Alpha(0.18*alpha), 12, 1)
				a.miniTileAnimPos[animKey] = ui.Point{X: slot.X, Y: slot.Y}
				continue
			}

			curPos, ok := a.miniTileAnimPos[animKey]
			if !ok {
				curPos = ui.Point{X: slot.X, Y: slot.Y}
			} else {
				dx := slot.X - curPos.X
				dy := slot.Y - curPos.Y
				if math.Hypot(float64(dx), float64(dy)) > 0.45 {
					curPos.X += dx * tileLerp
					curPos.Y += dy * tileLerp
					tileMoving = true
				} else {
					curPos.X, curPos.Y = slot.X, slot.Y
				}
			}
			a.miniTileAnimPos[animKey] = curPos

			holdFrac := float32(0)
			if !a.miniTileDragging && a.miniTilePressActive && a.miniTilePressIdx == i && !a.miniTilePressAt.IsZero() {
				holdFrac = clamp32(float32(now.Sub(a.miniTilePressAt).Milliseconds())/float32(miniTileLongPressMs), 0, 1)
			}
			tr := rect(curPos.X, curPos.Y, slot.W, slot.H)
			drawTile(i, site, tr, false, holdFrac)
			hits = append(hits, miniWinActionHit{kind: "quick", idx: i, url: site.URL, rect: slot})
		}

		// Trailing "+" add-shortcut tile in Edit Mode when under max capacity.
		tileCount := len(sites)
		if a.miniWinEditMode && tileCount < miniTileMaxCount {
			col := tileCount % miniTileCols
			row := tileCount / miniTileCols
			addR := rect(
				x+padX+float32(col)*(tileW+miniTileGap),
				gridTop+float32(row)*(miniTileHeight+miniTileGap),
				tileW,
				miniTileHeight,
			)
			addHov := a.miniWinHover == "add_site"
			addAnim := stepIconAnim("add_site", addHov)
			p.Fill(addR, th.tint.Alpha((0.04+0.07*addAnim)*alpha), 12)
			p.Stroke(addR, th.tint.Alpha((0.16+0.14*addAnim)*alpha), 12, 1)
			drawIslandIconPlus(p, addR.X+addR.W/2, addR.Y+22, th.text.Alpha((0.76+0.20*addAnim)*alpha), addAnim)
			addLbl := "添加"
			alw := measure(p, addLbl, 10.5)
			p.Text(addR.X+(addR.W-alw)/2, addR.Y+38.5, addLbl, 10.5, th.textSub.Alpha(0.84*alpha))
			hits = append(hits, miniWinActionHit{kind: "add_site", rect: addR})
			tileCount++
		}

		// Draw lifted dragged tile LAST so it floats cleanly above every sibling tile.
		if a.miniTileDragging && a.miniTilePressIdx >= 0 && a.miniTilePressIdx < len(sites) {
			site := sites[a.miniTilePressIdx]
			dragX := clamp32(a.miniTileCurX-a.miniTileGrabDX, x+6, x+w-tileW-6)
			dragY := clamp32(a.miniTileCurY-a.miniTileGrabDY, gridTop-10, r.Y+r.H-miniTileHeight-6)
			drawTile(a.miniTilePressIdx, site, rect(dragX, dragY, tileW, miniTileHeight), true, 0)
		}
		a.miniTileAnimating = tileMoving

		// --- Row 3: Bottom Browser-Style Tab Strip (adaptive icon+text -> icon-only) ---
		if cnt > 0 {
			rows := (tileCount + miniTileCols - 1) / miniTileCols
			gridH := float32(rows)*miniTileHeight + float32(max(0, rows-1))*miniTileGap
			tabTrayY := gridTop + gridH + sectionGap
			tabTrayR := rect(x+padX, tabTrayY, innerW, 36)
			p.Fill(tabTrayR, th.tint.Alpha(0.045*alpha), 11)

			const trayPad float32 = 3
			const tabGap float32 = 4
			tabInnerW := tabTrayR.W - trayPad*2
			tabH := tabTrayR.H - trayPad*2
			tabW := (tabInnerW - float32(cnt-1)*tabGap) / float32(cnt)
			showText := miniWinTabShowsText(tabW)

			for i, mw := range list {
				tx := tabTrayR.X + trayPad + float32(i)*(tabW+tabGap)
				ty := tabTrayR.Y + trayPad
				tabR := rect(tx, ty, tabW, tabH)

				focusKey := fmt.Sprintf("focus|%d", mw.id)
				closeKey := fmt.Sprintf("close|%d", mw.id)
				tabHov := a.miniWinHover == focusKey || a.miniWinHover == closeKey
				closeHov := a.miniWinHover == closeKey

				// Tab pill surface reflects active/compact/hidden window state.
				tabBgA := float32(0.11)
				contentDim := float32(1.0)
				if mw.hidden {
					tabBgA = 0.03
					contentDim = 0.56
				} else if mw.compact {
					tabBgA = 0.075
					contentDim = 0.88
				}
				if tabHov {
					tabBgA += 0.065
					if contentDim < 0.88 {
						contentDim = 0.88
					}
				}
				p.Fill(tabR, th.tint.Alpha(tabBgA*alpha), 8.5)
				if !mw.hidden && !mw.compact {
					p.Stroke(tabR, th.tint.Alpha(0.12*alpha), 8.5, 1)
				}

				title := mw.title
				if title == "" {
					title = shortMiniDomain(mw.url)
				}

				const tabIconS float32 = 17
				drawTabIcon := func(ir ui.Rect) {
					if mw.isNewTab {
						p.Fill(ir, th.tint.Alpha(0.14*alpha*contentDim), 4.5)
						drawIslandIconPlus(p, ir.X+ir.W/2, ir.Y+ir.H/2, th.text.Alpha(0.88*alpha*contentDim), 0)
					} else {
						a.drawSiteIconBadge(p, ir, 4.5, title, mw.url, th, alpha*contentDim)
					}
				}
				if showText {
					// Wide enough (e.g. 1-3 tabs): show crisp favicon + title (+ subtle close X).
					iconR := rect(tabR.X+7, tabR.Y+(tabR.H-tabIconS)/2, tabIconS, tabIconS)
					drawTabIcon(iconR)

					showClose := tabW >= 140 || tabHov
					rightReserve := float32(7)
					if showClose {
						const cs float32 = 18
						cr := rect(tabR.X+tabR.W-cs-5, tabR.Y+(tabR.H-cs)/2, cs, cs)
						cBg := ui.Transparent
						cFg := th.textSub.Alpha(0.72 * alpha)
						if closeHov {
							cBg = th.err.Alpha(0.20 * alpha)
							cFg = th.err.Alpha(alpha)
						} else if tabHov {
							cBg = th.tint.Alpha(0.08 * alpha)
							cFg = th.text.Alpha(0.86 * alpha)
						}
						if cBg.A > 0 {
							p.Fill(cr, cBg, 5)
						}
						cAnim := stepIconAnim("tab_c_"+closeKey, closeHov)
						drawIslandIconTinyClose(p, cr.X+cr.W/2, cr.Y+cr.H/2, 3.0, 1.65, cFg, cAnim)
						hits = append(hits, miniWinActionHit{kind: "close", id: mw.id, title: title, rect: cr})
						rightReserve = cs + 9
					}

					// Title (+ subtle compact/hidden state suffix when single wide tab).
					txtX := iconR.X + iconR.W + 6
					txtW := max(8, tabR.X+tabR.W-rightReserve-txtX)
					displayTitle := title
					if mw.compact && tabW >= 220 {
						displayTitle += " · 迷你"
					} else if mw.hidden && tabW >= 220 {
						displayTitle += " · 已收起"
					}
					p.Clip(rect(txtX, tabR.Y, txtW, tabR.H), 0, func() {
						p.Text(txtX, tabR.Y+7.5, displayTitle, 11.2, th.text.Alpha(0.92*alpha*contentDim))
					})
					if mw.audible && !mw.muted {
						pulse := float32(0.5 + 0.5*math.Sin(float64(now.UnixNano())/1e9*5.4))
						p.Fill(rect(iconR.X-1.5, iconR.Y-1.5, 4.5, 4.5), ui.Hex("#60a5fa").Alpha(pulse*alpha), 2.25)
					}
				} else {
					// Narrow tab (many tabs open): centered icon only, no text!
					iconR := rect(tabR.X+(tabR.W-tabIconS)/2, tabR.Y+(tabR.H-tabIconS)/2, tabIconS, tabIconS)
					drawTabIcon(iconR)

					if mw.audible && !mw.muted {
						pulse := float32(0.5 + 0.5*math.Sin(float64(now.UnixNano())/1e9*5.4))
						p.Fill(rect(iconR.X-1.5, iconR.Y-1.5, 4.5, 4.5), ui.Hex("#60a5fa").Alpha(pulse*alpha), 2.25)
					}
					// Subtle bottom indicator dot for compact windows in icon-only mode.
					if mw.compact {
						p.Fill(rect(tabR.X+tabR.W/2-2, tabR.Y+tabR.H-4, 4, 2), th.text.Alpha(0.55*alpha), 1)
					}
					// Compact corner close badge revealed on hover so individual icon-only tabs remain closable.
					if tabHov {
						const cs float32 = 13
						cr := rect(tabR.X+tabR.W-cs-1, tabR.Y+1, cs, cs)
						cBg := th.tint.Alpha(0.22 * alpha)
						cFg := th.text.Alpha(0.88 * alpha)
						if closeHov {
							cBg = th.err.Alpha(0.30 * alpha)
							cFg = th.err.Alpha(alpha)
						}
						p.Fill(cr, cBg, cs/2)
						cAnim := stepIconAnim("tab_ic_"+closeKey, closeHov)
						drawIslandIconTinyClose(p, cr.X+cr.W/2, cr.Y+cr.H/2, 2.4, 1.55, cFg, cAnim)
						hits = append(hits, miniWinActionHit{kind: "close", id: mw.id, title: title, rect: cr})
					}
				}

				hits = append(hits, miniWinActionHit{kind: "focus", id: mw.id, title: title, rect: tabR})
			}
		}
	})
	a.miniIconAnimating = iconMoving
	return hits
}

func (a *app) saveMiniWinQuickSitesAsync() {
	cfgCopy := a.cfg
	cfgCopy.MiniWinQuickSites = append([]miniWinSite(nil), a.cfg.MiniWinQuickSites...)
	cfgCopy.MiniWinCustomEngines = cloneMiniSearchEngines(a.cfg.MiniWinCustomEngines)
	cfgCopy.MiniWinSiteSizes = cloneMiniWinSiteSizes(a.cfg.MiniWinSiteSizes)
	go func() {
		_ = atomicSave(filepath.Join(root, "settings-mygo.json"), cfgCopy)
	}()
}

// handleMiniWinTilePointer manages long-press lifting and live drag-to-reorder of shortcut tiles.
// Returns true when the pointer event is consumed by an active tile drag.
func (a *app) handleMiniWinTilePointer(px, py float32, over, pressed bool, hit *miniWinActionHit) bool {
	if !a.miniWinOpen {
		if a.miniTilePressActive || a.miniTileDragging {
			a.miniTilePressActive = false
			a.miniTilePressIdx = -1
			a.miniTileDragging = false
		}
		return false
	}

	// Start tracking when user presses on a quick-site tile (not on its corner delete X).
	if !a.miniTilePressActive {
		if pressed && hit != nil && hit.kind == "quick" {
			a.miniTilePressActive = true
			a.miniTilePressIdx = hit.idx
			a.miniTilePressAt = time.Now()
			a.miniTileStartX, a.miniTileStartY = px, py
			a.miniTileCurX, a.miniTileCurY = px, py
			a.miniTileGrabDX = px - hit.rect.X
			a.miniTileGrabDY = py - hit.rect.Y
			a.miniTileDragging = false
			a.miniTileDirty = false
			if a.win != nil {
				a.win.Invalidate()
			}
		}
		return false
	}

	// Check if left mouse button is still held (handles dragging cleanly even near card edges).
	held := leftMouseDown()
	if !held {
		wasDragging := a.miniTileDragging
		dirty := a.miniTileDirty
		a.miniTilePressActive = false
		a.miniTilePressIdx = -1
		a.miniTileDragging = false
		a.miniTileDirty = false
		if wasDragging {
			a.miniTileSuppressClickUntil = time.Now().Add(200 * time.Millisecond)
			if dirty {
				a.saveMiniWinQuickSitesAsync()
			}
			if a.win != nil {
				a.win.Invalidate()
			}
			return true
		}
		return false
	}

	// Button still held: update cursor position in window coordinates.
	if over {
		a.miniTileCurX, a.miniTileCurY = px, py
	} else if a.win != nil && !a.win.IsDestroyed() {
		sc := mygo.Screen.CursorScreenPoint()
		wb := a.win.Bounds()
		a.miniTileCurX = float32(sc.X - wb.X)
		a.miniTileCurY = float32(sc.Y - wb.Y)
	}
	a.lastAction = time.Now()

	if !a.miniTileDragging {
		dist := math.Hypot(float64(a.miniTileCurX-a.miniTileStartX), float64(a.miniTileCurY-a.miniTileStartY))
		if a.miniWinEditMode {
			if dist >= 5 {
				a.miniTileDragging = true
			}
		} else {
			if dist > 12 {
				// User moved away before long-press completed: cancel pending lift.
				a.miniTilePressActive = false
				a.miniTilePressIdx = -1
				return false
			}
			if time.Since(a.miniTilePressAt) >= time.Duration(miniTileLongPressMs)*time.Millisecond {
				a.miniTileDragging = true
			}
		}
		if !a.miniTileDragging {
			return false
		}
	}

	// Active drag: find closest tile slot to dragged tile center and smoothly swap in place.
	if len(a.miniTileSlots) > 1 && a.miniTilePressIdx >= 0 && a.miniTilePressIdx < len(a.miniTileSlots) {
		slot0 := a.miniTileSlots[0]
		cx := a.miniTileCurX - a.miniTileGrabDX + slot0.W/2
		cy := a.miniTileCurY - a.miniTileGrabDY + slot0.H/2
		bestIdx := a.miniTilePressIdx
		bestDist := math.MaxFloat64
		for i, sl := range a.miniTileSlots {
			scx := sl.X + sl.W/2
			scy := sl.Y + sl.H/2
			d := math.Hypot(float64(cx-scx), float64(cy-scy))
			if d < bestDist {
				bestDist = d
				bestIdx = i
			}
		}
		if bestIdx != a.miniTilePressIdx {
			if len(a.cfg.MiniWinQuickSites) == 0 {
				a.cfg.MiniWinQuickSites = defaultMiniWinSites()
			}
			if bestIdx < len(a.cfg.MiniWinQuickSites) && a.miniTilePressIdx < len(a.cfg.MiniWinQuickSites) {
				a.cfg.MiniWinQuickSites = moveMiniWinSite(a.cfg.MiniWinQuickSites, a.miniTilePressIdx, bestIdx)
				if a.draft != nil && bestIdx < len(a.draft.cfg.MiniWinQuickSites) && a.miniTilePressIdx < len(a.draft.cfg.MiniWinQuickSites) {
					a.draft.cfg.MiniWinQuickSites = moveMiniWinSite(a.draft.cfg.MiniWinQuickSites, a.miniTilePressIdx, bestIdx)
				}
				a.miniTilePressIdx = bestIdx
				a.miniTileDirty = true
			}
		}
	}
	if a.win != nil {
		a.win.Invalidate()
	}
	return true
}

func (a *app) handleMiniWinAction(hit miniWinActionHit) {
	if a.miniWins == nil {
		return
	}
	if time.Now().Before(a.miniTileSuppressClickUntil) && hit.kind == "quick" {
		return
	}
	switch hit.kind {
	case "new":
		a.setMiniWinExpanded(false)
		a.miniWins.openNewLauncher()
	case "edit":
		a.miniWinEditMode = !a.miniWinEditMode
		a.lastAction = time.Now()
	case "add_site":
		a.setMiniWinExpanded(false)
		a.miniWins.openSiteEditor(-1)
	case "settings":
		a.setMiniWinExpanded(false)
		a.openSettingsPage("miniwin")
	case "delete_site":
		if len(a.cfg.MiniWinQuickSites) == 0 {
			a.cfg.MiniWinQuickSites = defaultMiniWinSites()
		}
		if len(a.cfg.MiniWinQuickSites) > 1 && hit.idx >= 0 && hit.idx < len(a.cfg.MiniWinQuickSites) {
			a.cfg.MiniWinQuickSites = append(a.cfg.MiniWinQuickSites[:hit.idx], a.cfg.MiniWinQuickSites[hit.idx+1:]...)
			if a.draft != nil && hit.idx < len(a.draft.cfg.MiniWinQuickSites) {
				a.draft.cfg.MiniWinQuickSites = append(a.draft.cfg.MiniWinQuickSites[:hit.idx], a.draft.cfg.MiniWinQuickSites[hit.idx+1:]...)
			}
			a.saveMiniWinQuickSitesAsync()
			a.miniWins.invalidateNewTabs()
			a.lastAction = time.Now()
		}
	case "quick":
		if a.miniWinEditMode {
			// In edit mode, clicking an existing tile opens its quick editor (name & URL).
			a.setMiniWinExpanded(false)
			a.miniWins.openSiteEditor(hit.idx)
			return
		}
		a.setMiniWinExpanded(false)
		a.miniWins.openURL(hit.url, "")
	case "toggle_all":
		a.miniWins.toggleAllVisibility()
	case "close_all":
		a.miniWins.closeAllAnimated()
		a.setMiniWinExpanded(false)
	case "focus":
		if mw := a.miniWins.findByID(hit.id); mw != nil {
			a.setMiniWinExpanded(false)
			mw.restoreFromIsland()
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
