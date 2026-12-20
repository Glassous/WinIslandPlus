package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCodexTailParsing(t *testing.T) {
	var c codexTail
	c.state = harness{Source: sourceCodex, Stage: "idle"}

	lines := []string{
		`{"timestamp":"2026-12-20T08:50:00Z","type":"session_meta","payload":{"model_provider":"openai"}}`,
		`{"timestamp":"2026-12-20T08:50:01Z","type":"turn_context","payload":{"model":"gpt-6.3-astra"}}`,
		`{"timestamp":"2026-12-20T08:50:02Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec"}}`,
		`{"timestamp":"2026-12-20T08:50:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":10000,"cached_input_tokens":8000,"output_tokens":500}}}}`,
	}
	for _, l := range lines {
		c.event([]byte(l))
	}
	now := time.Date(2026, 12, 20, 8, 50, 10, 0, time.UTC)
	snap := c.snapshot(now)

	if snap.Provider != "openai" || snap.Model != "gpt-6.3-astra" {
		t.Fatalf("unexpected meta: provider=%q model=%q", snap.Provider, snap.Model)
	}
	if snap.Stage != "tool" || snap.Tool != "exec" {
		t.Fatalf("unexpected stage/tool: stage=%q tool=%q", snap.Stage, snap.Tool)
	}
	// cached_input_tokens is a subset of input_tokens -> uncached must be 2000.
	if snap.InputTokens != 2000 || snap.CacheReadTokens != 8000 || snap.OutputTokens != 500 {
		t.Fatalf("unexpected tokens: in=%d cache=%d out=%d", snap.InputTokens, snap.CacheReadTokens, snap.OutputTokens)
	}
	if snap.tokens() != 10500 {
		t.Fatalf("expected total 10500 without double counting, got %d", snap.tokens())
	}

	c.event([]byte(`{"timestamp":"2026-12-20T08:50:08Z","type":"event_msg","payload":{"type":"task_complete"}}`))
	if snap := c.snapshot(now); snap.Stage != "done" || snap.Tool != "" {
		t.Fatalf("expected done without tool, got stage=%q tool=%q", snap.Stage, snap.Tool)
	}
}

func TestAntigravityTailDedupe(t *testing.T) {
	var g antigravityTail
	g.state = harness{Source: sourceAntigravity, Provider: "google", Stage: "idle"}

	lines := []string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-20T10:14:13Z"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-20T10:14:14Z","model":"gemini-helium-medium","input_tokens":1000,"cache_read_tokens":0,"output_tokens":100,"tool_calls":[{"name":"run_command"}]}`,
		// Duplicate step_index must not double-count tokens.
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-20T10:14:14Z","model":"gemini-helium-medium","input_tokens":1000,"cache_read_tokens":0,"output_tokens":100,"tool_calls":[{"name":"run_command"}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"2026-12-20T10:14:18Z","model":"gemini-helium-medium","input_tokens":500,"cache_read_tokens":2000,"output_tokens":50}`,
	}
	for _, l := range lines {
		g.event([]byte(l))
	}
	now := time.Date(2026, 12, 20, 10, 14, 20, 0, time.UTC)
	snap := g.snapshot(now)

	if snap.Model != "gemini-helium-medium" {
		t.Fatalf("unexpected model: %q", snap.Model)
	}
	if snap.InputTokens != 1500 || snap.CacheReadTokens != 2000 || snap.OutputTokens != 150 {
		t.Fatalf("unexpected tokens: in=%d cache=%d out=%d", snap.InputTokens, snap.CacheReadTokens, snap.OutputTokens)
	}
	if snap.Stage != "done" || snap.Tool != "" {
		t.Fatalf("expected done after final response without tool calls, got stage=%q tool=%q", snap.Stage, snap.Tool)
	}
}

