package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestDesktopLocal(t *testing.T) {
	if os.Getenv("WINISLAND_DESKTOP_TEST") != "1" {
		t.Skip("uses local desktop sessions")
	}
	flags := detectRunningAgents()
	now := time.Now()
	for _, agent := range desktopAgents {
		d := desktopSession{id: agent.id}
		d.scan(os.Getenv("USERPROFILE"), os.Getenv("APPDATA"), true, now)
		if agent.id == sourceGrok {
			var q quotaSnapshot
			var status int
			var ok bool
			authPath := grokAuthPath(d.home)
			if info, err := os.Stat(authPath); err == nil {
				q, status, ok = fetchGrokBilling(context.Background(), quotaClient, authPath)
				d.quota.modified = info.ModTime()
				if !ok {
					t.Errorf("signed-in Grok CLI billing unavailable (status %d)", status)
				}
			} else {
				q, status, ok = fetchGrokQuota(context.Background(), quotaClient, d.db)
			}
			t.Logf("Grok status=%d ok=%t period=%t", status, ok, q.period != nil)
			if q.QuotaWeekReset > 0 {
				t.Logf("Grok weekly reset=%s", time.Unix(q.QuotaWeekReset, 0).Local().Format(time.RFC3339))
			}
			d.quota.next = now.Add(time.Hour)
			if ok {
				d.quota.cached = q
			}
		}
		h := d.snapshot(context.Background(), now)
		pill, _ := h.pillMetrics(agentModes[2])
		t.Logf("%s running=%v stage=%s model=%v context=%s tokens=%v credits=%s pill=%s updated=%v", agent.label, flags.desktop[d.id], h.Stage, h.Model != "", h.contextShort(), h.tokens() > 0, h.money(), pill, h.UpdatedAtMs > 0)
		if h.Source != agent.id || h.UpdatedAtMs == 0 {
			t.Errorf("missing local session metadata for %s", agent.label)
		}
	}
}
