package main

import (
	"math"
	"testing"
)

func TestCornerResizeLocksAspectRatioAndOppositeAnchor(t *testing.T) {
	wa := miniRect{X: 0, Y: 0, W: 1920, H: 1040}
	start := miniRect{X: 500, Y: 250, W: 560, H: 350 + miniHeaderH}
	ratio := 16.0 / 10.0

	cases := []struct {
		name   string
		corner miniCorner
		curX   float64
		curY   float64
	}{
		{"BottomRightGrow", cornerBR, 1220, 740},
		{"BottomRightShrink", cornerBR, 760, 440},
		{"TopLeftGrow", cornerTL, 360, 150},
		{"TopRightGrow", cornerTR, 1240, 170},
		{"BottomLeftGrow", cornerBL, 340, 720},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ax, ay := cornerAnchor(start, tc.corner)
			got := solveCornerResize(tc.corner, ax, ay, tc.curX, tc.curY, ratio, wa)
			if got.W < miniMinContentW || got.H-miniHeaderH < miniMinContentH {
				t.Fatalf("resized below minimum bounds: %+v", got)
			}
			gotRatio := float64(got.W) / float64(got.H-miniHeaderH)
			if math.Abs(gotRatio-ratio) > 0.025 {
				t.Fatalf("aspect ratio drifted: got %.4f want %.4f (rect=%+v)", gotRatio, ratio, got)
			}
			// Verify opposite corner remained anchored.
			gotAX, gotAY := cornerAnchor(got, tc.corner)
			if math.Abs(gotAX-ax) > 1 || math.Abs(gotAY-ay) > 1 {
				t.Fatalf("opposite anchor shifted: got (%.1f,%.1f) want (%.1f,%.1f)", gotAX, gotAY, ax, ay)
			}
			// Verify stays inside work area.
			if got.X < wa.X || got.Y < wa.Y || got.X+got.W > wa.X+wa.W || got.Y+got.H > wa.Y+wa.H {
				t.Fatalf("resized rect escaped work area: got=%+v wa=%+v", got, wa)
			}
		})
	}
}

func TestRatioSwitchPreservesCenterAndArea(t *testing.T) {
	wa := miniRect{X: 0, Y: 0, W: 1920, H: 1040}
	cur := miniRect{X: 680, Y: 320, W: 560, H: 350 + miniHeaderH}
	origCX := cur.X + cur.W/2
	origCY := cur.Y + cur.H/2

	portrait := calcMiniWinRatioSwitchBounds(cur, "9:16", wa)
	gotRatio := float64(portrait.W) / float64(portrait.H-miniHeaderH)
	if math.Abs(gotRatio-(9.0/16.0)) > 0.02 {
		t.Fatalf("expected 9:16 ratio, got %.4f (%+v)", gotRatio, portrait)
	}
	newCX := portrait.X + portrait.W/2
	newCY := portrait.Y + portrait.H/2
	if math.Abs(float64(newCX-origCX)) > 2 || math.Abs(float64(newCY-origCY)) > 2 {
		t.Fatalf("center shifted during ratio switch: (%d,%d) -> (%d,%d)", origCX, origCY, newCX, newCY)
	}

	if !effectiveMiniMobileUA("自动", "9:16") {
		t.Fatal("expected portrait ratio to select mobile UA in auto mode")
	}
	if effectiveMiniMobileUA("自动", "16:10") {
		t.Fatal("expected landscape ratio to select desktop UA in auto mode")
	}
	if effectiveMiniMobileUA("桌面", "9:16") {
		t.Fatal("expected desktop override to force desktop UA even in portrait")
	}
	if !effectiveMiniMobileUA("移动", "16:10") {
		t.Fatal("expected mobile override to force mobile UA even in landscape")
	}
}

