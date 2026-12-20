package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	decisionAllow    = "allow"
	decisionDeny     = "deny"
	decisionFallback = "fallback"
)

type bridgeInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func bridgeInfoPath() string {
	return filepath.Join(root, "bridge.json")
}

type hookEventPayload struct {
	Source    string         `json:"source"`
	Event     string         `json:"event"`
	SessionID string         `json:"session_id"`
	Cwd       string         `json:"cwd"`
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
	Summary   string         `json:"summary"`
	Message   string         `json:"message"`
	Model     string         `json:"model"`
	TimeoutMs int            `json:"timeout_ms"`
}

type pendingApproval struct {
	ID        string
	Source    string
	SessionID string
	Cwd       string
	ToolName  string
	Summary   string
	CreatedAt time.Time
	Deadline  time.Time
	ch        chan string
}

type hookLiveState struct {
	Stage          string
	Tool           string
	PendingSummary string
	SessionID      string
	Cwd            string
	Model          string
	UpdatedAtMs    int64
}

type hookBridge struct {
	mu       sync.Mutex
	server   *http.Server
	token    string
	port     int
	pending  []*pendingApproval
	live     map[string]hookLiveState
	seq      uint64
	timeout  func() time.Duration
	onChange func(ev *pendingApproval, source string)
}

func newHookBridge(timeoutFn func() time.Duration, onChange func(*pendingApproval, string)) *hookBridge {
	return &hookBridge{
		live:     make(map[string]hookLiveState),
		timeout:  timeoutFn,
		onChange: onChange,
	}
}

func (b *hookBridge) start() error {
	b.mu.Lock()
	if b.server != nil {
		b.mu.Unlock()
		return nil
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		b.mu.Unlock()
		return err
	}
	b.token = hex.EncodeToString(raw[:])
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.mu.Unlock()
		return err
	}
	b.port = ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/event", b.handleEvent)
	mux.HandleFunc("/v1/permission", b.handlePermission)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	b.server = srv
	b.mu.Unlock()

	_ = atomicSave(bridgeInfoPath(), bridgeInfo{Port: b.port, Token: b.token, PID: os.Getpid()})
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

func (b *hookBridge) stop() {
	b.mu.Lock()
	srv := b.server
	b.server = nil
	pending := b.pending
	b.pending = nil
	b.mu.Unlock()
	for _, p := range pending {
		select {
		case p.ch <- decisionFallback:
		default:
		}
	}
	if srv != nil {
		_ = srv.Close()
	}
	_ = os.Remove(bridgeInfoPath())
}

func (b *hookBridge) authorized(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if auth == "" || len(auth) != len(b.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(auth), []byte(b.token)) == 1
}

func (b *hookBridge) handleEvent(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var ev hookEventPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&ev); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	now := time.Now()
	summary := ev.Summary
	if summary == "" {
		summary = summarizeToolInput(ev.ToolName, ev.ToolInput)
	}
	if summary == "" && ev.Message != "" {
		summary = sanitizeSummary(ev.Message, 80)
	}
	st := hookLiveState{
		SessionID:   ev.SessionID,
		Cwd:         ev.Cwd,
		Model:       ev.Model,
		Tool:        ev.ToolName,
		UpdatedAtMs: now.UnixMilli(),
	}
	switch ev.Event {
	case "PreToolUse", "beforeShellExecution":
		st.Stage = "tool"
		st.PendingSummary = summary
	case "PostToolUse":
		st.Stage = "thinking"
		st.Tool = ""
	case "Stop", "stop":
		st.Stage = "done"
		st.Tool = ""
	case "Notification":
		if strings.Contains(strings.ToLower(ev.Message), "permission") || strings.Contains(strings.ToLower(ev.Message), "approval") {
			st.Stage = "waiting"
		} else {
			st.Stage = "thinking"
		}
		st.PendingSummary = summary
	case "beforeSubmitPrompt", "UserPromptSubmit", "SessionStart":
		st.Stage = "thinking"
		st.Tool = ""
	case "SessionEnd":
		st.Stage = "idle"
		st.Tool = ""
	default:
		st.Stage = "thinking"
	}
	if ev.Source != "" {
		b.mu.Lock()
		b.live[ev.Source] = st
		b.mu.Unlock()
		if b.onChange != nil {
			b.onChange(nil, ev.Source)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (b *hookBridge) handlePermission(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var ev hookEventPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&ev); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	dur := 60 * time.Second
	if b.timeout != nil {
		if d := b.timeout(); d >= 10*time.Second {
			dur = d
		}
	}
	if ev.TimeoutMs > 0 {
		reqDur := time.Duration(ev.TimeoutMs) * time.Millisecond
		if reqDur < dur {
			dur = reqDur
		}
	}
	summary := ev.Summary
	if summary == "" {
		summary = summarizeToolInput(ev.ToolName, ev.ToolInput)
	}
	if summary == "" {
		summary = ev.ToolName
	}

	b.mu.Lock()
	b.seq++
	now := time.Now()
	p := &pendingApproval{
		ID:        fmt.Sprintf("%d", b.seq),
		Source:    ev.Source,
		SessionID: ev.SessionID,
		Cwd:       ev.Cwd,
		ToolName:  sanitizeSummary(ev.ToolName, 32),
		Summary:   sanitizeSummary(summary, 120),
		CreatedAt: now,
		Deadline:  now.Add(dur),
		ch:        make(chan string, 1),
	}
	b.pending = append(b.pending, p)
	b.live[ev.Source] = hookLiveState{
		Stage:          "waiting",
		Tool:           p.ToolName,
		PendingSummary: p.Summary,
		SessionID:      p.SessionID,
		Cwd:            p.Cwd,
		UpdatedAtMs:    now.UnixMilli(),
	}
	b.mu.Unlock()

	if b.onChange != nil {
		b.onChange(p, ev.Source)
	}

	decision := decisionFallback
	timer := time.NewTimer(dur)
	defer timer.Stop()
	select {
	case decision = <-p.ch:
	case <-timer.C:
		decision = decisionFallback
	case <-r.Context().Done():
		decision = decisionFallback
	}

	b.removePending(p.ID, p.Source, decision)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"decision": decision})
}