func TestClaudeTailCostAndStage(t *testing.T) {
	var c claudeTail
	c.state = harness{Source: sourceClaude, Provider: "anthropic", Currency: "USD", Stage: "idle"}

	lines := []string{
		`{"type":"assistant","uuid":"u1","timestamp":"2026-12-01T08:36:27Z","message":{"model":"claude-sonnet-5","stop_reason":"tool_use","usage":{"input_tokens":200,"cache_read_input_tokens":1000,"output_tokens":50}}}`,
		// Duplicate uuid must not double-count.
		`{"type":"assistant","uuid":"u1","timestamp":"2026-12-01T08:36:27Z","message":{"model":"claude-sonnet-5","stop_reason":"tool_use","usage":{"input_tokens":200,"cache_read_input_tokens":1000,"output_tokens":50}}}`,
	}
	for _, l := range lines {
		c.event([]byte(l))
	}
	now := time.Date(2026, 12, 1, 8, 36, 30, 0, time.UTC)
	snap := c.snapshot(now)
	if snap.Stage != "tool" || snap.InputTokens != 200 || snap.CacheReadTokens != 1000 || snap.OutputTokens != 50 {
		t.Fatalf("unexpected pre-cost-state snapshot: %+v", snap)
	}

	c.event([]byte(`{"type":"cost-state","totalCostUSD":1.25,"modelUsage":{"claude-sonnet-5":{"inputTokens":5000,"outputTokens":400,"cacheReadInputTokens":12000}}}`))
	c.event([]byte(`{"type":"system","subtype":"stop_hook_summary","timestamp":"2026-12-01T08:36:29Z"}`))
	snap = c.snapshot(now)
	if snap.Stage != "done" {
		t.Fatalf("expected done, got %q", snap.Stage)
	}
	if snap.InputTokens != 5000 || snap.OutputTokens != 400 || snap.CacheReadTokens != 12000 {
		t.Fatalf("expected cost-state totals, got in=%d out=%d cache=%d", snap.InputTokens, snap.OutputTokens, snap.CacheReadTokens)
	}
	if snap.SessionCost == nil || *snap.SessionCost != 1.25 || snap.Currency != "USD" {
		t.Fatalf("unexpected cost: %v %q", snap.SessionCost, snap.Currency)
	}
}

func TestPickActivePriorityAndPin(t *testing.T) {
	list := []*harness{
		{Source: sourceDsh, Stage: "thinking", UpdatedAtMs: 2000},
		{Source: sourceCodex, Stage: "tool", UpdatedAtMs: 1000},
		{Source: sourceAntigravity, Stage: "thinking", UpdatedAtMs: 3000},
	}
	// Highest stage rank wins even if slightly older.
	if got := pickActive(list, ""); got == nil || got.Source != sourceCodex {
		t.Fatalf("expected codex (tool), got %+v", got)
	}
	// Pinned source wins when present.
	if got := pickActive(list, sourceDsh); got == nil || got.Source != sourceDsh {
		t.Fatalf("expected pinned dsh, got %+v", got)
	}
	// Missing pinned source falls back to priority selection.
	if got := pickActive(list, sourceClaude); got == nil || got.Source != sourceCodex {
		t.Fatalf("expected fallback to codex, got %+v", got)
	}
	// Tie on stage rank picks newest timestamp.
	ties := []*harness{
		{Source: sourceDsh, Stage: "thinking", UpdatedAtMs: 2000},
		{Source: sourceAntigravity, Stage: "thinking", UpdatedAtMs: 3000},
	}
	if got := pickActive(ties, ""); got == nil || got.Source != sourceAntigravity {
		t.Fatalf("expected antigravity (newer), got %+v", got)
	}
}