func TestBoundsSpringConvergenceAndVelocityContinuity(t *testing.T) {
	var sp boundsSpring
	start := miniRect{X: 100, Y: 100, W: 560, H: 374}
	targetA := miniRect{X: 1100, Y: 520, W: 560, H: 374}
	targetB := miniRect{X: 400, Y: 200, W: 360, H: 664}

	sp.snap(start)
	sp.retarget(targetA, springMove)
	// Step 120ms mid-flight.
	for i := 0; i < 8; i++ {
		sp.step(0.016)
	}
	velBefore := sp.X.Vel
	posBefore := sp.X.Pos
	if velBefore <= 0 {
		t.Fatalf("expected positive X velocity moving right, got %.2f", velBefore)
	}
	// Mid-flight retarget must keep exact position and velocity continuous.
	sp.retarget(targetB, springMorph)
	if sp.X.Pos != posBefore || sp.X.Vel != velBefore {
		t.Fatalf("retarget broke continuity: pos %.2f->%.2f vel %.2f->%.2f", posBefore, sp.X.Pos, velBefore, sp.X.Vel)
	}
	// Run until settled (max 3 seconds).
	settled := false
	var final miniRect
	for i := 0; i < 200; i++ {
		var active bool
		final, active = sp.step(0.016)
		if !active {
			settled = true
			break
		}
	}
	if !settled {
		t.Fatalf("spring failed to settle within 3.2s: cur=%+v", final)
	}
	if final != targetB {
		t.Fatalf("spring settled at %+v, want %+v", final, targetB)
	}
}

func TestNormalizeMiniURLAndOAuthDetection(t *testing.T) {
	cases := []struct {
		in, engine, want string
	}{
		{"https://github.com/egoist/mygo", "Bing", "https://github.com/egoist/mygo"},
		{"bilibili.com", "Bing", "https://bilibili.com"},
		{"localhost:3000/app", "Bing", "http://localhost:3000/app"},
		{"golang spring physics", "Bing", "https://www.bing.com/search?q=golang+spring+physics"},
		{"golang", "Google", "https://www.google.com/search?q=golang"},
		{"测试", "百度", "https://www.baidu.com/s?wd=%E6%B5%8B%E8%AF%95"},
		{"", "Google", "https://www.google.com"},
		{"", "Bing", "https://www.bing.com"},
		{"", "", "https://www.google.com"},
	}
	for _, tc := range cases {
		got := normalizeMiniURL(tc.in, tc.engine)
		if got != tc.want {
			t.Fatalf("normalizeMiniURL(%q, %q) = %q, want %q", tc.in, tc.engine, got, tc.want)
		}
	}
	if !isOAuthOrPopupURL("https://accounts.google.com/o/oauth2/v2/auth?client_id=abc") {
		t.Fatal("expected Google OAuth URL to be detected as auth popup")
	}
	if isOAuthOrPopupURL("https://www.bilibili.com/video/BV1xx") {
		t.Fatal("did not expect regular video URL to be detected as OAuth popup")
	}
}

func TestComputeTargetsWithMiniWinIsland(t *testing.T) {
	a := &app{
		track: track{title: "Song"},
	}
	cfg := defaultConfig()
	cfg.Placement = placements[0]

	// Collapsed: media pill + mini-window icon pill on the same row without overlap.
	collapsed := a.computeTargetsAll(cfg, 68, 120, false, "", nil, nil, 0, false, 0, false, false, true, 34, false)
	if !collapsed.miniWinShow || collapsed.miniWin.W <= 0 || collapsed.miniWin.H <= 0 {
		t.Fatalf("expected mini-window pill to be laid out, got %+v", collapsed.miniWin)
	}
	if collapsed.miniWin.Y != collapsed.media.Y {
		t.Fatalf("expected mini-window pill on same row as media: media=%+v mini=%+v", collapsed.media, collapsed.miniWin)
	}
	if collapsed.media.X+collapsed.media.W >= collapsed.miniWin.X {
		t.Fatalf("mini-window pill overlapped media pill: media=%+v mini=%+v", collapsed.media, collapsed.miniWin)
	}

	// Expanded: mini-window control card sits below the pill row.
	opened := a.computeTargetsAll(cfg, 68, 120, false, "", nil, nil, 0, false, 0, false, false, true, 34, true)
	if opened.miniWinMorph != 1 || opened.miniWin.W != miniWinCardWidth {
		t.Fatalf("expected expanded mini-window card width %v, got %+v", miniWinCardWidth, opened.miniWin)
	}
	if opened.miniWin.Y <= opened.media.Y+opened.media.H {
		t.Fatalf("expected expanded mini-window card below pill row: media=%+v mini=%+v", opened.media, opened.miniWin)
	}

	// Bottom anchored: expanded mini-window card sits above pill row.
	cfg.Placement = placements[3]
	bot := a.computeTargetsAll(cfg, 68, 120, false, "", nil, nil, 0, false, 0, false, false, true, 34, true)
	if bot.miniWin.Y+bot.miniWin.H >= bot.media.Y {
		t.Fatalf("expected bottom-anchored mini-window card above pill row: media=%+v mini=%+v", bot.media, bot.miniWin)
	}
}

