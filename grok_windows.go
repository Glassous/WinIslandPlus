package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func parseGrokComposer(raw string) harness {
	var v struct {
		Name, Title                                         string
		LastUpdatedAt, ContextTokensUsed, ContextTokenLimit int64
		ContextUsagePercent                                 *float64
		Status                                              string
		HasBlockingPendingActions                           bool
		ModelConfig                                         struct{ ModelName string }
	}
	h := harness{Source: sourceGrok, Stage: "idle"}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return h
	}
	h.Model = v.ModelConfig.ModelName
	if v.Name != "" {
		h.SessionTitle = sanitizeSummary(v.Name, 48)
	} else if v.Title != "" {
		h.SessionTitle = sanitizeSummary(v.Title, 48)
	}
	h.UpdatedAtMs = v.LastUpdatedAt
	h.ContextUsed, h.ContextWindow = v.ContextTokensUsed, v.ContextTokenLimit
	h.contextPercent = v.ContextUsagePercent
	switch v.Status {
	case "generating", "running", "in_progress":
		h.Stage = "thinking"
	case "completed", "aborted", "cancelled":
		h.Stage = "done"
	case "error", "failed":
		h.Stage = "error"
	}
	if v.HasBlockingPendingActions {
		h.Stage = "waiting"
	}
	return h
}

func grokSession(home, db string, now time.Time) harness {
	// Never scan all conversation bodies. Read only the latest non-archived
	// top-level composer selected by the editor's header index.
	const latest = `SELECT value FROM cursorDiskKV WHERE key='composerData:' ||
        (SELECT composerId FROM composerHeaders WHERE isArchived=0 AND isSubagent=0
        ORDER BY lastUpdatedAt DESC LIMIT 1) AND length(value)<=8388608`
	h := parseGrokComposer(sqliteText(db, latest))
	h.PlanType = sqliteText(db, `SELECT value FROM ItemTable WHERE key='cursorAuth/stripeMembershipType' AND length(value)<32`)
	dir := filepath.Join(home, ".grok", "agent-host-daemon")
	var pulse struct {
		SavedAtMs           int64
		Sessions            int
		TurnRunningSessions int
		SubagentSessions    int
	}
	readJSON(filepath.Join(dir, "lifecycle", "last-memory.json"), 32<<10, &pulse)
	if pulse.Sessions > 0 {
		h.ActiveCount = pulse.Sessions
	}
	if pulse.SubagentSessions > 0 {
		h.SubagentCount = pulse.SubagentSessions
	}
	// New Build sessions live outside the older Cursor composer table.
	entries, _ := os.ReadDir(filepath.Join(dir, "sessions"))
	latestUpdate := time.Time{}
	var path string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		file := filepath.Join(dir, "sessions", entry.Name(), "session.sqlite")
		for _, suffix := range []string{"", "-wal"} {
			if st, err := os.Stat(file + suffix); err == nil && st.ModTime().After(latestUpdate) {
				latestUpdate, path = st.ModTime(), file
			}
		}
	}
	if path != "" {
		var listing struct {
			UpdatedAtMs int64
			IsArchived  bool
			Title       string
		}
		raw := sqliteText(path, `SELECT value FROM ItemTable WHERE key='agentHost:listingProjection'`)
		if json.Unmarshal([]byte(raw), &listing) == nil && !listing.IsArchived && listing.UpdatedAtMs > h.UpdatedAtMs {
			h = harness{
				Source:        sourceGrok,
				PlanType:      h.PlanType,
				Stage:         "done",
				UpdatedAtMs:   listing.UpdatedAtMs,
				SessionTitle:  sanitizeSummary(listing.Title, 48),
				ActiveCount:   h.ActiveCount,
				SubagentCount: h.SubagentCount,
			}
		}
	}
	if age := now.UnixMilli() - pulse.SavedAtMs; age >= 0 && age < 60000 && pulse.TurnRunningSessions > 0 {
		if h.Stage != "waiting" {
			h.Stage = "thinking"
		}
		h.UpdatedAtMs = pulse.SavedAtMs
	}
	return h
}

type periodQuota struct {
	used  float64
	reset int64
}

func parseGrokQuota(body []byte) (quotaSnapshot, bool) {
	var data struct {
		PlanUsage                          struct{ TotalPercentUsed *float64 }
		BillingCycleStart, BillingCycleEnd json.RawMessage
	}
	if json.Unmarshal(body, &data) != nil {
		return quotaSnapshot{}, false
	}
	used := data.PlanUsage.TotalPercentUsed
	if used == nil || *used < 0 || *used > 100 {
		return quotaSnapshot{}, false
	}
	stamp := func(v json.RawMessage) int64 {
		s := strings.Trim(string(v), "\"")
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return quotaReset(s)
		}
		if n > 1e12 {
			n /= 1000
		}
		return n
	}
	start, end := stamp(data.BillingCycleStart), stamp(data.BillingCycleEnd)
	if end < 0 {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{FetchedAt: time.Now()}
	if start > 0 && (end-start == int64(oneWeek/time.Second) || end-start == int64(fiveHours/time.Second)) {
		q.set(time.Duration(end-start)*time.Second, used, end)
	} else {
		q.period = &periodQuota{used: *used, reset: end}
	}
	return q, true
}

func fetchGrokQuota(ctx context.Context, client *http.Client, db string) (quotaSnapshot, int, bool) {
	token := sqliteText(db, `SELECT value FROM ItemTable WHERE key='cursorAuth/accessToken' AND length(value)<65536`)
	if token == "" {
		return quotaSnapshot{}, 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage", strings.NewReader("{}"))
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("X-Cursor-Client-Type", "cli")
	return requestQuota(client, req, parseGrokQuota)
}
