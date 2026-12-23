package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/windows"
)

//go:embed assets/icons/grok-build.png assets/icons/workbuddy.png assets/icons/codebuddy.png assets/icons/trae.png assets/icons/qoder.png assets/icons/opencode.png assets/icons/zcode.png
var desktopIcons embed.FS

//go:embed assets/icons/dsh.png
var dshIconPNG []byte

//go:embed assets/icons/codex.png
var codexIconPNG []byte

//go:embed assets/icons/antigravity.png
var antigravityIconPNG []byte

//go:embed assets/icons/claude.png
var claudeIconPNG []byte

// iconPolarity classifies a transparent monochrome silhouette icon:
//
//	 1 = white/light silhouette (invert for light backgrounds)
//	-1 = black/dark silhouette (invert for dark backgrounds)
//	 0 = colored or dual-tone/badge icon (keep original on both backgrounds)
func iconPolarity(img image.Image) int {
	b := img.Bounds()
	bw, bh := b.Dx(), b.Dy()
	if bw <= 0 || bh <= 0 {
		return 0
	}
	var total, opaque, colored, bright, dark int
	stepX := max(1, bw/48)
	stepY := max(1, bh/48)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r16, g16, b16, a16 := img.At(x, y).RGBA()
			total++
			if a16 < 0x8000 {
				continue
			}
			opaque++
			a := float64(a16)
			r := clamp64(float64(r16)/a, 0, 1)
			g := clamp64(float64(g16)/a, 0, 1)
			bl := clamp64(float64(b16)/a, 0, 1)
			if max(r, max(g, bl))-min(r, min(g, bl)) > 0.12 {
				colored++
			}
			lum := 0.2126*r + 0.7152*g + 0.0722*bl
			if lum > 0.75 {
				bright++
			} else if lum < 0.25 {
				dark++
			}
		}
	}
	if total == 0 || opaque == 0 {
		return 0
	}
	if float64(total-opaque)/float64(total) < 0.25 || float64(colored)/float64(opaque) > 0.05 {
		return 0
	}
	if float64(bright)/float64(opaque) >= 0.90 && float64(dark)/float64(opaque) <= 0.02 {
		return 1
	}
	if float64(dark)/float64(opaque) >= 0.90 && float64(bright)/float64(opaque) <= 0.02 {
		return -1
	}
	return 0
}

func invertIconImage(img image.Image) *image.NRGBA {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.A > 0 {
				c.R = 255 - c.R
				c.G = 255 - c.G
				c.B = 255 - c.B
			}
			dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, c)
		}
	}
	return dst
}

func decodeIconPair(data []byte) (darkBg, lightBg *ui.Bitmap) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil
	}
	bmp := ui.NewBitmap(img)
	switch iconPolarity(img) {
	case 1:
		return bmp, ui.NewBitmap(invertIconImage(img))
	case -1:
		return ui.NewBitmap(invertIconImage(img)), bmp
	default:
		return bmp, bmp
	}
}

func (a *app) loadAgentIcons() {
	a.agentIcons = make(map[string]*ui.Bitmap)
	a.agentIconsLight = make(map[string]*ui.Bitmap)
	put := func(id string, data []byte) {
		darkBmp, lightBmp := decodeIconPair(data)
		a.agentIcons[id] = darkBmp
		a.agentIconsLight[id] = lightBmp
	}
	put(sourceDsh, dshIconPNG)
	put(sourceCodex, codexIconPNG)
	put(sourceAntigravity, antigravityIconPNG)
	put(sourceClaude, claudeIconPNG)
	for _, agent := range desktopAgents {
		data, _ := desktopIcons.ReadFile("assets/icons/" + agent.icon + ".png")
		put(agent.id, data)
	}
}

func (a *app) agentIcon(source string) *ui.Bitmap {
	if a.agentIcons == nil {
		return nil
	}
	return a.agentIcons[source]
}

func (a *app) agentIconThemed(source string, light bool) *ui.Bitmap {
	if light && a.agentIconsLight != nil {
		if ico := a.agentIconsLight[source]; ico != nil {
			return ico
		}
	}
	return a.agentIcon(source)
}

type agentSessionSummary struct {
	ID, Title, Cwd, GitBranch, Stage, Tool, Model string
	UpdatedAtMs                                   int64
	NeedsAttention                                bool
}

type agentActionHit struct {
	kind   string // "focus" | "folder" | "copy" | "refresh" | "prompt" | "sessions" | "dismiss" | "allow" | "deny" | "fallback" | "select_session"
	source string
	id     string // approval ID or session ID
	rect   ui.Rect
}

type harness struct {
	Source                                             string
	Running                                            *bool
	Stage, StageLabel, Tool, Model, Provider, AuthMode string
	InputTokens, OutputTokens, CacheReadTokens         int64
	ContextUsed, ContextWindow                         int64
	quotaWindows
	contextPercent            *float64
	periodUsage               *periodQuota
	quotaGroup, otherGroup    string
	otherQuota                quotaWindows
	PlanType                  string
	Balance, SessionCost      *float64
	Currency, BalanceCurrency string
	UpdatedAtMs               int64

	// Extended optional metadata (backwards-compatible with *-status.json).
	SessionID, SessionTitle, Cwd, GitBranch string
	ReasoningEffort, PermissionMode         string
	LinesAdded, LinesRemoved, FilesChanged  int64
	DurationMs, ApiDurationMs, TTFTMs       int64
	Turns, Steps, RetryAttempt, RetryInMs   int64
	LastError, PendingSummary               string
	TodoDone, TodoTotal                     int
	SubagentCount, BackgroundTasks          int
	CompactCount                            int
	Sessions                                []agentSessionSummary
	ActiveCount, WaitingCount, ErrorCount   int
}

func formatCompactTokens(n int64) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fm", float64(n)/1000000.0)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

func (h harness) contextShort() string {
	if h.contextPercent != nil && h.ContextWindow == 0 {
		return fmt.Sprintf("%.1f%%", *h.contextPercent)
	}
	if h.ContextUsed <= 0 && h.ContextWindow <= 0 {
		return "--"
	}
	if h.ContextWindow > 0 {
		return fmt.Sprintf("%s/%s", formatCompactTokens(h.ContextUsed), formatCompactTokens(h.ContextWindow))
	}
	return formatCompactTokens(h.ContextUsed)
}

func (h harness) contextLong() string {
	if h.contextPercent != nil && h.ContextWindow == 0 {
		return "上下文 " + h.contextShort()
	}
	if h.ContextUsed <= 0 && h.ContextWindow <= 0 {
		return ""
	}
	if h.ContextWindow > 0 {
		pct := float64(h.ContextUsed) * 100.0 / float64(h.ContextWindow)
		return fmt.Sprintf("上下文 %s/%s (%.0f%%)", formatCompactTokens(h.ContextUsed), formatCompactTokens(h.ContextWindow), pct)
	}
	return fmt.Sprintf("上下文 %s", formatCompactTokens(h.ContextUsed))
}

func remainingPct(used *float64) string {
	if used == nil || *used < 0 || *used > 100 {
		return "--"
	}
	left := 100 - *used
	if left > 0 && left <= 0.5 {
		return "<1%"
	}
	if left < 100 && left >= 99.5 {
		return ">99%"
	}
	return fmt.Sprintf("%.0f%%", left)
}

func (w quotaWindows) quotaShort() string {
	return fmt.Sprintf("剩余 5h %s · 周 %s", remainingPct(w.Quota5hUsed), remainingPct(w.QuotaWeekUsed))
}

func (w quotaWindows) mostUsed() *float64 {
	if w.Quota5hUsed == nil || (w.QuotaWeekUsed != nil && *w.QuotaWeekUsed > *w.Quota5hUsed) {
		return w.QuotaWeekUsed
	}
	return w.Quota5hUsed
}

func quotaColorFor(v *float64, fallback ui.Color, th islandTheme) ui.Color {
	if v == nil {
		return fallback
	}
	if *v >= 90 {
		return th.quotaErr
	}
	if *v >= 70 {
		return th.warn
	}
	return th.mint
}

func quotaColor(v *float64, fallback ui.Color) ui.Color {
	return quotaColorFor(v, fallback, islandThemeFor(false))
}

func stageColorFor(stage string, th islandTheme) ui.Color {
	switch stage {
	case "waiting":
		return th.warn
	case "error":
		return th.err
	case "retrying":
		return th.retrying
	case "compacting":
		return th.compacting
	case "tool":
		return th.tool
	case "thinking":
		return th.mint
	case "done":
		return th.done
	default:
		return th.idle
	}
}

func stageColor(stage string) ui.Color {
	return stageColorFor(stage, islandThemeFor(false))
}

func validQuotaPct(v *float64) bool {
	return v != nil && *v >= 0 && *v <= 100
}

func (h harness) hasQuotaRing() bool {
	if validQuotaPct(h.Quota5hUsed) || validQuotaPct(h.QuotaWeekUsed) {
		return true
	}
	return h.desktop() && h.periodUsage != nil && validQuotaPct(&h.periodUsage.used)
}

func strokeArc(p *ui.Painter, cx, cy, r, startDeg, sweepDeg, width float32, c ui.Color) {
	if math.Abs(float64(sweepDeg)) < 0.5 {
		return
	}
	steps := int(math.Ceil(math.Abs(float64(sweepDeg)) / 8))
	if steps < 4 {
		steps = 4
	}
	var path ui.Path
	for i := 0; i <= steps; i++ {
		ang := float64(startDeg+sweepDeg*float32(i)/float32(steps)) * math.Pi / 180
		px := cx + r*float32(math.Cos(ang))
		py := cy + r*float32(math.Sin(ang))
		if i == 0 {
			path.MoveTo(px, py)
		} else {
			path.LineTo(px, py)
		}
	}
	path.Cap(ui.RoundCap)
	p.StrokePath(&path, width, c)
}

const (
	compactBarWidth float32 = 20
	quotaBarMinW    float32 = 40
	quotaBarMaxW    float32 = 92
	quotaBarDefW    float32 = 56
	quotaBarTrackH  float32 = 3.5
	quotaBarGap     float32 = 4
)

// Keep the quota slot while a supported source is warming up or resetting.
func (h harness) quotaSlot() bool {
	switch h.Source {
	case sourceCodex, sourceClaude, sourceAntigravity, sourceGrok:
		return true
	}
	return h.hasQuotaRing()
}

func quotaWidgetWidth(cfg config, h *harness) float32 {
	if h == nil || !h.quotaSlot() {
		return 0
	}
	if cfg.QuotaStyle == quotaStyles[1] {
		if cfg.QuotaBarWidth >= float64(quotaBarMinW) {
			return float32(cfg.QuotaBarWidth)
		}
		return quotaBarDefW
	}
	return pillRingSize
}

func drawQuotaBarsThemed(p *ui.Painter, x, cy, barW float32, h *harness, alpha float32, th islandTheme) {
	if h == nil || !h.hasQuotaRing() || barW <= 4 {
		return
	}
	track := th.track.Alpha(alpha)
	has5h := validQuotaPct(h.Quota5hUsed)
	hasWeek := validQuotaPct(h.QuotaWeekUsed)

	drawBar := func(by, bh float32, used *float64) {
		r := bh / 2
		p.Fill(rect(x, by, barW, bh), track, r)
		left := float32(max(0, min(1, 1-*used/100)))
		if fw := barW * left; fw > 0.5 {
			p.Fill(rect(x, by, max(bh, fw), bh), quotaColorFor(used, th.mint, th).Alpha(alpha), r)
		}
	}

	if has5h && hasWeek {
		// Top bar: 5h remaining; bottom bar: weekly remaining.
		topY := cy - quotaBarGap/2 - quotaBarTrackH
		botY := cy + quotaBarGap/2
		drawBar(topY, quotaBarTrackH, h.Quota5hUsed)
		drawBar(botY, quotaBarTrackH, h.QuotaWeekUsed)
		return
	}

	var used *float64
	if has5h {
		used = h.Quota5hUsed
	} else if hasWeek {
		used = h.QuotaWeekUsed
	} else if h.desktop() && h.periodUsage != nil && validQuotaPct(&h.periodUsage.used) {
		used = &h.periodUsage.used
	}
	if used == nil {
		return
	}
	const singleH float32 = 5
	drawBar(cy-singleH/2, singleH, used)
}