func TestMiniAdaptiveZoom(t *testing.T) {
	if z := calcMiniAdaptiveZoom(560, false); z != 0.50 {
		t.Fatalf("desktop 560px adaptive zoom = %.2f, want 0.50", z)
	}
	if z := calcMiniAdaptiveZoom(720, false); math.Abs(z-0.64) > 0.01 {
		t.Fatalf("desktop 720px adaptive zoom = %.2f, want ~0.64", z)
	}
	if z := calcMiniAdaptiveZoom(1280, false); z != 1.0 {
		t.Fatalf("desktop 1280px adaptive zoom = %.2f, want 1.00", z)
	}
	if z := calcMiniAdaptiveZoom(360, true); math.Abs(z-0.88) > 0.01 {
		t.Fatalf("mobile 360px adaptive zoom = %.2f, want ~0.88", z)
	}
	if z := calcMiniAdaptiveZoom(420, true); z != 1.0 {
		t.Fatalf("mobile 420px adaptive zoom = %.2f, want 1.00", z)
	}
}

func TestBuildMiniProxyBrowserArgs(t *testing.T) {
	got := buildMiniProxyBrowserArgs(miniSystemProxy{
		Server: "127.0.0.1:7897",
		Bypass: "localhost;127.*;<local>",
		Source: "系统代理",
	})
	want := "--proxy-server=127.0.0.1:7897 --proxy-bypass-list=localhost;127.*;<local> --disable-quic"
	if got != want {
		t.Fatalf("manual proxy args = %q, want %q", got, want)
	}
	if pac := buildMiniProxyBrowserArgs(miniSystemProxy{PacURL: "http://127.0.0.1:7897/pac"}); pac != "--proxy-pac-url=http://127.0.0.1:7897/pac --disable-quic" {
		t.Fatalf("pac proxy args = %q", pac)
	}
	if empty := buildMiniProxyBrowserArgs(miniSystemProxy{}); empty != "" {
		t.Fatalf("expected empty args when no proxy active, got %q", empty)
	}
}

