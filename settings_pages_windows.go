package main

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func stSection(c *ui.Context, th settingsTheme, title string) {
	ui.Text(c, title).FontSize(12).Bold().TextColor(th.textSecondary).Padding(6, 4, 2, 4)
}

func stCard(c *ui.Context, th settingsTheme, body func()) {
	ui.Column(c).FillWidth().Background(th.cardBg).Border(1, th.cardStroke).Radius(10).Padding(12, 16).Gap(10).Children(body)
}

func stRow(c *ui.Context, th settingsTheme, label string, body func()) {
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Gap(10).Children(func() {
		ui.Text(c, label).FontSize(13.5).TextColor(th.textPrimary)
		ui.Spacer(c)
		body()
	})
}

func stToggle(c *ui.Context, th settingsTheme, label string, v *bool) {
	stRow(c, th, label, func() { ui.Switch(c, v) })
}

func (a *app) notifyDraftChanged() {
	a.place()
	a.syncFPSState()
	a.win.Invalidate()
	if a.settings != nil {
		a.settings.Invalidate()
	}
}

func (a *app) enabledAgentCount(cfg config) (int, int) {
	total := 4 + len(desktopAgents)
	on := 0
	for _, b := range []bool{cfg.DshEnabled, cfg.CodexEnabled, cfg.AntigravityEnabled, cfg.ClaudeEnabled} {
		if b {
			on++
		}
	}
	for _, ag := range desktopAgents {
		if *ag.enabled(&cfg) {
			on++
		}
	}
	return on, total
}

func (a *app) renderSettingsHome(c *ui.Context, d *draft, th settingsTheme) {
	navRow := func(iconText, title, desc, value, target string) {
		r := ui.Row(c).FillWidth().Padding(11, 14).Radius(9).AlignItems(ui.Center).Gap(12).Cursor(ui.CursorPointer)
		if r.Hovered() {
			r.Background(th.cardHover)
		}
		r.Children(func() {
			ui.Row(c).Size(32, 32).Radius(8).Background(th.accentSoft).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, iconText).FontSize(14).TextColor(th.accent)
			})
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13.5).Bold().TextColor(th.textPrimary)
				ui.Text(c, desc).FontSize(11).TextColor(th.textSecondary)
			})
			if value != "" {
				ui.Text(c, value).FontSize(11.5).TextColor(th.textSecondary)
			}
			ui.Text(c, "›").FontSize(17).TextColor(th.textSecondary)
		})
		if r.Clicked() {
			d.page = target
			a.settings.Invalidate()
		}
	}
	divider := func() {
		ui.Row(c).FillWidth().Height(1).Background(th.cardStroke)
	}

	onAgents, totalAgents := a.enabledAgentCount(d.cfg)
	fsSummary := "桌面定位"
	if d.cfg.FullscreenCustomEnabled {
		fsSummary = "全屏独立位置"
	}
	notifySummary := "静默"
	if d.cfg.AutoExpandAlerts {
		notifySummary = "自动展开"
	}
	if d.cfg.HookBridgeEnabled {
		notifySummary += " · 审批开"
	}
	statsSummary := "0 Token"
	if a.stats != nil {
		tok, _, _, _, _, _ := a.stats.summary()
		statsSummary = "今日 " + formatCompactTokens(tok)
	}
	collapseSummary := d.cfg.AgentMode + " · " + d.cfg.QuotaStyle
	if d.cfg.KeepFullMediaPill {
		collapseSummary += " · 完整媒体"
	}

	appearanceSummary := d.cfg.Style + " · " + d.cfg.Placement
	if d.cfg.Placement == placements[5] {
		appearanceSummary += " · " + d.cfg.TaskbarTheme
	}
	stSection(c, th, "外观与展示")
	ui.Column(c).FillWidth().Background(th.cardBg).Border(1, th.cardStroke).Radius(10).Padding(4, 4).Gap(2).Children(func() {
		navRow("◉", "外观与位置", "显示样式、屏幕位置、任务栏微调、透明度与氛围光", appearanceSummary, "appearance")
		divider()
		navRow("◫", "折叠显示", "图形化演示、堆叠模式、双环/双线与自由组合搭配", collapseSummary, "collapse")
		divider()
		navRow("♪", "歌词与媒体", "在线匹配、逐字高亮、双行歌词、偏移校准", func() string {
			if d.cfg.Online {
				return "在线歌词"
			}
			return "仅本地"
		}(), "lyrics")
		divider()
		captionSummary := "已关闭"
		if d.cfg.CaptionEnabled {
			captionSummary = d.cfg.CaptionEngine
			if d.cfg.CaptionTranslateEnabled {
				captionSummary += " · 翻译开"
			}
		}
		navRow("CC", "实时字幕", "原生 / 本地模型 / API 接口与可选单层翻译", captionSummary, "captions")
		divider()
		miniSummary := "已关闭"
		if d.cfg.MiniWinEnabled {
			miniSummary = d.cfg.MiniWinDefaultRatio + " · " + d.cfg.MiniWinDefaultSize
			if a.miniWins != nil && a.miniWins.count() > 0 {
				miniSummary = fmt.Sprintf("%d 个活跃 · %s", a.miniWins.count(), d.cfg.MiniWinDefaultRatio)
			}
		}
		navRow("❐", "小窗模式", "无边框圆角网页小窗、内置把手、四角等比缩放与岛内控制", miniSummary, "miniwin")
	})

	stSection(c, th, "AI 与监控")
	ui.Column(c).FillWidth().Background(th.cardBg).Border(1, th.cardStroke).Radius(10).Padding(4, 4).Gap(2).Children(func() {
		navRow("◈", "AI 状态岛与工具", "启用或禁用各个 AI 编程工具的状态监测", fmt.Sprintf("%d / %d 个", onAgents, totalAgents), "ai")
		divider()
		navRow("⚡", "帧率显示", "显示策略、采样间隔、格式与阈值着色", d.cfg.FPSMode, "fps")
		divider()
		navRow("🔔", "通知与实时审批", "自动展开、系统通知、提示音、Hook 实时审批接入", notifySummary, "notify")
	})

	stSection(c, th, "交互与数据")
	ui.Column(c).FillWidth().Background(th.cardBg).Border(1, th.cardStroke).Radius(10).Padding(4, 4).Gap(2).Children(func() {
		navRow("▣", "交互与全屏行为", "自动收起、全屏自定义锚点、点击穿透与置顶保活", fsSummary, "behavior")
		divider()
		navRow("▤", "今日统计与数据", "各工具 Token / 轮次 / 审批 / 成本汇总与清零", statsSummary, "stats")
	})
}

func (a *app) mockPreviewAgents() []*harness {
	u5a, uwa := 28.0, 52.0
	u5b, uwb := 65.0, 20.0
	u5c, uwc := 92.0, 40.0
	return []*harness{
		{Source: sourceCodex, Stage: "thinking", InputTokens: 12400, OutputTokens: 3200, ContextUsed: 42000, ContextWindow: 128000, Quota5hUsed: &u5a, QuotaWeekUsed: &uwa, UpdatedAtMs: 300},
		{Source: sourceClaude, Stage: "tool", Tool: "edit_file", InputTokens: 8600, OutputTokens: 1100, ContextUsed: 26000, ContextWindow: 200000, Quota5hUsed: &u5b, QuotaWeekUsed: &uwb, UpdatedAtMs: 200, Sessions: make([]agentSessionSummary, 2)},
		{Source: sourceAntigravity, Stage: "waiting", InputTokens: 5400, OutputTokens: 900, ContextUsed: 18000, ContextWindow: 128000, Quota5hUsed: &u5c, QuotaWeekUsed: &uwc, UpdatedAtMs: 400},
	}
}