func drawQuotaBars(p *ui.Painter, x, cy, barW float32, h *harness, alpha float32) {
	drawQuotaBarsThemed(p, x, cy, barW, h, alpha, islandThemeFor(false))
}

func drawQuotaGraphicThemed(p *ui.Painter, rightX, cy, w float32, cfg config, h *harness, alpha float32, th islandTheme) float32 {
	if h == nil || !h.quotaSlot() {
		return 0
	}
	if !h.hasQuotaRing() {
		p.Text(rightX-(w+measure(p, "--", 11))/2, cy-7, "--", 11, th.textSub.Alpha(alpha))
		return w
	}
	if cfg.QuotaStyle == quotaStyles[1] {
		drawQuotaBarsThemed(p, rightX-w, cy, w, h, alpha, th)
		return w
	}
	drawQuotaRingThemed(p, rightX-pillRingSize/2, cy, pillRingRadius, h, alpha, th)
	return pillRingSize
}

func drawQuotaGraphic(p *ui.Painter, rightX, cy, w float32, cfg config, h *harness, alpha float32) float32 {
	return drawQuotaGraphicThemed(p, rightX, cy, w, cfg, h, alpha, islandThemeFor(false))
}

func drawQuotaRingThemed(p *ui.Painter, cx, cy, r float32, h *harness, alpha float32, th islandTheme) {
	if h == nil || !h.hasQuotaRing() {
		return
	}
	const strokeW float32 = 2
	track := th.track.Alpha(alpha)
	has5h := validQuotaPct(h.Quota5hUsed)
	hasWeek := validQuotaPct(h.QuotaWeekUsed)

	if has5h && hasWeek {
		// Top half-ring: 5h remaining; bottom half-ring: weekly remaining.
		const halfStartTop float32 = 198
		const halfSweep float32 = 144
		const halfStartBot float32 = 162

		left5h := float32(max(0, min(1, 1-*h.Quota5hUsed/100)))
		strokeArc(p, cx, cy, r, halfStartTop, halfSweep, strokeW, track)
		if left5h > 0 {
			strokeArc(p, cx, cy, r, halfStartTop, halfSweep*left5h, strokeW, quotaColorFor(h.Quota5hUsed, th.mint, th).Alpha(alpha))
		}

		leftWeek := float32(max(0, min(1, 1-*h.QuotaWeekUsed/100)))
		strokeArc(p, cx, cy, r, halfStartBot, -halfSweep, strokeW, track)
		if leftWeek > 0 {
			strokeArc(p, cx, cy, r, halfStartBot, -halfSweep*leftWeek, strokeW, quotaColorFor(h.QuotaWeekUsed, th.mint, th).Alpha(alpha))
		}
		return
	}

	var used *float64
	if has5h {
		used = h.Quota5hUsed
	} else if hasWeek {
		used = h.QuotaWeekUsed
	} else if h.desktop() && h.periodUsage != nil && validQuotaPct(&h.periodUsage.used) {
		used = &h.periodUsage.used
	}
	if used == nil {
		return
	}
	left := float32(max(0, min(1, 1-*used/100)))
	strokeArc(p, cx, cy, r, -90, 360, strokeW, track)
	if left > 0 {
		strokeArc(p, cx, cy, r, -90, 360*left, strokeW, quotaColorFor(used, th.mint, th).Alpha(alpha))
	}
}

func drawQuotaRing(p *ui.Painter, cx, cy, r float32, h *harness, alpha float32) {
	drawQuotaRingThemed(p, cx, cy, r, h, alpha, islandThemeFor(false))
}

func (h harness) desktop() bool {
	switch h.Source {
	case sourceGrok, sourceTrae, sourceWorkBuddy, sourceCodeBuddy, sourceQoder, sourceOpenCode, sourceZCode:
		return true
	}
	return false
}

func (h harness) periodLabel() string {
	if h.periodUsage != nil {
		return "本期剩余 " + remainingPct(&h.periodUsage.used)
	}
	return "额度不可用"
}

func (h harness) badgeSuffix() string {
	if h.WaitingCount > 1 {
		return fmt.Sprintf("!%d", h.WaitingCount)
	}
	if h.WaitingCount == 1 && h.Stage != "waiting" {
		return "!1"
	}
	if h.ErrorCount > 0 && h.Stage != "error" {
		return "!"
	}
	if len(h.Sessions) > 1 {
		return fmt.Sprintf("×%d", len(h.Sessions))
	}
	if h.ActiveCount > 1 {
		return fmt.Sprintf("×%d", h.ActiveCount)
	}
	return ""
}

func (h harness) cacheHitPct() int {
	total := h.InputTokens + h.CacheReadTokens
	if total <= 0 || h.CacheReadTokens <= 0 {
		return -1
	}
	return int(math.Round(float64(h.CacheReadTokens) * 100 / float64(total)))
}

func (h harness) hasContextMeta() bool {
	return h.SessionTitle != "" || h.Cwd != "" || h.GitBranch != "" || h.ReasoningEffort != "" || h.PermissionMode != ""
}

func (h harness) hasInfoStrip() bool {
	return h.LastError != "" || h.PendingSummary != "" || h.Stage == "error" || h.Stage == "compacting"
}

func (h harness) statsChipTexts() []string {
	var chips []string
	if d := formatDurationMs(h.DurationMs); d != "" {
		chips = append(chips, "耗时 "+d)
	}
	if t := formatDurationMs(h.TTFTMs); t != "" {
		chips = append(chips, "首字 "+t)
	}
	if h.LinesAdded > 0 || h.LinesRemoved > 0 {
		chips = append(chips, fmt.Sprintf("+%d -%d", h.LinesAdded, h.LinesRemoved))
	}
	if h.TodoTotal > 0 {
		chips = append(chips, fmt.Sprintf("待办 %d/%d", h.TodoDone, h.TodoTotal))
	}
	if h.SubagentCount > 0 {
		chips = append(chips, fmt.Sprintf("子代理 %d", h.SubagentCount))
	}
	if h.BackgroundTasks > 0 {
		chips = append(chips, fmt.Sprintf("后台 %d", h.BackgroundTasks))
	}
	if h.CompactCount > 0 {
		chips = append(chips, fmt.Sprintf("压缩 %d", h.CompactCount))
	}
	return chips
}

func agentCardHeightFor(h *harness, pending *pendingApproval, showSessions bool) float32 {
	if h == nil {
		return dshCardH
	}
	// Top pad (12) + header (22) + metrics (22) + context/quota (22) + action toolbar (6+28+8) + bottom pad (21) = 141 -> dshCardH.
	total := dshCardH
	if h.hasContextMeta() {
		total += 19
	}
	if pending != nil {
		total += 56
	} else if h.hasInfoStrip() {
		total += 25
	}
	if len(h.statsChipTexts()) > 0 {
		total += 22
	}
	if h.quotaGroup != "" {
		total += 21
	}
	if h.otherQuota.hasQuota() {
		total += 21
	}
	if showSessions && len(h.Sessions) > 1 {
		rows := min(4, len(h.Sessions))
		total += float32(rows)*22 + 8
	}
	return min(float32(height-pillBaseH-rowGap-edgeMargin-6), total)
}

const pillBaseH float32 = 34

func effectivePillSpec(mode string, cfg config, h *harness) pillSpec {
	if h != nil && cfg.IdleCompactIcon && (h.Stage == "" || h.Stage == "idle") && mode != agentModes[5] {
		return pillSpec{Icon: true}
	}
	return resolvePillSpec(mode, cfg)
}

func (h harness) pillQuotaText() string {
	if h.Source == sourceGrok && h.Quota5hUsed == nil && h.QuotaWeekUsed != nil {
		return "周剩余 " + remainingPct(h.QuotaWeekUsed)
	}
	if h.desktop() && !h.hasQuota() {
		if h.Source == sourceGrok && h.periodUsage != nil {
			return h.periodLabel()
		}
		if h.SessionCost != nil {
			return h.money()
		}
		return h.sourceLabel()
	}
	if h.quotaGroup != "" {
		return h.quotaGroup + " " + h.quotaShort()
	}
	return h.quotaShort()
}

func (h harness) specMetrics(spec pillSpec) (primary, secondary string) {
	var pParts []string
	if spec.Stage {
		pParts = append(pParts, h.label())
	}
	if spec.Context {
		pParts = append(pParts, h.contextShort())
	}
	if spec.QuotaText {
		pParts = append(pParts, h.pillQuotaText())
	}
	primary = strings.Join(pParts, " · ")

	var sParts []string
	if spec.Tokens && !(h.desktop() && h.tokens() == 0 && len(pParts) > 0) {
		sParts = append(sParts, formatCompactTokens(h.tokens()))
	}
	if spec.Badges {
		if b := h.badgeSuffix(); b != "" {
			sParts = append(sParts, b)
		}
	}
	secondary = strings.Join(sParts, " ")
	return primary, secondary
}

func (h harness) pillMetrics(mode string) (primary, secondary string) {
	switch mode {
	case agentModes[1]: // 上下文长度
		return h.contextShort(), ""
	case agentModes[2]: // 额度 (5h/周)
		return h.pillQuotaText(), ""
	case agentModes[3], agentModes[4], agentModes[5]: // 简化额度, 精简图标, 堆叠模式
		return "", ""
	default: // 状态与用量
		if h.desktop() && h.tokens() == 0 {
			return h.label(), h.badgeSuffix()
		}
		sec := formatCompactTokens(h.tokens())
		if b := h.badgeSuffix(); b != "" {
			sec += " " + b
		}
		return h.label(), sec
	}
}

const (
	pillPadX       float32 = 10
	pillIconSize   float32 = 14
	pillIconGap    float32 = 4
	pillDotSize    float32 = 7
	pillDotGap     float32 = 4
	pillSecGap     float32 = 6
	pillRingGap    float32 = 6
	pillRingRadius float32 = 6
	pillRingSize   float32 = 14
)

func measureAgentPillWidthCfg(cfg config, mode string, h *harness, hasIcon bool, measureFn func(string, float32) float32) float32 {
	if h == nil {
		return pillPadX*2 + pillIconSize
	}
	if mode == agentModes[5] {
		return pillBaseH
	}
	if measureFn == nil {
		return agentPillWidthCfg(cfg, mode, h)
	}
	spec := effectivePillSpec(mode, cfg, h)
	primary, secondary := h.specMetrics(spec)
	showIcon := hasIcon && spec.Icon
	showDot := spec.Dot
	showGraph := spec.QuotaGraph && h.quotaSlot()
	gw := float32(0)
	if showGraph {
		gw = quotaWidgetWidth(cfg, h)
	}

	if primary == "" && secondary == "" && !showDot && !showGraph {
		return pillPadX*2 + pillIconSize
	}

	w := pillPadX
	hasPrev := false
	if showIcon {
		w += pillIconSize
		hasPrev = true
	}
	if showDot {
		if hasPrev {
			w += pillIconGap
		}
		w += pillDotSize
		hasPrev = true
	}
	if primary != "" {
		if hasPrev {
			if showDot {
				w += pillDotGap
			} else {
				w += pillIconGap
			}
		}
		// Size numeric fields for typical full-length values. Keep the actual
		// status label so intentional stage changes still animate.
		pw := measureFn(primary, 11.5)
		if spec.Context || spec.QuotaText {
			reserved := primary
			if spec.Context {
				reserved = strings.Replace(reserved, h.contextShort(), "999k/999k", 1)
			}
			if spec.QuotaText && !h.desktop() {
				reserved = strings.Replace(reserved, h.quotaShort(), "剩余 5h 100% · 周 100%", 1)
			}
			pw = max(pw, measureFn(reserved, 11.5))
		}
		w += pw
		hasPrev = true
	}
	if secondary != "" {
		if hasPrev {
			w += pillSecGap
		}
		sw := measureFn(secondary, 10.5)
		if spec.Tokens && (!h.desktop() || h.tokens() > 0) {
			sw = max(sw, measureFn(strings.Replace(secondary, formatCompactTokens(h.tokens()), "99.9m", 1), 10.5))
		}
		w += sw
		hasPrev = true
	}
	if showGraph {
		if hasPrev {
			w += pillRingGap
		}
		w += gw
	}
	return float32(math.Ceil(float64(w + pillPadX)))
}

