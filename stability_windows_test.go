package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestFPSModeControlsAndReload(t *testing.T) {
	d := &draft{cfg: defaultConfig(), page: "fps"}
	a := &app{draft: d, fps: newFPSMonitor()}
	view := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.renderFPSPage(c, d, makeSettingsTheme(false)) })
	}, 520, 700)
	for _, mode := range []string{"常驻显示", "常驻不显示", "仅全屏应用", "常驻显示"} {
		if err := view.Click(mode); err != nil {
			t.Fatal(err)
		}
		if d.cfg.FPSMode != mode {
			t.Fatalf("clicked %q, selected %q", mode, d.cfg.FPSMode)
		}
		b, err := json.Marshal(d.cfg)
		if err != nil {
			t.Fatal(err)
		}
		var saved config
		if err := json.Unmarshal(b, &saved); err != nil {
			t.Fatal(err)
		}
		normalizeConfig(&saved)
		for _, fs := range []bool{false, true} {
			want := mode == "常驻显示" || (mode == "仅全屏应用" && fs)
			for _, snap := range []fpsSnapshot{{}, {Active: true, Value: 60}} {
				w, label := fpsPill(saved, fs, snap)
				if (w > 0) != want || (label != "") != want {
					t.Fatalf("mode=%q full=%v, w=%v text=%q", mode, fs, w, label)
				}
			}
		}
	}
	for legacy, mode := range map[string]string{"常驻开": "常驻显示", "常驻关": "常驻不显示", "仅全屏应用": "仅全屏应用"} {
		cfg := config{FPSMode: legacy}
		normalizeConfig(&cfg)
		if cfg.FPSMode != mode {
			t.Fatalf("legacy mode %q became %q", legacy, cfg.FPSMode)
		}
	}
}

func TestFullscreenAllowsBorderlessZoomed(t *testing.T) {
	screen := winRect{0, 0, 2560, 1600}
	work := winRect{0, 0, 2560, 1528}
	if !fullscreenBounds(winRect{-1, -1, 2561, 1601}, screen, work, true) ||
		!fullscreenBounds(winRect{-8, -8, 2568, 1608}, screen, work, true) ||
		fullscreenBounds(winRect{-8, -8, 2568, 1536}, screen, work, true) ||
		fullscreenBounds(winRect{-8, -8, 2568, 1608}, screen, screen, true) {
		t.Fatal("incorrect borderless or maximized detection")
	}
}

func TestTaskbarLyricsKeepAgentAndFPS(t *testing.T) {
	cfg := defaultConfig()
	cfg.Placement, cfg.AgentMode = "系统底栏", agentModes[6]
	cfg.PillSpec = pillSpec{Icon: true, Stage: true, QuotaGraph: true}
	cfg.KeepFullMediaPill, cfg.QuotaStyle, cfg.QuotaBarWidth = true, quotaStyles[1], 40
	cfg.TaskbarLeftOffset, cfg.TaskbarMaxWidth = 66, 520
	normalizeConfig(&cfg)
	if cfg.Placement != "任务栏模式" {
		t.Fatal(cfg.Placement)
	}
	d := mygo.Display{Bounds: mygo.Rectangle{Width: 1536, Height: 864}, WorkArea: mygo.Rectangle{Width: 1536, Height: 816}}
	a := app{track: track{title: "Song"}, taskbar: taskbarSlotFor(d, cfg, true, true)}
	if a.taskbar.X != 66 || a.taskbar.Width != 520 || a.taskbar.Height != 48 {
		t.Fatal(a.taskbar)
	}
	h := &harness{Source: sourceCodex, Stage: "idle"}
	measure := func(s string, sz float32) float32 { return float32(len([]rune(s))) * sz }
	w := measureAgentPillWidthCfg(cfg, cfg.AgentMode, h, true, measure)
	h.set(fiveHours, new(42.0), 0)
	h.set(oneWeek, new(90.0), 0)
	if got := measureAgentPillWidthCfg(cfg, cfg.AgentMode, h, true, measure); got != w || w <= 80 {
		t.Fatalf("quota changed layout: %v -> %v", w, got)
	}
	for _, format := range fpsFormats {
		cfg.FPSFormat = format
		fw, label := fpsPill(cfg, true, fpsSnapshot{})
		if fw == 0 || label == "" {
			t.Fatal("missing FPS during warm-up")
		}
		for lyric := float32(68); lyric <= 438; lyric++ {
			live, _ := fpsPill(cfg, true, fpsSnapshot{Active: true, Value: int(lyric)})
			tgt := a.computeTargetsMultiFull(cfg, 68, lyric, false, "", []*harness{h}, []float32{w}, live)
			r := tgt.agents[0]
			if tgt.fps.X != 6 || tgt.fps.W != fw || r.W != w || r.X != 6+fw+8 || r.Y != height-41 ||
				tgt.media.X < r.X+w || tgt.media.X+tgt.media.W > 526 {
				t.Fatalf("unstable row at %v: %+v", lyric, tgt)
			}
		}
	}
}

