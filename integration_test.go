package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClaudeTailToolAndError(t *testing.T) {
	var c claudeTail
	c.attachPath("")
	c.state = harness{Source: sourceClaude, Provider: "anthropic", Currency: "USD", Stage: "idle"}
	lines := []string{
		`{"type":"custom-title","customTitle":"Fix lyrics drift","sessionId":"s-123"}`,
		`{"type":"assistant","uuid":"u1","timestamp":"2026-12-20T10:00:00Z","cwd":"D:\\proj\\winisland","gitBranch":"main","perTurnEffort":"high","permissionMode":"ask","message":{"model":"claude-sonnet-5","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}}],"usage":{"input_tokens":100,"cache_read_input_tokens":900,"output_tokens":20}}}`,
		`{"type":"cost-state","totalCostUSD":0.42,"totalDuration":72000,"totalAPIDuration":45000,"totalLinesAdded":12,"totalLinesRemoved":3,"modelUsage":{"claude-sonnet-5":{"inputTokens":1000,"outputTokens":200,"cacheReadInputTokens":5000}}}`,
	}
	for _, l := range lines {
		c.event([]byte(l))
	}
	now := time.Date(2026, 12, 20, 10, 0, 10, 0, time.UTC)
	s := c.snapshot(now)
	if s.Stage != "tool" || s.Tool != "Bash" || s.PendingSummary != "go test ./..." {
		t.Fatalf("expected tool Bash with summary, got stage=%s tool=%q sum=%q", s.Stage, s.Tool, s.PendingSummary)
	}
	if s.SessionTitle != "Fix lyrics drift" || s.GitBranch != "main" || s.ReasoningEffort != "high" || s.LinesAdded != 12 || s.LinesRemoved != 3 || s.DurationMs != 72000 {
		t.Fatalf("missing enriched metadata: %+v", s)
	}

	c.event([]byte(`{"type":"system","subtype":"api_error","timestamp":"2026-12-20T10:00:11Z","retryAttempt":2,"retryInMs":4000}`))
	if got := c.snapshot(now.Add(2 * time.Second)); got.Stage != "retrying" || got.RetryAttempt != 2 || got.label() != "重试 #2" {
		t.Fatalf("expected retrying #2, got %+v (%s)", got, got.label())
	}

	c.event([]byte(`{"type":"system","subtype":"stop_hook_summary","timestamp":"2026-12-20T10:00:12Z","hookErrors":["hook failed"]}`))
	if got := c.snapshot(now.Add(3 * time.Second)); got.Stage != "error" || got.LastError != "hook failed" {
		t.Fatalf("expected error from hookErrors, got %+v", got)
	}
}

func TestCodexTailEnriched(t *testing.T) {
	var c codexTail
	c.state = harness{Source: sourceCodex, Stage: "idle"}
	lines := []string{
		`{"timestamp":"2026-12-20T10:00:00Z","type":"session_meta","payload":{"id":"thr-1","cwd":"D:\\repo","model_provider":"openai","git":{"branch":"feat/ui"}}}`,
		`{"timestamp":"2026-12-20T10:00:01Z","type":"turn_context","payload":{"model":"gpt-6.3","effort":"xhigh","approval_policy":"on-request"}}`,
		`{"timestamp":"2026-12-20T10:00:02Z","type":"event_msg","payload":{"type":"exec_approval_request","command":["rm","-rf","dist"]}}`,
	}
	for _, l := range lines {
		c.event([]byte(l))
	}
	now := time.Date(2026, 12, 20, 10, 0, 5, 0, time.UTC)
	s := c.snapshot(now)
	if s.SessionID != "thr-1" || s.GitBranch != "feat/ui" || s.ReasoningEffort != "xhigh" || s.PermissionMode != "on-request" {
		t.Fatalf("unexpected codex metadata: %+v", s)
	}
	if s.Stage != "waiting" || s.PendingSummary != "rm -rf dist" {
		t.Fatalf("unexpected codex approval summary: stage=%s sum=%q", s.Stage, s.PendingSummary)
	}
	c.event([]byte(`{"timestamp":"2026-12-20T10:00:10Z","type":"event_msg","payload":{"type":"task_complete","duration_ms":8500,"time_to_first_token_ms":640}}`))
	s = c.snapshot(now.Add(6 * time.Second))
	if s.Stage != "done" || s.DurationMs != 8500 || s.TTFTMs != 640 {
		t.Fatalf("unexpected task_complete stats: %+v", s)
	}
}