func (a *app) renderCollapsePage(c *ui.Context, d *draft, th settingsTheme) {
	oldMode, oldStyle, oldBarW := d.cfg.AgentMode, d.cfg.QuotaStyle, d.cfg.QuotaBarWidth
	oldSpec, oldIdleIcon := d.cfg.PillSpec, d.cfg.IdleCompactIcon
	oldStackO, oldStackM, oldStackE := d.cfg.StackOverlap, d.cfg.StackMaxIcons, d.cfg.StackExpandMode
	oldKeepMedia := d.cfg.KeepFullMediaPill
	isStack := d.cfg.AgentMode == agentModes[5]

	// Top live graphical preview canvas.
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "实时图形演示").FontSize(12).Bold().TextColor(th.textSecondary)
			ui.Spacer(c)
			if isStack {
				lbl := "模拟取消堆叠"
				if d.previewUnstack {
					lbl = "模拟重新堆叠"
				}
				if ui.Button(c, lbl).MinWidth(96).Clicked() {
					d.previewUnstack = !d.previewUnstack
					a.settings.Invalidate()
				}
			}
		})
		isLightPreview := a.isLightTheme(d.cfg)
		previewBg := th.previewBg
		if d.cfg.Placement == placements[5] && isLightPreview {
			previewBg = ui.Hex("#e7e9ed")
		}
		preview := ui.Box(c).FillWidth().Height(112).Radius(12).Background(previewBg).Border(1, th.cardStroke).Cursor(ui.CursorPointer)
		if preview.Clicked() && isStack {
			d.previewUnstack = !d.previewUnstack
			a.settings.Invalidate()
		}
		mocks := a.mockPreviewAgents()
		preview.Draw(func(p *ui.Painter, r ui.Rect) {
			ith := islandThemeFor(isLightPreview)
			// Subtle mock desktop horizon line.
			horizonTop := ui.RGBA(255, 255, 255, 0.04)
			horizonBot := ui.RGBA(110, 231, 183, 0.04)
			hintCol := ui.RGBA(255, 255, 255, 0.55)
			if isLightPreview {
				horizonTop = ui.RGBA(255, 255, 255, 0.45)
				horizonBot = ui.RGBA(0, 0, 0, 0.04)
				hintCol = ui.RGBA(0, 0, 0, 0.55)
			}
			p.FillGradient(r, ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: horizonTop, At: 0},
					{Color: ui.Transparent, At: 0.4},
					{Color: horizonBot, At: 1},
				},
			}, 12)
			const ph float32 = 34
			cy := r.Y + r.H/2 - 6
			gap := float32(d.cfg.PillGap)
			if gap <= 0 {
				gap = 8
			}
			effMode := d.cfg.AgentMode
			if isStack {
				effMode = d.cfg.StackExpandMode
				if effMode == "" {
					effMode = agentModes[0]
				}
			}
			measureFn := func(s string, sz float32) float32 { return measure(p, s, sz) }
			mediaCircle := !d.cfg.KeepFullMediaPill && d.cfg.AgentMode != agentModes[3]
			mediaW := float32(ph)
			if !mediaCircle {
				mediaW = 108
			}

			showStacked := isStack && !d.previewUnstack
			var totalW float32
			widths := make([]float32, len(mocks))
			if showStacked {
				step := float32(d.cfg.StackOverlap)
				vis := min(len(mocks), int(d.cfg.StackMaxIcons))
				totalW = ph + step*float32(max(0, vis-1)) + gap + mediaW
			} else {
				for i, m := range mocks {
					widths[i] = measureAgentPillWidthCfg(d.cfg, effMode, m, a.agentIcon(m.Source) != nil, measureFn)
					totalW += widths[i]
				}
				totalW += gap*float32(len(mocks)) + mediaW
			}
			// Clamp preview row cleanly if wide dual bars + full media exceed preview box width.
			maxW := r.W - 24
			scale := float32(1)
			if totalW > maxW && totalW > 0 {
				scale = maxW / totalW
			}
			centerX, centerY := r.X+r.W/2, cy
			p.Transform(ui.Scaling(scale, scale), centerX, centerY, func() {
				curX := centerX - totalW/2
				py := cy - ph/2
				pulse := float32(0.5 + 0.5*math.Sin(float64(time.Now().UnixNano())/1e9*4))
				if showStacked {
					step := float32(d.cfg.StackOverlap)
					order := stackSortBackToFront(mocks)
					vis := min(len(mocks), int(d.cfg.StackMaxIcons))
					visStart := len(mocks) - vis
					for pos, idx := range order {
						si := max(0, pos-visStart)
						cardR := rect(curX+step*float32(si), py, ph, ph)
						isFront := pos == len(order)-1
						ov := 0
						if isFront {
							ov = max(0, len(mocks)-vis)
						}
						a.drawStackedCard(p, mocks[idx], a.agentIconThemed(mocks[idx].Source, isLightPreview), cardR, ph/2, len(order)-1-pos, isFront, true, ith.warn, ov, pulse, d.cfg)
					}
					curX += ph + step*float32(max(0, vis-1)) + gap
				} else {
					for i, m := range mocks {
						ar := rect(curX, py, widths[i], ph)
						p.Fill(ar, a.islandSurfaceColor(d.cfg), ph/2)
						p.Stroke(ar, ith.border, ph/2, 1)
						a.drawAgentPillContent(p, m, a.agentIconThemed(m.Source, isLightPreview), ar, d.cfg, effMode, 1, ar.W, m.Stage == "waiting", pulse)
						curX += widths[i] + gap
					}
				}
				// Preview media pill (circle vs full lyric pill).
				mr := rect(curX, py, mediaW, ph)
				surf := a.islandSurfaceColor(d.cfg)
				p.Fill(mr, surf, ph/2)
				p.Stroke(mr, ith.border, ph/2, 1)
				mediaPal := defaultSongPalette(true)
				if isLightPreview {
					mediaPal = lightSongPalette(mediaPal, surf, ith)
				}
				if mediaCircle {
					bars(p, mr.X+mr.W/2-9.5, mr.Y+mr.H/2, 0.7, mediaPal, 1)
				} else {
					if a.logo != nil {
						p.Clip(rect(mr.X+7, mr.Y+7, 20, 20), 5, func() { p.Image(a.logo, rect(mr.X+7, mr.Y+7, 20, 20), ui.Cover) })
					}
					p.Text(mr.X+33, mr.Y+9.5, "♪ 正在播放歌词…", 10.5, ith.text.Alpha(0.88))
				}
			})
			hint := "当前显示：" + d.cfg.AgentMode + " · " + d.cfg.QuotaStyle
			if isStack {
				if d.previewUnstack {
					hint = "已取消堆叠（点击画布收回）"
				} else {
					hint = "堆叠态（点击画布预览展开散开）"
				}
			}
			hw := measure(p, hint, 10.5)
			p.Text(r.X+(r.W-hw)/2, r.Y+r.H-20, hint, 10.5, hintCol)
		})
	})

	// Quota visual style selector: Dual Ring vs Dual Line.
	stSection(c, th, "额度图形样式")
	ui.Row(c).FillWidth().Gap(10).Children(func() {
		mockQ := a.mockPreviewAgents()[0]
		for _, qs := range quotaStyles {
			styleVal := qs
			selected := d.cfg.QuotaStyle == styleVal
			cardBg := th.cardBg
			stroke := th.cardStroke
			if selected {
				cardBg = th.accentSoft
				stroke = th.accent
			}
			item := ui.Column(c).Grow(1).Background(cardBg).Border(1.5, stroke).Radius(10).Padding(10, 12).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			item.Children(func() {
				ui.Box(c).FillWidth().Height(28).Radius(14).Background(ui.Hex("#0d0d10")).Draw(func(p *ui.Painter, br ui.Rect) {
					if styleVal == quotaStyles[1] {
						bw := min(br.W-20, float32(d.cfg.QuotaBarWidth))
						drawQuotaBars(p, br.X+(br.W-bw)/2, br.Y+br.H/2, bw, mockQ, 1)
					} else {
						drawQuotaRing(p, br.X+br.W/2, br.Y+br.H/2, 7, mockQ, 1)
					}
				})
				desc := "紧凑上/下半圆环"
				if styleVal == quotaStyles[1] {
					desc = "上下双线 · 胶囊更长"
				}
				ui.Text(c, styleVal).FontSize(13).Bold().TextColor(th.textPrimary)
				ui.Text(c, desc).FontSize(10.5).TextColor(th.textSecondary)
			})
			if item.Clicked() {
				d.cfg.QuotaStyle = styleVal
				a.notifyDraftChanged()
			}
		}
	})
	if d.cfg.QuotaStyle == quotaStyles[1] {
		stCard(c, th, func() {
			stRow(c, th, "双线长度", func() {
				ui.Slider(c, &d.cfg.QuotaBarWidth, float64(quotaBarMinW), float64(quotaBarMaxW)).Width(160)
				ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.QuotaBarWidth)).FontSize(12).TextColor(th.textSecondary).Width(46)
			})
		})
	}

	// Mode presets list.
	stSection(c, th, "显示模式预设")
	modeDesc := map[string]string{
		agentModes[0]: "图标 + 状态点 + 阶段 + Token + 额度图形",
		agentModes[1]: "图标 + 当前上下文长度（如 42k/128k）",
		agentModes[2]: "图标 + 5h / 周剩余额度百分比",
		agentModes[3]: "紧凑图标 + 额度图形（保留完整媒体）",
		agentModes[4]: "仅显示 AI 应用图标，提醒时亮起角标",
		agentModes[5]: "像卡片一样叠放图标，点击后取消堆叠展开",
		agentModes[6]: "自由搭配下方每一项显示组件",
	}
	stCard(c, th, func() {
		for idx, m := range agentModes {
			modeVal := m
			selected := d.cfg.AgentMode == modeVal
			row := ui.Row(c).FillWidth().Padding(6, 10).Radius(8).AlignItems(ui.Center).Gap(10).Cursor(ui.CursorPointer)
			if selected {
				row.Background(th.accentSoft).Border(1, th.accent)
			} else if row.Hovered() {
				row.Background(th.cardHover)
			}
			row.Children(func() {
				dotColor := th.cardStroke
				if selected {
					dotColor = th.accent
				}
				ui.Row(c).Size(10, 10).Radius(5).Background(dotColor)
				ui.Column(c).Grow(1).Gap(1).Children(func() {
					ui.Text(c, modeVal).FontSize(13).Bold().TextColor(th.textPrimary)
					ui.Text(c, modeDesc[modeVal]).FontSize(10.5).TextColor(th.textSecondary)
				})
				if selected {
					ui.Text(c, "已选").FontSize(11).TextColor(th.accent)
				}
			})
			if row.Clicked() {
				d.cfg.AgentMode = modeVal
				if modeVal != agentModes[5] && modeVal != agentModes[6] {
					d.cfg.PillSpec = presetPillSpec(modeVal)
					d.cfg.PillSpecInit = true
				}
				d.previewUnstack = false
				a.notifyDraftChanged()
			}
			if idx < len(agentModes)-1 {
				ui.Row(c).FillWidth().Height(1).Background(th.cardStroke)
			}
		}
	})

	// Free-mix composable chips!
	stSection(c, th, "自由搭配组合（切换任意项自动进入自定义组合）")
	stCard(c, th, func() {
		editingStack := d.cfg.AgentMode == agentModes[5]
		if editingStack {
			ui.Text(c, "当前为堆叠模式：下方搭配将用于点击「取消堆叠」后的胶囊内容").FontSize(11).TextColor(th.textSecondary)
		}
		chipToggle := func(label string, v *bool) {
			on := *v
			bg := th.pageBg
			border := th.cardStroke
			fg := th.textSecondary
			if on {
				bg = th.accentSoft
				border = th.accent
				fg = th.accent
			}
			chip := ui.Row(c).Grow(1).Height(30).Radius(8).Background(bg).Border(1, border).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
			chip.Children(func() {
				prefix := "○ "
				if on {
					prefix = "● "
				}
				ui.Text(c, prefix+label).FontSize(12).Bold().TextColor(fg)
			})
			if chip.Clicked() {
				*v = !*v
				d.cfg.PillSpecInit = true
				if d.cfg.PillSpec.isEmpty() {
					d.cfg.PillSpec.Icon = true
				}
				if editingStack {
					d.cfg.StackExpandMode = agentModes[6]
				} else {
					d.cfg.AgentMode = agentModes[6]
				}
				a.notifyDraftChanged()
			}
		}
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			chipToggle("应用图标", &d.cfg.PillSpec.Icon)
			chipToggle("状态圆点", &d.cfg.PillSpec.Dot)
			chipToggle("阶段短词", &d.cfg.PillSpec.Stage)
			chipToggle("Token 用量", &d.cfg.PillSpec.Tokens)
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			chipToggle("上下文长度", &d.cfg.PillSpec.Context)
			chipToggle("额度文字", &d.cfg.PillSpec.QuotaText)
			chipToggle("额度图形", &d.cfg.PillSpec.QuotaGraph)
			chipToggle("徽标角标", &d.cfg.PillSpec.Badges)
		})
		ui.Text(c, "当前组合："+d.cfg.PillSpec.summary()).FontSize(11).TextColor(th.textSecondary)
		stToggle(c, th, "空闲时自动缩为仅图标", &d.cfg.IdleCompactIcon)
	})

	// Stack mode settings (only when stacked mode is selected).
	if isStack {
		stSection(c, th, "堆叠模式设置")
		stCard(c, th, func() {
			stRow(c, th, "展开后显示模式", func() { ui.Select(c, &d.cfg.StackExpandMode, stackExpandModes).Width(150) })
			stRow(c, th, "卡片重叠间距", func() {
				ui.Slider(c, &d.cfg.StackOverlap, 10, 22).Width(130)
				ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.StackOverlap)).FontSize(12).TextColor(th.textSecondary).Width(42)
			})
			stRow(c, th, "最多显示图标数", func() {
				ui.Slider(c, &d.cfg.StackMaxIcons, 2, 8).Width(130)
				ui.Text(c, fmt.Sprintf("%.0f 个", d.cfg.StackMaxIcons)).FontSize(12).TextColor(th.textSecondary).Width(42)
			})
			ui.Text(c, "点击叠放图标取消堆叠并展开成一排；再点击任意胶囊打开详情卡片；点击外部自动收回并重新堆叠。").FontSize(11).TextColor(th.textSecondary)
		})
	}

	stSection(c, th, "多岛共存媒体显示")
	stCard(c, th, func() {
		stToggle(c, th, "多岛时保持完整媒体胶囊（歌词/频谱/进度环）", &d.cfg.KeepFullMediaPill)
		ui.Text(c, "关闭时多岛共存会自动把媒体岛缩为小圆圈；开启后空间不足时先收窄非活跃 AI 胶囊。").FontSize(11).TextColor(th.textSecondary)
	})

	if oldMode != d.cfg.AgentMode || oldStyle != d.cfg.QuotaStyle || oldBarW != d.cfg.QuotaBarWidth ||
		oldSpec != d.cfg.PillSpec || oldIdleIcon != d.cfg.IdleCompactIcon ||
		oldStackO != d.cfg.StackOverlap || oldStackM != d.cfg.StackMaxIcons || oldStackE != d.cfg.StackExpandMode ||
		oldKeepMedia != d.cfg.KeepFullMediaPill {
		a.notifyDraftChanged()
	}
}

