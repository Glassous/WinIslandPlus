package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

type alertTrack struct {
	stage         string
	activeStart   time.Time
	dismissedAtMs int64
}

type alertEngine struct {
	mu      sync.Mutex
	seen    map[string]alertTrack
	pending string // source auto-expanded by alert
	until   time.Time
	isAuto  bool
}

func newAlertEngine() *alertEngine {
	return &alertEngine{seen: make(map[string]alertTrack)}
}

type alertAction struct {
	source   string
	title    string
	body     string
	kind     string // "waiting" | "error" | "done"
	duration time.Duration
}

func (e *alertEngine) evaluate(sources []*harness, cfg config, now time.Time) *alertAction {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.seen == nil {
		e.seen = make(map[string]alertTrack)
	}
	var best *alertAction
	bestPrio := -1

	for _, h := range sources {
		if h == nil {
			continue
		}
		key := h.Source + "|" + h.SessionID
		prev, existed := e.seen[key]
		cur := prev
		if h.Stage == "thinking" || h.Stage == "tool" || h.Stage == "retrying" {
			if cur.activeStart.IsZero() {
				cur.activeStart = now
			}
		}
		changed := existed && prev.stage != h.Stage
		if !existed {
			cur.stage = h.Stage
			// Initial attach: alert immediately only if already waiting for confirmation.
			if h.Stage == "waiting" {
				changed = true
			}
			e.seen[key] = cur
			if !changed {
				continue
			}
		} else {
			cur.stage = h.Stage
			if h.Stage == "idle" {
				cur.activeStart = time.Time{}
			}
			e.seen[key] = cur
		}
		if !changed {
			continue
		}
		// Skip if user already dismissed this exact update.
		if prev.dismissedAtMs > 0 && h.UpdatedAtMs <= prev.dismissedAtMs {
			continue
		}

		dismissDur := time.Duration(max(5, cfg.NotifyDismissSeconds)) * time.Second
		switch h.Stage {
		case "waiting":
			body := h.PendingSummary
			if body == "" {
				body = "需要你的确认，点击灵动岛即可查看与处理"
			}
			if prio := 3; prio > bestPrio {
				bestPrio = prio
				best = &alertAction{source: h.Source, title: h.sourceLabel() + " 等待确认", body: body, kind: "waiting", duration: dismissDur}
			}
		case "error":
			body := h.LastError
			if body == "" {
				body = "运行出现异常，点击查看详情"
			}
			if prio := 2; prio > bestPrio {
				bestPrio = prio
				best = &alertAction{source: h.Source, title: h.sourceLabel() + " 运行出错", body: body, kind: "error", duration: min(dismissDur, 16*time.Second)}
			}
		case "done":
			wasActive := prev.stage == "thinking" || prev.stage == "tool" || prev.stage == "retrying" || prev.stage == "compacting"
			ranLong := !prev.activeStart.IsZero() && now.Sub(prev.activeStart) >= 4*time.Second
			cur.activeStart = time.Time{}
			e.seen[key] = cur
			if wasActive && ranLong {
				body := h.SessionTitle
				if body == "" {
					body = "任务已完成"
				}
				if h.DurationMs > 0 {
					body += " · " + formatDurationMs(h.DurationMs)
				}
				if prio := 1; prio > bestPrio {
					bestPrio = prio
					best = &alertAction{source: h.Source, title: h.sourceLabel() + " 已完成", body: body, kind: "done", duration: min(dismissDur, 8*time.Second)}
				}
			}
		}
	}
	return best
}

func (e *alertEngine) dismiss(h *harness) {
	if h == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	key := h.Source + "|" + h.SessionID
	cur := e.seen[key]
	cur.stage = h.Stage
	cur.dismissedAtMs = max(h.UpdatedAtMs, time.Now().UnixMilli())
	e.seen[key] = cur
	if e.pending == h.Source {
		e.pending = ""
		e.isAuto = false
		e.until = time.Time{}
	}
}

func (e *alertEngine) isDismissed(h *harness) bool {
	if h == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	cur, ok := e.seen[h.Source+"|"+h.SessionID]
	return ok && cur.dismissedAtMs > 0 && h.UpdatedAtMs <= cur.dismissedAtMs
}

func (e *alertEngine) markAutoOpen(source string, dur time.Duration, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pending = source
	e.isAuto = true
	e.until = now.Add(dur)
}

func (e *alertEngine) clearAutoOpen() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pending = ""
	e.isAuto = false
	e.until = time.Time{}
}

func (e *alertEngine) shouldAutoClose(openSource string, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.isAuto && e.pending != "" && e.pending == openSource && !e.until.IsZero() && now.After(e.until)
}

func fireSystemAlert(act *alertAction, cfg config, onClick func()) {
	if act == nil {
		return
	}
	if cfg.NotifySound {
		mygo.Shell.Beep()
	}
	if cfg.NotifyToast && mygo.NotificationsSupported() {
		n := mygo.NewNotification(mygo.NotificationOptions{
			ID:     "winisland-" + act.source + "-" + act.kind,
			Title:  act.title,
			Body:   act.body,
			Silent: !cfg.NotifySound,
			Group:  "winisland-ai",
		})
		if onClick != nil {
			n.OnClick(onClick)
		}
		_ = n.Show()
	}
}

