package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	captionPillMinW   float32 = 96
	captionCardWidth  float32 = 360
	captionCardHeight float32 = 230
)

type captionActionHit struct {
	kind string
	rect ui.Rect
}

func (a *app) captionPillDisplay(cfg config) (text string, isTrans bool, dot ui.Color, pulse bool) {
	snap := a.captionSnap
	seg := snap.Live
	if strings.TrimSpace(seg.Original) == "" {
		if snap.Paused {
			return "字幕已暂停", false, dim, false
		}
		if snap.LastError != "" {
			return snap.EngineStatus, false, ui.Hex("#ff7a7a"), true
		}
		if snap.EngineStatus != "" && snap.EngineStatus != "运行中" && snap.EngineStatus != "未启用" {
			return snap.EngineStatus, false, ui.Hex("#ffbf70"), true
		}
		return "实时字幕待命", false, dim, false
	}

	txt, showingTrans := captionDisplayText(seg, cfg, a.captionShowTrans)
	if showingTrans {
		return txt, true, mint, false
	}
	if cfg.CaptionTranslateEnabled && a.captionShowTrans {
		if seg.TransState == "pending" {
			return txt, false, ui.Hex("#ffbf70"), true
		}
		if seg.TransState == "error" {
			return txt, false, ui.Hex("#ff7a7a"), false
		}
	}
	return txt, false, white.Alpha(0.85), false
}

func (a *app) captionEngineLabel(cfg config) string {
	switch cfg.CaptionEngine {
	case captionEngines[1]:
		return "本地 · " + cfg.CaptionLocalModelID
	case captionEngines[2]:
		return "API 接口"
	default:
		return "原生 (Win11)"
	}
}

func (a *app) drawCaptionTextTrailing(p *ui.Painter, r ui.Rect, size float32, text string, col ui.Color) {
	if text == "" || r.W <= 2 {
		return
	}
	total := measure(p, text, size)
	x := r.X
	if total > r.W {
		// Anchor to the trailing edge so the latest spoken words stay visible.
		x = r.X + r.W - total
	}
	y := r.Y + (r.H-size*1.22)/2
	p.Clip(r, 0, func() {
		p.Text(x, y, text, size, col)
	})
}

func wrapCaptionLines(p *ui.Painter, text string, maxW, size float32, maxLines int) []string {
	text = strings.TrimSpace(text)
	if text == "" || maxW <= 8 || maxLines <= 0 {
		return nil
	}
	runes := []rune(text)
	var lines []string
	start := 0
	for start < len(runes) && len(lines) < maxLines {
		if len(lines) == maxLines-1 {
			rem := string(runes[start:])
			if measure(p, rem, size) <= maxW {
				lines = append(lines, rem)
				break
			}
			// Ellipsize the final line if it overflows.
			end := len(runes)
			for end > start+1 && measure(p, string(runes[start:end])+"…", size) > maxW {
				end--
			}
			lines = append(lines, strings.TrimSpace(string(runes[start:end]))+"…")
			break
		}
		best := start
		lastSpace := -1
		for i := start + 1; i <= len(runes); i++ {
			if runes[i-1] == ' ' {
				lastSpace = i - 1
			}
			if measure(p, string(runes[start:i]), size) > maxW {
				break
			}
			best = i
		}
		if best <= start {
			best = start + 1
		}
		if best < len(runes) && lastSpace > start && lastSpace > best-16 {
			best = lastSpace
		}
		lines = append(lines, strings.TrimSpace(string(runes[start:best])))
		start = best
		for start < len(runes) && runes[start] == ' ' {
			start++
		}
	}
	return lines
}