func TestLegacyConfigDefaultsNewAgentsEnabled(t *testing.T) {
	cfg := config{
		DshEnabled:         true,
		CodexEnabled:       true,
		AntigravityEnabled: true,
		ClaudeEnabled:      true,
	}
	legacyJSON := `{"DshEnabled":false,"PillWidth":72}`
	if err := json.Unmarshal([]byte(legacyJSON), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.DshEnabled {
		t.Fatal("expected DshEnabled to respect legacy false")
	}
	if !cfg.CodexEnabled || !cfg.AntigravityEnabled || !cfg.ClaudeEnabled {
		t.Fatalf("expected new agent flags to stay true on legacy config: %+v", cfg)
	}
}

func TestCodexQuotaAndContext(t *testing.T) {
	var c codexTail
	c.state = harness{Source: sourceCodex, Stage: "idle"}
	line := `{"timestamp":"2026-12-20T08:51:27Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":20000,"cached_input_tokens":15000,"output_tokens":500},"last_token_usage":{"input_tokens":104642,"cached_input_tokens":104251,"output_tokens":166,"total_tokens":104808},"model_context_window":258400},"rate_limits":{"plan_type":"plus","primary":{"used_percent":92.0,"window_minutes":300,"resets_at":1797763822},"secondary":{"used_percent":18.0,"window_minutes":10080,"resets_at":1798329780}}}}`
	c.event([]byte(line))
	snap := c.snapshot(time.Date(2026, 12, 20, 8, 52, 0, 0, time.UTC))

	if snap.ContextUsed != 104808 || snap.ContextWindow != 258400 {
		t.Fatalf("unexpected context: %d/%d", snap.ContextUsed, snap.ContextWindow)
	}
	if snap.contextShort() != "104k/258k" {
		t.Fatalf("unexpected contextShort: %q", snap.contextShort())
	}
	if snap.Quota5hUsed == nil || *snap.Quota5hUsed != 92 {
		t.Fatalf("unexpected 5h quota: %v", snap.Quota5hUsed)
	}
	if snap.QuotaWeekUsed == nil || *snap.QuotaWeekUsed != 18 {
		t.Fatalf("unexpected weekly quota: %v", snap.QuotaWeekUsed)
	}
	if snap.PlanType != "plus" {
		t.Fatalf("unexpected plan type: %q", snap.PlanType)
	}
	if got := snap.quotaShort(); got != "5h 92% · 周 18%" {
		t.Fatalf("unexpected quotaShort: %q", got)
	}
}

func TestMultiIslandSimultaneousTargets(t *testing.T) {
	a := &app{track: track{title: "Song"}}
	sources := []*harness{
		{Source: sourceCodex, Stage: "thinking"},
		{Source: sourceAntigravity, Stage: "tool"},
	}
	cfg := config{Placement: placements[0], Style: styles[1], AgentMode: agentModes[2], PillWidth: 68}

	// Both agents + media collapsed: all 3 sit side-by-side on the pill row without overlap.
	collapsed := a.computeTargetsMulti(cfg, 68, 68, false, "", sources)
	if len(collapsed.agents) != 2 {
		t.Fatalf("expected 2 agent islands, got %d", len(collapsed.agents))
	}
	if collapsed.agents[0].X+collapsed.agents[0].W >= collapsed.agents[1].X {
		t.Fatalf("expected agent 0 left of agent 1: %+v %+v", collapsed.agents[0], collapsed.agents[1])
	}
	if collapsed.agents[1].X+collapsed.agents[1].W >= collapsed.media.X {
		t.Fatalf("expected agent 1 left of media: %+v %+v", collapsed.agents[1], collapsed.media)
	}
	if collapsed.agents[0].Y != collapsed.agents[1].Y || collapsed.agents[1].Y != collapsed.media.Y {
		t.Fatalf("expected all collapsed pills on same Y row")
	}

	// Expanding codex puts codex card on card row, while antigravity and media stay on pill row.
	opened := a.computeTargetsMulti(cfg, 68, 68, false, sourceCodex, sources)
	if opened.agents[0].H != dshCardH || opened.agents[0].Y <= opened.agents[1].Y+opened.agents[1].H {
		t.Fatalf("expected codex card below pill row: codex=%+v agy=%+v", opened.agents[0], opened.agents[1])
	}
	if opened.agents[1].Y != opened.media.Y {
		t.Fatalf("expected remaining collapsed pills on same Y row: agy=%+v media=%+v", opened.agents[1], opened.media)
	}
}

func TestParseCodexWhamUsageAndExpiry(t *testing.T) {
	body := `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1797783776},"secondary_window":{"used_percent":18,"limit_window_seconds":604800,"reset_at":1798329780}}}`
	q, ok := parseCodexWhamUsage([]byte(body))
	if !ok {
		t.Fatal("expected parseCodexWhamUsage to succeed")
	}
	if q.PlanType != "plus" || q.Quota5hUsed == nil || *q.Quota5hUsed != 0 || q.QuotaWeekUsed == nil || *q.QuotaWeekUsed != 18 {
		t.Fatalf("unexpected codex wham quota: %+v", q)
	}

	// Expired 5h window in JSONL snapshot should reset to 0% rather than staying stale.
	var c codexTail
	c.state = harness{Source: sourceCodex, Stage: "idle"}
	line := `{"timestamp":"2026-12-20T08:51:27Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":1000},"model_context_window":200000},"rate_limits":{"primary":{"used_percent":92.0,"window_minutes":300,"resets_at":1797763822},"secondary":{"used_percent":18.0,"window_minutes":10080,"resets_at":1798329780}}}}`
	c.event([]byte(line))
	afterReset := time.Unix(1797763822+60, 0)
	snap := c.snapshot(afterReset)
	if snap.Quota5hUsed == nil || *snap.Quota5hUsed != 0 {
		t.Fatalf("expected expired 5h window to reset to 0, got %v", snap.Quota5hUsed)
	}
	if snap.QuotaWeekUsed == nil || *snap.QuotaWeekUsed != 18 {
		t.Fatalf("expected unexpired weekly window to remain 18, got %v", snap.QuotaWeekUsed)
	}
}

func TestParseClaudeOAuthUsage(t *testing.T) {
	body := `{"five_hour":{"utilization":22.0,"resets_at":"2026-12-20T15:00:00Z"},"seven_day":{"utilization":14.0,"resets_at":"2026-12-27T00:00:00Z"}}`
	q, ok := parseClaudeOAuthUsage([]byte(body))
	if !ok {
		t.Fatal("expected parseClaudeOAuthUsage to succeed")
	}
	if q.Quota5hUsed == nil || *q.Quota5hUsed != 22 || q.QuotaWeekUsed == nil || *q.QuotaWeekUsed != 14 {
		t.Fatalf("unexpected claude oauth quota: %+v", q)
	}
	if q.Quota5hReset == 0 || q.QuotaWeekReset == 0 {
		t.Fatalf("expected reset timestamps to be parsed: 5h=%d week=%d", q.Quota5hReset, q.QuotaWeekReset)
	}
}
