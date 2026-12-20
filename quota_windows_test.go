package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodexWindowIdentity(t *testing.T) {
	// A weekly-only account may return the weekly limit as its primary window.
	q, ok := parseCodexWhamUsage([]byte(`{"rate_limit":{
        "primary_window":{"limit_window_seconds":604800,"used_percent":100,"reset_after_seconds":123},
        "secondary_window":{"limit_window_seconds":86400,"used_percent":45}
    },"code_review_rate_limit":{"primary_window":{"limit_window_seconds":18000,"used_percent":11}}}`))
	if !ok || q.quotaShort() != "剩余 5h -- · 周 0%" || q.QuotaWeekReset != q.FetchedAt.Unix()+123 || q.mostUsed() != q.QuotaWeekUsed {
		t.Fatalf("bad weekly-only quota %s reset=%d", q.quotaShort(), q.QuotaWeekReset)
	}
	for _, body := range []string{
		`{"rate_limit":{"primary_window":{"limit_window_seconds":18000}}}`,
		`{"rate_limit":{"primary_window":{"limit_window_seconds":18000,"used_percent":101}}}`,
		`{"rate_limit":{"primary_window":{"limit_window_seconds":3600,"used_percent":0}}}`,
		`{"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":-5}}}`,
	} {
		if _, ok := parseCodexWhamUsage([]byte(body)); ok {
			t.Errorf("accepted invalid limit %s", body)
		}
	}
}

func TestCodexQuotaFreshness(t *testing.T) {
	var c codexTail
	c.event([]byte(`{"timestamp":"2026-12-20T12:00:01Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","plan_type":"plus","primary":{"used_percent":12,"window_minutes":300}}}}`))
	c.event([]byte(`{"timestamp":"2026-12-20T12:00:02Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex_other","primary":{"used_percent":94,"window_minutes":300}}}}`))
	c.event([]byte(`{"timestamp":"2026-12-20T12:00:03Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"window_minutes":300}}}}`))
	now := time.Date(2026, 12, 20, 12, 0, 5, 0, time.UTC)
	q, _ := parseCodexWhamUsage([]byte(`{"plan_type":"plus","rate_limit":{"primary_window":{"limit_window_seconds":18000,"used_percent":11},"secondary_window":{"limit_window_seconds":604800,"used_percent":21}}}`))
	q.FetchedAt = now.Add(-5 * time.Second)
	if got := c.withQuota(now, q, time.Time{}).quotaShort(); got != "剩余 5h 88% · 周 79%" {
		t.Errorf("newer log %s", got)
	}
	q.PlanType = "pro"
	if got := c.withQuota(now, q, time.Time{}).quotaShort(); got != "剩余 5h 89% · 周 79%" {
		t.Errorf("different plan %s", got)
	}
	q.PlanType = "plus"
	q.FetchedAt = now
	if got := c.withQuota(now, q, time.Time{}).quotaShort(); got != "剩余 5h 89% · 周 79%" {
		t.Errorf("newer API %s", got)
	}
	if c.withQuota(now, quotaSnapshot{}, now).hasQuota() {
		t.Error("old login's session resurrected")
	}
	if c.snapshot(now.Add(time.Hour)).hasQuota() {
		t.Error("stale session resurrected")
	}
}

func TestAntigravityPools(t *testing.T) {
	q, ok := parseAntigravityQuota([]byte(`{"response":{"groups":[
        {"buckets":[{"bucketId":"3p-weekly","remainingFraction":0.71},{"bucketId":"3p-5h","remainingFraction":1}]},
        {"buckets":[{"bucketId":"gemini-5h","window":"5h","remainingFraction":0.8855814,"resetTime":"2026-12-20T13:58:49Z"},
                    {"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0.9896942},
                    {"bucketId":"other-weekly","remainingFraction":0.22}]}
    ]}}`))
	if !ok || q.Quota5hReset == 0 {
		t.Fatal("no Gemini quota or reset")
	}
	for _, tc := range []struct{ model, primary, secondary string }{
		{"gemini-helium-medium", "Gemini 剩余 5h 89% · 周 99%", "剩余 5h 100% · 周 71%"},
		{"Claude Sonnet", "Claude/GPT 剩余 5h 100% · 周 71%", "剩余 5h 89% · 周 99%"},
		{"gpt-5", "Claude/GPT 剩余 5h 100% · 周 71%", "剩余 5h 89% · 周 99%"},
	} {
		h := harness{Source: sourceAntigravity, Model: tc.model}
		h.applyAntigravityQuota(q)
		primary, _ := h.pillMetrics(agentModes[2])
		if primary != tc.primary || h.otherQuota.quotaShort() != tc.secondary {
			t.Errorf("%s got %s and %s", tc.model, primary, h.otherQuota.quotaShort())
		}
		a := app{}
		targets := a.computeTargetsMulti(config{Placement: placements[3]}, 68, 68, false, sourceAntigravity, []*harness{&h})
		if r := targets.agents[0]; r.H < dshCardH+42 || r.Y < 0 {
			t.Errorf("quota rows clipped %+v", r)
		}
	}
}

