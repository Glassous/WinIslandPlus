package main

import (
	"testing"
)

func TestLyricsCurrentAndNext(t *testing.T) {
	raw := "[00:01.00]First line\n[00:04.00]Second line\n[00:08.00]Third line"
	l := lyrics{Lines: parse(raw)}
	if len(l.Lines) != 3 {
		t.Fatalf("expected 3 lines, got %d", len(l.Lines))
	}
	v, end := l.current(2000)
	if v.Text != "First line" || end != 4000 {
		t.Fatalf("unexpected current: %q end=%d", v.Text, end)
	}
	next, _ := l.current(end)
	if next.Text != "Second line" {
		t.Fatalf("unexpected next line: %q", next.Text)
	}
}

func TestComputeTargetsVerticalDualIsland(t *testing.T) {
	a := &app{
		track: track{title: "Song"},
		dsh:   &harness{Stage: "thinking"},
	}
	cfg := config{Placement: placements[0], Style: styles[1], PillWidth: 68}

	// Both collapsed: DSH pill left + media circle right on same pill row.
	collapsed := a.computeTargets(cfg, 68, 68, false, false)
	if !collapsed.mediaCircle {
		t.Fatal("expected media island to be circular when both islands coexist and collapsed")
	}
	if collapsed.dsh.Y != collapsed.media.Y {
		t.Fatalf("expected same pill row Y, got dsh=%v media=%v", collapsed.dsh.Y, collapsed.media.Y)
	}
	if collapsed.media.W != collapsed.media.H {
		t.Fatalf("expected circular media bounds, got %vx%v", collapsed.media.W, collapsed.media.H)
	}
	if collapsed.dsh.X+collapsed.dsh.W >= collapsed.media.X {
		t.Fatalf("expected dsh pill to the left of media circle")
	}

	// Media expanded: media moves below DSH onto card row.
	mediaOpen := a.computeTargets(cfg, 68, 68, true, false)
	if mediaOpen.media.Y <= mediaOpen.dsh.Y+mediaOpen.dsh.H {
		t.Fatalf("expected media card below dsh pill: dsh=%+v media=%+v", mediaOpen.dsh, mediaOpen.media)
	}
	if mediaOpen.media.W != cardWidth || mediaOpen.media.H != cardHeight {
		t.Fatalf("unexpected media card size: %vx%v", mediaOpen.media.W, mediaOpen.media.H)
	}

	// DSH expanded: DSH moves below media onto card row with compact 88px height.
	dshOpen := a.computeTargets(cfg, 68, 68, false, true)
	if dshOpen.dsh.Y <= dshOpen.media.Y+dshOpen.media.H {
		t.Fatalf("expected dsh card below media pill: media=%+v dsh=%+v", dshOpen.media, dshOpen.dsh)
	}
	if dshOpen.dsh.H != dshCardH {
		t.Fatalf("expected compact dsh card height %v, got %v", dshCardH, dshOpen.dsh.H)
	}

	// Bottom anchored: card row sits above pill row.
	bottomCfg := config{Placement: placements[3], Style: styles[1], PillWidth: 68}
	bottomOpen := a.computeTargets(bottomCfg, 68, 68, true, false)
	if bottomOpen.media.Y+bottomOpen.media.H >= bottomOpen.dsh.Y {
		t.Fatalf("expected media card above dsh pill when bottom-anchored: media=%+v dsh=%+v", bottomOpen.media, bottomOpen.dsh)
	}
}

func TestNeedsLyricsLookup(t *testing.T) {
	old := track{player: "p", title: "A", artist: "X", duration: 210000}
	if needsLyricsLookup(old, old) {
		t.Fatal("same track should not re-trigger lookup")
	}
	if !needsLyricsLookup(old, track{player: "p", title: "B", artist: "X", duration: 210000}) {
		t.Fatal("changed title must trigger lookup")
	}
	if !needsLyricsLookup(track{player: "p", title: "A", duration: 0}, old) {
		t.Fatal("duration appearing must trigger lookup")
	}
	if !needsLyricsLookup(old, track{player: "p", title: "A", artist: "X", duration: 240000}) {
		t.Fatal("large duration jump from stale metadata must re-trigger lookup")
	}
	if needsLyricsLookup(old, track{player: "p", title: "A", artist: "X", duration: 211000}) {
		t.Fatal("small duration jitter should not re-trigger lookup")
	}
}
