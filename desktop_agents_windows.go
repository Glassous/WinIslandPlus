package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type desktopAgent struct {
	id, label, icon string
	processes       []string
	enabled         func(*config) *bool
}

var desktopAgents = []desktopAgent{
	{sourceGrok, "Grok Build", "grok-build", []string{"cursor.exe", "grok build.exe", "grokbuild.exe"}, func(c *config) *bool { return &c.GrokBuildEnabled }},
	{sourceWorkBuddy, "WorkBuddy CN", "workbuddy", []string{"workbuddy-app.exe", "workbuddy.exe"}, func(c *config) *bool { return &c.WorkBuddyEnabled }},
	{sourceTrae, "Trae CN", "trae", []string{"trae cn.exe", "traecn.exe"}, func(c *config) *bool { return &c.TraeEnabled }},
	{sourceQoder, "Qoder CN", "qoder", []string{"qoder cn.exe", "qoder cn ide.exe", "qodercn.exe"}, func(c *config) *bool { return &c.QoderEnabled }},
}

func desktopProcess(name string) string {
	for _, agent := range desktopAgents {
		if slices.Contains(agent.processes, strings.ToLower(name)) {
			return agent.id
		}
	}
	return ""
}

type desktopSession struct {
	id        string
	tail      jsonlTail
	state     harness
	seen      map[string]bool
	sessionID string
	replyID   string
	db        string
	quota     quotaPoller
}

func enabledDesktops(cfg *config) []*desktopSession {
	var sessions []*desktopSession
	for _, agent := range desktopAgents {
		if *agent.enabled(cfg) {
			sessions = append(sessions, &desktopSession{id: agent.id})
		}
	}
	return sessions
}

func (d *desktopSession) scan(home, roaming string, running bool, now time.Time) {
	if !running {
		*d = desktopSession{id: d.id}
		return
	}
	var path string
	switch d.id {
	case sourceGrok:
		d.db = filepath.Join(roaming, "Cursor", "User", "globalStorage", "state.vscdb")
		d.state = grokSession(home, d.db, now)
		return
	case sourceWorkBuddy:
		path, _ = latestProjectSession(filepath.Join(home, ".workbuddy", "projects"))
		d.db = filepath.Join(home, ".workbuddy", "workbuddy.db")
	case sourceQoder:
		path, _ = latestProjectSession(filepath.Join(home, ".qoder-cn", "projects"))
	case sourceTrae:
		path = traeLog(filepath.Join(roaming, "Trae CN", "logs"))
	}
	if path == d.tail.path && d.state.Source != "" {
		if st, err := os.Stat(path); err != nil || st.Size() >= d.tail.size {
			return
		}
	}
	d.state = harness{Source: d.id, Stage: "idle"}
	d.sessionID, d.replyID = "", ""
	d.seen = make(map[string]bool)
	var limit int64
	if d.id == sourceTrae {
		limit = 4 << 20
	}
	d.tail.reset(path, limit)
}

func (d *desktopSession) snapshot(ctx context.Context, now time.Time) harness {
	switch d.id {
	case sourceWorkBuddy:
		if d.tail.pump(d.workBuddyEvent) {
			// The session log contains token counts, the local usage table
			// supplies the context limit for that same session.
			id := strings.TrimSuffix(filepath.Base(d.tail.path), ".jsonl")
			row := sqliteText(d.db, `SELECT size FROM session_usage WHERE session_id=?`, id)
			if limit, err := strconv.ParseInt(row, 10, 64); err == nil && limit > 0 {
				d.state.ContextWindow = limit
			}
		}
	case sourceQoder:
		d.tail.pump(d.qoderEvent)
	case sourceTrae:
		d.tail.pump(d.traeEvent)
	case sourceGrok:
		// state.vscdb changes with every edit. Do not use its mtime as a login
		// change signal or it would defeat the account polling interval.
		q := d.quota.poll(ctx, now, d.db, 2*time.Minute, fetchGrokQuota)
		d.state.periodUsage = q.period
		d.state.quotaWindows = q.quotaWindows
	}
	return snapshotHarness(d.state, d.tail.mtime, now)
}

