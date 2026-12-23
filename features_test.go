package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestQuotaDualBarWidthExpansion(t *testing.T) {
	u5, uw := 30.0, 55.0
	h := &harness{Source: sourceCodex, Stage: "thinking", Quota5hUsed: &u5, QuotaWeekUsed: &uw}
	mockMeasure := func(s string, sz float32) float32 {
		return float32(len([]rune(s))) * sz * 0.55
	}
	cfgRing := defaultConfig()
	cfgRing.QuotaStyle = quotaStyles[0]
	cfgBar := defaultConfig()
	cfgBar.QuotaStyle = quotaStyles[1]
	cfgBar.QuotaBarWidth = 60

	wRing := measureAgentPillWidthCfg(cfgRing, agentModes[0], h, true, mockMeasure)
	wBar := measureAgentPillWidthCfg(cfgBar, agentModes[0], h, true, mockMeasure)
	if wBar <= wRing+30 {
		t.Fatalf("expected dual-line pill (%v) to be noticeably longer than dual-ring pill (%v)", wBar, wRing)
	}

	cfgBarWide := cfgBar
	cfgBarWide.QuotaBarWidth = 84
	wBarWide := measureAgentPillWidthCfg(cfgBarWide, agentModes[0], h, true, mockMeasure)
	if wBarWide-wBar < 20 {
		t.Fatalf("expected wider QuotaBarWidth to lengthen pill: %v -> %v", wBar, wBarWide)
	}

	// Simple quota mode also lengthens with dual lines.
	wSimRing := measureAgentPillWidthCfg(cfgRing, agentModes[3], h, true, mockMeasure)
	wSimBar := measureAgentPillWidthCfg(cfgBar, agentModes[3], h, true, mockMeasure)
	if wSimBar <= wSimRing+30 {
		t.Fatalf("expected simple quota dual-line (%v) > dual-ring (%v)", wSimBar, wSimRing)
	}
}

func TestComposablePillSpec(t *testing.T) {
	u5, uw := 20.0, 60.0
	h := &harness{
		Source:        sourceCodex,
		Stage:         "thinking",
		InputTokens:   5000,
		ContextUsed:   32000,
		ContextWindow: 128000,
		Quota5hUsed:   &u5,
		QuotaWeekUsed: &uw,
	}
	spec := pillSpec{Icon: true, Context: true, QuotaText: true, QuotaGraph: true, Badges: true}
	p, _ := h.specMetrics(spec)
	if p == "" {
		t.Fatal("expected combined context + quota text in primary")
	}
	cfg := defaultConfig()
	cfg.AgentMode = agentModes[6]
	cfg.PillSpec = spec
	if got := resolvePillSpec(agentModes[6], cfg); got != spec {
		t.Fatalf("expected custom spec resolved verbatim: %+v", got)
	}

	// IdleCompactIcon shrinks idle pill to icon-only.
	cfg.IdleCompactIcon = true
	idle := &harness{Source: sourceCodex, Stage: "idle"}
	if eff := effectivePillSpec(agentModes[0], cfg, idle); eff != (pillSpec{Icon: true}) {
		t.Fatalf("expected idle compact icon spec, got %+v", eff)
	}
}

func TestStackedModeLayout(t *testing.T) {
	a := &app{track: track{title: "Song"}}
	sources := []*harness{
		{Source: sourceDsh, Stage: "idle", UpdatedAtMs: 10},
		{Source: sourceCodex, Stage: "thinking", UpdatedAtMs: 20},
		{Source: sourceClaude, Stage: "waiting", UpdatedAtMs: 30},
		{Source: sourceAntigravity, Stage: "tool", UpdatedAtMs: 40},
		{Source: sourceTrae, Stage: "done", UpdatedAtMs: 50},
		{Source: sourceQoder, Stage: "idle", UpdatedAtMs: 60},
	}
	cfg := defaultConfig()
	cfg.AgentMode = agentModes[5]
	cfg.StackOverlap = 14
	cfg.StackMaxIcons = 4
	cfg.StackExpandMode = agentModes[0]

	tgt := a.computeTargetsMulti(cfg, 68, 68, false, "", sources)
	if !tgt.stacked {
		t.Fatal("expected stacked=true when collapsed with >1 agent")
	}
	if tgt.stackOverflow != 2 {
		t.Fatalf("expected overflow=2 for 6 agents with max=4, got %d", tgt.stackOverflow)
	}
	if tgt.stackFrontIdx != 2 { // claude is waiting -> highest priority
		t.Fatalf("expected waiting agent (idx 2) on front, got %d", tgt.stackFrontIdx)
	}
	expectedStackW := float32(34) + 14*3
	if tgt.stackBounds.W != expectedStackW {
		t.Fatalf("expected compact stack width %v, got %v", expectedStackW, tgt.stackBounds.W)
	}

	// Unstacked after click: pills separate cleanly with no overlap.
	a.stackOpen = true
	unstacked := a.computeTargetsMulti(cfg, 68, 68, false, "", sources)
	if unstacked.stacked {
		t.Fatal("expected stacked=false after stackOpen=true")
	}
	var end float32
	for i, r := range unstacked.agents {
		if r.X < end {
			t.Fatalf("unstacked pill %d overlapped prev end %v: %+v", i, end, r)
		}
		end = r.X + r.W
	}
}

