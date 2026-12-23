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
		{"", "Bing", "https://www.bing.com"},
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