func (a *app) drawCaption(p *ui.Painter, r ui.Rect, rad, mm float32, cfg config, now time.Time) []captionActionHit {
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

	txt, _, dotCol, wantPulse := a.captionPillDisplay(cfg)
	if th.light {
		switch dotCol {
		case mint:
			dotCol = th.mint
		case dim:
			dotCol = th.textSub
		case ui.Hex("#ffbf70"):
			dotCol = th.warn
		case ui.Hex("#ff7a7a"):
			dotCol = th.err
		default:
			dotCol = th.text.Alpha(0.85)
		}
	}
	pulseAlpha := float32(1)
	if wantPulse {
		pulseAlpha = float32(0.45 + 0.55*(0.5+0.5*math.Sin(float64(now.UnixNano())/1e9*4.8)))
	}

	var hits []captionActionHit
	p.Clip(r, rad, func() {
		if mm < 0.55 {
			// Collapsed single-layer caption pill: clean text only (no left dot).
			alpha := clamp32(1-mm/0.55, 0, 1)
			const padX float32 = 14
			fontSize := float32(12.5)
			a.drawCaptionTextTrailing(p, rect(r.X+padX, r.Y, max(0, r.W-padX*2), r.H), fontSize, txt, th.text.Alpha(0.92*alpha))
			return
		}

		// Expanded control card ("大岛"): unified controls for translation toggle & original/translated mode.
		alpha := clamp32((mm-0.35)/0.45, 0, 1)
		snap := a.captionSnap
		x, y, w, h := r.X, r.Y, r.W, r.H

		// Header row.
		dotR := rect(x+16, y+18, 7, 7)
		p.Fill(dotR, dotCol.Alpha(alpha*pulseAlpha), 3.5)
		engLbl := a.captionEngineLabel(cfg)
		p.Text(x+29, y+13, engLbl, 12, th.text.Alpha(0.92*alpha))

		modeLbl := "原文"
		modeCol := th.text.Alpha(0.65 * alpha)
		modeBg := th.tint.Alpha(0.10 * alpha)
		if cfg.CaptionTranslateEnabled && a.captionShowTrans {
			modeLbl = "译文"
			if snap.Live.Translated == "" {
				modeLbl = "原文"
			}
			modeCol = th.mint.Alpha(alpha)
			modeBg = th.mint.Alpha(0.16 * alpha)
			if snap.Live.Original != "" && snap.Live.Translated == "" && snap.Live.TransState == "pending" {
				modeLbl = "翻译中…"
				modeCol = th.warn.Alpha(alpha)
				modeBg = th.warn.Alpha(0.16 * alpha)
			}
		}
		mw := measure(p, modeLbl, 10.5) + 14
		badgeX := x + 29 + measure(p, engLbl, 12) + 8
		if badgeX+mw < x+w-74 {
			badgeR := rect(badgeX, y+12.5, mw, 19)
			p.Fill(badgeR, modeBg, 9.5)
			p.Text(badgeX+7, y+15, modeLbl, 10.5, modeCol)
		}

		// Pause / Resume pill button on header right.
		pauseLbl := "暂停"
		if snap.Paused {
			pauseLbl = "继续"
		}
		pauseR := rect(x+w-68, y+10.5, 52, 23)
		p.Fill(pauseR, th.tint.Alpha(a.captionBtnBg("pause", 0.09)*alpha), 11.5)
		pw := measure(p, pauseLbl, 11)
		p.Text(pauseR.X+(pauseR.W-pw)/2, pauseR.Y+4.5, pauseLbl, 11, th.text.Alpha(0.9*alpha))
		hits = append(hits, captionActionHit{kind: "pause", rect: pauseR})

		// Current utterance area (strictly single-layer, up to 2 lines).
		curBox := rect(x+14, y+41, w-28, 46)
		p.Fill(curBox, th.tint.Alpha(0.05*alpha), 10)
		lines := wrapCaptionLines(p, txt, curBox.W-20, 12.5, 2)
		if len(lines) == 1 {
			p.Text(curBox.X+10, curBox.Y+14.5, lines[0], 12.5, th.text.Alpha(0.95*alpha))
		} else {
			for i, ln := range lines {
				p.Text(curBox.X+10, curBox.Y+6+float32(i)*18, ln, 12.5, th.text.Alpha(0.95*alpha))
			}
		}

		// Recognition and written form are independent. Both selectors
		// fit on one row, even when a long model name fills the header.
		if w >= captionCardWidth-1 && h >= 200 {
			hits = append(hits, a.drawCaptionSelectors(p, x+14, y+93, cfg, alpha)...)
		}

		// Error hint line if present.
		errHint := snap.LastError
		if a.captionSaveError != "" {
			errHint = a.captionSaveError
		}
		if errHint == "" && cfg.CaptionTranslateEnabled {
			errHint = snap.TranslateError
		}
		histTop := y + 126
		histCount := 3
		if errHint != "" {
			eh := wrapCaptionLines(p, errHint, w-32, 10.5, 1)
			if len(eh) > 0 {
				errCol := ui.Hex("#ff8b8b")
				if th.light {
					errCol = th.err
				}
				p.Text(x+16, y+124, eh[0], 10.5, errCol.Alpha(0.9*alpha))
			}
			histTop = y + 142
			histCount = 2
		}

		// Recent finalized history (single-layer following current mode).
		end := len(snap.History)
		if end > 0 && snap.History[end-1].ID == snap.Live.ID {
			end--
		}
		if end > 0 {
			start := max(0, end-histCount)
			row := 0
			for i := end - 1; i >= start; i-- {
				ht, _ := captionDisplayText(snap.History[i], cfg, a.captionShowTrans)
				hl := wrapCaptionLines(p, ht, w-32, 11, 1)
				if len(hl) > 0 {
					p.Text(x+16, histTop+float32(row)*18, hl[0], 11, th.text.Alpha(0.66*alpha))
				}
				row++
			}
		} else if errHint == "" {
			p.Text(x+16, histTop+10, "暂无历史字幕记录", 11, th.textSub.Alpha(0.55*alpha))
		}

		// Divider + bottom action bar.
		btnY := y + h - 40
		p.Fill(rect(x+14, btnY-8, w-28, 1), th.tint.Alpha(0.08*alpha), 0)

		transBtnLbl := "翻译: 关"
		transCol := th.text.Alpha(0.88 * alpha)
		transBg := th.tint.Alpha(a.captionBtnBg("toggle_trans", 0.08) * alpha)
		if cfg.CaptionTranslateEnabled {
			transBtnLbl = "翻译: 开"
			transCol = th.mint.Alpha(alpha)
			transBg = th.mint.Alpha(a.captionBtnBg("toggle_trans", 0.16) * alpha)
		}

		modeBtnLbl := "看原文"
		if !a.captionShowTrans {
			modeBtnLbl = "看译文"
		}
		modeBtnEnabled := cfg.CaptionTranslateEnabled

		type btnDef struct {
			kind    string
			label   string
			w       float32
			bg      ui.Color
			fg      ui.Color
			enabled bool
		}
		defs := []btnDef{
			{kind: "toggle_trans", label: transBtnLbl, w: 74, bg: transBg, fg: transCol, enabled: true},
			{
				kind:    "toggle_mode",
				label:   modeBtnLbl,
				w:       66,
				bg:      th.tint.Alpha(a.captionBtnBg("toggle_mode", 0.08) * alpha),
				fg:      th.text.Alpha(0.90 * alpha),
				enabled: modeBtnEnabled,
			},
			{kind: "copy", label: "复制", w: 56, bg: th.tint.Alpha(a.captionBtnBg("copy", 0.08) * alpha), fg: th.text.Alpha(0.90 * alpha), enabled: true},
			{kind: "clear", label: "清空", w: 56, bg: th.tint.Alpha(a.captionBtnBg("clear", 0.08) * alpha), fg: th.text.Alpha(0.90 * alpha), enabled: true},
			{kind: "settings", label: "设置", w: 56, bg: th.tint.Alpha(a.captionBtnBg("settings", 0.08) * alpha), fg: th.text.Alpha(0.90 * alpha), enabled: true},
		}
		if a.copiedUntil.After(now) && a.toastMsg == "已复制字幕" {
			defs[2].label = "已复制"
			defs[2].fg = th.mint.Alpha(alpha)
		}
		const bGap float32 = 6
		bx := x + 14
		for _, d := range defs {
			br := rect(bx, btnY, d.w, 26)
			fg := d.fg
			bg := d.bg
			if !d.enabled {
				fg = th.textSub.Alpha(0.45 * alpha)
				bg = th.tint.Alpha(0.04 * alpha)
			}
			p.Fill(br, bg, 13)
			lw := measure(p, d.label, 11.2)
			p.Text(br.X+(br.W-lw)/2, br.Y+5.5, d.label, 11.2, fg)
			if d.enabled {
				hits = append(hits, captionActionHit{kind: d.kind, rect: br})
			}
			bx += d.w + bGap
		}
	})
	return hits
}