// --- Daily cross-tool statistics ---

type toolDayStat struct {
	Tokens    int64   `json:"tokens"`
	Turns     int64   `json:"turns"`
	Errors    int64   `json:"errors"`
	Approvals int64   `json:"approvals"`
	CostUSD   float64 `json:"costUsd,omitempty"`
	CostCNY   float64 `json:"costCny,omitempty"`
}

type dailyStats struct {
	Date  string                 `json:"date"`
	Tools map[string]toolDayStat `json:"tools"`
}

type statsTracker struct {
	mu           sync.Mutex
	data         dailyStats
	lastSaved    time.Time
	lastSessTok  map[string]int64
	lastSessTurn map[string]int64
	lastSessCost map[string]float64
	lastSessErr  map[string]string
	dirty        bool
}

func newStatsTracker() *statsTracker {
	today := time.Now().Format("2006-01-02")
	st := &statsTracker{
		data:         dailyStats{Date: today, Tools: make(map[string]toolDayStat)},
		lastSessTok:  make(map[string]int64),
		lastSessTurn: make(map[string]int64),
		lastSessCost: make(map[string]float64),
		lastSessErr:  make(map[string]string),
	}
	var loaded dailyStats
	if readJSON(filepath.Join(root, "daily-stats.json"), 128<<10, &loaded) && loaded.Date == today {
		if loaded.Tools == nil {
			loaded.Tools = make(map[string]toolDayStat)
		}
		st.data = loaded
	}
	return st
}

func (s *statsTracker) rolloverLocked(today string) {
	if s.data.Date != today {
		s.data = dailyStats{Date: today, Tools: make(map[string]toolDayStat)}
		s.lastSessTok = make(map[string]int64)
		s.lastSessTurn = make(map[string]int64)
		s.lastSessCost = make(map[string]float64)
		s.lastSessErr = make(map[string]string)
		s.dirty = true
	}
}

func (s *statsTracker) observe(sources []*harness, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rolloverLocked(now.Format("2006-01-02"))
	for _, h := range sources {
		if h == nil || h.Source == "" {
			continue
		}
		key := h.Source + "|" + h.SessionID
		entry := s.data.Tools[h.Source]
		changed := false

		tok := h.tokens()
		if prev, ok := s.lastSessTok[key]; ok && tok > prev {
			entry.Tokens += tok - prev
			changed = true
		}
		s.lastSessTok[key] = tok

		if prev, ok := s.lastSessTurn[key]; ok && h.Turns > prev {
			entry.Turns += h.Turns - prev
			changed = true
		}
		s.lastSessTurn[key] = h.Turns

		if h.SessionCost != nil {
			cost := *h.SessionCost
			if prev, ok := s.lastSessCost[key]; ok && cost > prev {
				delta := cost - prev
				if h.Currency == "USD" {
					entry.CostUSD += delta
				} else if h.Currency == "CNY" {
					entry.CostCNY += delta
				}
				changed = true
			}
			s.lastSessCost[key] = cost
		}

		if h.Stage == "error" && s.lastSessErr[key] != "error" {
			entry.Errors++
			changed = true
		}
		s.lastSessErr[key] = h.Stage

		if changed {
			s.data.Tools[h.Source] = entry
			s.dirty = true
		}
	}
	if s.dirty && now.Sub(s.lastSaved) >= 15*time.Second {
		s.dirty = false
		s.lastSaved = now
		_ = atomicSave(filepath.Join(root, "daily-stats.json"), s.data)
	}
}

func (s *statsTracker) recordApproval(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rolloverLocked(time.Now().Format("2006-01-02"))
	e := s.data.Tools[source]
	e.Approvals++
	s.data.Tools[source] = e
	s.dirty = true
	_ = atomicSave(filepath.Join(root, "daily-stats.json"), s.data)
}

func (s *statsTracker) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = dailyStats{Date: time.Now().Format("2006-01-02"), Tools: make(map[string]toolDayStat)}
	s.lastSaved = time.Now()
	s.dirty = false
	_ = atomicSave(filepath.Join(root, "daily-stats.json"), s.data)
}

func (s *statsTracker) summary() (tokens, turns, errors, approvals int64, usd, cny float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.data.Tools {
		tokens += t.Tokens
		turns += t.Turns
		errors += t.Errors
		approvals += t.Approvals
		usd += t.CostUSD
		cny += t.CostCNY
	}
	return
}

func (s *statsTracker) summaryLine() string {
	tok, turns, errs, appr, usd, cny := s.summary()
	parts := []string{fmt.Sprintf("Token %s", formatCompactTokens(tok))}
	if turns > 0 {
		parts = append(parts, fmt.Sprintf("%d 轮", turns))
	}
	if appr > 0 {
		parts = append(parts, fmt.Sprintf("审批 %d", appr))
	}
	if errs > 0 {
		parts = append(parts, fmt.Sprintf("异常 %d", errs))
	}
	if usd > 0 {
		parts = append(parts, fmt.Sprintf("$%.2f", usd))
	}
	if cny > 0 {
		parts = append(parts, fmt.Sprintf("¥%.2f", cny))
	}
	return strings.Join(parts, " · ")
}
