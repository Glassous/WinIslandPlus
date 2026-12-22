package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	{sourceCodeBuddy, "WorkBuddy Code CN", "codebuddy", []string{"codebuddy cn.exe", "codebuddy.exe", "codebuddycn.exe"}, func(c *config) *bool { return &c.CodeBuddyEnabled }},
	{sourceTrae, "Trae CN", "trae", []string{"trae cn.exe", "traecn.exe"}, func(c *config) *bool { return &c.TraeEnabled }},
	{sourceQoder, "Qoder CN", "qoder", []string{"qoder cn.exe", "qoder cn ide.exe", "qodercn.exe"}, func(c *config) *bool { return &c.QoderEnabled }},
	{sourceOpenCode, "OpenCode", "opencode", []string{"opencode.exe", "opencode desktop.exe"}, func(c *config) *bool { return &c.OpenCodeEnabled }},
	{sourceZCode, "ZCode", "zcode", []string{"zcode.exe"}, func(c *config) *bool { return &c.ZCodeEnabled }},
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
	id          string
	home        string
	preferredID string
	tail        jsonlTail
	state       harness
	seen        map[string]bool
	sessionID   string
	replyID     string
	db          string
	quota       quotaPoller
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
	d.home = home
	var path string
	switch d.id {
	case sourceGrok:
		d.db = filepath.Join(roaming, "Cursor", "User", "globalStorage", "state.vscdb")
		d.state = grokSession(home, d.db, now)
		return
	case sourceOpenCode:
		d.state = openCodeSession(home, d.preferredID, now)
		return
	case sourceZCode:
		d.state = zcodeSession(home, d.preferredID, now)
		return
	case sourceWorkBuddy:
		path, _ = latestProjectSession(filepath.Join(home, ".workbuddy", "projects"))
		d.db = filepath.Join(home, ".workbuddy", "workbuddy.db")
	case sourceCodeBuddy:
		path, _ = latestProjectSession(filepath.Join(home, ".codebuddy", "projects"))
		d.db = filepath.Join(home, ".codebuddy", "codebuddy.db")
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
	id := ""
	if path != "" && (d.id == sourceWorkBuddy || d.id == sourceCodeBuddy || d.id == sourceQoder) {
		id = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	d.state = harness{Source: d.id, Stage: "idle", SessionID: id}
	d.sessionID, d.replyID = id, ""
	d.seen = make(map[string]bool)
	var limit int64
	if d.id == sourceTrae {
		limit = 4 << 20
	}
	d.tail.reset(path, limit)
}

func qoderTaskProgress(home, sessionID string) (done, total int) {
	if home == "" || sessionID == "" {
		return 0, 0
	}
	dir := filepath.Join(home, ".qoder-cn", "tasks", sessionID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		var task struct {
			Status string `json:"status"`
		}
		if readJSON(filepath.Join(dir, e.Name()), 32<<10, &task) {
			total++
			if strings.EqualFold(task.Status, "completed") || strings.EqualFold(task.Status, "done") {
				done++
			}
		}
	}
	return done, total
}

func (d *desktopSession) snapshot(ctx context.Context, now time.Time) harness {
	switch d.id {
	case sourceWorkBuddy:
		if d.tail.pump(d.workBuddyEvent) {
			id := strings.TrimSuffix(filepath.Base(d.tail.path), ".jsonl")
			d.state.SessionID = id
			row := sqliteQuery(d.db, `SELECT used, size FROM session_usage WHERE session_id=?`, 1, id)
			if len(row) > 0 && len(row[0]) >= 2 {
				if used, err := strconv.ParseInt(row[0][0], 10, 64); err == nil && used > 0 && d.state.ContextUsed == 0 {
					d.state.ContextUsed = used
				}
				if limit, err := strconv.ParseInt(row[0][1], 10, 64); err == nil && limit > 0 {
					d.state.ContextWindow = limit
				}
			}
			meta := sqliteQuery(d.db, `SELECT COALESCE(custom_title, title, ''), COALESCE(cwd,''), COALESCE(permission_mode,''), COALESCE(thought_level,'') FROM sessions WHERE id=?`, 1, id)
			if len(meta) > 0 && len(meta[0]) >= 4 {
				if meta[0][0] != "" && d.state.SessionTitle == "" {
					d.state.SessionTitle = sanitizeSummary(meta[0][0], 48)
				}
				if meta[0][1] != "" && d.state.Cwd == "" {
					d.state.Cwd = meta[0][1]
				}
				if meta[0][2] != "" {
					d.state.PermissionMode = meta[0][2]
				}
				if meta[0][3] != "" {
					d.state.ReasoningEffort = meta[0][3]
				}
			}
			if autoCnt, err := strconv.Atoi(sqliteText(d.db, `SELECT COUNT(*) FROM automation_runtime_state WHERE running=1`)); err == nil {
				d.state.BackgroundTasks = autoCnt
			}
		}
	case sourceCodeBuddy:
		d.tail.pump(d.workBuddyEvent)
		id := strings.TrimSuffix(filepath.Base(d.tail.path), ".jsonl")
		if id != "" && id != "." {
			d.state.SessionID = id
		}
		meta := sqliteQuery(d.db, `SELECT id, COALESCE(custom_title, title, ''), COALESCE(display_cwd, workspace, ''), COALESCE(status,''), COALESCE(last_message_at, 0) FROM conversations WHERE id=? OR runtime_session_id=? ORDER BY last_message_at DESC LIMIT 1`, 1, d.state.SessionID, d.state.SessionID)
		if len(meta) == 0 {
			meta = sqliteQuery(d.db, `SELECT id, COALESCE(custom_title, title, ''), COALESCE(display_cwd, workspace, ''), COALESCE(status,''), COALESCE(last_message_at, 0) FROM conversations WHERE deleted_at IS NULL AND archived_at IS NULL ORDER BY last_message_at DESC LIMIT 1`, 1)
		}
		if len(meta) > 0 && len(meta[0]) >= 5 {
			if d.state.SessionID == "" {
				d.state.SessionID = meta[0][0]
			}
			if meta[0][1] != "" && d.state.SessionTitle == "" {
				d.state.SessionTitle = sanitizeSummary(meta[0][1], 48)
			}
			if meta[0][2] != "" && d.state.Cwd == "" {
				d.state.Cwd = meta[0][2]
			}
			if ts, err := strconv.ParseInt(meta[0][4], 10, 64); err == nil && ts > d.state.UpdatedAtMs {
				d.state.UpdatedAtMs = ts
			}
		}
		revCnt, _ := strconv.Atoi(sqliteText(d.db, `SELECT COUNT(*) FROM file_change_reviews WHERE conversation_id=?`, d.state.SessionID))
		secCnt, _ := strconv.Atoi(sqliteText(d.db, `SELECT COUNT(*) FROM security_cards WHERE conversation_id=?`, d.state.SessionID))
		if revCnt+secCnt > 0 && d.state.PendingSummary == "" {
			d.state.PendingSummary = fmt.Sprintf("待审改动 %d · 安全提示 %d", revCnt, secCnt)
		}
	case sourceQoder:
		if d.tail.pump(d.qoderEvent) {
			id := d.state.SessionID
			if id == "" && d.tail.path != "" {
				id = strings.TrimSuffix(filepath.Base(d.tail.path), ".jsonl")
				d.state.SessionID = id
			}
			d.state.TodoDone, d.state.TodoTotal = qoderTaskProgress(d.home, id)
		}
	case sourceTrae:
		d.tail.pump(d.traeEvent)
	case sourceGrok:
		q := d.grokQuota(ctx, now)
		d.state.periodUsage = q.period
		d.state.quotaWindows = q.quotaWindows
		d.state.PlanType = q.PlanType
	case sourceOpenCode, sourceZCode:
		// State already refreshed in scan() via read-only SQLite.
	}
	return snapshotHarness(d.state, d.tail.mtime, now)
}

func (d *desktopSession) grokQuota(ctx context.Context, now time.Time) quotaSnapshot {
	const interval = 2 * time.Minute
	path := grokAuthPath(d.home)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return d.quota.refresh(ctx, now, path, interval, fetchGrokBilling)
	}
	if !d.quota.modified.IsZero() {
		d.quota = quotaPoller{}
	}
	// The editor database changes with every edit. Its mtime isn't a login signal.
	return d.quota.poll(ctx, now, d.db, interval, fetchGrokQuota)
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
		ID, Type, Role, Name, Cwd, SessionID string
		AITitle                              string `json:"aiTitle"`
		StopReason                           string `json:"stopReason"`
		Timestamp, ContextTokens             int64
		ContextWindow                        int64
		ProviderData                         struct {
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
	if e.Cwd != "" {
		h.Cwd = e.Cwd
	}
	if e.SessionID != "" {
		h.SessionID = e.SessionID
	}
	switch e.Type {
	case "ai-title":
		if e.AITitle != "" {
			h.SessionTitle = sanitizeSummary(e.AITitle, 48)
		}
		return
	case "session-meta":
		if e.ContextWindow > 0 {
			h.ContextWindow = e.ContextWindow
		}
		return
	case "message":
		if e.Role == "user" {
			h.Stage = "thinking"
			h.Turns++
		} else if e.Role == "assistant" {
			h.Stage = "done"
		} else {
			return
		}
	case "reasoning", "function_call_result":
		h.Stage = "thinking"
	case "function_call":
		h.Stage, h.Tool = "tool", e.Name
		h.Steps++
	case "acp-terminal-state":
		if strings.EqualFold(e.StopReason, "error") || strings.EqualFold(e.StopReason, "failed") {
			h.Stage = "error"
			h.LastError = sanitizeSummary(e.StopReason, 40)
		} else {
			h.Stage = "done"
			if e.StopReason != "" && e.StopReason != "end_turn" {
				h.StageLabel = sanitizeSummary(e.StopReason, 16)
			}
		}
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
		Type, Subtype, UUID, Model   string
		SessionID, Cwd, GitBranch    string
		CustomTitle, ReasoningEffort string
		PermissionMode               string
		Timestamp                    json.RawMessage
		ContextWindow                int64
		IsSidechain                  bool
		Message                      struct {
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
	if e.SessionID != "" {
		h.SessionID = e.SessionID
	}
	if e.Cwd != "" {
		h.Cwd = e.Cwd
	}
	if e.GitBranch != "" {
		h.GitBranch = e.GitBranch
	}
	if e.PermissionMode != "" {
		h.PermissionMode = e.PermissionMode
	}
	switch e.Type {
	case "custom-title":
		if e.CustomTitle != "" {
			h.SessionTitle = sanitizeSummary(e.CustomTitle, 48)
		}
		return
	case "runtime-config":
		if e.Model != "" {
			h.Model = e.Model
		}
		if e.ContextWindow > 0 {
			h.ContextWindow = e.ContextWindow
		}
		if e.ReasoningEffort != "" {
			h.ReasoningEffort = e.ReasoningEffort
		}
		return
	case "system":
		if e.Subtype == "compact_boundary" {
			h.Stage = "compacting"
			h.CompactCount++
			break
		}
		return
	case "user":
		h.Stage = "thinking"
		h.Turns++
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
		var parts []struct {
			Type  string
			Name  string
			Input map[string]any
		}
		if json.Unmarshal(e.Message.Content, &parts) == nil {
			for _, part := range parts {
				if part.Type == "tool_use" {
					h.Stage, h.Tool = "tool", part.Name
					if sum := summarizeToolInput(part.Name, part.Input); sum != part.Name {
						h.PendingSummary = sum
					}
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
				h.Steps++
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
	if !strings.Contains(prefix, "[stream-diagnostics]") && !strings.Contains(prefix, "cn_session_usage_tail") && !strings.Contains(prefix, "[SessionStatusTrace]") {
		return
	}
	var e struct {
		SessionID, ToolCallName, AgentMessageID string
		Status, WorkspacePath                   string
		Options                                 struct{ RequestTracking struct{ Model string } }
		Session                                 string `json:"session_id"`
		AgentMessage                            string `json:"agent_message_id"`
		Usage                                   string `json:"usage_summary"`
	}
	if json.Unmarshal(line[i:], &e) != nil {
		return
	}
	h := &d.state
	if e.WorkspacePath != "" {
		h.Cwd = e.WorkspacePath
	}
	switch {
	case strings.Contains(prefix, "startStream entry"):
		d.sessionID, d.replyID = e.SessionID, ""
		*h = harness{Source: sourceTrae, Stage: "thinking", Model: e.Options.RequestTracking.Model, SessionID: e.SessionID, Cwd: h.Cwd}
		d.seen = nil
	case strings.Contains(prefix, "plan item first observed"):
		if e.ToolCallName == "" {
			h.Stage = "thinking"
		} else {
			h.Stage, h.Tool = "tool", e.ToolCallName
			h.Steps++
		}
	case strings.Contains(prefix, "done received"), strings.Contains(prefix, "finalizeStream completed"):
		if d.sessionID != "" && e.SessionID != "" && e.SessionID != d.sessionID {
			return
		}
		if e.SessionID != "" {
			d.sessionID = e.SessionID
			h.SessionID = e.SessionID
		}
		if e.AgentMessageID != "" {
			d.replyID = e.AgentMessageID
		}
		h.Stage = "done"
	case strings.Contains(prefix, "SessionStatusTrace"):
		switch strings.ToLower(e.Status) {
		case "error", "failed":
			h.Stage = "error"
			h.LastError = "流响应异常"
		case "generating", "streaming", "running":
			if h.Stage != "tool" {
				h.Stage = "thinking"
			}
		case "completed", "done", "idle":
			if h.Stage == "thinking" {
				h.Stage = "done"
			}
		}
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