func TestMiniCompactGeometryAndFreeExpand(t *testing.T) {
	wa := miniRect{X: 0, Y: 0, W: 1920, H: 1040}
	for _, rp := range miniRatioPresets {
		cw, ch := calcMiniCompactSize(rp.ID)
		if cw < miniCompactMinW || cw > miniCompactMaxW || ch < miniCompactMinH || ch > miniCompactMaxH {
			t.Fatalf("compact size out of bounds for %s: %dx%d", rp.ID, cw, ch)
		}
		gotRatio := float64(cw) / float64(ch)
		if math.Abs(gotRatio-rp.ratio()) > 0.03 {
			t.Fatalf("compact ratio drifted for %s: got %.4f want %.4f (%dx%d)", rp.ID, gotRatio, rp.ratio(), cw, ch)
		}
	}

	// Entering compact centered preserves center, then freely dragging compact window to a new
	// arbitrary position and expanding restores preCompact size centered at the new free position.
	orig := miniRect{X: 300, Y: 220, W: 560, H: 350}
	compact := calcMiniCompactCardCentered(orig, "16:10", wa)
	origCX, origCY := orig.X+orig.W/2, orig.Y+orig.H/2
	compCX, compCY := compact.X+compact.W/2, compact.Y+compact.H/2
	if math.Abs(float64(origCX-compCX)) > 1 || math.Abs(float64(origCY-compCY)) > 1 {
		t.Fatalf("compact card center shifted: (%d,%d) -> (%d,%d)", origCX, origCY, compCX, compCY)
	}

	// User freely drags compact window to middle-right (not a corner).
	movedCompact := clampMiniCompactToWorkArea(miniRect{X: 1120, Y: 480, W: compact.W, H: compact.H}, wa)
	if movedCompact.X != 1120 || movedCompact.Y != 480 {
		t.Fatalf("free position was unexpectedly altered: %+v", movedCompact)
	}
	expanded := calcMiniExpandCardFromCompact(movedCompact, orig, "16:10", wa)
	if expanded.W != orig.W || expanded.H != orig.H {
		t.Fatalf("expanded dimensions = %dx%d, want %dx%d", expanded.W, expanded.H, orig.W, orig.H)
	}
	expCX, expCY := expanded.X+expanded.W/2, expanded.Y+expanded.H/2
	mvCX, mvCY := movedCompact.X+movedCompact.W/2, movedCompact.Y+movedCompact.H/2
	if math.Abs(float64(expCX-mvCX)) > 1 || math.Abs(float64(expCY-mvCY)) > 1 {
		t.Fatalf("expanded card did not stay centered at moved free position: (%d,%d) vs (%d,%d)", expCX, expCY, mvCX, mvCY)
	}
}

func TestCornerResizeAutoSnapToCompactWithHysteresis(t *testing.T) {
	wa := miniRect{X: 0, Y: 0, W: 1920, H: 1040}
	start := miniRect{X: 400, Y: 240, W: 560, H: 350}
	ax, ay := cornerAnchor(start, cornerBR) // (400, 240)
	ratio := miniRatioPresetByID("16:10").ratio()
	minW := math.Max(miniMinContentW, miniMinContentH*ratio)

	// 1. Normal resize above minW.
	rNorm, rb, snap := solveCornerResizeWithCompact(cornerBR, ax, ay, ax+420, ay+420/ratio, "16:10", wa, false)
	if rb || snap {
		t.Fatalf("expected normal resize, got rb=%v snap=%v rect=%+v", rb, snap, rNorm)
	}

	// 2. Rubber-band resistance between snap enter threshold and minW.
	midW := minW * 0.88
	rRB, rb, snap := solveCornerResizeWithCompact(cornerBR, ax, ay, ax+midW, ay+midW/ratio, "16:10", wa, false)
	if !rb || snap {
		t.Fatalf("expected rubber-band zone, got rb=%v snap=%v rect=%+v", rb, snap, rRB)
	}
	if rRB.W >= int(math.Round(minW)) {
		t.Fatalf("expected rubber-band width slightly below minW (%.0f), got %d", minW, rRB.W)
	}

	// 3. Pulling past enter threshold triggers magnetic auto-snap to compact size at opposite anchor.
	snapW := minW * 0.72
	rSnap, rb, snap := solveCornerResizeWithCompact(cornerBR, ax, ay, ax+snapW, ay+snapW/ratio, "16:10", wa, false)
	if !snap || rb {
		t.Fatalf("expected compact auto-snap, got rb=%v snap=%v rect=%+v", rb, snap, rSnap)
	}
	expCW, expCH := calcMiniCompactSize("16:10")
	if rSnap.W != expCW || rSnap.H != expCH {
		t.Fatalf("snapped size = %dx%d, want compact %dx%d", rSnap.W, rSnap.H, expCW, expCH)
	}
	if rSnap.X != int(ax) || rSnap.Y != int(ay) {
		t.Fatalf("snapped compact card did not anchor at opposite corner (%.0f,%.0f): %+v", ax, ay, rSnap)
	}

	// 4. Hysteresis: slightly pulling back to 0.82*minW stays snapped (no jitter).
	hystW := minW * 0.82
	_, _, stillSnap := solveCornerResizeWithCompact(cornerBR, ax, ay, ax+hystW, ay+hystW/ratio, "16:10", wa, true)
	if !stillSnap {
		t.Fatal("expected hysteresis to keep compact snap active at 0.82*minW")
	}

	// 5. Pulling back out past exit threshold (0.90*minW) cleanly unsnaps.
	exitW := minW * 0.90
	_, rbExit, snapExit := solveCornerResizeWithCompact(cornerBR, ax, ay, ax+exitW, ay+exitW/ratio, "16:10", wa, true)
	if snapExit || !rbExit {
		t.Fatalf("expected unsnap into rubber-band at 0.90*minW, got rb=%v snap=%v", rbExit, snapExit)
	}
}

