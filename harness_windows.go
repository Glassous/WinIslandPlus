package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/windows"
)

//go:embed assets/icons/grok-build.png assets/icons/workbuddy.png assets/icons/trae.png assets/icons/qoder.png
var desktopIcons embed.FS

//go:embed assets/icons/dsh.png
var dshIconPNG []byte

//go:embed assets/icons/codex.png
var codexIconPNG []byte

//go:embed assets/icons/antigravity.png
var antigravityIconPNG []byte

//go:embed assets/icons/claude.png
var claudeIconPNG []byte

func decodeIconBitmap(data []byte) *ui.Bitmap {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return ui.NewBitmap(img)
}

func (a *app) loadAgentIcons() {
	a.agentIcons = map[string]*ui.Bitmap{
		sourceDsh:         decodeIconBitmap(dshIconPNG),
		sourceCodex:       decodeIconBitmap(codexIconPNG),
		sourceAntigravity: decodeIconBitmap(antigravityIconPNG),
		sourceClaude:      decodeIconBitmap(claudeIconPNG),
	}
	for _, agent := range desktopAgents {
		data, _ := desktopIcons.ReadFile("assets/icons/" + agent.icon + ".png")
		a.agentIcons[agent.id] = decodeIconBitmap(data)
	}
}

func (a *app) agentIcon(source string) *ui.Bitmap {
	if a.agentIcons == nil {
		return nil
	}
	return a.agentIcons[source]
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

func quotaColor(v *float64, fallback ui.Color) ui.Color {
	if v == nil {
		return fallback
	}
	if *v >= 90 {
		return ui.Hex("#ff7a7a")
	}
	if *v >= 70 {
		return ui.Hex("#ffbf70")
	}
	return mint
}

func stageColor(stage string) ui.Color {
	switch stage {
	case "waiting":
		return ui.Hex("#ffbf70")
	case "tool":
		return ui.Hex("#a78bfa")
	case "thinking":
		return mint
	case "done":
		return ui.Hex("#7dd3fc")
	default:
		return ui.Hex("#8a8a94")
	}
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

func drawQuotaRing(p *ui.Painter, cx, cy, r float32, h *harness, alpha float32) {
	if h == nil || !h.hasQuotaRing() {
		return
	}
	const strokeW float32 = 2
	track := ui.Hex("#3a3a42").Alpha(alpha)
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
			strokeArc(p, cx, cy, r, halfStartTop, halfSweep*left5h, strokeW, quotaColor(h.Quota5hUsed, mint).Alpha(alpha))
		}

		leftWeek := float32(max(0, min(1, 1-*h.QuotaWeekUsed/100)))
		strokeArc(p, cx, cy, r, halfStartBot, -halfSweep, strokeW, track)
		if leftWeek > 0 {
			strokeArc(p, cx, cy, r, halfStartBot, -halfSweep*leftWeek, strokeW, quotaColor(h.QuotaWeekUsed, mint).Alpha(alpha))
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
		strokeArc(p, cx, cy, r, -90, 360*left, strokeW, quotaColor(used, mint).Alpha(alpha))
	}
}

func (h harness) desktop() bool {
	switch h.Source {
	case sourceGrok, sourceTrae, sourceWorkBuddy, sourceQoder:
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

func (h harness) pillMetrics(mode string) (primary, secondary string) {
	switch mode {
	case agentModes[1]: // 上下文长度
		return h.contextShort(), ""
	case agentModes[2]: // 额度 (5h/周)
		if h.desktop() && !h.hasQuota() {
			if h.Source == sourceGrok && h.periodUsage != nil {
				return h.periodLabel(), ""
			}
			if h.SessionCost != nil {
				return h.money(), ""
			}
			return h.sourceLabel(), ""
		}
		if h.quotaGroup != "" {
			return h.quotaGroup + " " + h.quotaShort(), ""
		}
		return h.quotaShort(), ""
	case agentModes[3], agentModes[4]: // 简化额度, 精简图标
		return "", ""
	default: // 状态与用量
		if h.desktop() && h.tokens() == 0 {
			return h.label(), ""
		}
		return h.label(), formatCompactTokens(h.tokens())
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

func measureAgentPillWidth(mode string, h *harness, hasIcon bool, measureFn func(string, float32) float32) float32 {
	if h == nil {
		return pillPadX*2 + pillIconSize
	}
	if measureFn == nil {
		return agentPillWidth(mode, h)
	}
	primary, secondary := h.pillMetrics(mode)
	showDot := mode == agentModes[0]
	showRing := (mode == agentModes[0] || mode == agentModes[3]) && h.hasQuotaRing()

	if primary == "" && secondary == "" && !showDot && !showRing {
		return pillPadX*2 + pillIconSize
	}

	w := pillPadX
	hasPrev := false
	if hasIcon {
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
		w += measureFn(primary, 11.5)
		hasPrev = true
	}
	if secondary != "" {
		if hasPrev {
			w += pillSecGap
		}
		w += measureFn(secondary, 10.5)
		hasPrev = true
	}
	if showRing {
		if hasPrev {
			w += pillRingGap
		}
		w += pillRingSize
	}
	return float32(math.Ceil(float64(w + pillPadX)))
}

func agentPillWidth(mode string, h *harness) float32 {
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
		if h != nil && h.hasQuotaRing() {
			return pillPadX*2 + pillIconSize + pillRingGap + pillRingSize
		}
		return 48
	case agentModes[4]: // 精简图标
		return 48
	default: // 状态与用量
		return 128
	}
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
	flags := agentFlags{desktop: make(map[string]bool)}
	snap, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return flags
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
	return flags
}
func readJSON(path string, limit int64, target any) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, limit)).Decode(target) == nil
}
func statusFileAt(paths []string, source string, now time.Time) *harness {
	for _, path := range paths {
		var h harness
		if !readJSON(path, 128<<10, &h) {
			continue
		}
		if h.Source == "" {
			h.Source = source
		}
		if h.Running != nil && !*h.Running {
			return nil
		}
		if h.UpdatedAtMs == 0 {
			if i, e := os.Stat(path); e == nil {
				h.UpdatedAtMs = i.ModTime().UnixMilli()
			}
		}
		if now.UnixMilli()-h.UpdatedAtMs > 120000 {
			return nil
		}
		h.quotaWindows = h.validAt(now)
		return &h
	}
	return nil
}

type sessionTail struct {
	path  string
	size  int64
	mtime time.Time
	seq   int64
	state harness
}

func (s *sessionTail) attach(home string) {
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
		return
	}
	*s = sessionTail{path: latest}
	if latest == "" {
		return
	}
	id := strings.TrimPrefix(filepath.Base(filepath.Dir(latest)), "session-")
	var cache struct {
		Record struct {
			Rows struct {
				TokenUsage struct {
					Seq int64
					Val struct {
						Totals struct{ UncachedInputTokens, OutputTokens, CacheReadTokens int64 }
					}
				}
				ModelSelection struct {
					Val struct{ LastUsed struct{ Model string } }
				}
			}
		}
	}
	if readJSON(filepath.Join(home, "storages", "session_projcache", "sessions", id+".json"), 16<<20, &cache) {
		rows := cache.Record.Rows
		u := rows.TokenUsage.Val.Totals
		s.seq = rows.TokenUsage.Seq
		s.state.InputTokens = u.UncachedInputTokens
		s.state.OutputTokens = u.OutputTokens
		s.state.CacheReadTokens = u.CacheReadTokens
		s.state.Model = rows.ModelSelection.Val.LastUsed.Model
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
		a.agentRegions = nil
		a.agentRadii = nil
		a.setExpanded(a.expanded, "")
		a.visibility()
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stopHarness = stop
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
		agyDir := filepath.Join(agyHome, "brain")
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
		var cdxSession codexTail
		var agySession antigravityTail
		var cldSession claudeTail
		var cldMtime time.Time
		var cldHasFile bool
		var cdxQuota, agyQuota, cldQuota quotaPoller

		var scan time.Time
		var flags agentFlags
		for ctx.Err() == nil {
			now := time.Now()
			if now.Sub(scan) >= 2*time.Second {
				scan = now
				flags = detectRunningAgents()
				for _, d := range desktops {
					d.scan(userProfile, os.Getenv("APPDATA"), flags.desktop[d.id], now)
				}
				if cfg.DshEnabled && flags.dsh {
					dshSession.attach(dshHome)
				} else {
					dshSession = sessionTail{}
				}
				if cfg.CodexEnabled && flags.codex {
					cdxSession.attach(codexDir)
				} else {
					cdxSession = codexTail{}
					cdxQuota = quotaPoller{}
				}
				if cfg.AntigravityEnabled && flags.antigravity {
					agySession.attach(agyDir)
				} else {
					agySession = antigravityTail{}
					agyQuota = quotaPoller{}
				}
				if cfg.ClaudeEnabled {
					cldMtime, cldHasFile = cldSession.attach(claudeDir)
					if !flags.claude && !(cldHasFile && now.Sub(cldMtime) <= 120*time.Second) {
						cldSession = claudeTail{}
						cldQuota = quotaPoller{}
					}
				} else {
					cldSession = claudeTail{}
					cldHasFile = false
				}
			}

			var sources []*harness

			if cfg.DshEnabled {
				ov := statusFileAt([]string{filepath.Join(root, "dsh-status.json"), filepath.Join(dshHome, "winisland-status.json")}, sourceDsh, now)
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
				ov := statusFileAt([]string{filepath.Join(root, "codex-status.json")}, sourceCodex, now)
				if flags.codex {
					q := cdxQuota.refresh(ctx, now, codexAuth, 30*time.Second, fetchCodexQuota)
					cdxSession.pump()
					base := cdxSession.withQuota(now, q, cdxQuota.modified)
					sources = append(sources, mergeStatus(ov, base))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			if cfg.AntigravityEnabled {
				ov := statusFileAt([]string{filepath.Join(root, "antigravity-status.json")}, sourceAntigravity, now)
				if flags.antigravity {
					agySession.pump()
					q := agyQuota.refresh(ctx, now, agyDaemonDir, time.Minute, fetchAntigravityQuota)
					base := agySession.snapshot(now)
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
				ov := statusFileAt([]string{filepath.Join(root, "claude-status.json")}, sourceClaude, now)
				claudeActive := flags.claude || (cldHasFile && now.Sub(cldMtime) <= 120*time.Second)
				if claudeActive {
					q := cldQuota.refresh(ctx, now, claudeCred, 5*time.Minute, fetchClaudeQuota)
					if cldSession.tail.path != "" {
						cldSession.pump()
					}
					base := cldSession.snapshot(now)
					base.quotaWindows = q.quotaWindows
					sources = append(sources, mergeStatus(ov, base))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			for _, d := range desktops {
				ov := statusFileAt([]string{filepath.Join(root, d.id+"-status.json")}, d.id, now)
				if flags.desktop[d.id] {
					sources = append(sources, mergeStatus(ov, d.snapshot(ctx, now)))
				} else if ov != nil {
					sources = append(sources, ov)
				}
			}

			a.win.Update(func() {
				if ctx.Err() != nil {
					return
				}
				ordered := sortSources(sources)
				a.sources = ordered
				if a.openSource != "" {
					found := false
					for _, s := range ordered {
						if s.Source == a.openSource {
							found = true
							break
						}
					}
					if !found {
						a.openSource = ""
					}
				}
				picked := pickActive(ordered, a.openSource)
				a.dsh = picked
				a.dshOpen = a.openSource != ""
				if picked == nil && a.openSource != "" {
					a.setExpanded(a.expanded, "")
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
			case <-time.After(wait):
			}
		}
	}()
}
func (a *app) drawAgent(p *ui.Painter, h *harness, r ui.Rect, radius, morph float32, mode string) {
	if h == nil || r.W <= 1 || r.H <= 1 {
		return
	}
	rad := min(r.H/2, radius)
	p.Fill(r, black, rad)
	p.Clip(r, rad, func() {
		dot := stageColor(h.Stage)
		ico := a.agentIcon(h.Source)

		// Compact pill layer (fades out as morph increases).
		if morph < 0.7 {
			alpha := max(0, min(1, 1-morph/0.55))
			cy := r.Y + r.H/2
			showDot := mode == agentModes[0]
			showRing := (mode == agentModes[0] || mode == agentModes[3]) && h.hasQuotaRing()
			primary, secondary := h.pillMetrics(mode)
			if r.W <= 50 {
				primary, secondary = "", ""
			}
			minRingW := pillPadX*2 + pillIconSize + pillRingGap + pillRingSize - 2
			if mode == agentModes[0] && r.W <= 60 || mode == agentModes[3] && r.W < minRingW {
				showRing = false
			}
			iconOnly := primary == "" && secondary == "" && !showDot && !showRing
			px := r.X + pillPadX
			if iconOnly {
				if ico != nil && alpha > 0.2 {
					p.Image(ico, rect(r.X+(r.W-pillIconSize)/2, cy-pillIconSize/2, pillIconSize, pillIconSize), ui.Contain)
				}
			} else {
				if ico != nil && alpha > 0.2 {
					p.Image(ico, rect(px, cy-pillIconSize/2, pillIconSize, pillIconSize), ui.Contain)
					px += pillIconSize + pillIconGap
				}
				if showDot {
					p.Fill(rect(px, cy-pillDotSize/2, pillDotSize, pillDotSize), dot.Alpha(alpha), pillDotSize/2)
					px += pillDotSize + pillDotGap
				}
				if primary != "" {
					tc := white.Alpha(alpha)
					if mode == agentModes[0] {
						tc = dot.Alpha(alpha)
					} else if mode == agentModes[2] {
						used := h.mostUsed()
						if used == nil && h.periodUsage != nil {
							used = &h.periodUsage.used
						}
						tc = quotaColor(used, white).Alpha(alpha)
					}
					p.Text(px, cy-8, primary, 11.5, tc)
				}
				rightX := r.X + r.W - pillPadX
				if showRing {
					ringCX := rightX - pillRingSize/2
					drawQuotaRing(p, ringCX, cy, pillRingRadius, h, alpha)
					rightX -= pillRingSize + pillRingGap
				}
				if secondary != "" && r.W > 78 {
					tw := measure(p, secondary, 10.5)
					p.Text(rightX-tw, cy-7, secondary, 10.5, dim.Alpha(alpha))
				}
			}
		}

		// Expanded card layer (fades in as morph approaches 1).
		if morph > 0.3 {
			alpha := max(0, min(1, (morph-0.3)/0.5))
			x, y := r.X+16, r.Y+14
			// Row 1: icon + status dot + stage + tool/model + source badge
			hx := x
			if ico != nil && alpha > 0.2 {
				p.Image(ico, rect(hx, y+2, 16, 16), ui.Contain)
				hx += 22
			}
			p.Fill(rect(hx, y+5, 9, 9), dot.Alpha(alpha), 4.5)
			hx += 15
			title := h.label()
			p.Text(hx, y-1, title, 15, white.Alpha(alpha))
			tw := measure(p, title, 15)

			badgeText := h.sourceLabel()
			if h.PlanType != "" {
				badgeText = fmt.Sprintf("%s · %s", badgeText, strings.ToUpper(h.PlanType[:1])+h.PlanType[1:])
			}
			bw := measure(p, badgeText, 10) + 12
			bx := r.X + r.W - 16 - bw
			badge := rect(bx, y+1, bw, 18)
			p.Fill(badge, white.Alpha(0.09*alpha), 5)
			p.Text(badge.X+6, badge.Y+2, badgeText, 10, ui.Hex("#d4d4da").Alpha(alpha))

			chipX := hx + tw + 8
			maxChipW := max(0, bx-8-chipX)
			if h.Tool != "" && maxChipW > 28 {
				toolW := min(maxChipW, min(124, measure(p, h.Tool, 10.5)+12))
				chip := rect(chipX, y+1, toolW, 18)
				p.Fill(chip, white.Alpha(0.09*alpha), 5)
				p.Clip(chip, 5, func() {
					p.Text(chip.X+6, chip.Y+2, h.Tool, 10.5, ui.Hex("#c4c4ca").Alpha(alpha))
				})
			} else if h.Model != "" && maxChipW > 28 {
				p.Clip(rect(chipX, y+1, maxChipW, 18), 0, func() {
					p.Text(chipX, y+2, h.Model, 11, ui.Hex("#7e7e86").Alpha(alpha))
				})
			}

			// Row 2: Token usage + optional cost/balance
			by := y + 29
			metrics := fmt.Sprintf("输入 %s · 输出 %s · 缓存 %s", formatCompactTokens(h.InputTokens), formatCompactTokens(h.OutputTokens), formatCompactTokens(h.CacheReadTokens))
			if h.desktop() && h.tokens() == 0 {
				metrics = "Token 用量 --"
			}
			p.Text(x, by, metrics, 11.5, dim.Alpha(alpha))
			if money := h.money(); money != "" {
				mw := measure(p, money, 11)
				p.Text(r.X+r.W-16-mw, by, money, 11, white.Alpha(0.88*alpha))
			}

			// Row 3: Context length + 5h & weekly quotas
			qy := by + 23
			ctxStr := h.contextLong()
			if ctxStr == "" {
				ctxStr = "上下文 --"
			}
			p.Text(x, qy, ctxStr, 11, ui.Hex("#a8a8b2").Alpha(alpha))

			if h.desktop() && !h.hasQuota() {
				info := h.periodLabel()
				color := dim
				if h.periodUsage != nil {
					color = quotaColor(&h.periodUsage.used, dim)
				}
				p.Text(r.X+r.W-16-measure(p, info, 11), qy, info, 11, color.Alpha(alpha))
				return
			}

			drawQuota := func(label string, w quotaWindows, y float32) {
				if label != "" {
					p.Text(x, y, label, 11, dim.Alpha(alpha))
				}
				color := ui.Hex("#a8a8b2")
				right := r.X + r.W - 16
				week := "周 " + remainingPct(w.QuotaWeekUsed)
				short := "剩余 5h " + remainingPct(w.Quota5hUsed)
				weekX := right - measure(p, week, 11)
				sep := " · "
				sepX := weekX - measure(p, sep, 11)
				p.Text(weekX, y, week, 11, quotaColor(w.QuotaWeekUsed, color).Alpha(alpha))
				p.Text(sepX, y, sep, 11, color.Alpha(alpha))
				p.Text(sepX-measure(p, short, 11), y, short, 11, quotaColor(w.Quota5hUsed, color).Alpha(alpha))
			}
			if h.quotaGroup != "" {
				qy += 21
			}
			drawQuota(h.quotaGroup, h.quotaWindows, qy)
			if h.otherQuota.hasQuota() {
				drawQuota(h.otherGroup, h.otherQuota, qy+21)
			}
		}
	})
}
