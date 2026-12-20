package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type opencodeModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
}

func parseOpenCodeModel(raw string) (model, provider string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	var m opencodeModelRef
	if json.Unmarshal([]byte(raw), &m) == nil && m.ID != "" {
		return m.ID, m.ProviderID
	}
	return raw, ""
}

func parseOpenCodeSessionRows(rows [][]string, now time.Time) []harness {
	out := make([]harness, 0, len(rows))
	for _, r := range rows {
		if len(r) < 16 {
			continue
		}
		parseI64 := func(s string) int64 {
			n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			return n
		}
		parseF64 := func(s string) *float64 {
			s = strings.TrimSpace(s)
			if s == "" {
				return nil
			}
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || f < 0 {
				return nil
			}
			return &f
		}
		model, provider := parseOpenCodeModel(r[4])
		updatedMs := parseI64(r[10])
		busyMs := parseI64(r[11])
		idleMs := parseI64(r[12])
		compactMs := parseI64(r[13])
		idleOutcome := strings.TrimSpace(r[14])

		stage := "idle"
		lastErr := ""
		if compactMs > 0 && compactMs >= idleMs && now.UnixMilli()-compactMs < 60000 {
			stage = "compacting"
		} else if busyMs > 0 && busyMs >= idleMs && now.UnixMilli()-busyMs < 300000 {
			stage = "thinking"
		} else if idleMs > 0 && now.UnixMilli()-idleMs < 120000 {
			if strings.EqualFold(idleOutcome, "failed") || strings.EqualFold(idleOutcome, "error") {
				stage = "error"
				lastErr = "会话执行失败"
			} else {
				stage = "done"
			}
		} else if updatedMs > 0 && now.UnixMilli()-updatedMs < 120000 {
			if strings.EqualFold(idleOutcome, "failed") {
				stage = "error"
				lastErr = "会话执行失败"
			} else {
				stage = "done"
			}
		}

		cost := parseF64(r[5])
		if cost != nil && *cost <= 0 {
			cost = nil
		}
		add := parseI64(r[15])
		del := int64(0)
		files := int64(0)
		if len(r) > 16 {
			del = parseI64(r[16])
		}
		if len(r) > 17 {
			files = parseI64(r[17])
		}

		h := harness{
			Source:          sourceOpenCode,
			SessionID:       r[0],
			SessionTitle:    sanitizeSummary(r[1], 48),
			Cwd:             r[2],
			Model:           model,
			Provider:        provider,
			InputTokens:     parseI64(r[6]),
			OutputTokens:    parseI64(r[7]),
			CacheReadTokens: parseI64(r[8]),
			SessionCost:     cost,
			Currency:        "USD",
			Stage:           stage,
			LastError:       lastErr,
			UpdatedAtMs:     updatedMs,
			LinesAdded:      add,
			LinesRemoved:    del,
			FilesChanged:    files,
		}
		if r[3] != "" && h.Model == "" {
			h.Model = r[3]
		}
		if busyMs > h.UpdatedAtMs {
			h.UpdatedAtMs = busyMs
		}
		if r[9] != "" {
			h.PermissionMode = sanitizeSummary(r[9], 24)
		}
		out = append(out, h)
	}
	return out
}