func (a *app) captionBtnBg(kind string, base float32) float32 {
	if a.captionHover == kind {
		return base + 0.08
	}
	return base
}

func (a *app) drawCaptionSelectors(p *ui.Painter, x, y float32, cfg config, alpha float32) []captionActionHit {
	th := a.islandTheme(cfg)
	hits := make([]captionActionHit, 0, 8)
	button := func(left, width float32, kind, label string, selected bool) {
		r := rect(left, y, width, 25)
		bg, fg := th.tint.Alpha(a.captionBtnBg(kind, 0.07)*alpha), th.text.Alpha(0.74*alpha)
		if selected {
			bg, fg = th.mint.Alpha(a.captionBtnBg(kind, 0.17)*alpha), th.mint.Alpha(alpha)
		}
		p.Fill(r, bg, 9)
		p.Text(left+(width-measure(p, label, 11))/2, y+5, label, 11, fg)
		hits = append(hits, captionActionHit{kind: kind, rect: r})
	}
	if a.cfg.CaptionEngine == captionEngines[0] {
		p.Text(x+4, y+5, "识别语言由 Windows 管理", 11, th.textSub.Alpha(alpha))
	} else {
		for i, lang := range captionLanguages {
			button(x+float32(i)*41, 38, "lang:"+lang.code, lang.label, cfg.CaptionSTTLanguage == lang.code)
		}
	}
	for i, script := range captionScripts {
		button(x+212+float32(i)*41, 38, "script:"+script, script, cfg.CaptionChineseScript == script)
	}
	return hits
}