func measureAgentPillWidth(mode string, h *harness, hasIcon bool, measureFn func(string, float32) float32) float32 {
	return measureAgentPillWidthCfg(config{QuotaStyle: quotaStyles[0], StackExpandMode: agentModes[0]}, mode, h, hasIcon, measureFn)
}

func agentPillWidthCfg(cfg config, mode string, h *harness) float32 {
	if mode == agentModes[5] {
		return pillBaseH
	}
	gw := quotaWidgetWidth(cfg, h)
	switch mode {
	case agentModes[1]: // 上下文长度
		if h != nil && h.ContextWindow > 0 {
			return 118
		}
		return 88
	case agentModes[2]: // 额度 (5h/周)
		if h != nil && h.desktop() && !h.hasQuota() {
			if h.SessionCost != nil {
				return 155
			}
			if h.periodUsage != nil {
				return 144
			}
			return 134
		}
		if h != nil && h.Source == sourceAntigravity {
			return 238
		}
		return 176
	case agentModes[3]: // 简化额度
		if h != nil && h.quotaSlot() {
			return pillPadX*2 + pillIconSize + pillRingGap + gw
		}
		return 48
	case agentModes[4]: // 精简图标
		return 48
	case agentModes[6]: // 自定义组合
		spec := effectivePillSpec(mode, cfg, h)
		primary, secondary := "", ""
		if h != nil {
			primary, secondary = h.specMetrics(spec)
		}
		w := pillPadX * 2
		if spec.Icon {
			w += pillIconSize + pillIconGap
		}
		if spec.Dot {
			w += pillDotSize + pillDotGap
		}
		if primary != "" {
			w += float32(len([]rune(primary))) * 7.5
		}
		if secondary != "" {
			w += pillSecGap + float32(len([]rune(secondary)))*6.5
		}
		if spec.QuotaGraph && gw > 0 {
			w += pillRingGap + gw
		}
		return max(48, w)
	default: // 状态与用量
		extra := max(0, gw-pillRingSize)
		return 128 + extra
	}
}

func agentPillWidth(mode string, h *harness) float32 {
	return agentPillWidthCfg(config{QuotaStyle: quotaStyles[0], StackExpandMode: agentModes[0]}, mode, h)
}

func (h harness) sourceLabel() string {
	switch h.Source {
	case sourceCodex:
		return "Codex"
	case sourceAntigravity:
		return "AGY"
	case sourceClaude:
		return "Claude"
	case sourceDsh:
		return "DSH"
	default:
		for _, d := range desktopAgents {
			if d.id == h.Source {
				return d.label
			}
		}
		return "DSH"
	}
}

func (h harness) label() string {
	if h.StageLabel != "" {
		return h.StageLabel
	}
	switch h.Stage {
	case "waiting":
		return "等待确认"
	case "error":
		return "运行出错"
	case "retrying":
		if h.RetryAttempt > 0 {
			return fmt.Sprintf("重试 #%d", h.RetryAttempt)
		}
		return "自动重试"
	case "compacting":
		return "压缩上下文"
	case "thinking":
		return "思考中"
	case "tool":
		return "调用工具"
	case "done":
		return "已完成"
	}
	return "空闲"
}
func (h harness) tokens() int64 { return h.InputTokens + h.OutputTokens + h.CacheReadTokens }
func (h harness) money() string {
	part := func(value *float64, currency string) string {
		if value == nil {
			return ""
		}
		if currency == "" {
			currency = "CNY"
		}
		return fmt.Sprintf("%.2f %s", *value, currency)
	}
	var items []string
	if h.SessionCost != nil {
		prefix := "会话 "
		if h.Source == sourceTrae && h.Currency == "积分" {
			prefix = "本轮 "
		}
		items = append(items, prefix+part(h.SessionCost, h.Currency))
	}
	if h.Balance != nil && (h.AuthMode == "official" || h.AuthMode == "web") {
		items = append(items, "余额 "+part(h.Balance, h.BalanceCurrency))
	}
	return strings.Join(items, "    ")
}
func detectRunningAgents() agentFlags {
	flags, _ := scanRunningAgents()
	return flags
}

func scanRunningAgents() (agentFlags, bool) {
	flags := agentFlags{desktop: make(map[string]bool)}
	snap, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return flags, false
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for e = windows.Process32First(snap, &p); e == nil; e = windows.Process32Next(snap, &p) {
		name := strings.ToLower(windows.UTF16ToString(p.ExeFile[:]))
		switch name {
		case "deepseek harness.exe", "dsh.exe", "dsh":
			flags.dsh = true
		case "chatgpt.exe", "codex.exe", "codex", "codex-code-mode-host.exe":
			flags.codex = true
		case "antigravity.exe":
			flags.antigravity = true
		case "claude.exe", "claude":
			flags.claude = true
		default:
			if source := desktopProcess(name); source != "" {
				flags.desktop[source] = true
			}
		}
	}
	return flags, e == windows.ERROR_NO_MORE_FILES
}

// A missing process must be absent from two complete scans before we discard
// its transcript and quota poller. Starting a new agent is immediate.
func (f agentFlags) includingPrevious(prev agentFlags) agentFlags {
	out := agentFlags{codex: f.codex || prev.codex, claude: f.claude || prev.claude,
		dsh: f.dsh || prev.dsh, antigravity: f.antigravity || prev.antigravity,
		desktop: make(map[string]bool)}
	for _, d := range desktopAgents {
		out.desktop[d.id] = f.desktop[d.id] || prev.desktop[d.id]
	}
	return out
}

func readJSON(path string, limit int64, target any) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, limit)).Decode(target) == nil
}

// Writers can briefly truncate or replace a status file. Cache only the
// decoded override (never the merged session or hook state).
type statusCache map[string]cachedStatus

type cachedStatus struct {
	h      harness
	readAt time.Time
}

func (cache statusCache) read(paths []string, source string, now time.Time) *harness {
	for _, path := range paths {
		var h harness
		if !readJSON(path, 128<<10, &h) {
			continue
		}
		if h.Source == "" {
			h.Source = source
		}
		if h.Running != nil && !*h.Running {
			delete(cache, source)
			return nil
		}
		if h.UpdatedAtMs == 0 {
			if i, e := os.Stat(path); e == nil {
				h.UpdatedAtMs = i.ModTime().UnixMilli()
			}
		}
		if now.UnixMilli()-h.UpdatedAtMs > 120000 {
			delete(cache, source)
			return nil
		}
		h.quotaWindows = h.validAt(now)
		cache[source] = cachedStatus{h, now}
		return &h
	}
	if prev, ok := cache[source]; ok && now.Sub(prev.readAt) < 2*time.Second && now.UnixMilli()-prev.h.UpdatedAtMs <= 120000 {
		h := prev.h
		h.quotaWindows = h.validAt(now)
		return &h
	}
	delete(cache, source)
	return nil
}

var dshLedgerRe = regexp.MustCompile(`"id":"(session-[0-9a-fA-F\-]+)","input":(\d+),"output":(\d+),"cacheRead":(\d+),"cacheWrite":(\d+),"reasoning":(\d+),"calls":(\d+),"cost":([0-9.eE\+\-]+),"apiCost":([0-9.eE\+\-]+)`)

type dshLedgerCache struct {
	mtime time.Time
	size  int64
	costs map[string]float64
}

func (lc *dshLedgerCache) lookup(home, sessionID string) (float64, bool) {
	if home == "" || sessionID == "" {
		return 0, false
	}
	path := filepath.Join(home, "storages", "cost-meter", "ledger.json")
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	if !info.ModTime().Equal(lc.mtime) || info.Size() != lc.size {
		lc.mtime = info.ModTime()
		lc.size = info.Size()
		lc.costs = make(map[string]float64)
		// Stream-bounded read (ledger.json can include large pricing tables).
		if info.Size() <= 16<<20 {
			if raw, err := os.ReadFile(path); err == nil {
				for _, m := range dshLedgerRe.FindAllSubmatch(raw, -1) {
					if cost, err := strconv.ParseFloat(string(m[8]), 64); err == nil && cost >= 0 {
						lc.costs[string(m[1])] = cost
					}
				}
			}
		}
	}
	v, ok := lc.costs[sessionID]
	return v, ok
}

type sessionTail struct {
	path   string
	size   int64
	mtime  time.Time
	seq    int64
	home   string
	ledger dshLedgerCache
	state  harness
}

