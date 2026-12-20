package main

import (
	"bytes"
	"encoding/json"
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
		return 4
	case "tool":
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

func latestCodexSession(sessionsDir string) string {
	years, err := os.ReadDir(sessionsDir)
	if err != nil {
		return ""
	}
	sortDesc := func(entries []os.DirEntry) {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
	}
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
				var best string
				var newest time.Time
				for _, f := range files {
					if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
						continue
					}
					fp := filepath.Join(dp, f.Name())
					if info, e := os.Stat(fp); e == nil && info.ModTime().After(newest) {
						newest = info.ModTime()
						best = fp
					}
				}
				if best != "" {
					return best
				}
			}
		}
	}
	return ""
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
				Model         string `json:"model"`
				ModelProvider string `json:"model_provider"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Type == "session_meta" && ev.Payload.ModelProvider != "" {
			c.state.Provider = ev.Payload.ModelProvider
		}
		if ev.Type == "turn_context" && ev.Payload.Model != "" {
			c.state.Model = ev.Payload.Model
			break
		}
	}
}

func (c *codexTail) event(line []byte) {
	var ev struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Payload   struct {
			Type          string `json:"type"`
			Role          string `json:"role"`
			Name          string `json:"name"`
			Model         string `json:"model"`
			ModelProvider string `json:"model_provider"`
			Info          *struct {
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
	case "turn_context":
		if ev.Payload.Model != "" {
			h.Model = ev.Payload.Model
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
		case "task_complete", "turn_aborted":
			h.Stage = "done"
			updated = true
		case "exec_approval_request", "apply_patch_approval_request":
			h.Stage = "waiting"
			updated = true
		case "task_started":
			h.Stage = "thinking"
			updated = true
		}
	case "response_item":
		switch ev.Payload.Type {
		case "custom_tool_call", "function_call":
			h.Stage = "tool"
			if ev.Payload.Name != "" {
				h.Tool = ev.Payload.Name
			}
			updated = true
		case "reasoning", "custom_tool_call_output", "function_call_output":
			h.Stage = "thinking"
			updated = true
		case "message":
			if ev.Payload.Role == "user" {
				h.Stage = "thinking"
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

func latestAntigravitySession(brainDir string) string {
	entries, err := os.ReadDir(brainDir)
	if err != nil {
		return ""
	}
	var best string
	var newest time.Time
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "tempmediaStorage" {
			continue
		}
		p := filepath.Join(brainDir, entry.Name(), ".system_generated", "logs", "transcript.jsonl")
		if info, e := os.Stat(p); e == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
			best = p
		}
	}
	return best
}

type antigravityTail struct {
	tail      jsonlTail
	state     harness
	seenSteps map[int64]bool
}

func (g *antigravityTail) attach(brainDir string) {
	latest := latestAntigravitySession(brainDir)
	if latest == g.tail.path && g.state.Source != "" {
		return
	}
	*g = antigravityTail{
		state:     harness{Source: sourceAntigravity, Provider: "google", Stage: "idle"},
		seenSteps: make(map[int64]bool),
	}
	if latest == "" {
		return
	}
	g.tail.reset(latest, 0)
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
			}
		} else {
			h.InputTokens += ev.InputTokens
			h.CacheReadTokens += ev.CacheReadTokens
			h.OutputTokens += ev.OutputTokens
		}
		if ev.Model != "" {
			h.Model = ev.Model
		}
		if ctx := ev.InputTokens + ev.CacheReadTokens; ctx > 0 {
			h.ContextUsed = ctx
		}
		if len(ev.ToolCalls) > 0 {
			h.Stage = "tool"
			h.Tool = ev.ToolCalls[0].Name
		} else {
			h.Stage = "done"
			h.Tool = ""
		}
		updated = true
	case "GENERIC", "USER_INPUT":
		h.Stage = "thinking"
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

func latestProjectSession(projectsDir string) (string, time.Time) {
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return "", time.Time{}
	}
	var best string
	var newest time.Time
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
			if info, e := os.Stat(fp); e == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
				best = fp
			}
		}
	}
	return best, newest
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

func (c *claudeTail) attach(projectsDir string) (time.Time, bool) {
	latest, mtime := latestProjectSession(projectsDir)
	if latest == c.tail.path && c.state.Source != "" {
		return mtime, latest != ""
	}
	*c = claudeTail{
		state:          harness{Source: sourceClaude, Provider: "anthropic", Currency: "USD", Stage: "idle"},
		seenAssistUUID: make(map[string]bool),
	}
	if latest == "" {
		return time.Time{}, false
	}
	c.tail.reset(latest, 4<<20)
	return mtime, true
}

func (c *claudeTail) event(line []byte) {
	var ev struct {
		Type         string   `json:"type"`
		Subtype      string   `json:"subtype"`
		Timestamp    string   `json:"timestamp"`
		UUID         string   `json:"uuid"`
		TotalCostUSD *float64 `json:"totalCostUSD"`
		ModelUsage   map[string]struct {
			InputTokens          int64 `json:"inputTokens"`
			OutputTokens         int64 `json:"outputTokens"`
			CacheReadInputTokens int64 `json:"cacheReadInputTokens"`
		} `json:"modelUsage"`
		Message struct {
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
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
	updated := false
	switch ev.Type {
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
			}
		}
		switch ev.Message.StopReason {
		case "tool_use":
			h.Stage = "tool"
		case "end_turn":
			h.Stage = "done"
		default:
			h.Stage = "thinking"
		}
		updated = true
	case "user", "api-request":
		h.Stage = "thinking"
		updated = true
	case "system":
		if ev.Subtype == "stop_hook_summary" {
			h.Stage = "done"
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