func TestMiniCompactZoom(t *testing.T) {
	if z := calcMiniCompactZoom(184, false); z != 0.25 {
		t.Fatalf("desktop compact zoom = %.2f, want 0.25", z)
	}
	if z := calcMiniCompactZoom(112, true); math.Abs(z-0.27) > 0.01 {
		t.Fatalf("mobile compact zoom = %.2f, want ~0.27", z)
	}
}

func TestMiniTileReorderAndTabAdaptiveText(t *testing.T) {
	sites := []miniWinSite{
		{Name: "Bing", URL: "https://www.bing.com"},
		{Name: "B站", URL: "https://www.bilibili.com"},
		{Name: "GitHub", URL: "https://github.com"},
		{Name: "知乎", URL: "https://www.zhihu.com"},
	}
	sites = moveMiniWinSite(sites, 0, 2)
	if sites[0].Name != "B站" || sites[1].Name != "GitHub" || sites[2].Name != "Bing" || sites[3].Name != "知乎" {
		t.Fatalf("forward tile reorder wrong: %+v", sites)
	}
	sites = moveMiniWinSite(sites, 3, 1)
	if sites[0].Name != "B站" || sites[1].Name != "知乎" || sites[2].Name != "GitHub" || sites[3].Name != "Bing" {
		t.Fatalf("backward tile reorder wrong: %+v", sites)
	}

	// Bottom browser tab strip width = 334px, gap = 4px:
	// 1 tab -> 334px (text shown), 2 tabs -> 165px (text shown), 3 tabs -> 108px (text shown),
	// 4 tabs -> 80.5px (icon-only), 6 tabs -> 52.3px (icon-only).
	for cnt, wantText := range map[int]bool{1: true, 2: true, 3: true, 4: false, 5: false, 6: false} {
		tabW := (float32(334) - float32(cnt-1)*4) / float32(cnt)
		if got := miniWinTabShowsText(tabW); got != wantText {
			t.Fatalf("cnt=%d (tabW=%.1f) miniWinTabShowsText = %v, want %v", cnt, tabW, got, wantText)
		}
	}

	if m := miniSiteMonogram("GitHub", "https://github.com"); m != "G" {
		t.Fatalf("monogram = %q, want G", m)
	}
	if m := miniSiteMonogram("", "https://www.bilibili.com"); m != "B" {
		t.Fatalf("domain fallback monogram = %q, want B", m)
	}
}