func (b *hookBridge) removePending(id, source, decision string) {
	b.mu.Lock()
	out := b.pending[:0]
	for _, p := range b.pending {
		if p.ID != id {
			out = append(out, p)
		}
	}
	b.pending = out
	if st, ok := b.live[source]; ok && st.Stage == "waiting" {
		if decision == decisionAllow {
			st.Stage = "tool"
		} else {
			st.Stage = "thinking"
		}
		st.PendingSummary = ""
		st.UpdatedAtMs = time.Now().UnixMilli()
		b.live[source] = st
	}
	b.mu.Unlock()
	if b.onChange != nil {
		b.onChange(nil, source)
	}
}

func (b *hookBridge) resolve(id, decision string) bool {
	b.mu.Lock()
	var target *pendingApproval
	for _, p := range b.pending {
		if p.ID == id {
			target = p
			break
		}
	}
	b.mu.Unlock()
	if target == nil {
		return false
	}
	select {
	case target.ch <- decision:
		return true
	default:
		return false
	}
}

func (b *hookBridge) pendingFor(source string) *pendingApproval {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.pending {
		if p.Source == source {
			return p
		}
	}
	return nil
}

func (b *hookBridge) firstPending() *pendingApproval {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pending) == 0 {
		return nil
	}
	return b.pending[0]
}

func (b *hookBridge) applyLive(h *harness, now time.Time) {
	if h == nil {
		return
	}
	b.mu.Lock()
	st, ok := b.live[h.Source]
	var pending *pendingApproval
	for _, p := range b.pending {
		if p.Source == h.Source {
			pending = p
			break
		}
	}
	b.mu.Unlock()
	if pending != nil {
		h.Stage = "waiting"
		h.Tool = pending.ToolName
		h.PendingSummary = pending.Summary
		if pending.Cwd != "" {
			h.Cwd = pending.Cwd
		}
		if pending.SessionID != "" {
			h.SessionID = pending.SessionID
		}
		h.UpdatedAtMs = max(h.UpdatedAtMs, pending.CreatedAt.UnixMilli())
		h.WaitingCount = max(h.WaitingCount, 1)
		return
	}
	if ok && now.UnixMilli()-st.UpdatedAtMs < 120000 && st.UpdatedAtMs >= h.UpdatedAtMs {
		h.Stage = st.Stage
		if st.Tool != "" {
			h.Tool = st.Tool
		}
		if st.PendingSummary != "" {
			h.PendingSummary = st.PendingSummary
		}
		if st.Cwd != "" && h.Cwd == "" {
			h.Cwd = st.Cwd
		}
		if st.SessionID != "" && h.SessionID == "" {
			h.SessionID = st.SessionID
		}
		h.UpdatedAtMs = st.UpdatedAtMs
	}
}

// --- Self-invoked CLI relay (--hook-relay) ---

func runHookRelay(source, event string) int {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 512<<10))
	if err != nil {
		return 0
	}
	var info bridgeInfo
	if !readJSON(bridgeInfoPath(), 8<<10, &info) || info.Port <= 0 || info.Token == "" {
		// WinIslandPlus is not running; exit cleanly so host falls back to native prompt.
		return 0
	}
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	payload := hookEventPayload{
		Source: source,
		Event:  event,
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := in[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	payload.SessionID = str("session_id", "sessionId", "conversation_id", "thread_id")
	payload.Cwd = str("cwd", "workspace_dir")
	payload.ToolName = str("tool_name", "toolName")
	payload.Message = str("message", "notification_type")
	payload.Model = str("model")
	if m, ok := in["tool_input"].(map[string]any); ok {
		payload.ToolInput = m
	} else if cmd := str("command"); cmd != "" {
		payload.ToolName = "shell"
		payload.ToolInput = map[string]any{"command": cmd}
	}
	if payload.Event == "" {
		payload.Event = str("hook_event_name")
	}

	isPerm := payload.Event == "PermissionRequest" || payload.Event == "beforeShellExecution"
	endpoint := "/v1/event"
	timeout := 2 * time.Second
	if isPerm {
		endpoint = "/v1/permission"
		timeout = 120 * time.Second
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", info.Port, endpoint), bytes.NewReader(body))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+info.Token)
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if !isPerm || resp.StatusCode != http.StatusOK {
		return 0
	}
	var out struct {
		Decision string `json:"decision"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || out.Decision == "" || out.Decision == decisionFallback {
		return 0
	}
	emitHookDecision(source, payload.Event, out.Decision)
	return 0
}

func emitHookDecision(source, event, decision string) {
	if decision != decisionAllow && decision != decisionDeny {
		return
	}
	switch source {
	case sourceGrok:
		// Cursor hooks.json beforeShellExecution format.
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"permission": decision,
		})
	case sourceClaude, sourceCodex, sourceQoder, sourceCodeBuddy:
		resp := map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName": event,
				"decision": map[string]any{
					"behavior": decision,
				},
			},
		}
		if decision == decisionDeny {
			resp["hookSpecificOutput"].(map[string]any)["decision"].(map[string]any)["message"] = "已在 WinIslandPlus 中拒绝"
		}
		_ = json.NewEncoder(os.Stdout).Encode(resp)
	}
}