func (a *app) renderAppearancePage(c *ui.Context, d *draft, th settingsTheme) {
	oldP, oldS, oldW, oldG, oldO := d.cfg.Placement, d.cfg.Style, d.cfg.PillWidth, d.cfg.PillGap, d.cfg.PillOpacity
	oldTB := d.cfg.TaskbarLeftOffset
	oldTBW := d.cfg.TaskbarMaxWidth
	oldTBB := d.cfg.TaskbarBgMatch
	oldTBTheme := d.cfg.TaskbarTheme
	oldGlow, oldGI := d.cfg.AmbientGlow, d.cfg.GlowIntensity

	stSection(c, th, "基础外观")
	stCard(c, th, func() {
		stRow(c, th, "显示内容", func() { ui.Select(c, &d.cfg.Style, styles).Width(170) })
		stRow(c, th, "屏幕位置", func() { ui.Select(c, &d.cfg.Placement, placements).Width(170) })
		stToggle(c, th, "开机启动", &d.auto)
	})

	if d.cfg.Placement == placements[5] {
		stSection(c, th, "任务栏模式（天气组件右侧空白区）")
		stCard(c, th, func() {
			// Compact live preview simulating Windows light/dark taskbar surface.
			isLight := a.isLightTheme(d.cfg)
			tbPreviewBg := ui.Hex("#202226")
			tbPreviewBorder := ui.RGBA(255, 255, 255, 0.08)
			if isLight {
				tbPreviewBg = ui.Hex("#e7e9ed")
				tbPreviewBorder = ui.RGBA(0, 0, 0, 0.08)
			}
			previewBar := ui.Box(c).FillWidth().Height(48).Radius(8).Background(tbPreviewBg).Border(1, tbPreviewBorder)
			previewBar.Draw(func(p *ui.Painter, r ui.Rect) {
				ith := islandThemeFor(isLight)
				p.Text(r.X+14, r.Y+10, "-12°C", 10.5, ith.text)
				p.Text(r.X+14, r.Y+24, "多云", 10, ith.textSub)

				u5a, uwa := 10.0, 42.0
				u5b, uwb := 10.0, 62.0
				m1 := &harness{Source: sourceCodex, Stage: "thinking", Quota5hUsed: &u5a, QuotaWeekUsed: &uwa}
				m2 := &harness{Source: sourceAntigravity, Stage: "idle", Quota5hUsed: &u5b, QuotaWeekUsed: &uwb}
				previewCfg := d.cfg
				previewCfg.QuotaStyle = quotaStyles[1]
				previewCfg.QuotaBarWidth = 52
				measureFn := func(s string, sz float32) float32 { return measure(p, s, sz) }
				const ph float32 = 30
				py := r.Y + (r.H-ph)/2
				curX := r.X + 70
				for _, m := range []*harness{m1, m2} {
					w := measureAgentPillWidthCfg(previewCfg, agentModes[0], m, a.agentIcon(m.Source) != nil, measureFn)
					ar := rect(curX, py, w, ph)
					p.Fill(ar, a.islandSurfaceColor(previewCfg), ph/2)
					p.Stroke(ar, ith.border, ph/2, 1)
					a.drawAgentPillContent(p, m, a.agentIconThemed(m.Source, isLight), ar, previewCfg, agentModes[0], 1, ar.W, false, 0)
					curX += w + 8
				}
			})

			// Theme mode selector: Follow System / Dark / Light.
			sysState := "深色"
			if a.systemLight {
				sysState = "浅色"
			}
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "主题模式").FontSize(13.5).TextColor(th.textPrimary)
					ui.Spacer(c)
					if d.cfg.TaskbarTheme == taskbarThemes[0] {
						ui.Text(c, "当前系统："+sysState).FontSize(11).TextColor(th.textSecondary)
					}
				})
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					for _, tm := range taskbarThemes {
						val := tm
						selected := d.cfg.TaskbarTheme == val
						bg := th.pageBg
						border := th.cardStroke
						fg := th.textPrimary
						if selected {
							bg = th.accentSoft
							border = th.accent
							fg = th.accent
						}
						btn := ui.Row(c).Key(val).Grow(1).Height(30).Radius(8).Background(bg).Border(1, border).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
						btn.Children(func() {
							ui.Text(c, val).FontSize(12.5).Bold().TextColor(fg).PassThrough()
						})
						if btn.Clicked() {
							d.cfg.TaskbarTheme = val
							a.notifyDraftChanged()
						}
					}
				})
			})

			stRow(c, th, "左侧起始偏移", func() {
				ui.Slider(c, &d.cfg.TaskbarLeftOffset, 0, 600).Width(150)
				ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.TaskbarLeftOffset)).FontSize(12).TextColor(th.textSecondary).Width(48)
			})
			stRow(c, th, "最大可用宽度", func() {
				ui.Slider(c, &d.cfg.TaskbarMaxWidth, 160, 900).Width(150)
				ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.TaskbarMaxWidth)).FontSize(12).TextColor(th.textSecondary).Width(48)
			})
			stToggle(c, th, "融合任务栏半透明背景", &d.cfg.TaskbarBgMatch)
			ui.Text(c, "支持跟随系统或手动切换深色/浅色，不透明度可在下方调整。胶囊在任务栏内垂直居中，展开时向屏幕内侧弹出。").FontSize(11).TextColor(th.textSecondary)
		})
	}

	stSection(c, th, "尺寸、间距与质感")
	stCard(c, th, func() {
		stRow(c, th, "胶囊尺寸", func() {
			ui.Slider(c, &d.cfg.PillWidth, 60, 96).Width(150)
			ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.PillWidth)).FontSize(12).TextColor(th.textSecondary).Width(46)
		})
		stRow(c, th, "胶囊间距", func() {
			ui.Slider(c, &d.cfg.PillGap, 4, 16).Width(150)
			ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.PillGap)).FontSize(12).TextColor(th.textSecondary).Width(46)
		})
		stRow(c, th, "背景不透明度", func() {
			ui.Slider(c, &d.cfg.PillOpacity, 0.55, 1.0).Width(150)
			ui.Text(c, fmt.Sprintf("%.0f%%", d.cfg.PillOpacity*100)).FontSize(12).TextColor(th.textSecondary).Width(46)
		})
		stToggle(c, th, "专辑封面氛围光", &d.cfg.AmbientGlow)
		if d.cfg.AmbientGlow {
			stRow(c, th, "氛围光强度", func() {
				ui.Slider(c, &d.cfg.GlowIntensity, 0.2, 1.0).Width(150)
				ui.Text(c, fmt.Sprintf("%.0f%%", d.cfg.GlowIntensity*100)).FontSize(12).TextColor(th.textSecondary).Width(46)
			})
		}
	})

	if oldP != d.cfg.Placement || oldS != d.cfg.Style || oldW != d.cfg.PillWidth || oldG != d.cfg.PillGap ||
		oldO != d.cfg.PillOpacity || oldTB != d.cfg.TaskbarLeftOffset || oldTBW != d.cfg.TaskbarMaxWidth ||
		oldTBB != d.cfg.TaskbarBgMatch || oldTBTheme != d.cfg.TaskbarTheme || oldGlow != d.cfg.AmbientGlow || oldGI != d.cfg.GlowIntensity {
		a.notifyDraftChanged()
	}
}