func (d *desktopSession) first(id string) bool {
	if id == "" {
		return true
	}
	if d.seen == nil {
		d.seen = make(map[string]bool)
	}
	if d.seen[id] {
		return false
	}
	d.seen[id] = true
	return true
}

func (d *desktopSession) addCredits(credit *float64) {
	if credit == nil || *credit < 0 {
		return
	}
	sum := *credit
	if d.state.SessionCost != nil {
		sum += *d.state.SessionCost
	}
	d.state.SessionCost = &sum
	d.state.Currency = "积分"
}

type desktopUsage struct {
	Input        int64    `json:"input_tokens"`
	Output       int64    `json:"output_tokens"`
	Cached       int64    `json:"cache_read_input_tokens"`
	CacheWrite   int64    `json:"cache_creation_input_tokens"`
	RequestID    string   `json:"request_id"`
	Credits      *float64 `json:"credits"`
	ContextRatio *float64 `json:"context_usage_ratio"`
}

func (d *desktopSession) workBuddyEvent(line []byte) {
	var e struct {
		ID, Type, Role, Name     string
		Timestamp, ContextTokens int64
		ProviderData             struct {
			Model, MessageID string
			RawUsage         struct{ Credit *float64 }
			Usage            struct{ InputTokens, OutputTokens int64 }
		}
		Message struct{ Usage *desktopUsage }
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	h := &d.state
	switch e.Type {
	case "message":
		if e.Role == "user" {
			h.Stage = "thinking"
		} else if e.Role == "assistant" {
			h.Stage = "done"
		} else {
			return
		}
	case "reasoning", "function_call_result":
		h.Stage = "thinking"
	case "function_call":
		h.Stage, h.Tool = "tool", e.Name
	case "acp-terminal-state":
		h.Stage = "done"
	case "context-usage":
		if e.ContextTokens > 0 {
			h.ContextUsed = e.ContextTokens
		}
		return
	default:
		return
	}
	h.UpdatedAtMs = e.Timestamp
	if e.ProviderData.Model != "" {
		h.Model = e.ProviderData.Model
	}
	u := e.Message.Usage
	if u == nil && e.ProviderData.Usage.InputTokens > 0 {
		u = &desktopUsage{Input: e.ProviderData.Usage.InputTokens, Output: e.ProviderData.Usage.OutputTokens}
	}
	id := e.ProviderData.MessageID
	if id == "" {
		id = e.ID
	}
	if (u == nil && e.ProviderData.RawUsage.Credit == nil) || !d.first(id) {
		return
	}
	if u != nil {
		// WorkBuddy reports a prompt total that includes cache hits.
		h.InputTokens += max(0, u.Input-u.Cached)
		h.CacheReadTokens += u.Cached
		h.OutputTokens += u.Output
		if u.Input > 0 {
			h.ContextUsed = u.Input
		}
	}
	d.addCredits(e.ProviderData.RawUsage.Credit)
}

func (d *desktopSession) qoderEvent(line []byte) {
	var e struct {
		Type, UUID, Model string
		Timestamp         json.RawMessage
		ContextWindow     int64
		IsSidechain       bool
		Message           struct {
			Model   string
			Stop    string `json:"stop_reason"`
			Usage   *desktopUsage
			Content json.RawMessage
		}
	}
	if json.Unmarshal(line, &e) != nil || e.IsSidechain {
		return
	}
	h := &d.state
	switch e.Type {
	case "runtime-config":
		if e.Model != "" {
			h.Model = e.Model
		}
		if e.ContextWindow > 0 {
			h.ContextWindow = e.ContextWindow
		}
		return
	case "user":
		h.Stage = "thinking"
	case "assistant":
		if e.Message.Model == "<synthetic>" {
			h.Stage = "done"
			break
		}
		if e.Message.Model != "" {
			h.Model = e.Message.Model
		}
		switch e.Message.Stop {
		case "tool_use":
			h.Stage = "tool"
		case "end_turn", "stop_sequence":
			h.Stage = "done"
		default:
			h.Stage = "thinking"
		}
		var parts []struct{ Type, Name string }
		if json.Unmarshal(e.Message.Content, &parts) == nil {
			for _, part := range parts {
				if part.Type == "tool_use" {
					h.Stage, h.Tool = "tool", part.Name
				}
			}
		}
		if u := e.Message.Usage; u != nil {
			id := u.RequestID
			if id == "" {
				id = e.UUID
			}
			if d.first(id) {
				h.InputTokens += u.Input + u.CacheWrite
				h.CacheReadTokens += u.Cached
				h.OutputTokens += u.Output
				d.addCredits(u.Credits)
				if ratio := u.ContextRatio; ratio != nil && *ratio >= 0 && *ratio <= 1 {
					pct := *ratio * 100
					h.contextPercent = &pct
					if h.ContextWindow > 0 {
						h.ContextUsed = int64(*ratio*float64(h.ContextWindow) + 0.5)
					}
				} else if total := u.Input + u.Cached + u.CacheWrite; total > 0 {
					h.ContextUsed = total
					h.contextPercent = nil
				}
			}
		}
	default:
		return
	}
	if ts := parseRFC3339Ms(strings.Trim(string(e.Timestamp), "\"")); ts > 0 {
		h.UpdatedAtMs = ts
	}
}

func traeLog(dir string) string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*", "window*", "renderer.log"))
	var newest time.Time
	var latest string
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(newest) {
			latest, newest = p, st.ModTime()
		}
	}
	return latest
}