func TestKeepFullMediaPillMultiIsland(t *testing.T) {
	a := &app{track: track{title: "Song"}}
	sources := []*harness{
		{Source: sourceCodex, Stage: "thinking"},
	}
	cfg := defaultConfig()
	cfg.Placement = placements[0]
	cfg.Style = styles[0]
	cfg.AgentMode = agentModes[0]
	cfg.KeepFullMediaPill = false

	circleTgt := a.computeTargetsMulti(cfg, 68, 180, false, "", sources)
	if !circleTgt.mediaCircle {
		t.Fatal("expected media circle when KeepFullMediaPill=false")
	}

	cfg.KeepFullMediaPill = true
	fullTgt := a.computeTargetsMulti(cfg, 68, 180, false, "", sources)
	if fullTgt.mediaCircle {
		t.Fatal("expected full media pill when KeepFullMediaPill=true")
	}
	if fullTgt.media.W != 180 {
		t.Fatalf("expected full lyric pill width 180, got %v", fullTgt.media.W)
	}

	// Crowded row with many agents + very wide lyric pill should never exceed window width.
	many := make([]*harness, 10)
	for i := range many {
		many[i] = &harness{Source: sourceCodex, Stage: "idle"}
	}
	crowd := a.computeTargetsMulti(cfg, 68, 438, false, "", many)
	if crowd.media.X+crowd.media.W > width {
		t.Fatalf("expected clamped media pill within window width %d, got %+v", width, crowd.media)
	}
}

func TestTaskbarAndFullscreenModes(t *testing.T) {
	cfg := defaultConfig()
	cfg.Placement = placements[5]
	if !isBottomAnchored(cfg) {
		t.Fatal("expected taskbar mode to be bottom anchored")
	}

	a := &app{track: track{title: "Song"}}
	if !a.isTaskbarModeNow(cfg) {
		t.Fatal("expected isTaskbarModeNow=true when not fullscreen")
	}

	cfg.FullscreenCustomEnabled = true
	cfg.FullscreenAnchorY = 0.05
	a.fsInfo = fullscreenInfo{Active: true}
	if a.isTaskbarModeNow(cfg) {
		t.Fatal("expected taskbar mode suspended during custom fullscreen placement")
	}
	if a.isBottomAnchoredNow(cfg) {
		t.Fatal("expected top-anchored during fullscreen custom anchor Y=0.05")
	}
}

func TestFPSModeAndIgnoreList(t *testing.T) {
	cfg := defaultConfig()
	cfg.FPSMode = fpsModes[0]
	if shouldShowFPS(cfg, true) || shouldShowFPS(cfg, false) {
		t.Fatal("expected FPS off in 常驻关")
	}
	cfg.FPSMode = fpsModes[1]
	if shouldShowFPS(cfg, false) || !shouldShowFPS(cfg, true) {
		t.Fatal("expected FPS only on fullscreen in 仅全屏应用")
	}
	cfg.FPSMode = fpsModes[2]
	if !shouldShowFPS(cfg, false) || !shouldShowFPS(cfg, true) {
		t.Fatal("expected FPS always on in 常驻开")
	}

	if !isIgnoredExe("vlc.exe", "vlc.exe, potplayermini64.exe") {
		t.Fatal("expected vlc.exe to be ignored")
	}
	if !isIgnoredExe("mpv.exe", "mpv") {
		t.Fatal("expected mpv to match mpv.exe")
	}
	if isIgnoredExe("game.exe", "vlc.exe,mpv") {
		t.Fatal("did not expect game.exe to be ignored")
	}

	lbl := formatFPSLabel(fpsSnapshot{Active: true, Value: 144, FrameMs: 6.94}, fpsFormats[2])
	if lbl != "144 FPS · 6.9ms" {
		t.Fatalf("unexpected FPS label: %q", lbl)
	}

	// Verify FPS pill is placed on the far left before agents and media.
	a := &app{track: track{title: "Song"}}
	sources := []*harness{{Source: sourceCodex, Stage: "thinking"}}
	cfg.Placement = placements[0]
	tgt := a.computeTargetsMultiFull(cfg, 68, 68, false, "", sources, nil, 60)
	if tgt.fps.W <= 0 {
		t.Fatal("expected FPS pill rect")
	}
	if tgt.fps.X >= tgt.agents[0].X || tgt.fps.X >= tgt.media.X {
		t.Fatalf("expected FPS pill leftmost, got fps=%+v agent=%+v media=%+v", tgt.fps, tgt.agents[0], tgt.media)
	}
}