func (a *app) renderAIToolsPage(c *ui.Context, d *draft, th settingsTheme) {
	agentToggle := func(source, label string, v *bool) {
		ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Gap(8).Children(func() {
			if ico := a.agentIconThemed(source, !th.dark); ico != nil {
				ui.Image(c, ico).Width(16).Height(16).Radius(4)
			}
			ui.Text(c, label).FontSize(13.5).TextColor(th.textPrimary)
			ui.Spacer(c)
			ui.Switch(c, v)
		})
	}
	stSection(c, th, "AI 状态监测源")
	stCard(c, th, func() {
		agentToggle(sourceDsh, "DeepSeek Harness", &d.cfg.DshEnabled)
		agentToggle(sourceCodex, "Codex", &d.cfg.CodexEnabled)
		agentToggle(sourceAntigravity, "Antigravity", &d.cfg.AntigravityEnabled)
		agentToggle(sourceClaude, "Claude Code", &d.cfg.ClaudeEnabled)
		for _, agent := range desktopAgents {
			agentToggle(agent.id, agent.label, agent.enabled(&d.cfg))
		}
	})
	stSection(c, th, "快捷入口")
	stCard(c, th, func() {
		stRow(c, th, "折叠显示与自由搭配", func() {
			if ui.Button(c, "去配置 ›").Clicked() {
				d.page = "collapse"
				a.settings.Invalidate()
			}
		})
	})
}

func (a *app) renderFPSPage(c *ui.Context, d *draft, th settingsTheme) {
	oldMode, oldFormat := d.cfg.FPSMode, d.cfg.FPSFormat

	stSection(c, th, "显示策略")
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		for _, fm := range fpsModes {
			modeVal := fm
			selected := d.cfg.FPSMode == modeVal
			bg := th.cardBg
			border := th.cardStroke
			fg := th.textPrimary
			if selected {
				bg = th.accentSoft
				border = th.accent
				fg = th.accent
			}
			b := ui.Column(c).Key(modeVal).Grow(1).Background(bg).Border(1.5, border).Radius(10).Padding(10, 8).Gap(3).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			b.Children(func() {
				ui.Text(c, modeVal).FontSize(13).Bold().TextColor(fg).PassThrough()
				sub := "完全关闭，零采样"
				if modeVal == fpsModes[1] {
					sub = "进入全屏后显示"
				} else if modeVal == fpsModes[2] {
					sub = "桌面和应用中都显示"
				}
				ui.Text(c, sub).FontSize(10).TextColor(th.textSecondary).PassThrough()
			})
			if b.Clicked() {
				d.cfg.FPSMode = modeVal
			}
		}
	})

	if oldMode != d.cfg.FPSMode {
		a.syncFPSState()
	}
	stSection(c, th, "采样源状态")
	stCard(c, th, func() {
		srcText := "未启用"
		valText := "--"
		if a.fpsSnap.Active {
			switch a.fpsSnap.Source {
			case "RTSS":
				srcText = "RTSS 共享内存（真实游戏帧率）"
			case "D3DKMT":
				srcText = "D3DKMT 硬件翻转（实时显示帧率）"
			case "HZ":
				srcText = "显示器刷新率（回退）"
			default:
				srcText = "采样中…"
			}
			valText = formatFPSLabel(a.fpsSnap, d.cfg.FPSFormat)
		} else if shouldShowFPS(d.cfg, a.fsInfo.Active) {
			srcText = "采样中…"
		} else if d.cfg.FPSMode == fpsModes[1] {
			srcText = "等待全屏（普通最大化不触发）"
		}
		stRow(c, th, "当前采样源", func() { ui.Badge(c, srcText) })
		stRow(c, th, "当前读数", func() { ui.Text(c, valText).FontSize(13.5).Bold().TextColor(th.accent) })
		ui.Text(c, "优先读取 RTSS/Afterburner 共享内存；未运行时使用 WDDM D3DKMT 硬件翻转计数计算真实屏幕帧率，无需管理员权限与注入。").FontSize(11).TextColor(th.textSecondary)
	})

	stSection(c, th, "格式与阈值")
	stCard(c, th, func() {
		stRow(c, th, "显示格式", func() { ui.Select(c, &d.cfg.FPSFormat, fpsFormats).Width(160) })
		stRow(c, th, "采样间隔", func() {
			ui.Slider(c, &d.cfg.FPSIntervalMs, 250, 2000).Width(140)
			ui.Text(c, fmt.Sprintf("%.0f ms", d.cfg.FPSIntervalMs)).FontSize(12).TextColor(th.textSecondary).Width(52)
		})
		stRow(c, th, "标红阈值 (<)", func() {
			ui.Slider(c, &d.cfg.FPSWarnLow, 10, 120).Width(140)
			ui.Text(c, fmt.Sprintf("%.0f FPS", d.cfg.FPSWarnLow)).FontSize(12).TextColor(th.textSecondary).Width(52)
		})
		stRow(c, th, "标橙阈值 (<)", func() {
			ui.Slider(c, &d.cfg.FPSWarnMid, 30, 240).Width(140)
			ui.Text(c, fmt.Sprintf("%.0f FPS", d.cfg.FPSWarnMid)).FontSize(12).TextColor(th.textSecondary).Width(52)
		})
	})

	stSection(c, th, "排除进程（逗号分隔）")
	stCard(c, th, func() {
		ui.TextInput(c, &d.cfg.FPSIgnoreList).FillWidth().Placeholder("例如: vlc.exe,potplayermini64.exe")
		ui.Text(c, "列表中的程序即使全屏也不会触发全屏位置切换或 FPS 自动显示。").FontSize(11).TextColor(th.textSecondary)
	})

	if oldMode != d.cfg.FPSMode || oldFormat != d.cfg.FPSFormat {
		if a.win != nil {
			a.visibility()
			a.win.Invalidate()
		}
		if a.settings != nil {
			a.settings.Invalidate()
		}
	}
}