func openCodeSession(home string, preferredID string, now time.Time) harness {
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	const qV2 = `SELECT id, COALESCE(title,''), COALESCE(directory,''), COALESCE(agent,''), COALESCE(model,''),
		COALESCE(cost,0), COALESCE(tokens_input,0), COALESCE(tokens_output,0), COALESCE(tokens_cache_read,0),
		COALESCE(permission,''), COALESCE(time_updated,0), COALESCE(time_busy,0), COALESCE(time_idle,0),
		COALESCE(time_compacting,0), COALESCE(idle_outcome,''), COALESCE(summary_additions,0),
		COALESCE(summary_deletions,0), COALESCE(summary_files,0)
		FROM session_v2 WHERE time_archived IS NULL ORDER BY time_updated DESC LIMIT 6`
	rows := sqliteQuery(dbPath, qV2, 6)
	if len(rows) == 0 {
		const qV1 = `SELECT id, COALESCE(title,''), COALESCE(directory,''), COALESCE(agent,''), COALESCE(model,''),
			COALESCE(cost,0), COALESCE(tokens_input,0), COALESCE(tokens_output,0), COALESCE(tokens_cache_read,0),
			COALESCE(permission,''), COALESCE(time_updated,0), 0, 0,
			COALESCE(time_compacting,0), '', COALESCE(summary_additions,0),
			COALESCE(summary_deletions,0), COALESCE(summary_files,0)
			FROM session WHERE time_archived IS NULL ORDER BY time_updated DESC LIMIT 6`
		rows = sqliteQuery(dbPath, qV1, 6)
	}
	list := parseOpenCodeSessionRows(rows, now)
	if len(list) == 0 {
		return harness{Source: sourceOpenCode, Stage: "idle", Currency: "USD"}
	}

	// Enrich pending permissions count and active jobs/schedules.
	permCnt, _ := strconv.Atoi(sqliteText(dbPath, `SELECT COUNT(*) FROM permission`))
	jobCnt, _ := strconv.Atoi(sqliteText(dbPath, `SELECT COUNT(*) FROM job WHERE status IN ('running','pending','queued')`))
	schedCnt, _ := strconv.Atoi(sqliteText(dbPath, `SELECT COUNT(*) FROM schedule WHERE status='active'`))

	summaries, active, waiting, errCount := summarizeSessions(list, 5*time.Minute, now)
	h := selectPrimaryHarness(list, preferredID, now)
	h.Sessions = summaries
	h.ActiveCount = active
	h.WaitingCount = waiting
	h.ErrorCount = errCount
	h.BackgroundTasks = jobCnt + schedCnt

	if h.SessionID != "" {
		todoRows := sqliteQuery(dbPath, `SELECT COUNT(*), SUM(CASE WHEN status='completed' THEN 1 ELSE 0 END) FROM todo WHERE session_id=?`, 1, h.SessionID)
		if len(todoRows) > 0 && len(todoRows[0]) >= 2 {
			h.TodoTotal, _ = strconv.Atoi(todoRows[0][0])
			h.TodoDone, _ = strconv.Atoi(todoRows[0][1])
		}
		if latestPart := sqliteText(dbPath, `SELECT data FROM part WHERE session_id=? ORDER BY time_updated DESC LIMIT 1`, h.SessionID); latestPart != "" {
			var part struct {
				Type  string `json:"type"`
				Tool  string `json:"tool"`
				State struct {
					Status string `json:"status"`
					Title  string `json:"title"`
				} `json:"state"`
			}
			if json.Unmarshal([]byte(latestPart), &part) == nil && part.Type == "tool" {
				if part.State.Status == "running" || part.State.Status == "pending" {
					h.Stage = "tool"
					if part.Tool != "" {
						h.Tool = part.Tool
					}
					if part.State.Title != "" {
						h.PendingSummary = sanitizeSummary(part.State.Title, 80)
					}
				} else if part.State.Status == "error" && h.Stage == "done" {
					h.Stage = "error"
					h.LastError = sanitizeSummary(part.Tool+" 执行失败", 64)
				}
			}
		}
	}
	if permCnt > 0 {
		h.Stage = "waiting"
		h.WaitingCount = max(h.WaitingCount, permCnt)
		if h.PendingSummary == "" {
			h.PendingSummary = fmt.Sprintf("%d 项权限等待确认", permCnt)
		}
	}
	return h
}

// --- OpenCode local server optional live API client ---

func openCodeServerBase() (baseURL, authHeader string) {
	port := strings.TrimSpace(os.Getenv("OPENCODE_SERVER_PORT"))
	host := strings.TrimSpace(os.Getenv("OPENCODE_SERVER_HOSTNAME"))
	if host == "" {
		host = "127.0.0.1"
	}
	if host != "127.0.0.1" && host != "localhost" {
		return "", ""
	}
	pass := os.Getenv("OPENCODE_SERVER_PASSWORD")
	if pass == "" {
		home := os.Getenv("USERPROFILE")
		var svc struct {
			Password string `json:"password"`
			Port     int    `json:"port"`
		}
		if readJSON(filepath.Join(home, ".config", "opencode", "service.json"), 8<<10, &svc) {
			pass = svc.Password
			if port == "" && svc.Port > 0 {
				port = strconv.Itoa(svc.Port)
			}
		}
	}
	if port == "" {
		port = "4096"
	}
	baseURL = "http://" + host + ":" + port
	if pass != "" {
		user := os.Getenv("OPENCODE_SERVER_USERNAME")
		if user == "" {
			user = "opencode"
		}
		authHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	}
	return baseURL, authHeader
}

func sendOpenCodePrompt(ctx context.Context, sessionID, text string) error {
	base, auth := openCodeServerBase()
	if base == "" || sessionID == "" || strings.TrimSpace(text) == "" {
		return fmt.Errorf("未检测到本地 OpenCode 服务")
	}
	body, _ := json.Marshal(map[string]any{
		"parts": []map[string]any{{"type": "text", "text": text}},
	})
	url := fmt.Sprintf("%s/session/%s/prompt_async", base, sessionID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("OpenCode 返回 %d: %s", resp.StatusCode, sanitizeSummary(string(msg), 64))
	}
	return nil
}

func replyOpenCodePermission(ctx context.Context, sessionID, permID, reply string) error {
	base, auth := openCodeServerBase()
	if base == "" || permID == "" {
		return fmt.Errorf("未检测到本地 OpenCode 服务")
	}
	// reply: "once" | "always" | "reject"
	body, _ := json.Marshal(map[string]string{"response": reply})
	endpoints := []string{
		fmt.Sprintf("%s/session/%s/permissions/%s", base, sessionID, permID),
		fmt.Sprintf("%s/permission/%s/reply", base, permID),
	}
	client := &http.Client{Timeout: 4 * time.Second}
	var lastErr error
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(body))
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		resp.Body.Close()
		if resp.StatusCode < 300 {
			return nil
		}
		lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return lastErr
}