func TestConfigLoadBackwardCompat(t *testing.T) {
	legacy := []byte(`{"Placement":"顶部居中","Style":"歌词","AgentMode":"状态与用量","PillWidth":68}`)
	cfg := defaultConfig()
	if err := json.Unmarshal(legacy, &cfg); err != nil {
		t.Fatal(err)
	}
	normalizeConfig(&cfg)
	if cfg.QuotaStyle != quotaStyles[0] || cfg.QuotaBarWidth != 56 {
		t.Fatalf("unexpected quota defaults after legacy unmarshal: %q %v", cfg.QuotaStyle, cfg.QuotaBarWidth)
	}
	if cfg.FPSMode != fpsModes[1] || cfg.PillOpacity != 1.0 || cfg.PillGap != 8 {
		t.Fatalf("unexpected new field defaults: %q %v %v", cfg.FPSMode, cfg.PillOpacity, cfg.PillGap)
	}
	if cfg.AutoExpandOnDone {
		t.Fatal("expected AutoExpandOnDone default false")
	}
	if cfg.TaskbarTheme != taskbarThemes[0] {
		t.Fatalf("expected default TaskbarTheme=%q, got %q", taskbarThemes[0], cfg.TaskbarTheme)
	}
	bad := defaultConfig()
	bad.TaskbarTheme = "invalid"
	normalizeConfig(&bad)
	if bad.TaskbarTheme != taskbarThemes[0] {
		t.Fatalf("expected invalid TaskbarTheme normalized to %q, got %q", taskbarThemes[0], bad.TaskbarTheme)
	}
}

func TestTaskbarThemeModesAndSurface(t *testing.T) {
	if !resolveTaskbarLight(taskbarThemes[0], true) || resolveTaskbarLight(taskbarThemes[0], false) {
		t.Fatal("expected follow-system to mirror systemLight")
	}
	if resolveTaskbarLight(taskbarThemes[1], true) || resolveTaskbarLight(taskbarThemes[1], false) {
		t.Fatal("expected dark mode to always resolve false")
	}
	if !resolveTaskbarLight(taskbarThemes[2], true) || !resolveTaskbarLight(taskbarThemes[2], false) {
		t.Fatal("expected light mode to always resolve true")
	}

	a := &app{systemLight: true}
	cfg := defaultConfig()
	cfg.Placement = placements[0]
	cfg.TaskbarTheme = taskbarThemes[2]
	if a.isLightTheme(cfg) {
		t.Fatal("expected non-taskbar placement to ignore TaskbarTheme")
	}

	cfg.Placement = placements[5]
	if !a.isLightTheme(cfg) {
		t.Fatal("expected taskbar mode with light theme to resolve light")
	}
	lightMatch := a.islandSurfaceColor(cfg)
	if relLuminance(lightMatch) < 0.85 || lightMatch.A > 230 {
		t.Fatalf("expected translucent light taskbar surface, got %+v lum=%.2f", lightMatch, relLuminance(lightMatch))
	}

	cfg.TaskbarBgMatch = false
	cfg.PillOpacity = 1.0
	lightSolid := a.islandSurfaceColor(cfg)
	if relLuminance(lightSolid) < 0.90 || lightSolid.A != 255 {
		t.Fatalf("expected solid light surface when TaskbarBgMatch=false, got %+v lum=%.2f", lightSolid, relLuminance(lightSolid))
	}

	cfg.TaskbarBgMatch = true
	cfg.TaskbarTheme = taskbarThemes[1]
	if a.isLightTheme(cfg) {
		t.Fatal("expected explicit dark theme to override systemLight=true")
	}
	darkMatch := a.islandSurfaceColor(cfg)
	if relLuminance(darkMatch) > 0.05 {
		t.Fatalf("expected dark taskbar surface, got %+v lum=%.2f", darkMatch, relLuminance(darkMatch))
	}

	cfg.TaskbarTheme = taskbarThemes[0]
	cfg.FullscreenCustomEnabled = true
	a.fsInfo = fullscreenInfo{Active: true}
	if a.isLightTheme(cfg) {
		t.Fatal("expected custom fullscreen placement to suspend light taskbar theme")
	}
}