func (a *app) renderNotifyPage(c *ui.Context, d *draft, th settingsTheme) {
	stSection(c, th, "通知与交互")
	stCard(c, th, func() {
		stToggle(c, th, "通知/待确认自动展开", &d.cfg.AutoExpandAlerts)
		stToggle(c, th, "AI 执行完成时自动展开", &d.cfg.AutoExpandOnDone)
		stRow(c, th, "自动忽略时长", func() {
			ui.Slider(c, &d.cfg.NotifyDismissSeconds, 5, 120).Width(130)
			ui.Text(c, fmt.Sprintf("%.0f 秒", d.cfg.NotifyDismissSeconds)).FontSize(12).TextColor(th.textSecondary).Width(46)
		})
		stToggle(c, th, "Windows 系统通知", &d.cfg.NotifyToast)
		stToggle(c, th, "轻提示音", &d.cfg.NotifySound)
		stToggle(c, th, "优先深链直达会话", &d.cfg.PreferDeepLink)
		stToggle(c, th, "启用实时审批服务", &d.cfg.HookBridgeEnabled)
		stRow(c, th, "审批超时回退", func() {
			ui.Slider(c, &d.cfg.ApprovalTimeoutSeconds, 15, 120).Width(130)
			ui.Text(c, fmt.Sprintf("%.0f 秒", d.cfg.ApprovalTimeoutSeconds)).FontSize(12).TextColor(th.textSecondary).Width(46)
		})
		ui.Text(c, "超时或点「原窗口」一律交回原工具确认，绝不自动放行。").FontSize(11).TextColor(th.textSecondary)
	})

	stSection(c, th, "实时审批联动（可选）")
	stCard(c, th, func() {
		for _, ht := range hookTargets() {
			target := ht
			installed := isHookInstalled(target)
			ui.Row(c).FillWidth().Height(34).AlignItems(ui.Center).Gap(8).Children(func() {
				if ico := a.agentIconThemed(target.ID, !th.dark); ico != nil {
					ui.Image(c, ico).Width(18).Height(18).Radius(4)
				}
				ui.Column(c).Grow(1).Gap(1).Children(func() {
					ui.Text(c, target.Label).FontSize(13).TextColor(th.textPrimary)
					ui.Text(c, target.Note).FontSize(10.5).TextColor(th.textSecondary)
				})
				status := "未接入"
				if installed {
					status = "已接入"
				}
				ui.Badge(c, status)
				btnLbl := "接入"
				if installed {
					btnLbl = "卸载"
				}
				if ui.Button(c, btnLbl).MinWidth(60).Clicked() {
					var err error
					if installed {
						err = uninstallHookTarget(target)
					} else {
						err = installHookTarget(target)
					}
					if err != nil {
						d.warning = target.Label + " 操作失败：" + err.Error()
					} else {
						d.warning = ""
					}
					a.settings.Invalidate()
				}
			})
		}
		ui.Text(c, "写入前自动生成 .winisland.bak 备份，卸载时仅移除本程序添加的项。").FontSize(11).TextColor(th.textSecondary)
	})
}

func (a *app) renderBehaviorPage(c *ui.Context, d *draft, th settingsTheme) {
	before := d.cfg
	stSection(c, th, "常规交互行为")
	stCard(c, th, func() {
		stToggle(c, th, "没有媒体时仍显示", &d.cfg.Persistent)
		stToggle(c, th, "暂停时收起", &d.cfg.PauseCollapse)
		stRow(c, th, "自动收起", func() {
			if d.cfg.IdleCollapse {
				ui.Slider(c, &d.cfg.IdleSeconds, 2, 60).Width(120)
				ui.Text(c, fmt.Sprintf("%.0f 秒", d.cfg.IdleSeconds)).FontSize(12).TextColor(th.textSecondary).Width(42)
			}
			ui.Switch(c, &d.cfg.IdleCollapse)
		})
	})

	stSection(c, th, "全屏可用自定义位置与行为")
	stCard(c, th, func() {
		stToggle(c, th, "全屏应用时使用独立位置", &d.cfg.FullscreenCustomEnabled)
		if d.cfg.FullscreenCustomEnabled {
			// Visual 16:9 screen anchor picker so users can position fullscreen island without launching a game!
			screenBox := ui.Box(c).FillWidth().Height(140).Radius(8).Background(th.previewBg).Border(1, th.cardStroke).Cursor(ui.CursorPointer)
			if (screenBox.Pressed() || screenBox.Clicked()) && d.fsBoxRect.W > 10 && d.fsBoxRect.H > 10 {
				if px, py, ok := screenBox.PointerPosition(); ok {
					d.cfg.FullscreenAnchorX = clamp64(float64(px-d.fsBoxRect.X)/float64(d.fsBoxRect.W), 0, 1)
					d.cfg.FullscreenAnchorY = clamp64(float64(py-d.fsBoxRect.Y)/float64(d.fsBoxRect.H), 0, 1)
				}
			}
			screenBox.Draw(func(p *ui.Painter, r ui.Rect) {
				d.fsBoxRect = r
				p.Stroke(rect(r.X+r.W/3, r.Y, r.W/3, r.H), white.Alpha(0.05), 0, 1)
				p.Stroke(rect(r.X, r.Y+r.H/2, r.W, 1), white.Alpha(0.05), 0, 1)
				ax := r.X + float32(d.cfg.FullscreenAnchorX)*r.W
				ay := r.Y + float32(d.cfg.FullscreenAnchorY)*r.H
				pill := rect(max(r.X+4, min(r.X+r.W-48, ax-22)), max(r.Y+4, min(r.Y+r.H-16, ay-6)), 44, 12)
				p.Fill(pill, th.accent, 6)
				p.Stroke(pill, white, 6, 1)
				lbl := fmt.Sprintf("全屏锚点 X: %.0f%%  Y: %.0f%%（点击屏幕任意处或拖动滑块）", d.cfg.FullscreenAnchorX*100, d.cfg.FullscreenAnchorY*100)
				lw := measure(p, lbl, 10.5)
				p.Text(r.X+(r.W-lw)/2, r.Y+r.H-18, lbl, 10.5, white.Alpha(0.65))
			})
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				presets := []struct {
					label string
					x, y  float64
				}{
					{"左上角", 0.06, 0.03},
					{"顶部居中", 0.50, 0.03},
					{"右上角", 0.94, 0.03},
					{"左下角", 0.06, 0.96},
					{"右下角", 0.94, 0.96},
				}
				for _, pr := range presets {
					pt := pr
					if ui.Button(c, pt.label).Grow(1).Clicked() {
						d.cfg.FullscreenAnchorX = pt.x
						d.cfg.FullscreenAnchorY = pt.y
					}
				}
			})
			stRow(c, th, "横向位置 (X)", func() {
				ui.Slider(c, &d.cfg.FullscreenAnchorX, 0, 1).Width(160)
				ui.Text(c, fmt.Sprintf("%.0f%%", d.cfg.FullscreenAnchorX*100)).FontSize(12).TextColor(th.textSecondary).Width(42)
			})
			stRow(c, th, "纵向位置 (Y)", func() {
				ui.Slider(c, &d.cfg.FullscreenAnchorY, 0, 1).Width(160)
				ui.Text(c, fmt.Sprintf("%.0f%%", d.cfg.FullscreenAnchorY*100)).FontSize(12).TextColor(th.textSecondary).Width(42)
			})
		}
		stToggle(c, th, "全屏游戏下鼠标点击穿透", &d.cfg.FullscreenClickThrough)
		stToggle(c, th, "全屏与任务栏置顶保活", &d.cfg.FullscreenKeepOnTop)
		ui.Text(c, "支持无边框全屏游戏/应用（基于显示器完整 Bounds）。独占 DirectX 全屏受限于 Windows 合成机制，需切为无边框窗口。").FontSize(11).TextColor(th.textSecondary)
	})
	if before.FullscreenCustomEnabled != d.cfg.FullscreenCustomEnabled || before.FullscreenAnchorX != d.cfg.FullscreenAnchorX ||
		before.FullscreenAnchorY != d.cfg.FullscreenAnchorY || before.FullscreenKeepOnTop != d.cfg.FullscreenKeepOnTop {
		a.notifyDraftChanged()
	}
}

func (a *app) renderLyricsPage(c *ui.Context, d *draft, th settingsTheme, t track) {
	offset := func(label string, n *int) {
		stRow(c, th, label, func() {
			if ui.Button(c, "-").MinWidth(40).Disabled(t.title == "").Clicked() {
				*n = max(-5000, *n-100)
			}
			if ui.Button(c, fmt.Sprintf("%+d ms", *n)).MinWidth(92).Disabled(t.title == "").Clicked() {
				*n = 0
			}
			if ui.Button(c, "+").MinWidth(40).Disabled(t.title == "").Clicked() {
				*n = min(5000, *n+100)
			}
		})
	}
	stSection(c, th, "歌词与显示")
	stCard(c, th, func() {
		stToggle(c, th, "在线匹配歌词", &d.cfg.Online)
		stToggle(c, th, "逐字高亮", &d.cfg.Highlight)
		stToggle(c, th, "展开卡片显示双行歌词", &d.cfg.TwoLineLyrics)
		stToggle(c, th, "多岛时保持完整媒体胶囊", &d.cfg.KeepFullMediaPill)
	})
	stSection(c, th, "时间偏移校准")
	stCard(c, th, func() {
		offset("播放器偏移", &d.player)
		offset("本曲偏移", &d.song)
		ui.Text(c, "正值提前，负值延后，点击数值归零。").FontSize(11).TextColor(th.textSecondary)
	})
}