func (a *app) setCaptionOption(kind string) {
	next := a.cfg
	switch {
	case strings.HasPrefix(kind, "lang:") && next.CaptionEngine != captionEngines[0]:
		next.CaptionSTTLanguage = strings.TrimPrefix(kind, "lang:")
	case strings.HasPrefix(kind, "script:"):
		next.CaptionChineseScript = strings.TrimPrefix(kind, "script:")
	default:
		return
	}
	if next.CaptionChineseScript != a.cfg.CaptionChineseScript || next.CaptionSTTLanguage != a.cfg.CaptionSTTLanguage {
		if err := atomicSave(filepath.Join(root, "settings-mygo.json"), next); err != nil {
			a.captionSaveError = "未能保存字幕设置"
			if a.win != nil {
				a.win.Invalidate()
			}
			return
		}
	}
	a.captionSaveError = ""
	a.cfg = next
	if strings.HasPrefix(kind, "script:") {
		// Show the requested original script even if translated text was visible.
		a.captionShowTrans = false
		if a.draft != nil {
			a.draft.cfg.CaptionChineseScript = next.CaptionChineseScript
		}
	} else if a.draft != nil {
		a.draft.cfg.CaptionSTTLanguage = next.CaptionSTTLanguage
	}
	if a.captions != nil {
		a.captions.updateCaptionConfig(next)
	}
	if a.win != nil {
		a.win.Invalidate()
	}
	if a.settings != nil {
		a.settings.Invalidate()
	}
}

func (a *app) handleCaptionAction(kind string) {
	switch kind {
	case "pause":
		if a.captions != nil {
			a.captions.setPaused(!a.captionSnap.Paused)
		}
	case "toggle_trans":
		next := !a.cfg.CaptionTranslateEnabled
		a.cfg.CaptionTranslateEnabled = next
		if a.draft != nil {
			a.draft.cfg.CaptionTranslateEnabled = next
		}
		if next {
			a.captionShowTrans = true
		}
		if a.captions != nil {
			a.captions.updateCaptionConfig(a.cfg)
		}
		_ = atomicSave(filepath.Join(root, "settings-mygo.json"), a.cfg)
		if a.win != nil {
			a.win.Invalidate()
		}
		if a.settings != nil {
			a.settings.Invalidate()
		}
	case "toggle_mode":
		if a.cfg.CaptionTranslateEnabled {
			a.captionShowTrans = !a.captionShowTrans
			if a.win != nil {
				a.win.Invalidate()
			}
		}
	case "copy":
		if a.captions != nil {
			if txt := a.captions.formatCopyText(a.layout(), a.captionShowTrans); txt != "" {
				copyAgentText(txt)
				a.toastMsg = "已复制字幕"
				a.copiedUntil = time.Now().Add(1500 * time.Millisecond)
				if a.win != nil {
					a.win.Invalidate()
				}
			}
		}
	case "clear":
		if a.captions != nil {
			a.captions.clearHistory()
		}
	case "settings":
		a.setCaptionExpanded(false)
		a.openSettingsPage("captions")
	default:
		a.setCaptionOption(kind)
	}
}

func fmtBytesMB(n int64) string {
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}