// Read only chat lifecycle and usage diagnostics. The same usage event is
// emitted again whenever the user scrolls to the message.
func (d *desktopSession) traeEvent(line []byte) {
	if !bytes.Contains(line, []byte("[ai-chat")) {
		return
	}
	i := bytes.IndexByte(line, '{')
	if i < 0 {
		return
	}
	prefix := string(line[:i])
	if !strings.Contains(prefix, "[stream-diagnostics]") && !strings.Contains(prefix, "cn_session_usage_tail") {
		return
	}
	var e struct {
		SessionID, ToolCallName, AgentMessageID string
		Options                                 struct{ RequestTracking struct{ Model string } }
		Session                                 string `json:"session_id"`
		AgentMessage                            string `json:"agent_message_id"`
		Usage                                   string `json:"usage_summary"`
	}
	if json.Unmarshal(line[i:], &e) != nil {
		return
	}
	h := &d.state
	switch {
	case strings.Contains(prefix, "startStream entry"):
		d.sessionID, d.replyID = e.SessionID, ""
		*h = harness{Source: sourceTrae, Stage: "thinking", Model: e.Options.RequestTracking.Model}
		d.seen = nil
	case strings.Contains(prefix, "plan item first observed"):
		if e.ToolCallName == "" {
			h.Stage = "thinking"
		} else {
			h.Stage, h.Tool = "tool", e.ToolCallName
		}
	case strings.Contains(prefix, "done received"):
		if d.sessionID != "" && e.SessionID != d.sessionID {
			return
		}
		d.sessionID, d.replyID = e.SessionID, e.AgentMessageID
		h.Stage = "done"
	case strings.Contains(prefix, "cn_session_usage_tail"):
		if e.Session == "" || e.Session != d.sessionID || e.AgentMessage == "" || e.AgentMessage != d.replyID || e.Usage == "" {
			return
		}
		n, err := strconv.ParseFloat(e.Usage, 64)
		if err == nil && n >= 0 && n < 1e12 && d.first(e.AgentMessage) {
			h.SessionCost = &n
			h.Currency = "积分"
		}
		return
	default:
		return
	}
	stamp, _, _ := strings.Cut(prefix, " ")
	h.UpdatedAtMs = parseRFC3339Ms(stamp)
}