func TestAntigravityExhausted(t *testing.T) {
	q, ok := parseAntigravityQuota([]byte(`{"response":{"groups":[{"buckets":[
        {"bucketId":"gemini-weekly","window":"weekly","resetTime":"2026-12-27T10:00:00Z"},
        {"bucketId":"gemini-5h","disabled":true,"remainingFraction":1},
        {"bucketId":"3p-weekly","remainingAmount":"500"},
        {"bucketId":"3p-5h","remainingFraction":1.5}
    ]}]}}`))
	if !ok || q.quotaShort() != "剩余 5h -- · 周 0%" || q.thirdParty.hasQuota() {
		t.Fatalf("bad exhausted quota %s, %s", q.quotaShort(), q.thirdParty.quotaShort())
	}
}

func TestQuotaCacheResetAndBackoff(t *testing.T) {
	now := time.Unix(1700000000, 0)
	q := quotaSnapshot{FetchedAt: now}
	q.set(fiveHours, new(55.0), now.Unix()+10)
	q.set(oneWeek, new(95.0), now.Unix()+300)
	q.thirdParty.set(fiveHours, new(0.0), now.Unix()+5)
	path := t.TempDir()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	p := quotaPoller{modified: st.ModTime()}
	p.accept(quotaResult{q, 200, true}, now, time.Minute)
	if p.next != now.Add(5*time.Second) {
		t.Fatalf("missed earliest reset: %s", p.next)
	}
	p.accept(quotaResult{status: 429}, now, time.Minute)
	if p.next.Before(now.Add(5 * time.Minute)) {
		t.Fatal("no backoff")
	}
	newer := p.refresh(context.Background(), now.Add(11*time.Second), path, time.Minute, nil)
	if newer.Quota5hUsed != nil || newer.thirdParty.hasQuota() || newer.QuotaWeekUsed == nil {
		t.Error("expired cache windows still present or valid week lost")
	}
	if p.refresh(context.Background(), now.Add(3*time.Minute), path, time.Minute, nil).hasQuota() {
		t.Error("stale cache retained")
	}
	p.accept(quotaResult{status: 401}, now, time.Minute)
	if p.cached.hasQuota() {
		t.Error("retained unauthorized account")
	}
}

type quotaRoundTrip func(*http.Request) (*http.Response, error)

func (rt quotaRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func TestClaudeQuotaRequest(t *testing.T) {
	cred := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(cred, []byte(`{"claudeAiOauth":{"accessToken":"fake"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: quotaRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.anthropic.com/api/oauth/usage" || req.Header.Get("Authorization") != "Bearer fake" || req.Header.Get("anthropic-beta") != "oauth-2025-04-20" {
			t.Fatal("unexpected OAuth request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":91.2,"resets_at":"2026-12-27T08:00:00.000+08:00"},"seven_day_sonnet":{"utilization":1}}`))}, nil
	})}
	q, status, ok := fetchClaudeQuota(context.Background(), client, cred)
	if !ok || status != 200 || q.quotaShort() != "剩余 5h 100% · 周 9%" || q.QuotaWeekReset != time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("Claude status=%d %s", status, q.quotaShort())
	}
	if _, ok := parseClaudeOAuthUsage([]byte(`{"five_hour":null,"seven_day":{"utilization":null}}`)); ok {
		t.Error("missing utilization reported as zero")
	}
}

func TestQuotaProxy(t *testing.T) {
	if httpsProxyServer("http=localhost:123;https=localhost:456") != "localhost:456" || httpsProxyServer("localhost:789") != "localhost:789" || httpsProxyServer("http=localhost:123") != "" {
		t.Fatal("wrong system proxy")
	}
	t.Setenv("HTTPS_PROXY", "http://localhost:456")
	t.Setenv("HTTP_PROXY", "http://localhost:123")
	t.Setenv("NO_PROXY", "api.anthropic.com")
	for _, url := range []string{"http://127.0.0.1:456/", "https://api.anthropic.com/"} {
		req, _ := http.NewRequest("GET", url, nil)
		if proxy, _ := quotaProxy(req); proxy != nil {
			t.Fatalf("unexpected proxy for %s", url)
		}
	}
	req, _ := http.NewRequest("GET", "https://chatgpt.com/", nil)
	if proxy, _ := quotaProxy(req); proxy == nil || proxy.Host != "localhost:456" {
		t.Fatal("missing environment proxy")
	}
}

func TestQuotaWithoutTranscriptAndStatusOverride(t *testing.T) {
	empty := t.TempDir()
	var c codexTail
	var g antigravityTail
	var cl claudeTail
	c.attach(empty)
	g.attach(empty)
	cl.attach(empty)
	if c.state.Source != sourceCodex || g.state.Source != sourceAntigravity || cl.state.Source != sourceClaude {
		t.Fatal("missing source with no transcript")
	}
	var ov harness
	if err := json.Unmarshal([]byte(`{"Quota5hUsed":0}`), &ov); err != nil {
		t.Fatal(err)
	}
	c.state.set(fiveHours, new(25.0), 123)
	c.state.set(oneWeek, new(18.0), 456)
	h := mergeStatus(&ov, c.state)
	if h.quotaShort() != "剩余 5h 100% · 周 82%" || h.Quota5hReset != 0 || h.QuotaWeekReset != 456 {
		t.Errorf("override %s", h.quotaShort())
	}
}
