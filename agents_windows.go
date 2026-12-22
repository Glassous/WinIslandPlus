package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	sourceDsh         = "dsh"
	sourceCodex       = "codex"
	sourceAntigravity = "antigravity"
	sourceClaude      = "claude"
	sourceGrok        = "cursor"
	sourceWorkBuddy   = "workbuddy"
	sourceTrae        = "trae"
	sourceQoder       = "qoder"
	sourceCodeBuddy   = "codebuddy"
	sourceOpenCode    = "opencode"
	sourceZCode       = "zcode"
)

type agentFlags struct {
	dsh         bool
	codex       bool
	antigravity bool
	claude      bool
	desktop     map[string]bool
}

func parseRFC3339Ms(s string) int64 {
	if s == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

func sourceOrder(source string) int {
	switch source {
	case sourceDsh:
		return 0
	case sourceCodex:
		return 1
	case sourceAntigravity:
		return 2
	case sourceClaude:
		return 3
	default:
		for i, d := range desktopAgents {
			if source == d.id {
				return 4 + i
			}
		}
		return 9
	}
}

func sortSources(list []*harness) []*harness {
	out := make([]*harness, 0, len(list))
	for _, h := range list {
		if h != nil {
			out = append(out, h)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return sourceOrder(out[i].Source) < sourceOrder(out[j].Source)
	})
	return out
}

func stageRank(stage string) int {
	switch stage {
	case "waiting":
		return 6
	case "error":
		return 5
	case "tool":
		return 4
	case "retrying", "compacting":
		return 3
	case "thinking":
		return 2
	case "done":
		return 1
	default:
		return 0
	}
}

func pickActive(list []*harness, pinned string) *harness {
	if len(list) == 0 {
		return nil
	}
	if pinned != "" {
		for _, h := range list {
			if h != nil && h.Source == pinned {
				return h
			}
		}
	}
	var best *harness
	bestRank := -1
	for _, h := range list {
		if h == nil {
			continue
		}
		r := stageRank(h.Stage)
		if best == nil || r > bestRank || (r == bestRank && h.UpdatedAtMs > best.UpdatedAtMs) {
			best = h
			bestRank = r
		}
	}
	return best
}

// jsonlTail incrementally reads complete newline-delimited JSON lines from path.
type jsonlTail struct {
	path  string
	size  int64
	mtime time.Time
	// tailLimit > 0 bounds the initial read to the last tailLimit bytes of a large file.
	tailLimit int64
}

func (j *jsonlTail) reset(path string, tailLimit int64) {
	j.path = path
	j.size = 0
	j.mtime = time.Time{}
	j.tailLimit = tailLimit
}

func (j *jsonlTail) pump(onLine func(line []byte)) bool {
	if j.path == "" {
		return false
	}
	f, err := os.Open(j.path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == j.size {
		return false
	}
	if st.Size() < j.size {
		// File truncated/replaced; restart from beginning.
		j.size = 0
	}
	j.mtime = st.ModTime()
	start := j.size
	skipFirstPartial := false
	if start == 0 && j.tailLimit > 0 && st.Size() > j.tailLimit {
		start = st.Size() - j.tailLimit
		skipFirstPartial = true
	}
	const maxChunk = 4 << 20
	for start < st.Size() {
		n := st.Size() - start
		if n > maxChunk {
			n = maxChunk
		}
		buf := make([]byte, n)
		readN, rerr := f.ReadAt(buf, start)
		if readN <= 0 {
			break
		}
		buf = buf[:readN]
		lastNL := bytes.LastIndexByte(buf, '\n')
		if lastNL < 0 {
			if rerr != nil {
				break
			}
			// A writer can append a record across multiple polls. Keep an
			// unfinished last line until the next read unless it exceeds our bound.
			if int64(readN) < maxChunk {
				break
			}
			// Line longer than chunk without newline; skip forward.
			start += int64(readN)
			j.size = start
			skipFirstPartial = true
			continue
		}
		segment := buf[:lastNL]
		if skipFirstPartial {
			if firstNL := bytes.IndexByte(segment, '\n'); firstNL >= 0 {
				segment = segment[firstNL+1:]
			} else {
				segment = nil
			}
			skipFirstPartial = false
		}
		for _, line := range bytes.Split(segment, []byte{'\n'}) {
			line = bytes.TrimSpace(line)
			if len(line) > 0 {
				onLine(line)
			}
		}
		start += int64(lastNL + 1)
		j.size = start
		if rerr != nil {
			break
		}
	}
	return true
}

func snapshotHarness(base harness, mtime time.Time, now time.Time) harness {
	h := base
	if h.UpdatedAtMs <= 0 && !mtime.IsZero() {
		h.UpdatedAtMs = mtime.UnixMilli()
	}
	age := now.UnixMilli() - h.UpdatedAtMs
	if (h.Stage == "done" && age > 120000) || age > 300000 {
		h.Stage = "idle"
	}
	if h.Stage != "tool" {
		h.Tool = ""
	}
	return h
}

// --- Codex (ChatGPT Work) ---

type sessionCandidate struct {
	path  string
	mtime time.Time
}

// Tolerate one empty directory scan during log rotation. Never delay a
// nonempty replacement list, or extend the grace period on repeated misses.
type sessionScan []sessionCandidate

func (s *sessionScan) observe(next []sessionCandidate) []sessionCandidate {
	prev := *s
	*s = next
	if len(next) == 0 {
		return prev
	}
	return next
}

func sortAndCapCandidates(list []sessionCandidate, limit int) []sessionCandidate {
	sort.Slice(list, func(i, j int) bool {
		if list[i].mtime.Equal(list[j].mtime) {
			return list[i].path < list[j].path
		}
		return list[i].mtime.After(list[j].mtime)
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list
}

func recentCodexSessions(sessionsDir string, limit int, maxAge time.Duration) []sessionCandidate {
	years, err := os.ReadDir(sessionsDir)
	if err != nil {
		return nil
	}
	cutoff := time.Now().Add(-maxAge)
	sortDesc := func(entries []os.DirEntry) {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
	}
	var out []sessionCandidate
	sortDesc(years)
	for _, y := range years {
		if !y.IsDir() {
			continue
		}
		yp := filepath.Join(sessionsDir, y.Name())
		months, err := os.ReadDir(yp)
		if err != nil {
			continue
		}
		sortDesc(months)
		for _, m := range months {
			if !m.IsDir() {
				continue
			}
			mp := filepath.Join(yp, m.Name())
			days, err := os.ReadDir(mp)
			if err != nil {
				continue
			}
			sortDesc(days)
			for _, d := range days {
				if !d.IsDir() {
					continue
				}
				dp := filepath.Join(mp, d.Name())
				files, err := os.ReadDir(dp)
				if err != nil {
					continue
				}
				for _, f := range files {
					if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
						continue
					}
					fp := filepath.Join(dp, f.Name())
					if info, e := os.Stat(fp); e == nil {
						if maxAge <= 0 || info.ModTime().After(cutoff) || len(out) == 0 {
							out = append(out, sessionCandidate{path: fp, mtime: info.ModTime()})
						}
					}
				}
				if len(out) >= limit*2 && maxAge > 0 {
					return sortAndCapCandidates(out, limit)
				}
			}
		}
	}
	return sortAndCapCandidates(out, limit)
}

func summarizeSessions(list []harness, maxActiveAge time.Duration, now time.Time) (summaries []agentSessionSummary, active, waiting, errCount int) {
	items := make([]harness, len(list))
	copy(items, list)
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := stageRank(items[i].Stage), stageRank(items[j].Stage)
		if ri != rj {
			return ri > rj
		}
		if items[i].UpdatedAtMs == items[j].UpdatedAtMs {
			return items[i].SessionID < items[j].SessionID
		}
		return items[i].UpdatedAtMs > items[j].UpdatedAtMs
	})
	for _, h := range items {
		age := time.Duration(now.UnixMilli()-h.UpdatedAtMs) * time.Millisecond
		if h.Stage != "idle" && (maxActiveAge <= 0 || age <= maxActiveAge) {
			active++
		}
		if h.Stage == "waiting" {
			waiting++
		}
		if h.Stage == "error" {
			errCount++
		}
		id := h.SessionID
		title := h.SessionTitle
		if title == "" {
			title = shortFolderName(h.Cwd)
		}
		if title == "" {
			title = h.Model
		}
		if title == "" && len(id) > 8 {
			title = id[:8]
		}
		summaries = append(summaries, agentSessionSummary{
			ID:             id,
			Title:          sanitizeSummary(title, 36),
			Cwd:            h.Cwd,
			GitBranch:      h.GitBranch,
			Stage:          h.Stage,
			Tool:           h.Tool,
			Model:          h.Model,
			UpdatedAtMs:    h.UpdatedAtMs,
			NeedsAttention: h.Stage == "waiting" || h.Stage == "error",
		})
	}
	return summaries, active, waiting, errCount
}

func selectPrimaryHarness(list []harness, preferredID string, now time.Time) harness {
	if len(list) == 0 {
		return harness{}
	}
	if preferredID != "" {
		for _, h := range list {
			if h.SessionID == preferredID {
				return h
			}
		}
	}
	best := list[0]
	for _, h := range list[1:] {
		rb, rh := stageRank(best.Stage), stageRank(h.Stage)
		if rh > rb || (rh == rb && (h.UpdatedAtMs > best.UpdatedAtMs || (h.UpdatedAtMs == best.UpdatedAtMs && h.SessionID < best.SessionID))) {
			best = h
		}
	}
	_ = now
	return best
}

func latestCodexSession(sessionsDir string) string {
	c := recentCodexSessions(sessionsDir, 1, 0)
	if len(c) == 0 {
		return ""
	}
	return c[0].path
}

type codexTail struct {
	quotaAt time.Time
	tail    jsonlTail
	state   harness
}

func (c *codexTail) attach(sessionsDir string) {
	latest := latestCodexSession(sessionsDir)
	if latest == c.tail.path && c.state.Source != "" {
		return
	}
	*c = codexTail{
		state: harness{Source: sourceCodex, Stage: "idle"},
	}
	if latest == "" {
		return
	}
	c.tail.reset(latest, 4<<20)
	// Peek head lines for session_meta and initial turn_context (model/provider).
	c.peekHead(latest)
}

func (c *codexTail) peekHead(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	n, _ := f.Read(buf)
	if n <= 0 {
		return
	}
	for _, line := range bytes.Split(buf[:n], []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var ev struct {
			Type    string `json:"type"`
			Payload struct {
				ID             string `json:"id"`
				SessionID      string `json:"session_id"`
				Cwd            string `json:"cwd"`
				Model          string `json:"model"`
				ModelProvider  string `json:"model_provider"`
				Effort         string `json:"effort"`
				ApprovalPolicy string `json:"approval_policy"`
				Git            *struct {
					Branch string `json:"branch"`
				} `json:"git"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Type == "session_meta" {
			if ev.Payload.ModelProvider != "" {
				c.state.Provider = ev.Payload.ModelProvider
			}
			if ev.Payload.ID != "" {
				c.state.SessionID = ev.Payload.ID
			} else if ev.Payload.SessionID != "" {
				c.state.SessionID = ev.Payload.SessionID
			}
			if ev.Payload.Cwd != "" {
				c.state.Cwd = ev.Payload.Cwd
			}
			if ev.Payload.Git != nil && ev.Payload.Git.Branch != "" {
				c.state.GitBranch = ev.Payload.Git.Branch
			}
		}
		if ev.Type == "turn_context" {
			if ev.Payload.Model != "" {
				c.state.Model = ev.Payload.Model
			}
			if ev.Payload.Cwd != "" {
				c.state.Cwd = ev.Payload.Cwd
			}
			if ev.Payload.Effort != "" {
				c.state.ReasoningEffort = ev.Payload.Effort
			}
			if ev.Payload.ApprovalPolicy != "" {
				c.state.PermissionMode = ev.Payload.ApprovalPolicy
			}
			if c.state.Model != "" {
				break
			}
		}
	}
}

func (c *codexTail) enrichFromSQLite(codexHome string) {
	if c.state.SessionID == "" || codexHome == "" {
		return
	}
	dbPath := filepath.Join(codexHome, "state_5.sqlite")
	rows := sqliteQuery(dbPath, `SELECT title, name, cwd, git_branch, reasoning_effort, approval_mode FROM threads WHERE id=?`, 1, c.state.SessionID)
	if len(rows) > 0 && len(rows[0]) >= 6 {
		if rows[0][1] != "" {
			c.state.SessionTitle = sanitizeSummary(rows[0][1], 48)
		} else if rows[0][0] != "" {
			c.state.SessionTitle = sanitizeSummary(rows[0][0], 48)
		}
		if c.state.Cwd == "" && rows[0][2] != "" {
			c.state.Cwd = rows[0][2]
		}
		if c.state.GitBranch == "" && rows[0][3] != "" {
			c.state.GitBranch = rows[0][3]
		}
		if c.state.ReasoningEffort == "" && rows[0][4] != "" {
			c.state.ReasoningEffort = rows[0][4]
		}
		if c.state.PermissionMode == "" && rows[0][5] != "" {
			c.state.PermissionMode = sanitizeSummary(rows[0][5], 24)
		}
	}
	sub := sqliteText(dbPath, `SELECT COUNT(*) FROM thread_spawn_edges WHERE parent_thread_id=?`, c.state.SessionID)
	if sub != "" {
		var n int
		for _, ch := range sub {
			if ch >= '0' && ch <= '9' {
				n = n*10 + int(ch-'0')
			} else {
				n = 0
				break
			}
		}
		c.state.SubagentCount = n
	}
}

func (c *codexTail) event(line []byte) {
	var ev struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Payload   struct {
			Type           string          `json:"type"`
			Role           string          `json:"role"`
			Name           string          `json:"name"`
			ID             string          `json:"id"`
			SessionID      string          `json:"session_id"`
			ThreadID       string          `json:"thread_id"`
			Cwd            string          `json:"cwd"`
			Model          string          `json:"model"`
			ModelProvider  string          `json:"model_provider"`
			Effort         string          `json:"effort"`
			ApprovalPolicy string          `json:"approval_policy"`
			DurationMs     int64           `json:"duration_ms"`
			TTFTMs         int64           `json:"time_to_first_token_ms"`
			Command        json.RawMessage `json:"command"`
			Reason         string          `json:"reason"`
			Git            *struct {
				Branch string `json:"branch"`
			} `json:"git"`
			Info *struct {
				TotalTokenUsage struct {
					InputTokens       int64 `json:"input_tokens"`
					CachedInputTokens int64 `json:"cached_input_tokens"`
					OutputTokens      int64 `json:"output_tokens"`
				} `json:"total_token_usage"`
				LastTokenUsage struct {
					InputTokens       int64 `json:"input_tokens"`
					CachedInputTokens int64 `json:"cached_input_tokens"`
					OutputTokens      int64 `json:"output_tokens"`
					TotalTokens       int64 `json:"total_tokens"`
				} `json:"last_token_usage"`
				ModelContextWindow int64 `json:"model_context_window"`
			} `json:"info"`
			RateLimits *struct {
				LimitID   string       `json:"limit_id"`
				PlanType  string       `json:"plan_type"`
				Primary   *codexWindow `json:"primary"`
				Secondary *codexWindow `json:"secondary"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	h := &c.state
	updated := false
	switch ev.Type {
	case "session_meta":
		if ev.Payload.ModelProvider != "" {
			h.Provider = ev.Payload.ModelProvider
		}
		if ev.Payload.ID != "" {
			h.SessionID = ev.Payload.ID
		} else if ev.Payload.SessionID != "" {
			h.SessionID = ev.Payload.SessionID
		}
		if ev.Payload.Cwd != "" {
			h.Cwd = ev.Payload.Cwd
		}
		if ev.Payload.Git != nil && ev.Payload.Git.Branch != "" {
			h.GitBranch = ev.Payload.Git.Branch
		}
	case "turn_context":
		if ev.Payload.Model != "" {
			h.Model = ev.Payload.Model
		}
		if ev.Payload.Cwd != "" {
			h.Cwd = ev.Payload.Cwd
		}
		if ev.Payload.Effort != "" {
			h.ReasoningEffort = ev.Payload.Effort
		}
		if ev.Payload.ApprovalPolicy != "" {
			h.PermissionMode = ev.Payload.ApprovalPolicy
		}
	case "event_msg":
		switch ev.Payload.Type {
		case "token_count":
			if ev.Payload.Info != nil {
				u := ev.Payload.Info.TotalTokenUsage
				uncached := u.InputTokens - u.CachedInputTokens
				if uncached < 0 {
					uncached = 0
				}
				h.InputTokens = uncached
				h.CacheReadTokens = u.CachedInputTokens
				h.OutputTokens = u.OutputTokens
				if ev.Payload.Info.LastTokenUsage.TotalTokens > 0 {
					h.ContextUsed = ev.Payload.Info.LastTokenUsage.TotalTokens
				} else if ev.Payload.Info.LastTokenUsage.InputTokens > 0 {
					h.ContextUsed = ev.Payload.Info.LastTokenUsage.InputTokens
				}
				if ev.Payload.Info.ModelContextWindow > 0 {
					h.ContextWindow = ev.Payload.Info.ModelContextWindow
				}
				updated = true
			}
			if rl := ev.Payload.RateLimits; rl != nil && (rl.LimitID == "" || rl.LimitID == "codex") {
				stamp := time.UnixMilli(parseRFC3339Ms(ev.Timestamp))
				limits := codexWindows(stamp, rl.Primary, rl.Secondary)
				if limits.hasQuota() && !stamp.Before(c.quotaAt) {
					c.quotaAt = stamp
					h.quotaWindows = limits
					h.PlanType = rl.PlanType
					updated = true
				}
			}
		case "task_complete":
			h.Stage = "done"
			h.PendingSummary = ""
			h.LastError = ""
			if ev.Payload.DurationMs > 0 {
				h.DurationMs = ev.Payload.DurationMs
			}
			if ev.Payload.TTFTMs > 0 {
				h.TTFTMs = ev.Payload.TTFTMs
			}
			updated = true
		case "turn_aborted":
			h.Stage = "done"
			h.PendingSummary = ""
			if ev.Payload.Reason != "" {
				h.StageLabel = "已中止"
			}
			updated = true
		case "exec_approval_request":
			h.Stage = "waiting"
			if len(ev.Payload.Command) > 0 {
				var cmdStr string
				var cmdArr []string
				if json.Unmarshal(ev.Payload.Command, &cmdStr) == nil {
					h.PendingSummary = sanitizeSummary(cmdStr, 80)
				} else if json.Unmarshal(ev.Payload.Command, &cmdArr) == nil {
					h.PendingSummary = sanitizeSummary(strings.Join(cmdArr, " "), 80)
				}
			}
			updated = true
		case "apply_patch_approval_request":
			h.Stage = "waiting"
			h.PendingSummary = "等待确认应用文件补丁"
			updated = true
		case "task_started":
			h.Stage = "thinking"
			h.StageLabel = ""
			h.PendingSummary = ""
			h.LastError = ""
			h.Turns++
			updated = true
		}
	case "response_item":
		switch ev.Payload.Type {
		case "custom_tool_call", "function_call":
			h.Stage = "tool"
			h.StageLabel = ""
			if ev.Payload.Name != "" {
				h.Tool = ev.Payload.Name
			}
			h.Steps++
			updated = true
		case "reasoning", "custom_tool_call_output", "function_call_output":
			h.Stage = "thinking"
			h.PendingSummary = ""
			updated = true
		case "message":
			if ev.Payload.Role == "user" {
				h.Stage = "thinking"
				h.PendingSummary = ""
				updated = true
			}
		}
	}
	if updated {
		if ts := parseRFC3339Ms(ev.Timestamp); ts > 0 {
			h.UpdatedAtMs = ts
		}
	}
}

func (c *codexTail) pump() {
	c.tail.pump(c.event)
}

func (c *codexTail) snapshot(now time.Time) harness {
	h := snapshotHarness(c.state, c.tail.mtime, now)
	h.quotaWindows = h.validAt(now)
	if now.Sub(c.quotaAt) > 10*time.Minute || c.quotaAt.After(now.Add(time.Minute)) {
		h.quotaWindows = quotaWindows{}
		h.PlanType = ""
	}
	return h
}

// A token_count event may arrive between polls. Only a newer Codex event
// for the same plan can update the account-wide API values.
func (c *codexTail) withQuota(now time.Time, q quotaSnapshot, authModified time.Time) harness {
	h := c.snapshot(now)
	// A previous login can still have recent events in the same log.
	if c.quotaAt.Before(authModified) {
		h.quotaWindows = quotaWindows{}
		h.PlanType = ""
	}
	if q.FetchedAt.IsZero() {
		return h
	}
	if c.quotaAt.After(q.FetchedAt) && (q.PlanType == "" || h.PlanType == "" || h.PlanType == q.PlanType) {
		q.overlay(h.quotaWindows)
	}
	h.quotaWindows = q.validAt(now)
	if q.PlanType != "" {
		h.PlanType = q.PlanType
	}
	return h
}

// --- Antigravity ---

func recentAntigravitySessions(brainDirs []string, limit int) []sessionCandidate {
	var out []sessionCandidate
	for _, brainDir := range brainDirs {
		entries, err := os.ReadDir(brainDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name() == "tempmediaStorage" {
				continue
			}
			p := filepath.Join(brainDir, entry.Name(), ".system_generated", "logs", "transcript.jsonl")
			if info, e := os.Stat(p); e == nil {
				out = append(out, sessionCandidate{path: p, mtime: info.ModTime()})
			}
		}
	}
	return sortAndCapCandidates(out, limit)
}

func latestAntigravitySession(brainDir string) string {
	c := recentAntigravitySessions([]string{brainDir}, 1)
	if len(c) == 0 {
		return ""
	}
	return c[0].path
}

func antigravitySessionID(path string) string {
	// <brainDir>/<convId>/.system_generated/logs/transcript.jsonl
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

type antigravityTail struct {
	tail      jsonlTail
	state     harness
	seenSteps map[int64]bool
}

func (g *antigravityTail) attachPath(latest string) {
	if latest == g.tail.path && g.state.Source != "" {
		return
	}
	id := ""
	if latest != "" {
		id = antigravitySessionID(latest)
	}
	*g = antigravityTail{
		state:     harness{Source: sourceAntigravity, Provider: "google", Stage: "idle", SessionID: id},
		seenSteps: make(map[int64]bool),
	}
	if latest == "" {
		return
	}
	g.tail.reset(latest, 0)
}

func (g *antigravityTail) attach(brainDir string) {
	g.attachPath(latestAntigravitySession(brainDir))
}

func (g *antigravityTail) event(line []byte) {
	var ev struct {
		StepIndex       *int64 `json:"step_index"`
		Type            string `json:"type"`
		Status          string `json:"status"`
		CreatedAt       string `json:"created_at"`
		Model           string `json:"model"`
		InputTokens     int64  `json:"input_tokens"`
		CacheReadTokens int64  `json:"cache_read_tokens"`
		OutputTokens    int64  `json:"output_tokens"`
		ToolCalls       []struct {
			Name string `json:"name"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	h := &g.state
	if g.seenSteps == nil {
		g.seenSteps = make(map[int64]bool)
	}
	updated := false
	switch ev.Type {
	case "PLANNER_RESPONSE":
		if ev.StepIndex != nil {
			if !g.seenSteps[*ev.StepIndex] {
				g.seenSteps[*ev.StepIndex] = true
				h.InputTokens += ev.InputTokens
				h.CacheReadTokens += ev.CacheReadTokens
				h.OutputTokens += ev.OutputTokens
				h.Steps++
			}
		} else {
			h.InputTokens += ev.InputTokens
			h.CacheReadTokens += ev.CacheReadTokens
			h.OutputTokens += ev.OutputTokens
			h.Steps++
		}
		if ev.Model != "" {
			h.Model = ev.Model
		}
		if ctx := ev.InputTokens + ev.CacheReadTokens; ctx > 0 {
			h.ContextUsed = ctx
		}
		if strings.EqualFold(ev.Status, "error") || strings.EqualFold(ev.Status, "failed") {
			h.Stage = "error"
			h.Tool = ""
		} else if len(ev.ToolCalls) > 0 {
			h.Stage = "tool"
			h.Tool = ev.ToolCalls[0].Name
			if len(ev.ToolCalls) > 1 {
				h.PendingSummary = fmt.Sprintf("并行调用 %d 个工具", len(ev.ToolCalls))
			} else {
				h.PendingSummary = ""
			}
		} else {
			h.Stage = "done"
			h.Tool = ""
			h.PendingSummary = ""
		}
		updated = true
	case "GENERIC", "USER_INPUT":
		if ev.Type == "USER_INPUT" {
			h.Turns++
		}
		h.Stage = "thinking"
		h.PendingSummary = ""
		updated = true
	}
	if updated {
		if ts := parseRFC3339Ms(ev.CreatedAt); ts > 0 {
			h.UpdatedAtMs = ts
		}
	}
}

func (g *antigravityTail) pump() {
	g.tail.pump(g.event)
}

func (g *antigravityTail) snapshot(now time.Time) harness {
	return snapshotHarness(g.state, g.tail.mtime, now)
}

// Claude Code, Qoder CN and WorkBuddy CN keep top-level JSONL sessions per project.

func recentProjectSessions(projectsDir string, limit int) []sessionCandidate {
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	var nonEmpty, empty []sessionCandidate
	for _, proj := range projects {
		if !proj.IsDir() {
			continue
		}
		pp := filepath.Join(projectsDir, proj.Name())
		files, err := os.ReadDir(pp)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			fp := filepath.Join(pp, f.Name())
			if info, e := os.Stat(fp); e == nil {
				cand := sessionCandidate{path: fp, mtime: info.ModTime()}
				if info.Size() > 0 {
					nonEmpty = append(nonEmpty, cand)
				} else {
					empty = append(empty, cand)
				}
			}
		}
	}
	if len(nonEmpty) > 0 {
		return sortAndCapCandidates(nonEmpty, limit)
	}
	return sortAndCapCandidates(empty, limit)
}

func latestProjectSession(projectsDir string) (string, time.Time) {
	c := recentProjectSessions(projectsDir, 1)
	if len(c) == 0 {
		return "", time.Time{}
	}
	return c[0].path, c[0].mtime
}

type claudeTail struct {
	tail           jsonlTail
	state          harness
	hasCostState   bool
	seenAssistUUID map[string]bool
	assistIn       int64
	assistOut      int64
	assistCache    int64
}

func (c *claudeTail) attachPath(latest string) {
	if latest == c.tail.path && c.state.Source != "" {
		return
	}
	id := ""
	if latest != "" {
		id = strings.TrimSuffix(filepath.Base(latest), ".jsonl")
	}
	*c = claudeTail{
		state:          harness{Source: sourceClaude, Provider: "anthropic", Currency: "USD", Stage: "idle", SessionID: id},
		seenAssistUUID: make(map[string]bool),
	}
	if latest == "" {
		return
	}
	c.tail.reset(latest, 4<<20)
}

func (c *claudeTail) attach(projectsDir string) (time.Time, bool) {
	latest, mtime := latestProjectSession(projectsDir)
	if latest == c.tail.path && c.state.Source != "" {
		return mtime, latest != ""
	}
	c.attachPath(latest)
	return mtime, latest != ""
}

func (c *claudeTail) event(line []byte) {
	var ev struct {
		Type              string   `json:"type"`
		Subtype           string   `json:"subtype"`
		Timestamp         string   `json:"timestamp"`
		UUID              string   `json:"uuid"`
		SessionID         string   `json:"sessionId"`
		Cwd               string   `json:"cwd"`
		GitBranch         string   `json:"gitBranch"`
		Effort            string   `json:"effort"`
		PerTurnEffort     string   `json:"perTurnEffort"`
		PermissionMode    string   `json:"permissionMode"`
		CustomTitle       string   `json:"customTitle"`
		AgentName         string   `json:"agentName"`
		RetryAttempt      int64    `json:"retryAttempt"`
		RetryInMs         int64    `json:"retryInMs"`
		HookErrors        []string `json:"hookErrors"`
		TotalCostUSD      *float64 `json:"totalCostUSD"`
		TotalDuration     int64    `json:"totalDuration"`
		TotalAPIDuration  int64    `json:"totalAPIDuration"`
		TotalLinesAdded   int64    `json:"totalLinesAdded"`
		TotalLinesRemoved int64    `json:"totalLinesRemoved"`
		ModelUsage        map[string]struct {
			InputTokens          int64 `json:"inputTokens"`
			OutputTokens         int64 `json:"outputTokens"`
			CacheReadInputTokens int64 `json:"cacheReadInputTokens"`
		} `json:"modelUsage"`
		Message struct {
			Model      string          `json:"model"`
			StopReason string          `json:"stop_reason"`
			Content    json.RawMessage `json:"content"`
			Usage      *struct {
				InputTokens          int64 `json:"input_tokens"`
				OutputTokens         int64 `json:"output_tokens"`
				CacheReadInputTokens int64 `json:"cache_read_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	h := &c.state
	if ev.SessionID != "" {
		h.SessionID = ev.SessionID
	}
	if ev.Cwd != "" {
		h.Cwd = ev.Cwd
	}
	if ev.GitBranch != "" {
		h.GitBranch = ev.GitBranch
	}
	if ev.PerTurnEffort != "" {
		h.ReasoningEffort = ev.PerTurnEffort
	} else if ev.Effort != "" {
		h.ReasoningEffort = ev.Effort
	}
	if ev.PermissionMode != "" {
		h.PermissionMode = ev.PermissionMode
	}
	updated := false
	switch ev.Type {
	case "custom-title":
		if ev.CustomTitle != "" {
			h.SessionTitle = sanitizeSummary(ev.CustomTitle, 48)
		}
	case "agent-name":
		if ev.AgentName != "" && h.SessionTitle == "" {
			h.SessionTitle = sanitizeSummary(ev.AgentName, 48)
		}
	case "cost-state":
		var in, out, cache int64
		for _, mu := range ev.ModelUsage {
			in += mu.InputTokens
			out += mu.OutputTokens
			cache += mu.CacheReadInputTokens
		}
		if len(ev.ModelUsage) > 0 {
			c.hasCostState = true
			h.InputTokens = in
			h.OutputTokens = out
			h.CacheReadTokens = cache
		}
		if ev.TotalCostUSD != nil {
			cost := *ev.TotalCostUSD
			h.SessionCost = &cost
			h.Currency = "USD"
		}
		if ev.TotalDuration > 0 {
			h.DurationMs = ev.TotalDuration
		}
		if ev.TotalAPIDuration > 0 {
			h.ApiDurationMs = ev.TotalAPIDuration
		}
		if ev.TotalLinesAdded > 0 || ev.TotalLinesRemoved > 0 {
			h.LinesAdded = ev.TotalLinesAdded
			h.LinesRemoved = ev.TotalLinesRemoved
		}
	case "assistant":
		if ev.Message.Model != "" {
			h.Model = ev.Message.Model
		}
		if ev.Message.Usage != nil {
			if ctx := ev.Message.Usage.InputTokens + ev.Message.Usage.CacheReadInputTokens; ctx > 0 {
				h.ContextUsed = ctx
			}
			if c.seenAssistUUID == nil {
				c.seenAssistUUID = make(map[string]bool)
			}
			key := ev.UUID
			if key == "" || !c.seenAssistUUID[key] {
				if key != "" {
					c.seenAssistUUID[key] = true
				}
				c.assistIn += ev.Message.Usage.InputTokens
				c.assistOut += ev.Message.Usage.OutputTokens
				c.assistCache += ev.Message.Usage.CacheReadInputTokens
				if !c.hasCostState {
					h.InputTokens = c.assistIn
					h.OutputTokens = c.assistOut
					h.CacheReadTokens = c.assistCache
				}
				h.Steps++
			}
		}
		var parts []struct {
			Type  string         `json:"type"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		}
		if len(ev.Message.Content) > 0 && json.Unmarshal(ev.Message.Content, &parts) == nil {
			for _, part := range parts {
				if part.Type == "tool_use" && part.Name != "" {
					h.Tool = part.Name
					if sum := summarizeToolInput(part.Name, part.Input); sum != part.Name {
						h.PendingSummary = sum
					}
				}
			}
		}
		switch ev.Message.StopReason {
		case "tool_use":
			h.Stage = "tool"
			h.RetryAttempt = 0
			h.LastError = ""
		case "end_turn":
			h.Stage = "done"
			h.RetryAttempt = 0
			h.PendingSummary = ""
		default:
			if h.Tool != "" && ev.Message.StopReason == "" {
				h.Stage = "tool"
			} else {
				h.Stage = "thinking"
			}
		}
		updated = true
	case "user", "api-request":
		if ev.Type == "user" {
			h.Turns++
		}
		h.Stage = "thinking"
		h.RetryAttempt = 0
		h.LastError = ""
		updated = true
	case "system":
		switch ev.Subtype {
		case "stop_hook_summary":
			if len(ev.HookErrors) > 0 {
				h.Stage = "error"
				h.LastError = sanitizeSummary(ev.HookErrors[0], 64)
			} else {
				h.Stage = "done"
			}
			updated = true
		case "api_error":
			h.Stage = "retrying"
			h.RetryAttempt = ev.RetryAttempt
			h.RetryInMs = ev.RetryInMs
			h.LastError = "API 重试中"
			updated = true
		}
	}
	if updated {
		if ts := parseRFC3339Ms(ev.Timestamp); ts > 0 {
			h.UpdatedAtMs = ts
		}
	}
}

func (c *claudeTail) pump() {
	c.tail.pump(c.event)
}

func (c *claudeTail) snapshot(now time.Time) harness {
	return snapshotHarness(c.state, c.tail.mtime, now)
}
