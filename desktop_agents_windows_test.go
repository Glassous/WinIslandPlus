package main

import (
	"bytes"
	"context"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDesktopRegistry(t *testing.T) {
	old := root
	root = t.TempDir()
	t.Cleanup(func() { root = old })
	if err := os.WriteFile(filepath.Join(root, "settings-mygo.json"), []byte(`{"ClaudeEnabled":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load()
	if err != nil || len(enabledDesktops(&cfg)) != 7 || cfg.ClaudeEnabled {
		t.Fatalf("legacy settings: %+v, %v", cfg, err)
	}
	for _, tc := range []struct{ name, id, label string }{
		{"Cursor.exe", sourceGrok, "Grok Build"}, {"Grok Build.exe", sourceGrok, "Grok Build"},
		{"WorkBuddy-app.exe", sourceWorkBuddy, "WorkBuddy CN"},
		{"CodeBuddy CN.exe", sourceCodeBuddy, "WorkBuddy Code CN"}, {"CodeBuddy.exe", sourceCodeBuddy, "WorkBuddy Code CN"},
		{"Trae CN.exe", sourceTrae, "Trae CN"}, {"Qoder CN.exe", sourceQoder, "Qoder CN"},
		{"Qoder CN IDE.exe", sourceQoder, "Qoder CN"},
		{"OpenCode.exe", sourceOpenCode, "OpenCode"}, {"ZCode.exe", sourceZCode, "ZCode"},
	} {
		h := harness{Source: desktopProcess(tc.name)}
		if h.Source != tc.id || h.sourceLabel() != tc.label {
			t.Errorf("wrong identity %s: %s", tc.name, h.sourceLabel())
		}
	}
	for _, name := range []string{"Trae.exe", "Qoder.exe", "WorkBuddyUpdateService.exe"} {
		if desktopProcess(name) != "" {
			t.Errorf("unrelated process %s", name)
		}
	}
	for _, agent := range desktopAgents {
		data, err := desktopIcons.ReadFile("assets/icons/" + agent.icon + ".png")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			t.Errorf("bad icon %s: %v", agent.id, err)
		}
		*agent.enabled(&cfg) = false
	}
	if len(enabledDesktops(&cfg)) != 0 {
		t.Fatal("disabled agents still active")
	}
}

func TestWorkBuddyUsage(t *testing.T) {
	d := desktopSession{id: sourceWorkBuddy, state: harness{Source: sourceWorkBuddy}}
	l := []byte(`{"type":"function_call","name":"Read","timestamp":1796400956224,"providerData":{"model":"deepseek","messageId":"a","rawUsage":{"credit":1.25}},"message":{"usage":{"input_tokens":100,"output_tokens":7,"cache_read_input_tokens":85}}}`)
	d.workBuddyEvent(l)
	d.workBuddyEvent(l)
	if h := d.state; h.Stage != "tool" || h.Tool != "Read" || h.Model != "deepseek" || h.tokens() != 107 || h.InputTokens != 15 || h.money() != "会话 1.25 积分" {
		t.Fatalf("bad workbuddy values %+v", h)
	}
	d.workBuddyEvent([]byte(`{"type":"acp-terminal-state","timestamp":1796400978253,"stopReason":"end_turn"}`))
	d.workBuddyEvent([]byte(`{"type":"context-usage","contextTokens":121}`))
	if d.state.Stage != "done" || d.state.ContextUsed != 121 {
		t.Fatal(d.state)
	}
}

func TestQoderSession(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".qoder-cn", "projects", "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "session.jsonl")
	data := `{"type":"runtime-config","model":"model-a","timestamp":1796278245281}
{"type":"assistant","timestamp":"2026-12-03T07:19:37Z","message":{"content":[{"type":"tool_use","name":"Read"}],"usage":{"request_id":"r","credits":2.25,"context_usage_ratio":0.42}}}
{"type":"assistant","timestamp":"2026-12-03T07:19:38Z","message":{"stop_reason":"end_turn","usage":{"request_id":"r","credits":2.25}}}
`
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	d := desktopSession{id: sourceQoder}
	now := time.Date(2026, 12, 3, 7, 19, 39, 0, time.UTC)
	d.scan(home, "", true, now)
	h := d.snapshot(context.Background(), now)
	if h.Source != sourceQoder || h.Stage != "done" || h.Model != "model-a" || h.contextShort() != "42.0%" || h.money() != "会话 2.25 积分" {
		t.Fatal(h, h.money(), h.contextShort())
	}
	if got, _ := h.pillMetrics(agentModes[2]); got != "会话 2.25 积分" {
		t.Fatal(got)
	}
	d.scan(home, "", false, now)
	if d.tail.path != "" || d.state.SessionCost != nil {
		t.Fatal("retained desktop after exit")
	}
}

func TestTraeSessionDiagnostics(t *testing.T) {
	d := desktopSession{id: sourceTrae}
	feed := func(line string) { d.traeEvent([]byte("2026-12-20T19:20:37.735+08:00 [info] [ai-chat/v2] " + line)) }
	feed(`[stream-diagnostics][context] startStream entry {"sessionId":"s","options":{"requestTracking":{"model":"m"}}}`)
	feed(`[stream-diagnostics][sse-summary] plan item first observed {"toolCallName":"Grep"}`)
	if d.state.Stage != "tool" || d.state.Tool != "Grep" || d.state.Model != "m" || d.state.UpdatedAtMs == 0 {
		t.Fatal(d.state)
	}
	feed(`[stream-diagnostics][done] done received {"sessionId":"s","agentMessageId":"turn"}`)
	for _, line := range []string{
		`{"session_id":"s","agent_message_id":"turn","usage_summary":"0.60"}`,
		`{"session_id":"s","agent_message_id":"turn","usage_summary":"0.60"}`,
		`{"session_id":"s","agent_message_id":"older","usage_summary":"9.60"}`,
		`{"session_id":"different","agent_message_id":"turn","usage_summary":"8.60"}`,
	} {
		feed("event:  cn_session_usage_tail ; params:  " + line)
	}
	if d.state.Stage != "done" || d.state.money() != "本轮 0.60 积分" {
		t.Fatal(d.state, d.state.money())
	}
}

func TestGrokAccountAndComposer(t *testing.T) {
	h := parseGrokComposer(`{"status":"running","modelConfig":{"modelName":"grok"},"contextTokensUsed":12000,"contextTokenLimit":128000,"hasBlockingPendingActions":true}`)
	if h.Stage != "waiting" || h.contextShort() != "12k/128k" || h.Model != "grok" {
		t.Fatal(h)
	}
	q, ok := parseGrokQuota([]byte(`{"planUsage":{"totalPercentUsed":24.5},"billingCycleStart":"2026-11-01T00:00:00Z","billingCycleEnd":"2026-12-01T00:00:00Z"}`))
	if !ok || q.hasQuota() || q.period == nil || q.period.used != 24.5 {
		t.Fatal("billing month incorrectly treated as a week")
	}
	q, ok = parseGrokQuota([]byte(`{"planUsage":{"totalPercentUsed":0},"billingCycleStart":"1796400000000","billingCycleEnd":"1797004800000"}`))
	if !ok || q.QuotaWeekUsed == nil || *q.QuotaWeekUsed != 0 || q.Quota5hUsed != nil {
		t.Fatal("invalid weekly window")
	}
	if _, ok := parseGrokQuota([]byte(`{"planUsage":{"apiPercentUsed":20}}`)); ok {
		t.Fatal("partial pool treated as total")
	}
}

func TestGrokBillingPeriods(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	body := []byte(`{"subscriptionTier":"Premium","config":{
		"creditUsagePercent":4,"productUsage":[{"product":"GrokBuild","usagePercent":1}],
		"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2026-12-20T12:00:00Z","end":"2026-12-28T00:00:00Z"}}}`)
	q, ok := parseGrokBilling(body, now)
	if !ok || q.QuotaWeekUsed == nil || *q.QuotaWeekUsed != 4 || q.Quota5hUsed != nil ||
		q.QuotaWeekReset != time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC).Unix() || q.PlanType != "Premium" {
		t.Fatalf("weekly billing was not parsed correctly: %+v", q)
	}
	h := harness{Source: sourceGrok, quotaWindows: q.quotaWindows}
	if got, _ := h.pillMetrics(agentModes[2]); got != "周剩余 96%" {
		t.Fatalf("weekly meter: %q", got)
	}

	body = []byte(`{"config":{"currentPeriod":{
		"type":"USAGE_PERIOD_TYPE_MONTHLY","start":"2026-12-01T00:00:00Z","end":"2027-01-01T00:00:00Z"}}}`)
	q, ok = parseGrokBilling(body, now)
	if !ok || q.period == nil || q.period.used != 0 || q.hasQuota() {
		t.Fatalf("active monthly cycle with default zero: %+v", q)
	}
	if _, ok := parseGrokBilling(body, now.AddDate(0, 1, 0)); ok {
		t.Fatal("accepted an expired billing cycle")
	}
	if _, ok := parseGrokBilling([]byte(`{"config":{}}`), now); ok {
		t.Fatal("accepted a missing billing cycle")
	}
}

func TestCrowdedAgentRow(t *testing.T) {
	a := app{track: track{title: "Song"}}
	sources := []*harness{{Source: sourceDsh}, {Source: sourceCodex}, {Source: sourceAntigravity}, {Source: sourceClaude}}
	for _, agent := range desktopAgents {
		sources = append(sources, &harness{Source: agent.id})
	}
	sources[7].Stage = "waiting"
	for _, mode := range agentModes {
		if mode == agentModes[5] {
			continue // stacked mode intentionally overlaps cards when collapsed
		}
		cfg := config{Placement: placements[0], AgentMode: mode}
		targets := a.computeTargetsMulti(cfg, 96, 400, false, "", sources)
		var end float32
		for i, r := range targets.agents {
			if r.X < end || r.W < 48 {
				t.Fatalf("%s overlapping or missing pill %d %+v", mode, i, r)
			}
			end = r.X + r.W
		}
		if targets.media.X < end || targets.media.X+targets.media.W > width || targets.agents[7].W != agentPillWidth(mode, sources[7]) {
			t.Fatalf("crowded mode %q %+v", mode, targets)
		}
	}
}