func TestTaskbarNarrowAndTopAnchored(t *testing.T) {
	cfg := defaultConfig()
	cfg.Placement, cfg.QuotaStyle, cfg.QuotaBarWidth = placements[5], quotaStyles[1], 40
	cfg.TaskbarMaxWidth = 180
	d := mygo.Display{Bounds: mygo.Rectangle{Width: 1920, Height: 1080}, WorkArea: mygo.Rectangle{Y: 48, Width: 1920, Height: 1032}}
	a := app{taskbar: taskbarSlotFor(d, cfg, true, true)}
	src := []*harness{{Source: sourceCodex, Stage: "idle"}}
	compact := a.computeTargetsMultiFull(cfg, 68, 68, false, "", src, []float32{118}, 68)
	if r := compact.agents[0]; r.W < 98 || r.X+r.W > 186 || r.Y != 7 {
		t.Fatalf("lost compact quota: %+v", r)
	}
	open := a.computeTargetsMultiFull(cfg, 68, 68, false, sourceCodex, src, nil, 68)
	if r := open.agents[0]; r.Y < open.fps.Y+open.fps.H || r.Y+r.H > height {
		t.Fatalf("card outside screen: %+v", r)
	}
	cfg.FullscreenCustomEnabled = true
	a.fsInfo.Active = true
	if a.isTaskbarModeNow(cfg) {
		t.Fatal("taskbar still active with separate full-screen anchor")
	}
}

func TestPillInputKeepsCornersClear(t *testing.T) {
	r := mygo.Rectangle{X: 6, Y: 327, Width: 68, Height: 34}
	bands := appendPillInput(nil, r)
	hit := func(x, y int) bool {
		for _, b := range bands {
			if x >= b.X && x < b.X+b.Width && y >= b.Y && y < b.Y+b.Height {
				return true
			}
		}
		return false
	}
	if hit(r.X, r.Y) || hit(r.X+r.Width-1, r.Y+r.Height-1) {
		t.Fatal("transparent taskbar corners intercepted")
	}
	for y := r.Y; y < r.Y+r.Height; y++ {
		if !hit(r.X+r.Width/2, y) {
			t.Fatal("hole in pill hit region")
		}
	}
}

func TestStableAgentMetricWidths(t *testing.T) {
	cfg := defaultConfig()
	measure := func(s string, _ float32) float32 { return float32(len([]rune(s))) * 7 }
	for _, mode := range []string{agentModes[0], agentModes[1], agentModes[2]} {
		h := &harness{Source: sourceCodex, Stage: "idle"}
		w := measureAgentPillWidthCfg(cfg, mode, h, true, measure)
		for _, n := range []int64{1, 99, 1000, 999000, 10100000} {
			h.InputTokens = n
			h.ContextUsed, h.ContextWindow = min(n, 256000), 256000
			h.set(fiveHours, new(float64(n%100)), 0)
			if got := measureAgentPillWidthCfg(cfg, mode, h, true, measure); got != w {
				t.Fatalf("mode %s changed width from %v to %v", mode, w, got)
			}
		}
	}
}

func TestFullscreenStabilityAcrossFocusGaps(t *testing.T) {
	bounds := winRect{Left: -2560, Top: 0, Right: 0, Bottom: 1440}
	if !coversMonitor(bounds, bounds) || coversMonitor(winRect{-2568, -8, 8, 1376}, bounds) {
		t.Fatal("physical bounds mismatch")
	}
	em := newEnvMonitor(nil)
	now := time.Now()
	active := fullscreenInfo{Active: true, PID: 200, Monitor: mygo.Display{ID: 1}}
	em.observeFullscreen(active, false, now)
	em.observeFullscreen(active, false, now.Add(300*time.Millisecond))
	for i := 2; i <= 6; i++ {
		got, changed := em.observeFullscreen(fullscreenInfo{}, false, now.Add(time.Duration(i)*300*time.Millisecond))
		if !got.Active || changed {
			t.Fatalf("brief focus loss unloaded FPS on tick %v", i)
		}
	}
	em.observeFullscreen(fullscreenInfo{}, true, now.Add(2*time.Second))
	active.PID = 300
	if got, ch := em.observeFullscreen(active, false, now.Add(3*time.Second)); ch || got.PID != 300 {
		t.Fatal("same monitor switch reloaded")
	}
	em.observeFullscreen(fullscreenInfo{}, false, now.Add(4*time.Second))
	if got, ch := em.observeFullscreen(fullscreenInfo{}, false, now.Add(6*time.Second)); !ch || got.Active {
		t.Fatal("real exit ignored")
	}
}