func (a *app) renderCaptionsPage(c *ui.Context, d *draft, th settingsTheme) {
	before := d.cfg

	stSection(c, th, "基础与媒体联动")
	stCard(c, th, func() {
		stToggle(c, th, "启用实时字幕", &d.cfg.CaptionEnabled)
		stToggle(c, th, "未知来源有歌词时自动隐藏字幕", &d.cfg.CaptionHideWithLyrics)
		stToggle(c, th, "播放中停说超过 8 秒自动隐藏（暂停时常驻上一句）", &d.cfg.CaptionHideWhenIdle)
		stRow(c, th, "中文原文字形（不影响语种识别）", func() {
			ui.Select(c, &d.cfg.CaptionChineseScript, captionScripts).Width(120)
		})
		stRow(c, th, "胶囊最大宽度", func() {
			ui.Slider(c, &d.cfg.CaptionMaxWidth, 220, 560).Width(150)
			ui.Text(c, fmt.Sprintf("%.0f px", d.cfg.CaptionMaxWidth)).FontSize(12).TextColor(th.textSecondary).Width(48)
		})
		curKind, curName := a.currentMediaKind(d.cfg)
		stRow(c, th, "当前媒体识别", func() { ui.Badge(c, mediaKindLabel(curKind, curName)) })
		stRow(c, th, "强制显示字幕（视频关键词）", func() {
			ui.TextInput(c, &d.cfg.CaptionForceVideoApps).Width(220).Placeholder("逗号分隔，如: coursera,ted")
		})
		stRow(c, th, "强制隐藏字幕（音乐关键词）", func() {
			ui.TextInput(c, &d.cfg.CaptionForceMusicApps).Width(220).Placeholder("逗号分隔，如: bandcamp,last.fm")
		})
		ui.Text(c, "已内置适配抖音、B站、YouTube、爱奇艺、优酷、腾讯视频等视频源（强制显示字幕并缩媒体为圆形），以及 QQ音乐、网易云、酷狗、汽水音乐、Spotify、Apple Music、YouTube Music 等音乐源（强制隐藏字幕）。").FontSize(11).TextColor(th.textSecondary)
	})

	stSection(c, th, "字幕识别引擎")
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		descs := []string{"系统离线免配置", "单独下载 whisper", "OpenAI 兼容 STT"}
		for i, eng := range captionEngines {
			engVal := eng
			sub := descs[i]
			selected := d.cfg.CaptionEngine == engVal
			bg := th.cardBg
			border := th.cardStroke
			fg := th.textPrimary
			if selected {
				bg = th.accentSoft
				border = th.accent
				fg = th.accent
			}
			b := ui.Column(c).Key("capeng-"+engVal).Grow(1).Background(bg).Border(1.5, border).Radius(10).Padding(10, 8).Gap(3).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			b.Children(func() {
				ui.Text(c, engVal).FontSize(12.5).Bold().TextColor(fg).PassThrough()
				ui.Text(c, sub).FontSize(10).TextColor(th.textSecondary).PassThrough()
			})
			if b.Clicked() {
				d.cfg.CaptionEngine = engVal
				a.settings.Invalidate()
			}
		}
	})

	switch d.cfg.CaptionEngine {
	case captionEngines[0]:
		stSection(c, th, "原生引擎 (Win11 Live Captions)")
		stCard(c, th, func() {
			avail := "已检测到 LiveCaptions.exe"
			if !liveCaptionsAvailable() {
				avail = "未检测到系统组件"
			}
			stRow(c, th, "组件状态", func() { ui.Badge(c, avail) })
			stRow(c, th, "运行状态", func() { ui.Badge(c, a.captionSnap.EngineStatus) })
			stToggle(c, th, "未运行时自动启动 LiveCaptions", &d.cfg.CaptionAutoLaunchWin)
			stToggle(c, th, "显示原生 Win11 浮层（首次配置/排查用）", &d.cfg.CaptionShowNativeOverlay)
			stRow(c, th, "手动启动原生字幕窗", func() {
				if ui.Button(c, "启动 LiveCaptions").Disabled(!liveCaptionsAvailable()).Clicked() {
					if err := launchLiveCaptions(); err != nil {
						d.warning = err.Error()
					}
				}
			})
			ui.Text(c, "默认完全隐藏原生 Win11 浮层（透明点击穿透并移出屏幕），字幕仅在胶囊岛内显示。首次使用若提示需要完成设置，可临时开启上方开关。").FontSize(11).TextColor(th.textSecondary)
		})

	case captionEngines[1]:
		stSection(c, th, "本地模型 (whisper.cpp · 单独下载)")
		var dl localDownloadState
		var mgr *localAssetManager
		if a.captions != nil {
			mgr = a.captions.localAssets
		}
		if mgr != nil {
			dl = mgr.getState()
		}
		onDLUpdate := func() {
			if a.win != nil {
				a.win.Update(func() {
					if a.settings != nil {
						a.settings.Invalidate()
					}
				})
			}
		}
		onDLReady := func() {
			if a.win != nil {
				a.win.Update(func() {
					if a.cfg.CaptionEnabled && a.cfg.CaptionEngine == captionEngines[1] {
						a.syncCaptionService()
					}
				})
			}
		}
		stCard(c, th, func() {
			stRow(c, th, "运行状态", func() {
				ui.Badge(c, a.captionSnap.EngineStatus)
				if ui.Button(c, "重启服务").Disabled(!d.cfg.CaptionEnabled || dl.Active).Clicked() {
					a.syncCaptionService()
				}
			})
			if a.captionSnap.LastError != "" {
				ui.Text(c, a.captionSnap.LastError).FontSize(11).TextColor(th.warnColor)
			}
			stRow(c, th, "计算后端", func() {
				gpuHint := "未检测到 NVIDIA CUDA"
				if hasNvidiaCUDA() {
					gpuHint = "已检测到 NVIDIA CUDA"
				}
				ui.Badge(c, gpuHint)
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				bDescs := []string{"通用轻量 · ~8.7 MB", "NVIDIA GPU 极速 · ~701 MB"}
				for i, bk := range captionLocalBackends {
					bkVal := bk
					selected := d.cfg.CaptionLocalBackend == bkVal
					bg := th.cardBg
					border := th.cardStroke
					fg := th.textPrimary
					if selected {
						bg = th.accentSoft
						border = th.accent
						fg = th.accent
					}
					item := ui.Column(c).Key("capbk-"+bkVal).Grow(1).Background(bg).Border(1.5, border).Radius(8).Padding(8, 8).Gap(2).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					item.Children(func() {
						ui.Text(c, bkVal).FontSize(12).Bold().TextColor(fg).PassThrough()
						ui.Text(c, bDescs[i]).FontSize(10).TextColor(th.textSecondary).PassThrough()
					})
					if item.Clicked() {
						d.cfg.CaptionLocalBackend = bkVal
						a.settings.Invalidate()
					}
				}
			})
			rtReady := mgr != nil && mgr.runtimeReady(d.cfg)
			rtBadge := "未下载"
			if rtReady {
				rtBadge = "已就绪"
			}
			rtTarget := "runtime-cpu"
			if d.cfg.CaptionLocalBackend == captionLocalBackends[1] {
				rtTarget = "runtime-cuda"
			}
			stRow(c, th, "推理运行时 (whisper-server.exe)", func() {
				ui.Badge(c, rtBadge)
				if dl.Active && dl.Target == rtTarget {
					if ui.Button(c, "取消").MinWidth(56).Clicked() {
						mgr.cancelDownload()
					}
				} else if mgr != nil && strings.TrimSpace(d.cfg.CaptionLocalBinaryPath) == "" {
					lbl := "下载运行时"
					if rtReady {
						lbl = "更新"
					}
					if ui.Button(c, lbl).Disabled(dl.Active).Clicked() {
						mgr.startDownloadRuntime(d.cfg.CaptionLocalBackend, onDLUpdate, onDLReady)
					}
				}
			})
			if dl.Active || dl.Error != "" {
				statusLine := dl.Status
				if dl.Total > 0 && dl.Active {
					pct := float64(dl.Downloaded) / float64(dl.Total)
					ui.Progress(c, pct).FillWidth()
					statusLine = fmt.Sprintf("%s  %s / %s (%.0f%%)", dl.Status, fmtBytesMB(dl.Downloaded), fmtBytesMB(dl.Total), pct*100)
				}
				col := th.textSecondary
				if dl.Error != "" {
					statusLine = dl.Error
					col = th.warnColor
				}
				ui.Text(c, statusLine).FontSize(11).TextColor(col)
			}
			stRow(c, th, "识别语言（固定语言可减少延迟）", func() {
				ui.TextInput(c, &d.cfg.CaptionSTTLanguage).Width(90).Placeholder("auto")
			})
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				for _, lg := range captionLanguages {
					item := lg
					if ui.Button(c, item.label).Grow(1).Clicked() {
						d.cfg.CaptionSTTLanguage = item.code
						a.settings.Invalidate()
					}
				}
			})
			stRow(c, th, "推理线程数", func() {
				ui.Slider(c, &d.cfg.CaptionLocalThreads, 1, 16).Width(140)
				ui.Text(c, fmt.Sprintf("%.0f 线程", d.cfg.CaptionLocalThreads)).FontSize(12).TextColor(th.textSecondary).Width(56)
			})
			stRow(c, th, "模型存储目录", func() {
				if ui.Button(c, "打开目录").Clicked() {
					openAgentFolder(captionLocalRoot())
				}
			})
		})

		stCard(c, th, func() {
			for i, m := range localWhisperModels {
				spec := m
				selected := d.cfg.CaptionLocalModelID == spec.ID
				ready := mgr != nil && mgr.modelReady(spec.ID)
				row := ui.Row(c).FillWidth().Padding(6, 8).Radius(8).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer)
				if selected {
					row.Background(th.accentSoft).Border(1, th.accent)
				} else if row.Hovered() {
					row.Background(th.cardHover)
				}
				row.Children(func() {
					dotCol := th.cardStroke
					if selected {
						dotCol = th.accent
					}
					ui.Row(c).Size(9, 9).Radius(4.5).Background(dotCol)
					ui.Column(c).Grow(1).Gap(1).Children(func() {
						ui.Text(c, fmt.Sprintf("%s  (%s)", spec.Label, spec.SizeDesc)).FontSize(12.5).Bold().TextColor(th.textPrimary)
						ui.Text(c, spec.Desc).FontSize(10.5).TextColor(th.textSecondary)
					})
					if ready {
						ui.Badge(c, "已下载")
						if mgr != nil && ui.Button(c, "删除").MinWidth(48).Disabled(dl.Active).Clicked() {
							if err := mgr.deleteModel(spec.ID); err != nil {
								d.warning = err.Error()
							}
							a.settings.Invalidate()
						}
					} else if dl.Active && dl.Target == spec.ID {
						if mgr != nil && ui.Button(c, "取消").MinWidth(52).Clicked() {
							mgr.cancelDownload()
						}
					} else if mgr != nil {
						if ui.Button(c, "下载").MinWidth(52).Disabled(dl.Active).Clicked() {
							mgr.startDownloadModel(spec.ID, onDLUpdate, onDLReady)
						}
					}
				})
				if row.Clicked() {
					d.cfg.CaptionLocalModelID = spec.ID
					a.settings.Invalidate()
				}
				if i < len(localWhisperModels)-1 {
					ui.Row(c).FillWidth().Height(1).Background(th.cardStroke)
				}
			}
		})

		stCard(c, th, func() {
			ui.Text(c, "高级：自定义路径（可选，留空使用上方托管目录）").FontSize(11).TextColor(th.textSecondary)
			stRow(c, th, "运行时 exe", func() {
				ui.TextInput(c, &d.cfg.CaptionLocalBinaryPath).Width(260).Placeholder("可选：Vulkan 版 whisper-server.exe")
			})
			stRow(c, th, "模型 .bin", func() {
				ui.TextInput(c, &d.cfg.CaptionLocalModelPath).Width(260).Placeholder("可选：本地 GGML .bin 路径")
			})
		})

	case captionEngines[2]:
		stSection(c, th, "STT API 接口 (OpenAI 兼容)")
		stCard(c, th, func() {
			stRow(c, th, "运行状态", func() {
				ui.Badge(c, a.captionSnap.EngineStatus)
				if ui.Button(c, "重启服务").Disabled(!d.cfg.CaptionEnabled).Clicked() {
					a.syncCaptionService()
				}
			})
			if a.captionSnap.LastError != "" {
				ui.Text(c, a.captionSnap.LastError).FontSize(11).TextColor(th.warnColor)
			}
			stRow(c, th, "Base URL", func() {
				ui.TextInput(c, &d.cfg.CaptionSTTBaseURL).Width(260).Placeholder("https://api.openai.com/v1")
			})
			stRow(c, th, "API Key", func() {
				ui.TextInput(c, &d.cfg.CaptionSTTAPIKey).Width(260).Password().Placeholder("本地服务可留空")
			})
			stRow(c, th, "模型名", func() {
				ui.TextInput(c, &d.cfg.CaptionSTTModel).Width(260).Placeholder("whisper-1")
			})
			stRow(c, th, "语言代码（可选）", func() {
				ui.TextInput(c, &d.cfg.CaptionSTTLanguage).Width(140).Placeholder("留空自动检测")
			})
			ui.Text(c, "采集系统播放音频（WASAPI 回环），经静音切分后上传至 <Base URL>/audio/transcriptions。").FontSize(11).TextColor(th.textSecondary)
		})
	}

	if d.cfg.CaptionEngine != captionEngines[0] {
		stSection(c, th, "音频分片参数 (VAD · 低延迟)")
		stCard(c, th, func() {
			stRow(c, th, "静音切分阈值", func() {
				ui.Slider(c, &d.cfg.CaptionSilenceMs, 250, 2000).Width(140)
				ui.Text(c, fmt.Sprintf("%.0f ms", d.cfg.CaptionSilenceMs)).FontSize(12).TextColor(th.textSecondary).Width(56)
			})
			stRow(c, th, "滚动切片上限", func() {
				ui.Slider(c, &d.cfg.CaptionMaxChunkSec, 1.5, 10).Width(140)
				ui.Text(c, fmt.Sprintf("%.1f 秒", d.cfg.CaptionMaxChunkSec)).FontSize(12).TextColor(th.textSecondary).Width(56)
			})
			hint := "首段最多 1.2 秒，仅提交完整分片"
			if d.cfg.CaptionEngine == captionEngines[1] {
				hint = "约 0.8 秒开始预览，每 0.6 秒刷新"
			}
			stRow(c, th, hint, func() {
				if ui.Button(c, "恢复低延迟默认").Clicked() {
					d.cfg.CaptionSilenceMs = defaultCaptionSilenceMs
					d.cfg.CaptionMaxChunkSec = defaultCaptionChunkSec
					d.cfg.CaptionLocalThreads = defaultWhisperThreads()
					a.settings.Invalidate()
				}
			})
		})
	}

	stSection(c, th, "可选翻译层 (OpenAI 兼容 API)")
	stCard(c, th, func() {
		stToggle(c, th, "启用翻译", &d.cfg.CaptionTranslateEnabled)
		stRow(c, th, "目标语言", func() {
			ui.Select(c, &d.cfg.CaptionTargetLang, captionTargetLangs).Width(150)
		})
		stRow(c, th, "Base URL", func() {
			ui.TextInput(c, &d.cfg.CaptionTranslateBaseURL).Width(260).Placeholder("https://api.deepseek.com / http://127.0.0.1:11434/v1")
		})
		stRow(c, th, "API Key", func() {
			ui.TextInput(c, &d.cfg.CaptionTranslateAPIKey).Width(260).Password().Placeholder("sk-...（Ollama 等本地服务可留空）")
		})
		stRow(c, th, "模型名", func() {
			ui.TextInput(c, &d.cfg.CaptionTranslateModel).Width(260).Placeholder("deepseek-chat / gpt-4o-mini / qwen2.5")
		})
		stRow(c, th, "自定义提示词", func() {
			ui.TextInput(c, &d.cfg.CaptionCustomPrompt).Width(260).Placeholder("可选：留空使用简洁字幕翻译提示")
		})
		stRow(c, th, "连接测试", func() {
			btnLbl := "测试翻译"
			if d.capTestBusy {
				btnLbl = "测试中…"
			}
			if ui.Button(c, btnLbl).Disabled(d.capTestBusy).Clicked() {
				d.capTestBusy = true
				d.capTestResult = ""
				cfgCopy := d.cfg
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
					defer cancel()
					out, dur, err := testCaptionTranslate(ctx, cfgCopy)
					if a.settings == nil || a.draft != d {
						return
					}
					a.win.Update(func() {
						d.capTestBusy = false
						if err != nil {
							d.capTestResult = "失败：" + sanitizeSummary(err.Error(), 160)
						} else {
							d.capTestResult = fmt.Sprintf("成功 (%dms)：%s", dur.Milliseconds(), out)
						}
						if a.settings != nil {
							a.settings.Invalidate()
						}
					})
				}()
			}
		})
		if d.capTestResult != "" {
			col := th.accent
			if strings.HasPrefix(d.capTestResult, "失败") {
				col = th.warnColor
			}
			ui.Text(c, d.capTestResult).FontSize(11).TextColor(col)
		}
		ui.Text(c, "启用后默认显示单层译文，可在展开大岛内随时切换「原文 / 译文」或开关翻译。同语言文本自动跳过以节省费用。").FontSize(11).TextColor(th.textSecondary)
	})

	if before.CaptionEnabled != d.cfg.CaptionEnabled ||
		before.CaptionHideWithLyrics != d.cfg.CaptionHideWithLyrics ||
		before.CaptionHideWhenIdle != d.cfg.CaptionHideWhenIdle ||
		before.CaptionChineseScript != d.cfg.CaptionChineseScript ||
		before.CaptionMaxWidth != d.cfg.CaptionMaxWidth {
		a.notifyDraftChanged()
	}
}

