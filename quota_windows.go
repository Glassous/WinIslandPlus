package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"
)

const (
	fiveHours = 5 * time.Hour
	oneWeek   = 7 * 24 * time.Hour
)

// Keep the status-file contract in used percentages. Only the view converts
// these to remaining percentages. A nil value means unknown, including after reset.
type quotaWindows struct {
	Quota5hUsed, QuotaWeekUsed   *float64
	Quota5hReset, QuotaWeekReset int64
}

func (w quotaWindows) hasQuota() bool {
	return w.Quota5hUsed != nil || w.QuotaWeekUsed != nil
}

func (w *quotaWindows) set(duration time.Duration, used *float64, reset int64) {
	if used == nil || *used < 0 || *used > 100 || reset < 0 {
		return
	}
	switch duration {
	case fiveHours:
		w.Quota5hUsed, w.Quota5hReset = used, reset
	case oneWeek:
		w.QuotaWeekUsed, w.QuotaWeekReset = used, reset
	}
}

func (w quotaWindows) validAt(now time.Time) quotaWindows {
	var out quotaWindows
	if w.Quota5hReset == 0 || w.Quota5hReset > now.Unix() {
		out.set(fiveHours, w.Quota5hUsed, w.Quota5hReset)
	}
	if w.QuotaWeekReset == 0 || w.QuotaWeekReset > now.Unix() {
		out.set(oneWeek, w.QuotaWeekUsed, w.QuotaWeekReset)
	}
	return out
}

func (w *quotaWindows) overlay(other quotaWindows) {
	w.set(fiveHours, other.Quota5hUsed, other.Quota5hReset)
	w.set(oneWeek, other.QuotaWeekUsed, other.QuotaWeekReset)
}

type quotaSnapshot struct {
	quotaWindows
	period     *periodQuota
	thirdParty quotaWindows // Antigravity's shared Claude/GPT pool
	PlanType   string
	FetchedAt  time.Time
}

type codexWindow struct {
	UsedPercent *float64 `json:"used_percent"`
	Seconds     int64    `json:"limit_window_seconds"`
	Minutes     int64    `json:"window_minutes"`
	ResetAt     int64    `json:"reset_at"`
	ResetsAt    int64    `json:"resets_at"`
	ResetAfter  *int64   `json:"reset_after_seconds"`
}

func codexWindows(now time.Time, windows ...*codexWindow) quotaWindows {
	var q quotaWindows
	for _, w := range windows {
		if w == nil {
			continue
		}
		duration := time.Duration(w.Seconds) * time.Second
		if w.Seconds == 0 {
			duration = time.Duration(w.Minutes) * time.Minute
		}
		reset := w.ResetAt
		if reset == 0 {
			reset = w.ResetsAt
		}
		if reset == 0 && w.ResetAfter != nil {
			reset = now.Unix() + *w.ResetAfter
		}
		q.set(duration, w.UsedPercent, reset)
	}
	return q
}

