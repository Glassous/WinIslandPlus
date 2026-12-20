package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type quotaSnapshot struct {
	PlanType       string
	Quota5hUsed    *float64
	Quota5hReset   int64
	QuotaWeekUsed  *float64
	QuotaWeekReset int64
	FetchedAt      time.Time
}

func (q quotaSnapshot) apply(h *harness) {
	if h == nil {
		return
	}
	if q.PlanType != "" {
		h.PlanType = q.PlanType
	}
	if q.Quota5hUsed != nil {
		v := *q.Quota5hUsed
		h.Quota5hUsed = &v
		h.Quota5hReset = q.Quota5hReset
	}
	if q.QuotaWeekUsed != nil {
		v := *q.QuotaWeekUsed
		h.QuotaWeekUsed = &v
		h.QuotaWeekReset = q.QuotaWeekReset
	}
}

func parseCodexWhamUsage(body []byte) (quotaSnapshot, bool) {
	var resp struct {
		PlanType  string `json:"plan_type"`
		RateLimit *struct {
			PrimaryWindow *struct {
				UsedPercent        *float64 `json:"used_percent"`
				LimitWindowSeconds int      `json:"limit_window_seconds"`
				ResetAt            int64    `json:"reset_at"`
			} `json:"primary_window"`
			SecondaryWindow *struct {
				UsedPercent        *float64 `json:"used_percent"`
				LimitWindowSeconds int      `json:"limit_window_seconds"`
				ResetAt            int64    `json:"reset_at"`
			} `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.Unmarshal(body, &resp) != nil || resp.RateLimit == nil {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{PlanType: resp.PlanType, FetchedAt: time.Now()}
	apply := func(pct *float64, secs int, resetAt int64) {
		if pct == nil {
			return
		}
		v := *pct
		switch {
		case secs > 0 && secs <= 36000:
			q.Quota5hUsed = &v
			q.Quota5hReset = resetAt
		case secs >= 86400:
			q.QuotaWeekUsed = &v
			q.QuotaWeekReset = resetAt
		}
	}
	if w := resp.RateLimit.PrimaryWindow; w != nil {
		apply(w.UsedPercent, w.LimitWindowSeconds, w.ResetAt)
	}
	if w := resp.RateLimit.SecondaryWindow; w != nil {
		apply(w.UsedPercent, w.LimitWindowSeconds, w.ResetAt)
	}
	if q.Quota5hUsed == nil && q.QuotaWeekUsed == nil {
		return quotaSnapshot{}, false
	}
	return q, true
}

func parseClaudeOAuthUsage(body []byte) (quotaSnapshot, bool) {
	var resp struct {
		FiveHour *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		} `json:"five_hour"`
		SevenDay *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		} `json:"seven_day"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{FetchedAt: time.Now()}
	if resp.FiveHour != nil && resp.FiveHour.Utilization != nil {
		v := *resp.FiveHour.Utilization
		q.Quota5hUsed = &v
		q.Quota5hReset = parseRFC3339Ms(resp.FiveHour.ResetsAt) / 1000
	}
	if resp.SevenDay != nil && resp.SevenDay.Utilization != nil {
		v := *resp.SevenDay.Utilization
		q.QuotaWeekUsed = &v
		q.QuotaWeekReset = parseRFC3339Ms(resp.SevenDay.ResetsAt) / 1000
	}
	if q.Quota5hUsed == nil && q.QuotaWeekUsed == nil {
		return quotaSnapshot{}, false
	}
	return q, true
}

func fetchCodexQuota(ctx context.Context, client *http.Client, authPath string) (quotaSnapshot, int, bool) {
	var auth struct {
		Tokens struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if !readJSON(authPath, 256<<10, &auth) || auth.Tokens.AccessToken == "" {
		return quotaSnapshot{}, 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://chatgpt.com/backend-api/wham/usage", nil)
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	req.Header.Set("Authorization", "Bearer "+auth.Tokens.AccessToken)
	req.Header.Set("User-Agent", "codex-cli")
	if auth.Tokens.AccountID != "" {
		req.Header.Set("ChatGPT-Account-Id", auth.Tokens.AccountID)
	}
	resp, err := client.Do(req)
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return quotaSnapshot{}, resp.StatusCode, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return quotaSnapshot{}, resp.StatusCode, false
	}
	q, ok := parseCodexWhamUsage(body)
	return q, resp.StatusCode, ok
}

func fetchClaudeQuota(ctx context.Context, client *http.Client, credPath string) (quotaSnapshot, int, bool) {
	var cred struct {
		ClaudeAiOauth struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if !readJSON(credPath, 256<<10, &cred) || cred.ClaudeAiOauth.AccessToken == "" {
		return quotaSnapshot{}, 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.anthropic.com/api/oauth/usage", nil)
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	req.Header.Set("Authorization", "Bearer "+cred.ClaudeAiOauth.AccessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return quotaSnapshot{}, resp.StatusCode, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return quotaSnapshot{}, resp.StatusCode, false
	}
	q, ok := parseClaudeOAuthUsage(body)
	return q, resp.StatusCode, ok
}

type quotaCache struct {
	mu      sync.RWMutex
	codex   *quotaSnapshot
	claude  *quotaSnapshot
	nextCdx time.Time
	nextCld time.Time
	busyCdx bool
	busyCld bool
	client  *http.Client
}

func newQuotaCache() *quotaCache {
	return &quotaCache{
		client: &http.Client{Timeout: 8 * time.Second},
	}
}

func (qc *quotaCache) maybeRefreshCodex(ctx context.Context, userProfile string) {
	now := time.Now()
	qc.mu.Lock()
	if qc.busyCdx || now.Before(qc.nextCdx) {
		qc.mu.Unlock()
		return
	}
	qc.busyCdx = true
	qc.mu.Unlock()

	authPath := filepath.Join(userProfile, ".codex", "auth.json")
	go func() {
		q, status, ok := fetchCodexQuota(ctx, qc.client, authPath)
		qc.mu.Lock()
		defer qc.mu.Unlock()
		qc.busyCdx = false
		if ok {
			cp := q
			qc.codex = &cp
			qc.nextCdx = time.Now().Add(60 * time.Second)
			return
		}
		if status == http.StatusTooManyRequests {
			qc.nextCdx = time.Now().Add(5 * time.Minute)
		} else if _, err := os.Stat(authPath); err != nil {
			qc.nextCdx = time.Now().Add(5 * time.Minute)
		} else {
			qc.nextCdx = time.Now().Add(2 * time.Minute)
		}
	}()
}

func (qc *quotaCache) maybeRefreshClaude(ctx context.Context, userProfile string) {
	now := time.Now()
	qc.mu.Lock()
	if qc.busyCld || now.Before(qc.nextCld) {
		qc.mu.Unlock()
		return
	}
	qc.busyCld = true
	qc.mu.Unlock()

	credPath := filepath.Join(userProfile, ".claude", ".credentials.json")
	go func() {
		q, status, ok := fetchClaudeQuota(ctx, qc.client, credPath)
		qc.mu.Lock()
		defer qc.mu.Unlock()
		qc.busyCld = false
		if ok {
			cp := q
			qc.claude = &cp
			qc.nextCld = time.Now().Add(5 * time.Minute)
			return
		}
		if status == http.StatusTooManyRequests {
			qc.nextCld = time.Now().Add(10 * time.Minute)
		} else {
			qc.nextCld = time.Now().Add(5 * time.Minute)
		}
	}()
}

func (qc *quotaCache) getCodex() *quotaSnapshot {
	qc.mu.RLock()
	defer qc.mu.RUnlock()
	if qc.codex == nil {
		return nil
	}
	cp := *qc.codex
	return &cp
}

func (qc *quotaCache) getClaude() *quotaSnapshot {
	qc.mu.RLock()
	defer qc.mu.RUnlock()
	if qc.claude == nil {
		return nil
	}
	cp := *qc.claude
	return &cp
}