func TestLightThemeContrastAndPalette(t *testing.T) {
	th := islandThemeFor(true)
	bg := ui.Hex("#f6f7f9")
	if r := contrastRatio(th.text, bg); r < 10.0 {
		t.Fatalf("light text contrast too low: %.2f", r)
	}
	if r := contrastRatio(th.textSub, bg); r < 5.0 {
		t.Fatalf("light subtext contrast too low: %.2f", r)
	}
	for _, stage := range []string{"idle", "thinking", "tool", "waiting", "done", "error", "retrying", "compacting"} {
		c := stageColorFor(stage, th)
		if r := contrastRatio(c, bg); r < 4.0 {
			t.Fatalf("light stage %q contrast too low: %.2f (%+v)", stage, r, c)
		}
	}

	artPal := extractPalette(solidArt(80, 80, color.RGBA{120, 240, 200, 255}))
	lp := lightSongPalette(artPal, bg, th)
	if r := contrastRatio(lp.accent, bg); r < 4.2 {
		t.Fatalf("light adapted accent contrast too low: %.2f (%+v)", r, lp.accent)
	}
	if r := contrastRatio(lp.lyricLit, bg); r < 10.0 {
		t.Fatalf("light adapted lyricLit contrast too low: %.2f", r)
	}
}

func TestIconPolarityAndInversion(t *testing.T) {
	decode := func(name string, data []byte) image.Image {
		t.Helper()
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		return img
	}

	// White monochrome transparent logos must invert for light backgrounds.
	if got := iconPolarity(decode("codex.png", codexIconPNG)); got != 1 {
		t.Fatalf("expected codex.png polarity=1, got %d", got)
	}
	if got := iconPolarity(decode("dsh.png", dshIconPNG)); got != 1 {
		t.Fatalf("expected dsh.png polarity=1, got %d", got)
	}
	grokData, err := desktopIcons.ReadFile("assets/icons/grok-build.png")
	if err != nil {
		t.Fatal(err)
	}
	if got := iconPolarity(decode("grok-build.png", grokData)); got != 1 {
		t.Fatalf("expected grok-build.png polarity=1, got %d", got)
	}

	// Colored and dual-tone badge logos must keep original colors.
	if got := iconPolarity(decode("antigravity.png", antigravityIconPNG)); got != 0 {
		t.Fatalf("expected antigravity.png polarity=0, got %d", got)
	}
	if got := iconPolarity(decode("claude.png", claudeIconPNG)); got != 0 {
		t.Fatalf("expected claude.png polarity=0, got %d", got)
	}
	for _, name := range []string{"opencode.png", "trae.png", "zcode.png", "codebuddy.png", "workbuddy.png", "qoder.png"} {
		data, err := desktopIcons.ReadFile("assets/icons/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if got := iconPolarity(decode(name, data)); got != 0 {
			t.Fatalf("expected %s polarity=0, got %d", name, got)
		}
	}

	// Synthetic pure-black silhouette must report polarity=-1 and invert cleanly.
	blackLogo := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 8; y < 24; y++ {
		for x := 8; x < 24; x++ {
			blackLogo.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
		}
	}
	blackLogo.SetNRGBA(10, 10, color.NRGBA{0, 0, 0, 128})
	if got := iconPolarity(blackLogo); got != -1 {
		t.Fatalf("expected synthetic black logo polarity=-1, got %d", got)
	}
	inv := invertIconImage(blackLogo)
	if c := inv.NRGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent corner preserved, got %+v", c)
	}
	if c := inv.NRGBAAt(12, 12); c != (color.NRGBA{255, 255, 255, 255}) {
		t.Fatalf("expected inverted opaque white pixel, got %+v", c)
	}
	if c := inv.NRGBAAt(10, 10); c != (color.NRGBA{255, 255, 255, 128}) {
		t.Fatalf("expected inverted semi-transparent pixel, got %+v", c)
	}
}

func TestEnvMonitorDebounceAndFixedFPSWidth(t *testing.T) {
	em := newEnvMonitor(nil)
	fsOn := fullscreenInfo{Active: true, PID: 100}
	// Transient Alt+Tab window is ignored completely.
	if _, ch := em.debounceFS(fsOn, true); ch {
		t.Fatal("expected transient window switch ignored")
	}
	// Single fullscreen observation should not flip immediately.
	got, ch := em.debounceFS(fsOn, false)
	if ch || got.Active {
		t.Fatal("expected debounce to wait for second observation")
	}
	// Second consecutive observation commits cleanly.
	got, ch = em.debounceFS(fsOn, false)
	if !ch || !got.Active {
		t.Fatal("expected debounce to commit on second observation")
	}
	// Width stays constant per format regardless of digit count.
	if fixedFPSPillWidth(fpsFormats[0]) != 68 || fixedFPSPillWidth(fpsFormats[1]) != 46 || fixedFPSPillWidth(fpsFormats[2]) != 116 {
		t.Fatal("unexpected fixed FPS pill widths")
	}
}