func parseCodexWhamUsage(body []byte) (quotaSnapshot, bool) {
	var resp struct {
		PlanType  string `json:"plan_type"`
		RateLimit struct {
			Primary   *codexWindow `json:"primary_window"`
			Secondary *codexWindow `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{PlanType: resp.PlanType, FetchedAt: time.Now()}
	q.quotaWindows = codexWindows(q.FetchedAt, resp.RateLimit.Primary, resp.RateLimit.Secondary)
	return q, q.hasQuota()
}

func quotaReset(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return -1
	}
	return t.Unix()
}

func parseClaudeOAuthUsage(body []byte) (quotaSnapshot, bool) {
	type window struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	}
	var resp struct {
		FiveHour window `json:"five_hour"`
		SevenDay window `json:"seven_day"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{FetchedAt: time.Now()}
	q.set(fiveHours, resp.FiveHour.Utilization, quotaReset(resp.FiveHour.ResetsAt))
	q.set(oneWeek, resp.SevenDay.Utilization, quotaReset(resp.SevenDay.ResetsAt))
	return q, q.hasQuota()
}

// Do not forward account headers or local daemon tokens on redirects.
var quotaClient = newQuotaClient()

func requestQuota(client *http.Client, req *http.Request, parse func([]byte) (quotaSnapshot, bool)) (quotaSnapshot, int, bool) {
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
	q, ok := parse(body)
	return q, resp.StatusCode, ok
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
	return requestQuota(client, req, parseCodexWhamUsage)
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
	return requestQuota(client, req, parseClaudeOAuthUsage)
}

type quotaFetch func(context.Context, *http.Client, string) (quotaSnapshot, int, bool)

type quotaResult struct {
	snapshot quotaSnapshot
	status   int
	ok       bool
}

// The monitor owns the poller. A worker can only publish into its own
// buffered channel, so a response from a previous login can be discarded.
type quotaPoller struct {
	cached       quotaSnapshot
	previous     quotaSnapshot // one unmerged response, with its original expiry
	next         time.Time
	backoffUntil time.Time
	modified     time.Time
	pending      <-chan quotaResult
}

func (p *quotaPoller) forceNext(now time.Time) bool {
	if !p.backoffUntil.IsZero() && now.Before(p.backoffUntil) {
		return false
	}
	p.next = time.Time{}
	return true
}

func (p *quotaPoller) refresh(ctx context.Context, now time.Time, path string, interval time.Duration, fetch quotaFetch) quotaSnapshot {
	var modified time.Time
	if info, err := os.Stat(path); err == nil {
		modified = info.ModTime()
	} else if !os.IsNotExist(err) {
		// A sharing violation while the file is being written is not a logout.
		return p.current(now, interval)
	}
	if !modified.Equal(p.modified) {
		*p = quotaPoller{modified: modified}
	}
	if modified.IsZero() {
		return quotaSnapshot{}
	}
	return p.poll(ctx, now, path, interval, fetch)
}

func (p *quotaPoller) poll(ctx context.Context, now time.Time, path string, interval time.Duration, fetch quotaFetch) quotaSnapshot {
	select {
	case result := <-p.pending:
		p.pending = nil
		p.accept(result, now, interval)
	default:
	}
	if p.pending == nil && !now.Before(p.next) {
		ch := make(chan quotaResult, 1)
		p.pending = ch
		go func() {
			q, status, ok := fetch(ctx, quotaClient, path)
			ch <- quotaResult{q, status, ok}
		}()
	}
	return p.current(now, interval)
}

func (p *quotaPoller) current(now time.Time, interval time.Duration) quotaSnapshot {
	q := p.cached
	if q.FetchedAt.IsZero() || now.Sub(q.FetchedAt) > 2*interval {
		return quotaSnapshot{}
	}
	// A partial response can omit one window. Do not renew the lifetime
	// of that window, cross plans, or bring it back after its reset.
	if prev := p.previous; prev.PlanType == q.PlanType && !prev.FetchedAt.IsZero() && now.Sub(prev.FetchedAt) <= 2*interval {
		w := prev.validAt(now)
		w.overlay(q.quotaWindows)
		q.quotaWindows = w
		w = prev.thirdParty.validAt(now)
		w.overlay(q.thirdParty)
		q.thirdParty = w
	}
	q.quotaWindows = q.validAt(now)
	q.thirdParty = q.thirdParty.validAt(now)
	if q.period != nil && q.period.reset > 0 && q.period.reset <= now.Unix() {
		q.period = nil
	}
	return q
}

func (p *quotaPoller) accept(r quotaResult, now time.Time, interval time.Duration) {
	p.next = now.Add(interval)
	if !r.ok {
		switch r.status {
		case http.StatusTooManyRequests:
			backoff := max(5*time.Minute, 2*interval)
			p.next = now.Add(backoff)
			p.backoffUntil = p.next
		case http.StatusUnauthorized, http.StatusForbidden:
			p.cached, p.previous = quotaSnapshot{}, quotaSnapshot{}
		default:
			// Allow a retry before a still-valid reading expires after a
			// transient network failure or an unreadable response.
			if !p.cached.FetchedAt.IsZero() && now.Sub(p.cached.FetchedAt) < 2*interval {
				p.next = now.Add(min(interval, 10*time.Second))
			}
		}
		return
	}
	p.backoffUntil = time.Time{}
	p.previous, p.cached = p.cached, r.snapshot
	if q := p.cached.period; q != nil {
		if t := time.Unix(q.reset, 0); t.After(now) && t.Before(p.next) {
			p.next = t
		}
	}
	for _, w := range []quotaWindows{p.cached.quotaWindows, p.cached.thirdParty} {
		for _, reset := range []int64{w.Quota5hReset, w.QuotaWeekReset} {
			if t := time.Unix(reset, 0); t.After(now) && t.Before(p.next) {
				p.next = t
			}
		}
	}
}