func TestStatusGraceAndProcessScan(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "codex-status.json")
	cache := make(statusCache)
	read := func(at time.Time) *harness { return cache.read([]string{path}, sourceCodex, at) }
	write := func(body string) {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(fmt.Sprintf(`{"Stage":"idle","Quota5hUsed":50,"Quota5hReset":%d,"QuotaWeekUsed":75}`, now.Unix()+1))
	first := read(now)
	if first == nil {
		t.Fatal("no initial status")
	}
	first.Stage = "waiting"
	write("{")
	if got := read(now.Add(time.Second)); got == nil || got.Stage != "idle" || got.Quota5hUsed != nil || got.QuotaWeekUsed == nil {
		t.Fatalf("bad override during rewrite: %+v", got)
	}
	if read(now.Add(3*time.Second)) != nil {
		t.Fatal("held status indefinitely")
	}
	write(`{"Stage":"idle"}`)
	read(now)
	write(`{"Running":false}`)
	if read(now) != nil || len(cache) != 0 {
		t.Fatal("explicit stop ignored")
	}

	running := agentFlags{codex: true, desktop: map[string]bool{sourceGrok: true}}
	absent := agentFlags{}
	if got := absent.includingPrevious(running); !got.codex || !got.desktop[sourceGrok] {
		t.Fatal("single scan dropped agent")
	}
	if got := absent.includingPrevious(absent); got.codex || got.desktop[sourceGrok] {
		t.Fatal("process kept after exit")
	}
}

func TestPartialQuotaCannotExtendStaleData(t *testing.T) {
	var p quotaPoller
	now := time.Now()
	q := quotaSnapshot{FetchedAt: now, PlanType: "plus"}
	q.set(fiveHours, new(12.0), 0)
	q.set(oneWeek, new(20.0), 0)
	const interval = 30 * time.Second
	p.accept(quotaResult{q, 200, true}, now, interval)
	p.accept(quotaResult{status: 200}, now.Add(time.Second), interval)
	if !p.current(now.Add(time.Second), interval).hasQuota() {
		t.Fatal("bad body cleared fresh quota")
	}
	partial := quotaSnapshot{FetchedAt: now.Add(interval), PlanType: "plus"}
	partial.set(fiveHours, new(19.0), 0)
	p.accept(quotaResult{partial, 200, true}, partial.FetchedAt, interval)
	if got := p.current(partial.FetchedAt, interval); got.QuotaWeekUsed == nil || *got.Quota5hUsed != 19 {
		t.Fatal("partial response dropped still valid data")
	}
	if p.current(now.Add(61*time.Second), interval).QuotaWeekUsed != nil {
		t.Fatal("old weekly window was renewed")
	}
	p.accept(quotaResult{status: 403}, now.Add(time.Minute), interval)
	if p.current(now.Add(time.Minute), interval).hasQuota() {
		t.Fatal("quota retained after revocation")
	}
}

func TestMediaDisplayHoldsOnlyBriefGaps(t *testing.T) {
	var display mediaDisplay
	now := time.Now()
	display.observe(track{title: "A"}, now)
	if held, live := display.observe(track{}, now.Add(2*time.Second)); live || held.title != "A" {
		t.Fatal("missing or interactive stale frame")
	}
	if got, live := display.observe(track{title: "B"}, now.Add(2100*time.Millisecond)); !live || got.title != "B" {
		t.Fatal("new song delayed")
	}
	if got, _ := display.observe(track{}, now.Add(5*time.Second)); got.title != "" {
		t.Fatal("closed player still visible")
	}
}

func TestTransientSessionScanAndTiedActivity(t *testing.T) {
	var files sessionScan
	files.observe([]sessionCandidate{{path: "a"}})
	if len(files.observe(nil)) != 1 || len(files.observe(nil)) != 0 {
		t.Fatal("empty directory grace must last one scan")
	}
	a, b := harness{SessionID: "a", Stage: "thinking"}, harness{SessionID: "b", Stage: "thinking"}
	for _, list := range [][]harness{{a, b}, {b, a}} {
		if got := selectPrimaryHarness(list, "", time.Now()); got.SessionID != "a" {
			t.Fatal("map iteration order changed the selected session")
		}
	}
}

func TestNarrowTaskbarOverflowAndCard(t *testing.T) {
	cfg := defaultConfig()
	cfg.Placement = placements[5]
	src := []*harness{{Source: sourceCodex}, {Source: sourceClaude}, {Source: sourceAntigravity}}
	for _, top := range []bool{true, false} {
		a := app{track: track{title: "Song"}, taskbar: taskbarSlot{Width: 160, Height: 60, Top: top}}
		tgt := a.computeTargetsMultiFull(cfg, 68, 438, false, sourceClaude, src, nil, 116)
		if tgt.fps.X+tgt.fps.W > 166 || tgt.agents[0].Y == tgt.fps.Y {
			t.Fatal("overflow covered taskbar controls")
		}
		r, card := tgt.agents[0], tgt.agents[1]
		if (top && (r.Y < 60 || card.Y < r.Y+r.H)) || (!top && (r.Y+r.H > height-60 || card.Y+card.H > r.Y)) {
			t.Fatalf("card overlaps overflow row: %+v", tgt)
		}
	}
}