func (s *sessionTail) attach(home string) {
	s.home = home
	paths, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "session-*", "session.v4.jsonl.zstd"))
	var latest string
	var newest time.Time
	for _, path := range paths {
		if info, e := os.Stat(path); e == nil && info.ModTime().After(newest) {
			latest = path
			newest = info.ModTime()
		}
	}
	if latest == s.path {
		// Still refresh ledger cost if updated.
		if s.state.SessionID != "" {
			if cost, ok := s.ledger.lookup(home, "session-"+s.state.SessionID); ok {
				c := cost
				s.state.SessionCost = &c
				s.state.Currency = "CNY"
			}
		}
		return
	}
	lc := s.ledger
	*s = sessionTail{path: latest, home: home, ledger: lc}
	if latest == "" {
		return
	}
	id := strings.TrimPrefix(filepath.Base(filepath.Dir(latest)), "session-")
	s.state.Source = sourceDsh
	s.state.SessionID = id
	s.state.Currency = "CNY"
	var cache struct {
		Record struct {
			Rows struct {
				Title struct {
					Val any `json:"val"`
				} `json:"title"`
				WorkingDirectory struct {
					Val string `json:"val"`
				} `json:"workingDirectory"`
				TokenUsage struct {
					Seq int64
					Val struct {
						Totals struct{ UncachedInputTokens, OutputTokens, CacheReadTokens int64 }
					}
				}
				ModelSelection struct {
					Val struct{ LastUsed struct{ Model string } }
				}
				SessionStats struct {
					Val struct {
						Turns  int64 `json:"turns"`
						Steps  int64 `json:"steps"`
						LLMMs  int64 `json:"llmMs"`
						ToolMs int64 `json:"toolMs"`
						TTFTMs int64 `json:"ttftMs"`
					} `json:"val"`
				} `json:"sessionStats"`
				Permissions struct {
					Val struct {
						Preset   string `json:"preset"`
						Approval string `json:"approval"`
					} `json:"val"`
				} `json:"permissions"`
				Todos struct {
					Val []struct {
						Status string `json:"status"`
					} `json:"val"`
				} `json:"todos"`
				UserQuestions struct {
					Val struct {
						Questions []any `json:"questions"`
					} `json:"val"`
				} `json:"userQuestions"`
			}
		}
	}
	if readJSON(filepath.Join(home, "storages", "session_projcache", "sessions", "session-"+id+".json"), 16<<20, &cache) ||
		readJSON(filepath.Join(home, "storages", "session_projcache", "sessions", id+".json"), 16<<20, &cache) {
		rows := cache.Record.Rows
		u := rows.TokenUsage.Val.Totals
		s.seq = rows.TokenUsage.Seq
		s.state.InputTokens = u.UncachedInputTokens
		s.state.OutputTokens = u.OutputTokens
		s.state.CacheReadTokens = u.CacheReadTokens
		s.state.Model = rows.ModelSelection.Val.LastUsed.Model
		if titleStr, ok := rows.Title.Val.(string); ok && titleStr != "" {
			s.state.SessionTitle = sanitizeSummary(titleStr, 48)
		}
		if rows.WorkingDirectory.Val != "" {
			s.state.Cwd = rows.WorkingDirectory.Val
		}
		st := rows.SessionStats.Val
		s.state.Turns = st.Turns
		s.state.Steps = st.Steps
		s.state.DurationMs = st.LLMMs + st.ToolMs
		s.state.ApiDurationMs = st.LLMMs
		if st.Steps > 0 && st.TTFTMs > 0 {
			s.state.TTFTMs = st.TTFTMs / st.Steps
		}
		if rows.Permissions.Val.Approval != "" {
			s.state.PermissionMode = rows.Permissions.Val.Approval
		} else if rows.Permissions.Val.Preset != "" {
			s.state.PermissionMode = rows.Permissions.Val.Preset
		}
		if len(rows.Todos.Val) > 0 {
			s.state.TodoTotal = len(rows.Todos.Val)
			for _, td := range rows.Todos.Val {
				if td.Status == "completed" || td.Status == "done" {
					s.state.TodoDone++
				}
			}
		}
		if len(rows.UserQuestions.Val.Questions) > 0 {
			s.state.WaitingCount = max(s.state.WaitingCount, len(rows.UserQuestions.Val.Questions))
		}
	}
	if cost, ok := s.ledger.lookup(home, "session-"+id); ok {
		c := cost
		s.state.SessionCost = &c
		s.state.Currency = "CNY"
	}
}
func (s *sessionTail) event(line []byte) {
	var ev struct {
		Type string
		Seq  int64
		Time float64
		Data struct {
			Name    string
			Usage   struct{ InputTokens, OutputTokens, CacheReadTokens int64 }
			Message struct {
				Source struct{ Model, Provider string }
			}
		}
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	h := &s.state
	switch ev.Type {
	case "assistant/message":
		if ev.Seq > s.seq {
			u := ev.Data.Usage
			h.InputTokens += u.InputTokens
			h.OutputTokens += u.OutputTokens
			h.CacheReadTokens += u.CacheReadTokens
			s.seq = ev.Seq
		}
		if ctx := ev.Data.Usage.InputTokens + ev.Data.Usage.CacheReadTokens; ctx > 0 {
			h.ContextUsed = ctx
		}
		if m := ev.Data.Message.Source; m.Model != "" {
			h.Model = m.Model
			h.Provider = m.Provider
		}
		h.Stage = "thinking"
	case "tool/call":
		h.Stage = "tool"
		h.Tool = ev.Data.Name
	case "approval/asked":
		h.Stage = "waiting"
	case "turn/end":
		h.Stage = "done"
	case "tool/result", "turn/start", "user/message", "step/start", "step/end", "request/header":
		h.Stage = "thinking"
	default:
		return
	}
	h.UpdatedAtMs = int64(ev.Time)
	if h.UpdatedAtMs <= 0 {
		h.UpdatedAtMs = s.mtime.UnixMilli()
	}
}

// A session appends independent zstd frames. Keep a partial last frame for
// the next poll. Only metadata fields are decoded into the view model.
func (s *sessionTail) pump(dec *zstd.Decoder) {
	f, e := os.Open(s.path)
	if e != nil {
		return
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || st.Size() == s.size {
		return
	}
	if st.Size() < s.size {
		*s = sessionTail{}
		return
	}
	s.mtime = st.ModTime()
	start := max(s.size, st.Size()-(2<<20))
	b := make([]byte, st.Size()-start)
	if _, e = f.ReadAt(b, start); e != nil {
		return
	}
	magic := []byte{0x28, 0xb5, 0x2f, 0xfd}
	i := bytes.Index(b, magic)
	for i >= 0 && i < len(b) {
		j := bytes.Index(b[i+4:], magic)
		if j < 0 {
			j = len(b)
		} else {
			j += i + 4
		}
		raw, err := dec.DecodeAll(b[i:j], nil)
		if err != nil && j == len(b) {
			break
		}
		if err == nil {
			for _, line := range bytes.Split(raw, []byte{'\n'}) {
				s.event(line)
			}
		}
		s.size = start + int64(j)
		i = j
	}
}
func (s *sessionTail) snapshot(now time.Time) harness {
	h := s.state
	age := now.UnixMilli() - h.UpdatedAtMs
	if h.Stage == "done" && age > 120000 || age > 300000 {
		h.Stage = "idle"
	}
	if h.Stage != "tool" {
		h.Tool = ""
	}
	return h
}
func mergeStatus(override *harness, base harness) *harness {
	if override == nil {
		b := base
		return &b
	}
	if override.Stage == "" {
		override.Stage, override.StageLabel = base.Stage, base.StageLabel
	}
	if override.Source == "" {
		override.Source = base.Source
	}
	if override.Model == "" {
		override.Model = base.Model
	}
	if override.Provider == "" {
		override.Provider = base.Provider
	}
	if override.tokens() == 0 {
		override.InputTokens = base.InputTokens
		override.OutputTokens = base.OutputTokens
		override.CacheReadTokens = base.CacheReadTokens
	}
	if override.SessionCost == nil && base.SessionCost != nil {
		c := *base.SessionCost
		override.SessionCost = &c
		if override.Currency == "" {
			override.Currency = base.Currency
		}
	}
	if override.ContextUsed == 0 && base.ContextUsed > 0 {
		override.ContextUsed = base.ContextUsed
	}
	if override.ContextWindow == 0 && base.ContextWindow > 0 {
		override.ContextWindow = base.ContextWindow
	}
	// Explicit status files override only the windows they actually provide.
	if override.ContextUsed == 0 && override.ContextWindow == 0 {
		override.contextPercent = base.contextPercent
	}
	override.periodUsage = base.periodUsage
	base.overlay(override.quotaWindows)
	override.quotaWindows = base.quotaWindows
	override.quotaGroup, override.otherGroup, override.otherQuota = base.quotaGroup, base.otherGroup, base.otherQuota
	if override.PlanType == "" {
		override.PlanType = base.PlanType
	}
	if override.SessionID == "" {
		override.SessionID = base.SessionID
	}
	if override.SessionTitle == "" {
		override.SessionTitle = base.SessionTitle
	}
	if override.Cwd == "" {
		override.Cwd = base.Cwd
	}
	if override.GitBranch == "" {
		override.GitBranch = base.GitBranch
	}
	if override.ReasoningEffort == "" {
		override.ReasoningEffort = base.ReasoningEffort
	}
	if override.PermissionMode == "" {
		override.PermissionMode = base.PermissionMode
	}
	if override.DurationMs == 0 {
		override.DurationMs = base.DurationMs
	}
	if override.TTFTMs == 0 {
		override.TTFTMs = base.TTFTMs
	}
	if override.LinesAdded == 0 && override.LinesRemoved == 0 {
		override.LinesAdded, override.LinesRemoved = base.LinesAdded, base.LinesRemoved
	}
	if override.TodoTotal == 0 {
		override.TodoDone, override.TodoTotal = base.TodoDone, base.TodoTotal
	}
	if override.SubagentCount == 0 {
		override.SubagentCount = base.SubagentCount
	}
	if override.BackgroundTasks == 0 {
		override.BackgroundTasks = base.BackgroundTasks
	}
	if override.CompactCount == 0 {
		override.CompactCount = base.CompactCount
	}
	if override.PendingSummary == "" {
		override.PendingSummary = base.PendingSummary
	}
	if override.LastError == "" {
		override.LastError = base.LastError
	}
	if len(override.Sessions) == 0 {
		override.Sessions = base.Sessions
		override.ActiveCount = base.ActiveCount
		override.WaitingCount = base.WaitingCount
		override.ErrorCount = base.ErrorCount
	}
	return override
}

func (a *app) monitorHarness() {
	if a.stopHarness != nil {
		a.stopHarness()
		a.stopHarness = nil
	}
	cfg := a.cfg
	desktops := enabledDesktops(&cfg)
	if !cfg.DshEnabled && !cfg.CodexEnabled && !cfg.AntigravityEnabled && !cfg.ClaudeEnabled && len(desktops) == 0 {
		a.dsh = nil
		a.sources = nil
		a.openSource = ""
		a.agentRects = nil
		a.setExpanded(a.expanded, "")
		a.visibility()
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stopHarness = stop
	if a.alerts == nil {
		a.alerts = newAlertEngine()
	}
	if a.stats == nil {
		a.stats = newStatsTracker()
	}
	if a.preferredSessions == nil {
		a.preferredSessions = make(map[string]string)
	}
	go func() {
		userProfile := os.Getenv("USERPROFILE")
		dshHome := filepath.Join(userProfile, ".dsh")
		codexHome := os.Getenv("CODEX_HOME")
		if codexHome == "" {
			codexHome = filepath.Join(userProfile, ".codex")
		}
		codexDir := filepath.Join(codexHome, "sessions")
		codexAuth := filepath.Join(codexHome, "auth.json")
		agyHome := filepath.Join(userProfile, ".gemini", "antigravity")
		agyBrainDirs := []string{
			filepath.Join(agyHome, "brain"),
			filepath.Join(userProfile, ".gemini", "antigravity-cli", "brain"),
		}
		agyDaemonDir := filepath.Join(agyHome, "daemon")
		claudeHome := os.Getenv("CLAUDE_CONFIG_DIR")
		if claudeHome == "" {
			claudeHome = filepath.Join(userProfile, ".claude")
		}
		claudeDir := filepath.Join(claudeHome, "projects")
		claudeCred := filepath.Join(claudeHome, ".credentials.json")

		var dec *zstd.Decoder
		if cfg.DshEnabled {
			if d, e := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(32<<20)); e == nil {
				dec = d
				defer dec.Close()
			}
		}

		var dshSession sessionTail
		codexPool := make(map[string]*codexTail)
		agyPool := make(map[string]*antigravityTail)
		claudePool := make(map[string]*claudeTail)
		var cldMtime time.Time
		var cldHasFile bool
		var cdxQuota, agyQuota, cldQuota quotaPoller

		var scan time.Time
		var flags, previousScan agentFlags
		var codexFiles, agyFiles, claudeFiles sessionScan
		statuses := make(statusCache)
		for ctx.Err() == nil {
			now := time.Now()
			// Drain manual quota refresh requests immediately.
			for drained := false; !drained && a.quotaRefresh != nil; {
				select {
				case src := <-a.quotaRefresh:
					switch src {
					case sourceCodex:
						cdxQuota.forceNext(now)
					case sourceAntigravity:
						agyQuota.forceNext(now)
					case sourceClaude:
						cldQuota.forceNext(now)
					case sourceGrok:
						for _, d := range desktops {
							if d.id == sourceGrok {
								d.quota.forceNext(now)
							}
						}
					}
				default:
					drained = true
				}
			}

			a.prefMu.Lock()
			pref := make(map[string]string, len(a.preferredSessions))
			for k, v := range a.preferredSessions {
				pref[k] = v
			}
			a.prefMu.Unlock()

			if now.Sub(scan) >= 2*time.Second {
				scan = now
				if current, ok := scanRunningAgents(); ok {
					flags = current.includingPrevious(previousScan)
					previousScan = current
				}
				for _, d := range desktops {
					d.preferredID = pref[d.id]
					d.scan(userProfile, os.Getenv("APPDATA"), flags.desktop[d.id], now)
				}
				if cfg.DshEnabled && flags.dsh {
					dshSession.attach(dshHome)
				} else {
					dshSession = sessionTail{ledger: dshSession.ledger}
				}
				if cfg.CodexEnabled && flags.codex {
					cands := codexFiles.observe(recentCodexSessions(codexDir, 5, 24*time.Hour))
					keep := make(map[string]bool, len(cands))
					for _, cand := range cands {
						keep[cand.path] = true
						ct, ok := codexPool[cand.path]
						if !ok {
							ct = &codexTail{state: harness{Source: sourceCodex, Stage: "idle"}}
							ct.tail.reset(cand.path, 4<<20)
							ct.peekHead(cand.path)
							codexPool[cand.path] = ct
						}
					}
					for k := range codexPool {
						if !keep[k] {
							delete(codexPool, k)
						}
					}
				} else {
					codexFiles = nil
					clear(codexPool)
					cdxQuota = quotaPoller{}
				}
				if cfg.AntigravityEnabled && flags.antigravity {
					cands := agyFiles.observe(recentAntigravitySessions(agyBrainDirs, 5))
					keep := make(map[string]bool, len(cands))
					for _, cand := range cands {
						keep[cand.path] = true
						gt, ok := agyPool[cand.path]
						if !ok {
							gt = &antigravityTail{}
							gt.attachPath(cand.path)
							agyPool[cand.path] = gt
						}
					}
					for k := range agyPool {
						if !keep[k] {
							delete(agyPool, k)
						}
					}
				} else {
					agyFiles = nil
					clear(agyPool)
					agyQuota = quotaPoller{}
				}
				if cfg.ClaudeEnabled {
					cands := claudeFiles.observe(recentProjectSessions(claudeDir, 5))
					cldHasFile = len(cands) > 0
					if cldHasFile {
						cldMtime = cands[0].mtime
					}
					if !flags.claude && !(cldHasFile && now.Sub(cldMtime) <= 120*time.Second) {
						claudeFiles = nil
						clear(claudePool)
						cldQuota = quotaPoller{}
					} else {
						keep := make(map[string]bool, len(cands))
						for _, cand := range cands {
							keep[cand.path] = true
							ct, ok := claudePool[cand.path]
							if !ok {
								ct = &claudeTail{}
								ct.attachPath(cand.path)
								claudePool[cand.path] = ct
							}
						}
						for k := range claudePool {
							if !keep[k] {
								delete(claudePool, k)
							}
						}
					}
				} else {
					clear(claudePool)
					cldHasFile = false
				}
			}

			var sources []*harness

			if cfg.DshEnabled {
				ov := statuses.read([]string{filepath.Join(root, "dsh-status.json"), filepath.Join(dshHome, "winisland-status.json")}, sourceDsh, now)
				if flags.dsh && dec != nil {
					if dshSession.path != "" {
						dshSession.pump(dec)
					}
					base := dshSession.snapshot(now)
					base.Source = sourceDsh
					sources = append(sources, mergeStatus(ov, base))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			if cfg.CodexEnabled {
				ov := statuses.read([]string{filepath.Join(root, "codex-status.json")}, sourceCodex, now)
				if flags.codex {
					q := cdxQuota.refresh(ctx, now, codexAuth, 30*time.Second, fetchCodexQuota)
					var snaps []harness
					var newestQuota *codexTail
					for _, ct := range codexPool {
						if ct.tail.pump(ct.event) || ct.state.SessionTitle == "" {
							ct.enrichFromSQLite(codexHome)
						}
						snaps = append(snaps, ct.withQuota(now, q, cdxQuota.modified))
						if newestQuota == nil || ct.quotaAt.After(newestQuota.quotaAt) ||
							(ct.quotaAt.Equal(newestQuota.quotaAt) && ct.tail.path < newestQuota.tail.path) {
							newestQuota = ct
						}
					}
					var base harness
					if len(snaps) > 0 {
						base = selectPrimaryHarness(snaps, pref[sourceCodex], now)
						base.Sessions, base.ActiveCount, base.WaitingCount, base.ErrorCount = summarizeSessions(snaps, 5*time.Minute, now)
						if newestQuota != nil {
							nq := newestQuota.withQuota(now, q, cdxQuota.modified)
							if nq.hasQuota() {
								base.quotaWindows = nq.quotaWindows
								base.PlanType = nq.PlanType
							}
						}
					} else {
						base = (&codexTail{state: harness{Source: sourceCodex, Stage: "idle"}}).withQuota(now, q, cdxQuota.modified)
					}
					sources = append(sources, mergeStatus(ov, base))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			if cfg.AntigravityEnabled {
				ov := statuses.read([]string{filepath.Join(root, "antigravity-status.json")}, sourceAntigravity, now)
				if flags.antigravity {
					q := agyQuota.refresh(ctx, now, agyDaemonDir, time.Minute, fetchAntigravityQuota)
					var snaps []harness
					for _, gt := range agyPool {
						gt.pump()
						snaps = append(snaps, gt.snapshot(now))
					}
					var base harness
					if len(snaps) > 0 {
						base = selectPrimaryHarness(snaps, pref[sourceAntigravity], now)
						base.Sessions, base.ActiveCount, base.WaitingCount, base.ErrorCount = summarizeSessions(snaps, 5*time.Minute, now)
					} else {
						base = harness{Source: sourceAntigravity, Provider: "google", Stage: "idle"}
					}
					if ov != nil && ov.Model != "" {
						base.Model = ov.Model
					}
					base.applyAntigravityQuota(q)
					sources = append(sources, mergeStatus(ov, base))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			if cfg.ClaudeEnabled {
				ov := statuses.read([]string{filepath.Join(root, "claude-status.json")}, sourceClaude, now)
				claudeActive := flags.claude || (cldHasFile && now.Sub(cldMtime) <= 120*time.Second)
				if claudeActive {
					q := cldQuota.refresh(ctx, now, claudeCred, 5*time.Minute, fetchClaudeQuota)
					var snaps []harness
					for _, ct := range claudePool {
						ct.pump()
						snaps = append(snaps, ct.snapshot(now))
					}
					var base harness
					if len(snaps) > 0 {
						base = selectPrimaryHarness(snaps, pref[sourceClaude], now)
						base.Sessions, base.ActiveCount, base.WaitingCount, base.ErrorCount = summarizeSessions(snaps, 5*time.Minute, now)
					} else {
						base = harness{Source: sourceClaude, Provider: "anthropic", Currency: "USD", Stage: "idle"}
					}
					base.quotaWindows = q.quotaWindows
					sources = append(sources, mergeStatus(ov, base))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			for _, d := range desktops {
				ov := statuses.read([]string{filepath.Join(root, d.id+"-status.json")}, d.id, now)
				if flags.desktop[d.id] {
					sources = append(sources, mergeStatus(ov, d.snapshot(ctx, now)))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			// Overlay live Hook events & active approval requests.
			if a.bridge != nil {
				for _, h := range sources {
					a.bridge.applyLive(h, now)
				}
			}

			a.stats.observe(sources, now)
			var alert *alertAction
			if cfg.AutoExpandAlerts || cfg.AutoExpandOnDone || cfg.NotifyToast || cfg.NotifySound {
				alert = a.alerts.evaluate(sources, cfg, now)
			}

			a.win.Update(func() {
				if ctx.Err() != nil {
					return
				}
				ordered := sortSources(sources)
				a.sources = ordered
				if a.openSource != "" && a.findSource(a.openSource) == nil {
					a.setExpanded(a.expanded, "")
				}
				a.dsh = pickActive(ordered, a.openSource)
				a.dshOpen = a.openSource != ""
				// Auto-expand on alert transitions (never steal focus!).
				if alert != nil && !a.expanded {
					shouldExpand := cfg.AutoExpandAlerts
					if alert.kind == "done" {
						shouldExpand = cfg.AutoExpandOnDone
					}
					if shouldExpand && (a.bridge == nil || a.bridge.firstPending() == nil) {
						a.setExpanded(false, alert.source)
						a.alerts.markAutoOpen(alert.source, alert.duration, now)
					}
					if cfg.NotifyToast || cfg.NotifySound {
						targetSrc := alert.source
						fireSystemAlert(alert, cfg, func() {
							a.win.Update(func() {
								a.setExpanded(false, targetSrc)
							})
						})
					}
				} else if a.openSource != "" && a.alerts.shouldAutoClose(a.openSource, now) && (a.bridge == nil || a.bridge.pendingFor(a.openSource) == nil) {
					a.alerts.clearAutoOpen()
					a.setExpanded(false, "")
				}
				a.visibility()
			})
			wait := 2 * time.Second
			if len(sources) > 0 {
				wait = 550 * time.Millisecond
			}
			select {
			case <-ctx.Done():
				return
			case <-a.wakeMonitor:
			case <-time.After(wait):
			}
		}
	}()
}
func (a *app) islandSurfaceColor(cfg config) ui.Color {
	op := float32(cfg.PillOpacity)
	if op <= 0 {
		op = 1.0
	}
	op = clamp32(op, 0.55, 1.0)
	if a.isLightTheme(cfg) {
		if cfg.TaskbarBgMatch {
			return ui.Hex("#f6f7f9").Alpha(min(op, 0.88))
		}
		return ui.Hex("#fbfbfc").Alpha(op)
	}
	if a.isTaskbarModeNow(cfg) && cfg.TaskbarBgMatch {
		return ui.Hex("#16161a").Alpha(min(op, 0.88))
	}
	return black.Alpha(op)
}

func (a *app) drawAgentPillContent(p *ui.Painter, h *harness, ico *ui.Bitmap, r ui.Rect, cfg config, mode string, alpha, naturalW float32, needPulse bool, pulse float32) {
	th := a.islandTheme(cfg)
	cy := r.Y + r.H/2
	dot := stageColorFor(h.Stage, th)
	spec := effectivePillSpec(mode, cfg, h)
	primary, secondary := h.specMetrics(spec)
	showIcon := ico != nil && spec.Icon && alpha > 0.2
	showDot := spec.Dot
	showGraph := spec.QuotaGraph && h.quotaSlot()
	gw := quotaWidgetWidth(cfg, h)
	if showGraph && cfg.QuotaStyle == quotaStyles[1] {
		gw = max(compactBarWidth, gw-max(0, naturalW-r.W))
	}

	// Respect narrow custom layouts (for example, status without an icon).
	// Only use the icon fallback when the selected content cannot fit.
	minGraphW := pillPadX*2 + gw
	if showIcon {
		minGraphW += pillIconSize + pillRingGap
	}
	if showDot {
		minGraphW += pillDotSize + pillDotGap
	}
	if r.W < minGraphW-1 {
		showGraph = false
	}
	if r.W <= 50 && showIcon && !showGraph && (primary != "" || secondary != "") {
		primary, secondary, showDot = "", "", false
	}
	iconOnly := primary == "" && secondary == "" && !showDot && !showGraph
	px := r.X + pillPadX
	if iconOnly {
		if ico != nil && alpha > 0.2 {
			p.Image(ico, rect(r.X+(r.W-pillIconSize)/2, cy-pillIconSize/2, pillIconSize, pillIconSize), ui.Contain)
		}
		if needPulse {
			p.Fill(rect(r.X+r.W-12, r.Y+5, 6, 6), dot.Alpha((0.65+0.35*pulse)*alpha), 3)
		}
		return
	}
	if showIcon {
		p.Image(ico, rect(px, cy-pillIconSize/2, pillIconSize, pillIconSize), ui.Contain)
		px += pillIconSize + pillIconGap
	}
	if showDot {
		if needPulse {
			p.Fill(rect(px-2.5, cy-pillDotSize/2-2.5, pillDotSize+5, pillDotSize+5), dot.Alpha(0.28*pulse*alpha), (pillDotSize+5)/2)
		}
		p.Fill(rect(px, cy-pillDotSize/2, pillDotSize, pillDotSize), dot.Alpha(alpha), pillDotSize/2)
		px += pillDotSize + pillDotGap
	}
	rightX := r.X + r.W - pillPadX
	if showGraph {
		usedW := drawQuotaGraphicThemed(p, rightX, cy, gw, cfg, h, alpha, th)
		rightX -= usedW + pillRingGap
	}
	if secondary != "" {
		sc := th.textSub.Alpha(alpha)
		if strings.Contains(secondary, "!") {
			sc = th.warn.Alpha(alpha)
		}
		tw := measure(p, secondary, 10.5)
		if rightX-tw >= px-1 && (primary == "" || rightX-tw >= px+pillSecGap+measure(p, primary, 11.5)-1) {
			p.Text(rightX-tw, cy-7, secondary, 10.5, sc)
			rightX -= tw + pillSecGap
		}
	}
	if primary != "" && rightX > px+4 {
		tc := th.text.Alpha(alpha)
		if spec.Stage {
			tc = dot.Alpha(alpha)
		} else if spec.QuotaText && !spec.Context {
			used := h.mostUsed()
			if used == nil && h.periodUsage != nil {
				used = &h.periodUsage.used
			}
			tc = quotaColorFor(used, th.text, th).Alpha(alpha)
		}
		p.Clip(rect(px, r.Y, max(0, rightX-px), r.H), 0, func() {
			p.Text(px, cy-8, primary, 11.5, tc)
		})
	}
}

func (a *app) drawStackedCard(p *ui.Painter, h *harness, ico *ui.Bitmap, r ui.Rect, radius float32, depth int, isFront, anyAlert bool, alertColor ui.Color, overflow int, pulse float32, cfg config) {
	if h == nil || r.W <= 1 || r.H <= 1 {
		return
	}
	th := a.islandTheme(cfg)
	rad := min(r.H/2, radius)
	sc := float32(max(0.84, 1.0-0.05*float32(depth)))
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	bg := a.islandSurfaceColor(cfg)
	if depth > 0 {
		bg = bg.MixOklab(th.stackBgMix, min(0.45, float32(depth)*0.16))
	}
	shadowAlpha := float32(0.36)
	if th.light {
		shadowAlpha = 0.14
	}
	borderCol := th.tint.Alpha(0.16)
	if th.light {
		borderCol = th.border
	}
	p.Transform(ui.Scaling(sc, sc), cx, cy, func() {
		if depth < 3 {
			p.Shadow(r, rad, -1, 1, 6, 0, ui.RGBA(0, 0, 0, shadowAlpha))
		}
		p.Fill(r, bg, rad)
		if isFront && anyAlert {
			borderCol = alertColor.Alpha(0.55 + 0.35*pulse)
		}
		p.Stroke(r, borderCol, rad, 1.4)
		iconSz := min(r.W, r.H) * 0.50
		if ico != nil {
			p.Image(ico, rect(cx-iconSz/2, cy-iconSz/2, iconSz, iconSz), ui.Contain)
		}
		if isFront && anyAlert {
			p.Fill(rect(r.X+r.W-9, r.Y+2, 7, 7), alertColor.Alpha(0.75+0.25*pulse), 3.5)
			p.Stroke(rect(r.X+r.W-9, r.Y+2, 7, 7), th.dotOutline, 3.5, 1)
		}
		if isFront && overflow > 0 {
			badge := fmt.Sprintf("+%d", overflow)
			bw := measure(p, badge, 8.5) + 6
			br := rect(r.X+r.W-bw+4, r.Y+r.H-12, bw, 12)
			p.Fill(br, th.badgeBg, 6)
			p.Stroke(br, th.tint.Alpha(0.18), 6, 0.8)
			p.Text(br.X+3, br.Y+0.8, badge, 8.5, th.text)
		}
	})
}

func (a *app) drawAgent(p *ui.Painter, h *harness, r ui.Rect, radius, morph, naturalW float32, mode string) []agentActionHit {
	if h == nil || r.W <= 1 || r.H <= 1 {
		return nil
	}
	var hits []agentActionHit
	now := time.Now()
	cfg := a.layout()
	th := a.islandTheme(cfg)
	rad := min(r.H/2, radius)
	bg := a.islandSurfaceColor(cfg)
	p.Fill(r, bg, rad)
	if (a.isTaskbarModeNow(cfg) && cfg.TaskbarBgMatch || th.light) && morph < 0.7 {
		p.Stroke(r, th.border, rad, 1)
	}
	var pending *pendingApproval
	if a.bridge != nil {
		pending = a.bridge.pendingFor(h.Source)
	}
	needPulse := (h.Stage == "waiting" || h.Stage == "error" || h.Stage == "retrying" || pending != nil) && (a.alerts == nil || !a.alerts.isDismissed(h) || pending != nil)
	pulse := float32(0.5 + 0.5*math.Sin(float64(now.UnixNano())/1e9*5.2))
	dot := stageColorFor(h.Stage, th)
	if needPulse && morph < 0.7 {
		p.Stroke(r, dot.Alpha(0.28+0.36*pulse), rad, 1.2)
	}

	p.Clip(r, rad, func() {
		ico := a.agentIconThemed(h.Source, th.light)

		// Compact pill layer (fades out as morph increases).
		if morph < 0.7 {
			alpha := max(0, min(1, 1-morph/0.55))
			a.drawAgentPillContent(p, h, ico, r, cfg, mode, alpha, naturalW, needPulse, pulse)
		}

		// Expanded card layer (fades in as morph approaches 1).
		if morph > 0.3 {
			alpha := max(0, min(1, (morph-0.3)/0.5))
			x, y := r.X+14, r.Y+12
			innerW := r.W - 28
			rightEdge := r.X + r.W - 14

			// Subtle top hairline border glow when waiting or error.
			if pending != nil {
				p.Stroke(r, th.warn.Alpha(0.45*alpha), rad, 1.2)
			} else if h.Stage == "error" {
				p.Stroke(r, th.err.Alpha(0.35*alpha), rad, 1)
			} else {
				p.Stroke(r, th.cardBorder.Alpha(alpha), rad, 1)
			}

			// Row 1: icon + status dot + stage + tool/model + source badge
			hx := x
			if ico != nil && alpha > 0.2 {
				p.Image(ico, rect(hx, y+2, 16, 16), ui.Contain)
				hx += 22
			}
			p.Fill(rect(hx, y+5.5, 8.5, 8.5), dot.Alpha(alpha), 4.25)
			hx += 14
			title := h.label()
			p.Text(hx, y-0.5, title, 14.5, th.text.Alpha(alpha))
			tw := measure(p, title, 14.5)

			badgeText := h.sourceLabel()
			if h.PlanType != "" {
				badgeText = fmt.Sprintf("%s · %s", badgeText, strings.ToUpper(h.PlanType[:1])+h.PlanType[1:])
			}
			bw := measure(p, badgeText, 10) + 12
			bx := rightEdge - bw
			badge := rect(bx, y+1, bw, 18)
			p.Fill(badge, th.tint.Alpha(0.08*alpha), 5)
			badgeTextCol := ui.Hex("#d4d4da")
			chipTextCol := ui.Hex("#d0d0d8")
			metaCol := ui.Hex("#9c9ca6")
			modelCol := ui.Hex("#8c8c96")
			rcTextCol := ui.Hex("#a0a0aa")
			ctxCol := ui.Hex("#a8a8b2")
			if th.light {
				badgeTextCol = th.textSub
				chipTextCol = th.text
				metaCol = th.textSub
				modelCol = th.textMuted
				rcTextCol = th.textSub
				ctxCol = th.textSub
			}
			p.Text(badge.X+6, badge.Y+2, badgeText, 10, badgeTextCol.Alpha(alpha))

			chipX := hx + tw + 7
			maxChipW := max(0, bx-7-chipX)
			if h.Tool != "" && maxChipW > 28 {
				toolW := min(maxChipW, min(118, measure(p, h.Tool, 10)+12))
				chip := rect(chipX, y+1, toolW, 18)
				p.Fill(chip, th.tint.Alpha(0.08*alpha), 5)
				p.Clip(chip, 5, func() {
					p.Text(chip.X+6, chip.Y+2, h.Tool, 10, chipTextCol.Alpha(alpha))
				})
			} else if h.Model != "" && maxChipW > 28 {
				p.Clip(rect(chipX, y+1, maxChipW, 18), 0, func() {
					p.Text(chipX, y+2.5, h.Model, 10.5, modelCol.Alpha(alpha))
				})
			}
			y += 22

			// Row 2 (optional): project / branch / session title + effort/permission
			if h.hasContextMeta() {
				var meta []string
				if f := shortFolderName(h.Cwd); f != "" {
					meta = append(meta, f)
				}
				if h.GitBranch != "" {
					meta = append(meta, h.GitBranch)
				}
				if h.SessionTitle != "" {
					meta = append(meta, h.SessionTitle)
				}
				rightChip := ""
				if h.ReasoningEffort != "" {
					rightChip = h.ReasoningEffort
				} else if h.PermissionMode != "" && len(h.PermissionMode) <= 14 {
					rightChip = h.PermissionMode
				}
				rcW := float32(0)
				if rightChip != "" {
					rcW = measure(p, rightChip, 9.5) + 10
					rcRect := rect(rightEdge-rcW, y+1, rcW, 15)
					p.Fill(rcRect, th.tint.Alpha(0.065*alpha), 4)
					p.Text(rcRect.X+5, rcRect.Y+1.5, rightChip, 9.5, rcTextCol.Alpha(alpha))
					rcW += 6
				}
				if len(meta) > 0 {
					lineText := strings.Join(meta, " · ")
					p.Clip(rect(x, y, max(0, innerW-rcW), 16), 0, func() {
						p.Text(x, y+1, lineText, 10.5, metaCol.Alpha(alpha))
					})
				}
				y += 19
			}

			// Approval Banner (real-time interactive Hook permission!)
			if pending != nil {
				banner := rect(x, y+2, innerW, 50)
				p.Fill(banner, th.warn.Alpha(0.11*alpha), 9)
				p.Stroke(banner, th.warn.Alpha(0.38*alpha), 9, 1)
				totalDur := pending.Deadline.Sub(pending.CreatedAt)
				rem := pending.Deadline.Sub(now)
				frac := float32(0)
				if totalDur > 0 && rem > 0 {
					frac = clamp32(float32(rem)/float32(totalDur), 0, 1)
				}
				// Countdown progress strip along top edge of banner.
				barRect := rect(banner.X+8, banner.Y+4, (banner.W-16)*frac, 2)
				p.Fill(rect(banner.X+8, banner.Y+4, banner.W-16, 2), th.tint.Alpha(0.08*alpha), 1)
				if barRect.W > 0.5 {
					p.Fill(barRect, th.warn.Alpha(0.9*alpha), 1)
				}
				promptText := pending.Summary
				if promptText == "" {
					promptText = pending.ToolName
				}
				if pending.ToolName != "" && !strings.HasPrefix(strings.ToLower(promptText), strings.ToLower(pending.ToolName)) {
					promptText = pending.ToolName + ": " + promptText
				}
				p.Clip(rect(banner.X+8, banner.Y+8, banner.W-16, 16), 0, func() {
					p.Text(banner.X+8, banner.Y+8, promptText, 10.5, th.text.Alpha(0.94*alpha))
				})

				by := banner.Y + 25
				remText := fmt.Sprintf("%ds", max(0, int(math.Ceil(rem.Seconds()))))
				remCol := ui.Hex("#d9b478")
				allowFg, denyFg, fbFg := ui.Hex("#86f3ca"), ui.Hex("#fca5a5"), ui.Hex("#dcdce4")
				if th.light {
					remCol = th.warn
					allowFg, denyFg, fbFg = th.mint, th.err, th.text
				}
				p.Text(banner.X+8, by+3.5, remText+" 后交回原窗口", 9.5, remCol.Alpha(0.88*alpha))

				// Right-aligned Allow / Deny / Original Window translucent glass pills.
				btnDefs := []struct {
					kind, label             string
					bg, hoverBg, border, fg ui.Color
					hoverBorder             ui.Color
					w                       float32
				}{
					{"allow", "允许", ui.Hex("#34d399").Alpha(0.14), ui.Hex("#34d399").Alpha(0.24), ui.Hex("#34d399").Alpha(0.28), allowFg, ui.Hex("#34d399").Alpha(0.46), 46},
					{"deny", "拒绝", ui.Hex("#f87171").Alpha(0.13), ui.Hex("#f87171").Alpha(0.22), ui.Hex("#f87171").Alpha(0.26), denyFg, ui.Hex("#f87171").Alpha(0.44), 46},
					{"fallback", "原窗口", th.tint.Alpha(0.06), th.tint.Alpha(0.12), th.tint.Alpha(0.09), fbFg, th.tint.Alpha(0.18), 52},
				}
				curRight := banner.X + banner.W - 8
				for idx := len(btnDefs) - 1; idx >= 0; idx-- {
					bd := btnDefs[idx]
					br := rect(curRight-bd.w, by, bd.w, 20)
					hover := a.hoverHit != "" && a.hoverHit == bd.kind+"|"+pending.ID
					fillCol, strokeCol := bd.bg, bd.border
					fgCol := bd.fg
					if hover {
						fillCol, strokeCol = bd.hoverBg, bd.hoverBorder
						fgCol = fgCol.MixOklab(th.tint, 0.20)
					}
					p.Fill(br, fillCol.Alpha(alpha), 10)
					p.Stroke(br, strokeCol.Alpha(alpha), 10, 1)
					lw := measure(p, bd.label, 10)
					p.Text(br.X+(br.W-lw)/2, br.Y+3, bd.label, 10, fgCol.Alpha(alpha))
					hits = append(hits, agentActionHit{kind: bd.kind, source: h.Source, id: pending.ID, rect: br})
					curRight -= bd.w + 5
				}
				y += 56
			} else if h.hasInfoStrip() {
				stripCol := th.warn
				stripTxt := h.PendingSummary
				if h.Stage == "error" || (h.LastError != "" && h.Stage != "waiting") {
					stripCol = th.err
					if h.LastError != "" {
						stripTxt = h.LastError
					} else {
						stripTxt = "运行异常，请检查原窗口"
					}
				} else if h.Stage == "compacting" {
					stripCol = th.compacting
					if stripTxt == "" {
						stripTxt = "正在压缩上下文…"
					}
				}
				strip := rect(x, y+2, innerW, 20)
				p.Fill(strip, stripCol.Alpha(0.12*alpha), 6)
				p.Stroke(strip, stripCol.Alpha(0.28*alpha), 6, 1)
				stripFg := stripCol.MixOklab(white, 0.35)
				if th.light {
					stripFg = stripCol
				}
				p.Clip(rect(strip.X+8, strip.Y+2, strip.W-16, 16), 0, func() {
					p.Text(strip.X+8, strip.Y+2.5, stripTxt, 10, stripFg.Alpha(alpha))
				})
				y += 25
			}

			// Metrics Row: Token usage (+ cache hit %) + optional cost/balance
			y += 3
			metrics := fmt.Sprintf("输入 %s · 输出 %s · 缓存 %s", formatCompactTokens(h.InputTokens), formatCompactTokens(h.OutputTokens), formatCompactTokens(h.CacheReadTokens))
			if pct := h.cacheHitPct(); pct >= 0 {
				metrics += fmt.Sprintf(" (%d%%)", pct)
			}
			if h.desktop() && h.tokens() == 0 {
				metrics = "Token 用量 --"
			}
			p.Text(x, y, metrics, 10.5, th.textSub.Alpha(alpha))
			if money := h.money(); money != "" {
				mw := measure(p, money, 10.5)
				p.Text(rightEdge-mw, y, money, 10.5, th.text.Alpha(0.88*alpha))
			}
			y += 19

			// Stats Chips Row (optional)
			if chips := h.statsChipTexts(); len(chips) > 0 {
				cx := x
				for _, ch := range chips {
					cw := measure(p, ch, 9.5) + 10
					if cx+cw > rightEdge {
						break
					}
					cr := rect(cx, y+1, cw, 16)
					tc := ui.Hex("#b8b8c2")
					if th.light {
						tc = th.textSub
					}
					if strings.HasPrefix(ch, "+") {
						tc = th.mint
					} else if strings.HasPrefix(ch, "待办") {
						tc = th.done
					}
					p.Fill(cr, th.tint.Alpha(0.06*alpha), 4)
					p.Text(cr.X+5, cr.Y+2, ch, 9.5, tc.Alpha(alpha))
					cx += cw + 5
				}
				y += 22
			}

			// Context & Quotas Row (with reset countdown!)
			y += 2
			ctxStr := h.contextLong()
			if ctxStr == "" {
				ctxStr = "上下文 --"
			}
			p.Text(x, y, ctxStr, 10.5, ctxCol.Alpha(alpha))

			if h.Source == sourceGrok && h.Quota5hUsed == nil && h.QuotaWeekUsed != nil {
				info := "周剩余 " + remainingPct(h.QuotaWeekUsed)
				if cd := formatResetCountdown(h.QuotaWeekReset, now); cd != "" {
					info += " (" + cd + ")"
				}
				p.Text(rightEdge-measure(p, info, 10.5), y, info, 10.5, quotaColorFor(h.QuotaWeekUsed, th.textSub, th).Alpha(alpha))
				y += 20
			} else if h.desktop() && !h.hasQuota() {
				info := h.periodLabel()
				if h.periodUsage != nil && h.periodUsage.reset > 0 {
					if cd := formatResetCountdown(h.periodUsage.reset, now); cd != "" {
						info += " (" + cd + ")"
					}
				}
				color := th.textSub
				if h.periodUsage != nil {
					color = quotaColorFor(&h.periodUsage.used, th.textSub, th)
				}
				p.Text(rightEdge-measure(p, info, 10.5), y, info, 10.5, color.Alpha(alpha))
				y += 20
			} else {
				drawQuota := func(label string, w quotaWindows, qy float32) {
					if label != "" {
						p.Text(x, qy, label, 10.5, th.textSub.Alpha(alpha))
					}
					color := ctxCol
					week := "周 " + remainingPct(w.QuotaWeekUsed)
					if w.QuotaWeekUsed != nil && w.QuotaWeekReset > 0 {
						if cd := formatResetCountdown(w.QuotaWeekReset, now); cd != "" {
							week += " (" + cd + ")"
						}
					}
					short := "5h " + remainingPct(w.Quota5hUsed)
					if w.Quota5hUsed != nil && w.Quota5hReset > 0 {
						if cd := formatResetCountdown(w.Quota5hReset, now); cd != "" {
							short += " (" + cd + ")"
						}
					}
					weekX := rightEdge - measure(p, week, 10)
					sep := " · "
					sepX := weekX - measure(p, sep, 10)
					p.Text(weekX, qy, week, 10, quotaColorFor(w.QuotaWeekUsed, color, th).Alpha(alpha))
					p.Text(sepX, qy, sep, 10, color.Alpha(alpha))
					p.Text(sepX-measure(p, short, 10), qy, short, 10, quotaColorFor(w.Quota5hUsed, color, th).Alpha(alpha))
				}
				if h.quotaGroup != "" {
					y += 21
				}
				drawQuota(h.quotaGroup, h.quotaWindows, y)
				if h.otherQuota.hasQuota() {
					y += 21
					drawQuota(h.otherGroup, h.otherQuota, y)
				}
				y += 20
			}

			// Action Dock (unified glass footer with borderless ghost actions)
			showSessions := a.sessionsMenuOpen == h.Source && len(h.Sessions) > 1
			y += 13
			type tbBtn struct{ kind, label string }
			var btns []tbBtn
			btns = append(btns, tbBtn{"focus", "跳转"})
			if h.Cwd != "" {
				btns = append(btns, tbBtn{"folder", "目录"})
			}
			copied := now.Before(a.copiedUntil)
			copyLbl := "复制"
			if copied {
				copyLbl = "已复制"
			}
			btns = append(btns, tbBtn{"copy", copyLbl})
			if supportsQuotaRefresh(h.Source) {
				btns = append(btns, tbBtn{"refresh", "刷额度"})
			}
			if supportsQuickPrompt(h.Source) {
				btns = append(btns, tbBtn{"prompt", "追问"})
			}
			if len(h.Sessions) > 1 {
				btns = append(btns, tbBtn{"sessions", fmt.Sprintf("会话%d", len(h.Sessions))})
			}
			if (h.Stage == "waiting" || h.Stage == "error" || h.Stage == "done") && pending == nil {
				btns = append(btns, tbBtn{"dismiss", "忽略"})
			}

			n := len(btns)
			tbFont := float32(10.5)
			iconSz := float32(10.5)
			iconGap := float32(3.5)
			if n >= 7 {
				tbFont = 10
				iconSz = 9.5
				iconGap = 2.5
			}
			const (
				tbH     = float32(32)
				dockPad = float32(3)
				dockGap = float32(2)
				dockRad = float32(10)
				btnRad  = float32(7.5)
				chevW   = float32(9.5)
			)
			tbY := y
			dockRect := rect(x, tbY, innerW, tbH)
			p.FillGradient(dockRect, ui.LinearGradient{
				Angle: 180,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: th.tint.Alpha(0.044 * alpha), At: 0},
					{Color: th.tint.Alpha(0.024 * alpha), At: 1},
				},
			}, dockRad)
			p.Stroke(dockRect, th.tint.Alpha(0.055*alpha), dockRad, 1)

			textWidths := make([]float32, n)
			contentWidths := make([]float32, n)
			totalContent := float32(0)
			for i, b := range btns {
				tw := measure(p, b.label, tbFont)
				textWidths[i] = tw
				cw := iconSz + iconGap + tw
				if b.kind == "sessions" {
					cw += chevW
				}
				contentWidths[i] = cw
				totalContent += cw
			}
			slotInnerW := innerW - dockPad*2 - dockGap*float32(max(0, n-1))
			extraPerBtn := float32(0)
			showIcons := true
			if n > 0 {
				extraPerBtn = (slotInnerW - totalContent) / float32(n)
				if extraPerBtn < 3 {
					showIcons = false
					totalContent = 0
					for i, b := range btns {
						cw := textWidths[i]
						if b.kind == "sessions" {
							cw += chevW
						}
						contentWidths[i] = cw
						totalContent += cw
					}
					extraPerBtn = max(0, (slotInnerW-totalContent)/float32(n))
				}
			}
			bxCur := dockRect.X + dockPad
			for i, b := range btns {
				bw := contentWidths[i] + extraPerBtn
				br := rect(bxCur, dockRect.Y+dockPad, bw, tbH-dockPad*2)
				hk := b.kind + "|" + h.Source
				isPrimary := b.kind == "focus"
				isDismiss := b.kind == "dismiss"
				isCopied := b.kind == "copy" && copied
				isSessOpen := b.kind == "sessions" && showSessions
				hover := a.hoverHit == hk

				// Surface & foreground colors melted harmoniously into card background.
				var bgTop, bgBot, strokeCol ui.Color
				hasBg, hasStroke := false, false
				tc := ui.Hex("#aeaeba")
				ic := ui.Hex("#9a9aa8")
				if isDismiss {
					tc = ui.Hex("#8c8c98")
					ic = ui.Hex("#80808c")
				}
				if th.light {
					tc = th.textSub
					ic = th.textSub
					if isDismiss {
						tc = th.textMuted
						ic = th.textMuted
					}
				}
				switch {
				case isCopied:
					hasBg, hasStroke = true, true
					bgTop, bgBot = th.mint.Alpha(0.14*alpha), th.mint.Alpha(0.09*alpha)
					strokeCol = th.mint.Alpha(0.20 * alpha)
					tc, ic = th.mint, th.mint
					if !th.light {
						tc = ui.Hex("#a6f3d8")
					}
				case isSessOpen:
					hasBg, hasStroke = true, true
					bgTop, bgBot = th.tint.Alpha(0.125*alpha), th.tint.Alpha(0.085*alpha)
					strokeCol = th.tint.Alpha(0.10 * alpha)
					tc, ic = th.text, th.text
					if !th.light {
						ic = ui.Hex("#e4e4ec")
					}
				case isPrimary && hover:
					hasBg, hasStroke = true, true
					bgTop, bgBot = th.tint.Alpha(0.155*alpha), th.tint.Alpha(0.105*alpha)
					strokeCol = th.tint.Alpha(0.11 * alpha)
					tc, ic = th.text, th.text
				case isPrimary:
					hasBg, hasStroke = true, true
					bgTop, bgBot = th.tint.Alpha(0.088*alpha), th.tint.Alpha(0.056*alpha)
					strokeCol = th.tint.Alpha(0.065 * alpha)
					tc, ic = th.text, th.text
					if !th.light {
						tc, ic = ui.Hex("#ededf3"), ui.Hex("#d4d4de")
					}
				case hover && isDismiss:
					hasBg = true
					bgTop, bgBot = th.tint.Alpha(0.085*alpha), th.tint.Alpha(0.06*alpha)
					tc, ic = th.text, th.text
					if !th.light {
						tc, ic = ui.Hex("#e8e8f0"), ui.Hex("#d8d8e2")
					}
				case hover:
					hasBg = true
					bgTop, bgBot = th.tint.Alpha(0.105*alpha), th.tint.Alpha(0.072*alpha)
					tc, ic = th.text, th.text
					if !th.light {
						ic = ui.Hex("#ececf4")
					}
				}
				if hasBg {
					p.FillGradient(br, ui.LinearGradient{
						Angle: 180,
						Oklab: true,
						Stops: []ui.GradientStop{
							{Color: bgTop, At: 0},
							{Color: bgBot, At: 1},
						},
					}, btnRad)
				}
				if hasStroke {
					p.Stroke(br, strokeCol, btnRad, 1)
				}

				cw := contentWidths[i]
				startX := br.X + (bw-cw)/2
				cyMid := br.Y + br.H/2 - 0.3
				if showIcons {
					iconKind := b.kind
					if isCopied {
						iconKind = "check"
					}
					drawActionIcon(p, iconKind, startX+iconSz/2, cyMid, ic.Alpha(alpha))
					startX += iconSz + iconGap
				}
				textY := br.Y + (br.H-tbFont)/2 - 1.5
				p.Text(startX, textY, b.label, tbFont, tc.Alpha(alpha))
				if b.kind == "sessions" {
					drawChevron(p, startX+textWidths[i]+chevW/2+1.2, cyMid+0.4, showSessions, ic.Alpha(alpha))
				}
				hits = append(hits, agentActionHit{kind: b.kind, source: h.Source, id: h.SessionID, rect: br})
				bxCur += bw + dockGap
			}
			y += tbH + 6

			// Compact status feedback toast (never dropped even when toolbar is full).
			if now.Before(a.toastUntil) && a.toastMsg != "" && !showSessions {
				tw := measure(p, a.toastMsg, 9.5)
				dotSz := float32(4.5)
				tot := dotSz + 4.5 + tw
				tx := x + (innerW-tot)/2
				ty := tbY + tbH + 3
				toastCol := ui.Hex("#b8f3df")
				if th.light {
					toastCol = th.mint
				}
				p.Fill(rect(tx, ty+3.5, dotSz, dotSz), th.mint.Alpha(0.9*alpha), dotSz/2)
				p.Text(tx+dotSz+4.5, ty, a.toastMsg, 9.5, toastCol.Alpha(0.92*alpha))
			}

			// Inline multi-session switcher list (when toggled open)
			if showSessions {
				maxRows := min(4, len(h.Sessions))
				boxH := float32(maxRows)*22 + 6
				listBox := rect(x, y+1, innerW, boxH)
				p.Fill(listBox, th.tint.Alpha(0.035*alpha), dockRad)
				p.Stroke(listBox, th.tint.Alpha(0.055*alpha), dockRad, 1)
				ry := listBox.Y + 3
				for i := 0; i < maxRows; i++ {
					s := h.Sessions[i]
					rowR := rect(listBox.X+3, ry, listBox.W-6, 20)
					hk := "select_session|" + s.ID
					selected := s.ID != "" && s.ID == h.SessionID
					if selected {
						p.Fill(rowR, th.tint.Alpha(0.085*alpha), 7)
					} else if a.hoverHit == hk {
						p.Fill(rowR, th.tint.Alpha(0.06*alpha), 7)
					}
					p.Fill(rect(rowR.X+7, rowR.Y+7, 6, 6), stageColorFor(s.Stage, th).Alpha(alpha), 3)
					rel := formatRelativeTime(s.UpdatedAtMs, now)
					relW := measure(p, rel, 9.5)
					p.Text(rowR.X+rowR.W-7-relW, rowR.Y+3.5, rel, 9.5, th.textSub.Alpha(alpha))
					p.Clip(rect(rowR.X+18, rowR.Y+2, max(0, rowR.W-31-relW), 16), 0, func() {
						p.Text(rowR.X+18, rowR.Y+3, s.Title, 10, th.text.Alpha((0.76+0.22*b2f(selected))*alpha))
					})
					hits = append(hits, agentActionHit{kind: "select_session", source: h.Source, id: s.ID, rect: rowR})
					ry += 22
				}
			}
		}
	})
	return hits
}

func drawActionIcon(p *ui.Painter, kind string, cx, cy float32, c ui.Color) {
	const sw float32 = 1.15
	switch kind {
	case "focus":
		// Crisp external-arrow glyph (diagonal arrow exiting top-right).
		var box ui.Path
		box.MoveTo(cx+0.5, cy-3.6).LineTo(cx-2.4, cy-3.6).QuadTo(cx-3.8, cy-3.6, cx-3.8, cy-2.2).
			LineTo(cx-3.8, cy+2.4).QuadTo(cx-3.8, cy+3.8, cx-2.4, cy+3.8).
			LineTo(cx+2.2, cy+3.8).QuadTo(cx+3.6, cy+3.8, cx+3.6, cy+2.4).LineTo(cx+3.6, cy-0.5)
		box.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&box, sw, c)
		var arr ui.Path
		arr.MoveTo(cx-0.4, cy+0.4).LineTo(cx+3.8, cy-3.8)
		arr.MoveTo(cx+1.2, cy-3.8).LineTo(cx+3.8, cy-3.8).LineTo(cx+3.8, cy-1.2)
		arr.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&arr, sw, c)
	case "folder":
		var f ui.Path
		f.MoveTo(cx-4.2, cy-2.1).QuadTo(cx-4.2, cy-3.4, cx-2.9, cy-3.4).
			LineTo(cx-1.0, cy-3.4).LineTo(cx+0.2, cy-2.1).
			LineTo(cx+2.9, cy-2.1).QuadTo(cx+4.2, cy-2.1, cx+4.2, cy-0.8).
			LineTo(cx+4.2, cy+2.3).QuadTo(cx+4.2, cy+3.6, cx+2.9, cy+3.6).
			LineTo(cx-2.9, cy+3.6).QuadTo(cx-4.2, cy+3.6, cx-4.2, cy+2.3).Close()
		f.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&f, sw, c)
	case "copy":
		var back ui.Path
		back.MoveTo(cx-2.4, cy+1.0).LineTo(cx-2.4, cy-2.6).QuadTo(cx-2.4, cy-3.6, cx-1.4, cy-3.6).
			LineTo(cx+1.8, cy-3.6)
		back.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&back, sw, c.Alpha(0.72))
		p.Stroke(rect(cx-0.9, cy-1.8, 4.7, 5.5), c, 1.3, sw)
	case "check":
		var ck ui.Path
		ck.MoveTo(cx-3.4, cy+0.2).LineTo(cx-1.0, cy+2.7).LineTo(cx+3.6, cy-2.5)
		ck.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&ck, sw+0.2, c)
	case "refresh":
		strokeArc(p, cx, cy, 3.4, -45, 290, sw, c)
		var tip ui.Path
		tip.MoveTo(cx+1.6, cy-4.0).LineTo(cx+2.4, cy-2.3).LineTo(cx+4.1, cy-2.8)
		tip.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&tip, sw, c)
	case "prompt":
		var b ui.Path
		b.MoveTo(cx-2.8, cy-3.5).LineTo(cx+2.8, cy-3.5).QuadTo(cx+4.1, cy-3.5, cx+4.1, cy-2.2).
			LineTo(cx+4.1, cy+1.0).QuadTo(cx+4.1, cy+2.3, cx+2.8, cy+2.3).
			LineTo(cx-0.8, cy+2.3).LineTo(cx-2.8, cy+3.9).LineTo(cx-2.8, cy+2.3).
			QuadTo(cx-4.1, cy+2.3, cx-4.1, cy+1.0).LineTo(cx-4.1, cy-2.2).
			QuadTo(cx-4.1, cy-3.5, cx-2.8, cy-3.5).Close()
		b.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&b, sw, c)
	case "sessions":
		var l ui.Path
		l.MoveTo(cx-4.0, cy-1.8).LineTo(cx, cy-3.9).LineTo(cx+4.0, cy-1.8).LineTo(cx, cy+0.3).Close()
		l.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&l, sw, c)
		var l2 ui.Path
		l2.MoveTo(cx-3.8, cy+1.2).LineTo(cx, cy+3.3).LineTo(cx+3.8, cy+1.2)
		l2.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&l2, sw, c.Alpha(0.78))
	case "dismiss":
		var x ui.Path
		x.MoveTo(cx-2.9, cy-2.9).LineTo(cx+2.9, cy+2.9)
		x.MoveTo(cx+2.9, cy-2.9).LineTo(cx-2.9, cy+2.9)
		x.Cap(ui.RoundCap)
		p.StrokePath(&x, sw, c)
	}
}

func drawChevron(p *ui.Painter, cx, cy float32, up bool, c ui.Color) {
	var ch ui.Path
	if up {
		ch.MoveTo(cx-2.4, cy+1.0).LineTo(cx, cy-1.4).LineTo(cx+2.4, cy+1.0)
	} else {
		ch.MoveTo(cx-2.4, cy-1.2).LineTo(cx, cy+1.2).LineTo(cx+2.4, cy-1.2)
	}
	ch.Cap(ui.RoundCap).Join(ui.RoundJoin)
	p.StrokePath(&ch, 1.15, c)
}

func b2f(b bool) float32 {
	if b {
		return 1
	}
	return 0
}
