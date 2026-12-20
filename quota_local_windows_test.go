package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt in to read the signed-in desktop apps' real quotas. No credentials or
// complete API responses are printed.
func TestLocalQuota(t *testing.T) {
	if os.Getenv("WINISLAND_QUOTA_TEST") != "1" {
		t.Skip("requires signed-in Codex and a running Antigravity hub")
	}
	home := os.Getenv("USERPROFILE")
	ctx := context.Background()
	q, status, ok := fetchCodexQuota(ctx, quotaClient, filepath.Join(home, ".codex", "auth.json"))
	if !ok {
		t.Errorf("codex status=%d", status)
	} else {
		var c codexTail
		c.attach(filepath.Join(home, ".codex", "sessions"))
		c.pump()
		auth, err := os.Stat(filepath.Join(home, ".codex", "auth.json"))
		if err != nil {
			t.Fatal(err)
		}
		h := c.withQuota(time.Now(), q, auth.ModTime())
		t.Log("Codex API", q.quotaShort(), "log", c.snapshot(time.Now()).quotaShort(), "render", h.quotaShort())
		if !h.hasQuota() || h.Source != sourceCodex {
			t.Error("missing Codex")
		}
	}
	dir := filepath.Join(home, ".gemini", "antigravity")
	q, status, ok = fetchAntigravityQuota(ctx, quotaClient, filepath.Join(dir, "daemon"))
	if !ok {
		t.Fatalf("Antigravity status=%d", status)
	}
	var g antigravityTail
	g.attach(filepath.Join(dir, "brain"))
	g.pump()
	h := g.snapshot(time.Now())
	h.applyAntigravityQuota(q)
	primary, _ := h.pillMetrics(agentModes[2])
	t.Log("Antigravity", primary, h.otherGroup, h.otherQuota.quotaShort())
	if !h.hasQuota() || h.Source != sourceAntigravity {
		t.Error("missing Antigravity")
	}
}