func (a *app) renderStatsPage(c *ui.Context, d *draft, th settingsTheme) {
	stSection(c, th, "今日汇总")
	stCard(c, th, func() {
		summary := "暂无数据"
		if a.stats != nil {
			summary = a.stats.summaryLine()
		}
		stRow(c, th, summary, func() {
			if ui.Button(c, "清零").MinWidth(60).Clicked() {
				if a.stats != nil {
					a.stats.reset()
				}
				a.settings.Invalidate()
			}
		})
	})

	if a.stats != nil {
		a.stats.mu.Lock()
		date := a.stats.data.Date
		tools := make(map[string]toolDayStat, len(a.stats.data.Tools))
		for k, v := range a.stats.data.Tools {
			tools[k] = v
		}
		a.stats.mu.Unlock()

		stSection(c, th, "各工具明细（"+date+"）")
		stCard(c, th, func() {
			if len(tools) == 0 {
				ui.Text(c, "今日尚无活跃工具记录").FontSize(12).TextColor(th.textSecondary)
				return
			}
			for src, st := range tools {
				label := (harness{Source: src}).sourceLabel()
				parts := []string{"Token " + formatCompactTokens(st.Tokens)}
				if st.Turns > 0 {
					parts = append(parts, fmt.Sprintf("%d 轮", st.Turns))
				}
				if st.Approvals > 0 {
					parts = append(parts, fmt.Sprintf("审批 %d", st.Approvals))
				}
				if st.Errors > 0 {
					parts = append(parts, fmt.Sprintf("异常 %d", st.Errors))
				}
				ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Gap(8).Children(func() {
					if ico := a.agentIconThemed(src, !th.dark); ico != nil {
						ui.Image(c, ico).Width(16).Height(16).Radius(4)
					}
					ui.Text(c, label).FontSize(13).TextColor(th.textPrimary)
					ui.Spacer(c)
					ui.Text(c, strings.Join(parts, " · ")).FontSize(11.5).TextColor(th.textSecondary)
				})
			}
		})
	}
}

