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
		dsh:   &harness{Source: sourceDsh, Stage: "thinking"},
	}
	cfg := config{Placement: placements[0], Style: styles[1], PillWidth: 68}

	// Both collapsed: DSH pill left + media circle right on same pill row.
	collapsed := a.computeTargets(cfg, 68, 68, false, false)
	if !collapsed.mediaCircle {
		t.Fatal("expected media island to be circular when both islands coexist and collapsed")
	}
	if len(collapsed.agents) != 1 {
		t.Fatalf("expected 1 agent island, got %d", len(collapsed.agents))
	}
	if collapsed.agents[0].Y != collapsed.media.Y {
		t.Fatalf("expected same pill row Y, got dsh=%v media=%v", collapsed.agents[0].Y, collapsed.media.Y)
	}
	if collapsed.media.W != collapsed.media.H {
		t.Fatalf("expected circular media bounds, got %vx%v", collapsed.media.W, collapsed.media.H)
	}
	if collapsed.agents[0].X+collapsed.agents[0].W >= collapsed.media.X {
		t.Fatalf("expected dsh pill to the left of media circle")
	}

	// Media expanded: media moves below DSH onto card row.
	mediaOpen := a.computeTargets(cfg, 68, 68, true, false)
	if mediaOpen.media.Y <= mediaOpen.agents[0].Y+mediaOpen.agents[0].H {
		t.Fatalf("expected media card below dsh pill: dsh=%+v media=%+v", mediaOpen.agents[0], mediaOpen.media)
	}
	if mediaOpen.media.W != cardWidth || mediaOpen.media.H != cardHeight {
		t.Fatalf("unexpected media card size: %vx%v", mediaOpen.media.W, mediaOpen.media.H)
	}

	// DSH expanded: DSH moves below media onto card row with compact card height.
	dshOpen := a.computeTargets(cfg, 68, 68, false, true)
	if dshOpen.agents[0].Y <= dshOpen.media.Y+dshOpen.media.H {
		t.Fatalf("expected dsh card below media pill: media=%+v dsh=%+v", dshOpen.media, dshOpen.agents[0])
	}
	if dshOpen.agents[0].H != dshCardH {
		t.Fatalf("expected compact dsh card height %v, got %v", dshCardH, dshOpen.agents[0].H)
	}

	// Bottom anchored: card row sits above pill row.
	bottomCfg := config{Placement: placements[3], Style: styles[1], PillWidth: 68}
	bottomOpen := a.computeTargets(bottomCfg, 68, 68, true, false)
	if bottomOpen.media.Y+bottomOpen.media.H >= bottomOpen.agents[0].Y {
		t.Fatalf("expected media card above dsh pill when bottom-anchored: media=%+v dsh=%+v", bottomOpen.media, bottomOpen.agents[0])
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

func TestStageColorDistinct(t *testing.T) {
	stages := []string{"idle", "thinking", "tool", "waiting", "done", "error", "retrying", "compacting"}
	seen := make(map[string]string)
	for _, s := range stages {
		c := stageColor(s)
		key := string(rune(c.R)) + "," + string(rune(c.G)) + "," + string(rune(c.B))
		if prev, ok := seen[key]; ok {
			t.Fatalf("stage %q shares color with %q", s, prev)
		}
		seen[key] = s
	}
}

func TestHasQuotaRing(t *testing.T) {
	u5 := 35.0
	uw := 72.0
	cost := 0.6

	if !(harness{Source: sourceCodex, Quota5hUsed: &u5, QuotaWeekUsed: &uw}).hasQuotaRing() {
		t.Fatal("expected quota ring for 5h+weekly quota")
	}
	if !(harness{Source: sourceCodex, Quota5hUsed: &u5}).hasQuotaRing() {
		t.Fatal("expected quota ring for 5h-only quota")
	}
	if (harness{Source: sourceTrae, SessionCost: &cost, Currency: "积分"}).hasQuotaRing() {
		t.Fatal("expected no quota ring for credits-only agent")
	}
	if (harness{Source: sourceAntigravity}).hasQuotaRing() {
		t.Fatal("expected no quota ring when quota fetch failed")
	}
	if !(harness{Source: sourceGrok, periodUsage: &periodQuota{used: 20}}).hasQuotaRing() {
		t.Fatal("expected quota ring for desktop period percentage quota")
	}
	bad := 150.0
	if (harness{Source: sourceCodex, Quota5hUsed: &bad}).hasQuotaRing() {
		t.Fatal("expected no quota ring for invalid quota value")
	}
}

func TestMeasureAgentPillWidthSymmetric(t *testing.T) {
	u5 := 37.0
	uw := 24.0
	h := &harness{Source: sourceCodex, Stage: "thinking", Quota5hUsed: &u5, QuotaWeekUsed: &uw}
	mockMeasure := func(s string, sz float32) float32 {
		return float32(len([]rune(s))) * sz * 0.55
	}
	wQuota := measureAgentPillWidth(agentModes[2], h, true, mockMeasure)
	if wQuota >= agentPillWidth(agentModes[2], h) {
		t.Fatalf("expected measured quota pill width (%v) to be tighter than legacy fixed width (%v)", wQuota, agentPillWidth(agentModes[2], h))
	}
	wSimple := measureAgentPillWidth(agentModes[3], h, true, mockMeasure)
	if wSimple != pillPadX*2+pillIconSize+pillRingGap+pillRingSize {
		t.Fatalf("expected simple quota ring width %v, got %v", pillPadX*2+pillIconSize+pillRingGap+pillRingSize, wSimple)
	}
	wIcon := measureAgentPillWidth(agentModes[4], h, true, mockMeasure)
	if wIcon != pillPadX*2+pillIconSize {
		t.Fatalf("expected symmetric icon-only width %v, got %v", pillPadX*2+pillIconSize, wIcon)
	}
}

func TestSimpleQuotaKeepsMediaPillFull(t *testing.T) {
	u5 := 40.0
	a := &app{track: track{title: "Song"}}
	sources := []*harness{
		{Source: sourceCodex, Stage: "thinking", Quota5hUsed: &u5},
	}
	cfg := config{Placement: placements[0], Style: styles[1], AgentMode: agentModes[3], PillWidth: 68}
	tgt := a.computeTargetsMulti(cfg, 68, 68, false, "", sources)
	if tgt.mediaCircle {
		t.Fatal("expected media island to stay full pill in simple quota mode")
	}
	if tgt.media.W != 68 {
		t.Fatalf("expected full media pill width 68, got %v", tgt.media.W)
	}
}