func TestOpenCodeAndZCodeRowParsing(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	ocRows := [][]string{
		{"oc1", "Refactor parser", `D:\app`, "build", `{"id":"deepseek-v4.1-flash","providerID":"opencode"}`, "0.05", "1000", "200", "3000", "ask",
			fmt.Sprint(now.UnixMilli()), fmt.Sprint(now.UnixMilli() - 1000), fmt.Sprint(now.UnixMilli() - 2000), "0", "", "42", "9", "3"},
		{"oc2", "Failed run", `D:\app`, "build", "gemini-4", "0", "0", "0", "0", "",
			fmt.Sprint(now.UnixMilli() - 5000), "0", fmt.Sprint(now.UnixMilli() - 4000), "0", "failed", "0", "0", "0"},
	}
	oc := parseOpenCodeSessionRows(ocRows, now)
	if len(oc) != 2 || oc[0].Model != "deepseek-v4.1-flash" || oc[0].Stage != "thinking" || oc[0].LinesAdded != 42 || oc[1].Stage != "error" {
		t.Fatalf("unexpected opencode parsed rows: %+v", oc)
	}

	zcRows := [][]string{
		{"zc1", "ZCode build", `D:\z`, fmt.Sprint(now.UnixMilli() - 2000), "0", "10", "2", "1", "completed"},
		{"zc2", "ZCode compact", `D:\z`, fmt.Sprint(now.UnixMilli() - 2000), fmt.Sprint(now.UnixMilli() - 5000), "0", "0", "0", ""},
	}
	zc := parseZCodeSessionRows(zcRows, now)
	if len(zc) != 2 || zc[0].Stage != "done" || zc[1].Stage != "compacting" {
		t.Fatalf("unexpected zcode parsed rows: %+v", zc)
	}
}

func TestMultiSessionPriorityAndBadge(t *testing.T) {
	now := time.Now()
	list := []harness{
		{Source: sourceCodex, SessionID: "a", Stage: "thinking", UpdatedAtMs: now.UnixMilli()},
		{Source: sourceCodex, SessionID: "b", Stage: "waiting", UpdatedAtMs: now.Add(-10 * time.Second).UnixMilli()},
	}
	primary := selectPrimaryHarness(list, "", now)
	if primary.SessionID != "b" {
		t.Fatalf("expected waiting session b to beat newer thinking a, got %s", primary.SessionID)
	}
	pinned := selectPrimaryHarness(list, "a", now)
	if pinned.SessionID != "a" {
		t.Fatalf("expected preferred session a, got %s", pinned.SessionID)
	}
	summaries, active, waiting, _ := summarizeSessions(list, 5*time.Minute, now)
	if len(summaries) != 2 || active != 2 || waiting != 1 || summaries[0].ID != "b" {
		t.Fatalf("unexpected summary stats: active=%d waiting=%d list=%+v", active, waiting, summaries)
	}
}

