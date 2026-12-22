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

func grokAuthPath(home string) string {
	if configured := os.Getenv("GROK_HOME"); configured != "" {
		return filepath.Join(configured, "auth.json")
	}
	return filepath.Join(home, ".grok", "auth.json")
}

func parseGrokBilling(body []byte, now time.Time) (quotaSnapshot, bool) {
	var data struct {
		SubscriptionTier string
		Config           struct {
			CreditUsagePercent *float64
			CurrentPeriod      struct {
				Type       string
				Start, End time.Time
			}
		}
	}
	if json.Unmarshal(body, &data) != nil {
		return quotaSnapshot{}, false
	}
	config := data.Config
	period := config.CurrentPeriod
	if period.Start.IsZero() || now.Before(period.Start) || !now.Before(period.End) {
		return quotaSnapshot{}, false
	}
	used := config.CreditUsagePercent
	if used == nil {
		// The billing RPC omits the default zero percentage in an active period.
		used = new(0.0)
	}
	if !validQuotaPct(used) {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{FetchedAt: now, PlanType: sanitizeSummary(data.SubscriptionTier, 24)}
	switch period.Type {
	case "USAGE_PERIOD_TYPE_WEEKLY":
		q.set(oneWeek, used, period.End.Unix())
	case "USAGE_PERIOD_TYPE_MONTHLY":
		q.period = &periodQuota{used: *used, reset: period.End.Unix()}
	default:
		return quotaSnapshot{}, false
	}
	return q, true
}

func fetchGrokBilling(ctx context.Context, client *http.Client, path string) (quotaSnapshot, int, bool) {
	const cliScope = "https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828"
	var entries map[string]struct {
		Key       string
		UserID    string    `json:"user_id"`
		Mode      string    `json:"auth_mode"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if !readJSON(path, 256<<10, &entries) {
		return quotaSnapshot{}, 0, false
	}
	auth := entries[cliScope]
	if auth.Mode != "oidc" || auth.Key == "" || auth.UserID == "" {
		return quotaSnapshot{}, 0, false
	}
	if !auth.ExpiresAt.IsZero() && !time.Now().Before(auth.ExpiresAt) {
		return quotaSnapshot{}, http.StatusUnauthorized, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://cli-chat-proxy.grok.com/v1/billing?format=credits", nil)
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	req.Header.Set("Authorization", "Bearer "+auth.Key)
	req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	req.Header.Set("X-Userid", auth.UserID)
	return requestQuota(client, req, func(body []byte) (quotaSnapshot, bool) {
		return parseGrokBilling(body, time.Now())
	})
}

func parseGrokQuota(body []byte) (quotaSnapshot, bool) {
	var data struct {
		PlanUsage                          struct{ TotalPercentUsed *float64 }
		BillingCycleStart, BillingCycleEnd json.RawMessage
		MembershipType                     string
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
	q := quotaSnapshot{FetchedAt: time.Now(), PlanType: sanitizeSummary(data.MembershipType, 24)}
	if start > 0 && (end-start == int64(oneWeek/time.Second) || end-start == int64(fiveHours/time.Second)) {
		q.set(time.Duration(end-start)*time.Second, used, end)
	} else {
		q.period = &periodQuota{used: *used, reset: end}
	}
	return q, true
}

func fetchGrokQuota(ctx context.Context, client *http.Client, db string) (quotaSnapshot, int, bool) {
	token := sqliteText(db, `SELECT value FROM ItemTable WHERE key='cursorAuth/accessToken' AND length(value)<65536`)
	// Older desktop releases persisted the login JWT here. Current releases
	// store an encrypted value, which cannot serve as a bearer token.
	if strings.Count(token, ".") != 2 {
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