func TestMiniSiteRememberedOpenSize(t *testing.T) {
	wa := miniRect{X: 0, Y: 0, W: 1920, H: 1040}
	if k := miniSiteSizeKey("https://www.bilibili.com/video/BV1xx"); k != "bilibili.com" {
		t.Fatalf("miniSiteSizeKey = %q, want bilibili.com", k)
	}
	if k := miniSiteSizeKey("https://github.com/login"); k != "github.com" {
		t.Fatalf("miniSiteSizeKey = %q, want github.com", k)
	}

	remembered := map[string]miniWinSiteSize{
		"bilibili.com": {RatioID: "16:9", W: 720, H: 405},
		"zhihu.com":    {RatioID: "9:16", W: 360, H: 640},
	}

	// Opening bilibili.com without ratio override restores exact remembered ratio & dimensions.
	rID, w, h := resolveMiniWinOpenSize("https://www.bilibili.com/video/BV999", "", "16:10", "中", remembered, wa)
	if rID != "16:9" || w != 720 || h != 405 {
		t.Fatalf("bilibili remembered open = (%s, %dx%d), want (16:9, 720x405)", rID, w, h)
	}

	// Opening zhihu.com restores portrait 9:16 size.
	rID, w, h = resolveMiniWinOpenSize("https://www.zhihu.com/question/1", "", "16:10", "中", remembered, wa)
	if rID != "9:16" || w != 360 || h != 640 {
		t.Fatalf("zhihu remembered open = (%s, %dx%d), want (9:16, 360x640)", rID, w, h)
	}

	// Explicit ratio override with a different ratio honors the override instead of stale ratio.
	rID, w, h = resolveMiniWinOpenSize("https://www.bilibili.com", "4:3", "16:10", "中", remembered, wa)
	if rID != "4:3" || w != 540 {
		t.Fatalf("override open = (%s, %dx%d), want (4:3, 540x...)", rID, w, h)
	}

	// Unseen host falls back to defaults.
	rID, w, h = resolveMiniWinOpenSize("https://example.com", "", "16:10", "中", remembered, wa)
	if rID != "16:10" || w != 560 || h != 350 {
		t.Fatalf("default open = (%s, %dx%d), want (16:10, 560x350)", rID, w, h)
	}
}

func TestMiniCustomSearchEnginesAndURLDetection(t *testing.T) {
	if miniSearchEngines[0] != "Google" {
		t.Fatalf("default search engine = %q, want Google", miniSearchEngines[0])
	}
	custom := []miniSearchEngine{
		{Name: "DuckDuckGo", URLTemplate: "https://duckduckgo.com/?q=%s"},
		{Name: "Kagi", URLTemplate: "https://kagi.com/search?q={q}"},
		{Name: "Perplexity", URLTemplate: "https://www.perplexity.ai/search?q="},
	}
	names := allMiniSearchEngineNames(custom)
	if len(names) != 6 || names[0] != "Google" || names[3] != "DuckDuckGo" || names[4] != "Kagi" || names[5] != "Perplexity" {
		t.Fatalf("allMiniSearchEngineNames = %v", names)
	}

	if got := normalizeMiniURLWithEngines("rust async", "DuckDuckGo", custom); got != "https://duckduckgo.com/?q=rust+async" {
		t.Fatalf("DuckDuckGo query = %q", got)
	}
	if got := normalizeMiniURLWithEngines("win11", "Kagi", custom); got != "https://kagi.com/search?q=win11" {
		t.Fatalf("Kagi query = %q", got)
	}
	if got := normalizeMiniURLWithEngines("ai", "Perplexity", custom); got != "https://www.perplexity.ai/search?q=ai" {
		t.Fatalf("Perplexity query = %q", got)
	}
	if got := normalizeMiniURLWithEngines("hello", "", custom); got != "https://www.google.com/search?q=hello" {
		t.Fatalf("empty engine should fall back to Google, got %q", got)
	}
	if !looksLikeMiniURL("github.com/egoist/mygo") || !looksLikeMiniURL("localhost:8080") {
		t.Fatal("expected domain/localhost to be detected as URL")
	}
	if looksLikeMiniURL("golang tutorial") || looksLikeMiniURL("你好") {
		t.Fatal("did not expect plain search query to be detected as URL")
	}
}