func TestAlertEngineAutoExpandAndDismiss(t *testing.T) {
	cfg := config{AutoExpandAlerts: true, NotifyDismissSeconds: 20}
	eng := newAlertEngine()
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	h := &harness{Source: sourceClaude, SessionID: "s1", Stage: "thinking", UpdatedAtMs: t0.UnixMilli()}
	if act := eng.evaluate([]*harness{h}, cfg, t0); act != nil {
		t.Fatalf("initial thinking should not alert: %+v", act)
	}
	// Short done (<4s) suppressed.
	h.Stage = "done"
	h.UpdatedAtMs = t0.Add(2 * time.Second).UnixMilli()
	if act := eng.evaluate([]*harness{h}, cfg, t0.Add(2*time.Second)); act != nil {
		t.Fatalf("short turn done should not alert: %+v", act)
	}
	// Long done alerts.
	h.Stage = "thinking"
	eng.evaluate([]*harness{h}, cfg, t0.Add(3*time.Second))
	h.Stage = "done"
	h.UpdatedAtMs = t0.Add(10 * time.Second).UnixMilli()
	act := eng.evaluate([]*harness{h}, cfg, t0.Add(10*time.Second))
	if act == nil || act.kind != "done" {
		t.Fatalf("expected long turn done alert, got %+v", act)
	}
	eng.markAutoOpen(act.source, 5*time.Second, t0.Add(10*time.Second))
	if !eng.shouldAutoClose(sourceClaude, t0.Add(16*time.Second)) {
		t.Fatal("expected auto close after duration")
	}
	// Waiting alerts and dismiss silences same update.
	h.Stage = "waiting"
	h.PendingSummary = "rm temp"
	h.UpdatedAtMs = t0.Add(20 * time.Second).UnixMilli()
	if act := eng.evaluate([]*harness{h}, cfg, t0.Add(20*time.Second)); act == nil || act.kind != "waiting" {
		t.Fatalf("expected waiting alert, got %+v", act)
	}
	eng.dismiss(h)
	if !eng.isDismissed(h) {
		t.Fatal("expected dismissed state")
	}
}

func TestHookBridgeAuthDecisionTimeout(t *testing.T) {
	oldRoot := root
	root = t.TempDir()
	t.Cleanup(func() { root = oldRoot })

	chPending := make(chan *pendingApproval, 2)
	b := newHookBridge(func() time.Duration { return 300 * time.Millisecond }, func(p *pendingApproval, _ string) {
		if p != nil {
			chPending <- p
		}
	})
	if err := b.start(); err != nil {
		t.Fatal(err)
	}
	defer b.stop()

	var info bridgeInfo
	if !readJSON(bridgeInfoPath(), 4096, &info) || info.Port == 0 || info.Token == "" {
		t.Fatalf("missing bridge info: %+v", info)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/v1/permission", info.Port)

	// Unauthorized must fail with 401.
	resp, err := http.Post(url, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Authorized allow resolves immediately.
	done := make(chan string, 1)
	go func() {
		body, _ := json.Marshal(hookEventPayload{Source: sourceClaude, Event: "PermissionRequest", ToolName: "Bash", ToolInput: map[string]any{"command": "echo ok"}})
		req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+info.Token)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- "err:" + err.Error()
			return
		}
		defer r.Body.Close()
		var out struct{ Decision string }
		_ = json.NewDecoder(r.Body).Decode(&out)
		done <- out.Decision
	}()
	p := <-chPending
	if !b.resolve(p.ID, decisionAllow) {
		t.Fatal("failed to resolve pending approval")
	}
	if got := <-done; got != decisionAllow {
		t.Fatalf("expected allow, got %q", got)
	}

	// Timeout must safely return fallback (never allow).
	body, _ := json.Marshal(hookEventPayload{Source: sourceCodex, Event: "PermissionRequest", ToolName: "exec", TimeoutMs: 120})
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+info.Token)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var out struct{ Decision string }
	_ = json.NewDecoder(r.Body).Decode(&out)
	if out.Decision != decisionFallback {
		t.Fatalf("timeout must return fallback, got %q", out.Decision)
	}
}

func TestHookInstallerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	claudePath := filepath.Join(dir, "claude-settings.json")
	if err := os.WriteFile(claudePath, []byte(`{"theme":"dark","hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo user"}]}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ct := hookTarget{ID: sourceClaude, Path: claudePath, Mode: "settings", CanAllow: true}
	if err := installHookTargetWithExe(ct, `C:\App\WinIslandPlus.exe`); err != nil {
		t.Fatal(err)
	}
	if !isHookInstalled(ct) {
		t.Fatal("expected claude hook installed")
	}
	if _, err := os.Stat(claudePath + ".winisland.bak"); err != nil {
		t.Fatal("expected backup file")
	}
	if err := uninstallHookTarget(ct); err != nil {
		t.Fatal(err)
	}
	if isHookInstalled(ct) {
		t.Fatal("expected claude hook removed")
	}
	raw, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(raw), "echo user") || !strings.Contains(string(raw), `"theme": "dark"`) {
		t.Fatalf("user config damaged after uninstall: %s", raw)
	}

	curPath := filepath.Join(dir, "cursor-hooks.json")
	cur := hookTarget{ID: sourceGrok, Path: curPath, Mode: "cursor", CanAllow: true}
	if err := installHookTargetWithExe(cur, `C:\App\WinIslandPlus.exe`); err != nil {
		t.Fatal(err)
	}
	if !isHookInstalled(cur) {
		t.Fatal("expected cursor hook installed")
	}
	_ = uninstallHookTarget(cur)
	if isHookInstalled(cur) {
		t.Fatal("expected cursor hook removed")
	}

	agyPath := filepath.Join(dir, "agy-hooks.json")
	agy := hookTarget{ID: sourceAntigravity, Path: agyPath, Mode: "agy", CanAllow: false}
	if err := installHookTargetWithExe(agy, `C:\App\WinIslandPlus.exe`); err != nil {
		t.Fatal(err)
	}
	if !isHookInstalled(agy) {
		t.Fatal("expected agy hook installed")
	}
	_ = uninstallHookTarget(agy)
	if isHookInstalled(agy) {
		t.Fatal("expected agy hook removed")
	}
}

func TestSanitizeCountdownAndForceRefresh(t *testing.T) {
	masked := sanitizeSummary("curl -H 'Authorization: Bearer secret_token_123456' https://example.com", 80)
	if strings.Contains(masked, "secret_token_123456") {
		t.Fatalf("secret leaked: %q", masked)
	}
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if got := formatResetCountdown(now.Add(78*time.Minute).Unix(), now); got != "1h18m 后" {
		t.Fatalf("unexpected countdown: %q", got)
	}
	p := quotaPoller{next: now.Add(5 * time.Minute)}
	if !p.forceNext(now) || !p.next.IsZero() {
		t.Fatal("forceNext should bypass normal interval")
	}
	p.backoffUntil = now.Add(4 * time.Minute)
	p.next = now.Add(4 * time.Minute)
	if p.forceNext(now) {
		t.Fatal("forceNext must respect 429 backoff")
	}
}

func TestCardHeightAndBottomAnchorBounds(t *testing.T) {
	a := &app{sessionsMenuOpen: sourceAntigravity}
	h := &harness{
		Source:          sourceAntigravity,
		Stage:           "waiting",
		SessionTitle:    "Big Task",
		Cwd:             `D:\repo`,
		DurationMs:      65000,
		PendingSummary:  "run command",
		quotaGroup:      "Gemini",
		quotaWindows:    quotaWindows{Quota5hUsed: new(20.0)},
		otherGroup:      "Claude/GPT",
		otherQuota:      quotaWindows{QuotaWeekUsed: new(30.0)},
		Sessions:        []agentSessionSummary{{ID: "1"}, {ID: "2"}, {ID: "3"}, {ID: "4"}},
	}
	cfg := config{Placement: placements[3], AgentMode: agentModes[0], PillWidth: 68}
	tgt := a.computeTargetsMulti(cfg, 68, 68, false, sourceAntigravity, []*harness{h})
	r := tgt.agents[0]
	if r.Y < 0 || r.Y+r.H > height || r.X < 0 || r.X+r.W > width {
		t.Fatalf("expanded bottom card out of bounds: %+v (canvas %dx%d)", r, width, height)
	}
}