func (a *app) renderMiniWinPage(c *ui.Context, d *draft, th settingsTheme) {
	before := d.cfg.MiniWinEnabled
	stSection(c, th, "小窗控制岛")
	stCard(c, th, func() {
		stToggle(c, th, "在灵动岛常驻显示小窗控制岛", &d.cfg.MiniWinEnabled)
		ui.Text(c, "开启后主岛会显示紧凑小窗图标，点击可展开管理多个网页小窗或一键新建；关闭后有活跃小窗时仍会自动显示。").
			FontSize(11).TextColor(th.textSecondary)
		stRow(c, th, "快捷操作", func() {
			if ui.PrimaryButton(c, "新建网页小窗").Clicked() && a.miniWins != nil {
				a.miniWins.openNewLauncher()
			}
		})
	})
	if d.cfg.MiniWinEnabled != before {
		a.notifyDraftChanged()
	}

	stSection(c, th, "新建小窗默认形态")
	stCard(c, th, func() {
		ratioIDs := make([]string, len(miniRatioPresets))
		for i, p := range miniRatioPresets {
			ratioIDs[i] = p.ID
		}
		stRow(c, th, "默认固定比例", func() {
			ui.Select(c, &d.cfg.MiniWinDefaultRatio, ratioIDs).Width(130)
		})
		stRow(c, th, "默认尺寸档位", func() {
			ui.Select(c, &d.cfg.MiniWinDefaultSize, miniSizeTiers).Width(130)
		})
		stRow(c, th, "视图模式（User-Agent）", func() {
			ui.Select(c, &d.cfg.MiniWinDefaultUAMode, miniUAModes).Width(130)
		})
		stToggle(c, th, "新建小窗默认置顶在最上层", &d.cfg.MiniWinDefaultTopmost)
		engineNames := allMiniSearchEngineNames(d.cfg.MiniWinCustomEngines)
		if !containsStr(engineNames, d.cfg.MiniWinSearchEngine) {
			d.cfg.MiniWinSearchEngine = engineNames[0]
		}
		stRow(c, th, "地址栏默认搜索引擎", func() {
			ui.Select(c, &d.cfg.MiniWinSearchEngine, engineNames).Width(140)
		})
		ui.Text(c, "新开空白小窗将直接进入原生新标签页，可随时临时切换搜索引擎而不影响全局默认。长按小窗四个角 0.26 秒可锁定比例缩放。").
			FontSize(11).TextColor(th.textSecondary)
	})

	stSection(c, th, "自定义搜索引擎")
	stCard(c, th, func() {
		removeEng := -1
		for i := range d.cfg.MiniWinCustomEngines {
			idx := i
			ui.Row(c.Key(fmt.Sprintf("custom_eng_%d", idx))).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.TextInput(c, &d.cfg.MiniWinCustomEngines[idx].Name).Width(96).Placeholder("名称")
				ui.TextInput(c, &d.cfg.MiniWinCustomEngines[idx].URLTemplate).Grow(1).Placeholder("含 %s 的搜索链接")
				if ui.Button(c, "删除").Clicked() {
					removeEng = idx
				}
			})
		}
		if removeEng >= 0 && removeEng < len(d.cfg.MiniWinCustomEngines) {
			removedName := d.cfg.MiniWinCustomEngines[removeEng].Name
			d.cfg.MiniWinCustomEngines = append(d.cfg.MiniWinCustomEngines[:removeEng], d.cfg.MiniWinCustomEngines[removeEng+1:]...)
			if strings.EqualFold(d.cfg.MiniWinSearchEngine, removedName) {
				d.cfg.MiniWinSearchEngine = miniSearchEngines[0]
			}
			a.notifyDraftChanged()
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.TextInput(c, &d.miniNewEngName).Width(96).Placeholder("如 DuckDuckGo")
			ui.TextInput(c, &d.miniNewEngURL).Grow(1).Placeholder("https://duckduckgo.com/?q=%s")
			canAdd := strings.TrimSpace(d.miniNewEngName) != "" && strings.TrimSpace(d.miniNewEngURL) != ""
			if ui.Button(c, "添加").Disabled(!canAdd).Clicked() {
				name := strings.TrimSpace(d.miniNewEngName)
				tpl := strings.TrimSpace(d.miniNewEngURL)
				if !strings.HasPrefix(strings.ToLower(tpl), "http://") && !strings.HasPrefix(strings.ToLower(tpl), "https://") {
					tpl = "https://" + tpl
				}
				d.cfg.MiniWinCustomEngines = append(d.cfg.MiniWinCustomEngines, miniSearchEngine{
					Name:        name,
					URLTemplate: tpl,
				})
				d.miniNewEngName = ""
				d.miniNewEngURL = ""
				a.notifyDraftChanged()
			}
		})
		ui.Text(c, "搜索模板中使用 %s（或 {q}）代表关键词，保存后即可在上方默认选项及新标签页临时切换中使用。").
			FontSize(11).TextColor(th.textSecondary)
	})

	stSection(c, th, "快捷卡片（岛内与新标签页共享，最多 8 个）")
	stCard(c, th, func() {
		removeIdx := -1
		for i := range d.cfg.MiniWinQuickSites {
			idx := i
			ui.Row(c.Key(fmt.Sprintf("quick_site_%d", idx))).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.TextInput(c, &d.cfg.MiniWinQuickSites[idx].Name).Width(92).Placeholder("外显名称")
				ui.TextInput(c, &d.cfg.MiniWinQuickSites[idx].URL).Grow(1).Placeholder("目标网址")
				if ui.Button(c, "删除").Disabled(len(d.cfg.MiniWinQuickSites) <= 1).Clicked() {
					removeIdx = idx
				}
			})
		}
		if removeIdx >= 0 && removeIdx < len(d.cfg.MiniWinQuickSites) {
			d.cfg.MiniWinQuickSites = append(d.cfg.MiniWinQuickSites[:removeIdx], d.cfg.MiniWinQuickSites[removeIdx+1:]...)
			a.notifyDraftChanged()
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.TextInput(c, &d.miniNewName).Width(92).Placeholder("新增名称")
			ui.TextInput(c, &d.miniNewURL).Grow(1).Placeholder("网址（如 bilibili.com）")
			if ui.Button(c, "添加").Disabled(strings.TrimSpace(d.miniNewName) == "" || strings.TrimSpace(d.miniNewURL) == "" || len(d.cfg.MiniWinQuickSites) >= miniTileMaxCount).Clicked() {
				u := normalizeMiniURLWithEngines(d.miniNewURL, d.cfg.MiniWinSearchEngine, d.cfg.MiniWinCustomEngines)
				d.cfg.MiniWinQuickSites = append(d.cfg.MiniWinQuickSites, miniWinSite{
					Name: strings.TrimSpace(d.miniNewName),
					URL:  u,
				})
				d.miniNewName = ""
				d.miniNewURL = ""
				a.notifyDraftChanged()
			}
		})
	})

	stSection(c, th, "内置浏览器引擎与网络代理")
	stCard(c, th, func() {
		wvStatus := "已就绪（WebView2）"
		wvCol := th.accent
		if !mygo.WebViewAvailable() {
			wvStatus = "未检测到 WebView2 Runtime"
			wvCol = th.warnColor
		}
		stRow(c, th, "渲染引擎状态", func() {
			ui.Text(c, wvStatus).FontSize(12).Bold().TextColor(wvCol)
		})
		stToggle(c, th, "默认接入系统代理（含关闭 QUIC 防卡顿）", &d.cfg.MiniWinUseSystemProxy)
		stRow(c, th, "当前检测代理", func() {
			ui.Text(c, sanitizeSummary(detectSystemProxy().summary(), 32)).FontSize(11.5).TextColor(th.textSecondary)
		})
		ui.Text(c, "开启后自动读取 Windows 系统代理或环境变量并接入 WebView2；修改代理开关在下次重启应用后生效。").
			FontSize(11).TextColor(th.textSecondary)
		stRow(c, th, "登录信息与站点数据", func() {
			if ui.Button(c, "清除登录与缓存").Clicked() && a.miniWins != nil {
				d.miniClearStatus = "正在清除…"
				a.settings.Invalidate()
				a.miniWins.clearBrowsingData(func(err error) {
					if a.settings == nil {
						return
					}
					a.settings.Update(func() {
						if err != nil {
							d.miniClearStatus = "清除失败: " + err.Error()
						} else {
							d.miniClearStatus = "已清除所有小窗登录态与缓存"
						}
						a.settings.Invalidate()
					})
				})
			}
		})
		if d.miniClearStatus != "" {
			ui.Text(c, d.miniClearStatus).FontSize(11.5).TextColor(th.accent)
		}
		ui.Text(c, "所有小窗共享独立的持久化浏览器会话（Cookies / LocalStorage / IndexedDB），关闭或重启应用后仍保持登录状态，且与主程序完全安全隔离。").
			FontSize(11).TextColor(th.textSecondary)
	})
}
