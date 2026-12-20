package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func parseZCodeSessionRows(rows [][]string, now time.Time) []harness {
	out := make([]harness, 0, len(rows))
	for _, r := range rows {
		if len(r) < 9 {
			continue
		}
		parseI64 := func(s string) int64 {
			n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			return n
		}
		updatedMs := parseI64(r[3])
		compactMs := parseI64(r[4])
		outcome := strings.TrimSpace(r[8])
		stage := "idle"
		lastErr := ""
		stageLabel := ""
		if compactMs > 0 && now.UnixMilli()-compactMs < 60000 {
			stage = "compacting"
		} else if updatedMs > 0 && now.UnixMilli()-updatedMs < 180000 {
			switch strings.ToLower(outcome) {
			case "completed", "succeeded":
				stage = "done"
			case "error", "failed":
				stage = "error"
				lastErr = "执行出错"
			case "cancelled", "aborted":
				stage = "done"
				stageLabel = "已取消"
			default:
				stage = "thinking"
			}
		}
		h := harness{
			Source:       sourceZCode,
			SessionID:    r[0],
			SessionTitle: sanitizeSummary(r[1], 48),
			Cwd:          r[2],
			UpdatedAtMs:  updatedMs,
			LinesAdded:   parseI64(r[5]),
			LinesRemoved: parseI64(r[6]),
			FilesChanged: parseI64(r[7]),
			Stage:        stage,
			StageLabel:   stageLabel,
			LastError:    lastErr,
		}
		out = append(out, h)
	}
	return out
}

func zcodeSession(home, preferredID string, now time.Time) harness {
	dbPath := filepath.Join(home, ".zcode", "cli", "db", "db.sqlite")
	const q = `SELECT id, COALESCE(title,''), COALESCE(directory,''), COALESCE(time_updated,0),
		COALESCE(time_compacting,0), COALESCE(summary_additions,0), COALESCE(summary_deletions,0),
		COALESCE(summary_files,0), COALESCE(last_outcome,'')
		FROM session WHERE time_deleted IS NULL AND time_archived IS NULL ORDER BY time_updated DESC LIMIT 6`
	list := parseZCodeSessionRows(sqliteQuery(dbPath, q, 6), now)
	if len(list) == 0 {
		return harness{Source: sourceZCode, Stage: "idle"}
	}

	summaries, active, waiting, errCount := summarizeSessions(list, 5*time.Minute, now)
	h := selectPrimaryHarness(list, preferredID, now)
	h.Sessions = summaries
	h.ActiveCount = active
	h.WaitingCount = waiting
	h.ErrorCount = errCount

	if h.SessionID != "" {
		// Aggregate token totals for the selected session.
		agg := sqliteQuery(dbPath, `SELECT COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
			COALESCE(SUM(cache_read_input_tokens),0), COALESCE(SUM(duration_ms),0), COUNT(*)
			FROM model_usage WHERE session_id=?`, 1, h.SessionID)
		if len(agg) > 0 && len(agg[0]) >= 5 {
			inTotal, _ := strconv.ParseInt(agg[0][0], 10, 64)
			outTotal, _ := strconv.ParseInt(agg[0][1], 10, 64)
			cacheTotal, _ := strconv.ParseInt(agg[0][2], 10, 64)
			// Avoid double counting cache_read if ZCode includes it inside input_tokens.
			if cacheTotal > 0 && inTotal >= cacheTotal {
				inTotal -= cacheTotal
			}
			h.InputTokens = inTotal
			h.OutputTokens = outTotal
			h.CacheReadTokens = cacheTotal
			h.DurationMs, _ = strconv.ParseInt(agg[0][3], 10, 64)
			h.Steps, _ = strconv.ParseInt(agg[0][4], 10, 64)
		}
		// Inspect the most recent model_usage row for model, latency, retry, error and context.
		last := sqliteQuery(dbPath, `SELECT COALESCE(provider_id,''), COALESCE(model_id,''), COALESCE(status,''),
			COALESCE(time_to_first_token_ms,0), COALESCE(retry_count,0), COALESCE(cancelled_by_user,0),
			COALESCE(context_exceeded,0), COALESCE(error_type,''), COALESCE(input_tokens,0), COALESCE(completed_at,0)
			FROM model_usage WHERE session_id=? ORDER BY started_at DESC LIMIT 1`, 1, h.SessionID)
		if len(last) > 0 && len(last[0]) >= 10 {
			if last[0][0] != "" {
				h.Provider = last[0][0]
			}
			if last[0][1] != "" {
				h.Model = last[0][1]
			}
			h.TTFTMs, _ = strconv.ParseInt(last[0][3], 10, 64)
			h.RetryAttempt, _ = strconv.ParseInt(last[0][4], 10, 64)
			cancelled := last[0][5] == "1"
			ctxExceeded := last[0][6] == "1"
			errType := strings.TrimSpace(last[0][7])
			if lastIn, _ := strconv.ParseInt(last[0][8], 10, 64); lastIn > 0 {
				h.ContextUsed = lastIn
			}
			completedAt, _ := strconv.ParseInt(last[0][9], 10, 64)
			if completedAt > h.UpdatedAtMs {
				h.UpdatedAtMs = completedAt
			}
			status := strings.ToLower(last[0][2])
			age := now.UnixMilli() - h.UpdatedAtMs
			if age < 300000 {
				switch {
				case ctxExceeded:
					h.Stage = "error"
					h.LastError = "上下文已超限"
				case status == "error":
					h.Stage = "error"
					if errType != "" {
						h.LastError = sanitizeSummary(errType, 48)
					} else {
						h.LastError = "模型调用出错"
					}
				case cancelled || status == "cancelled":
					h.Stage = "done"
					h.StageLabel = "已取消"
				case status == "running" || status == "pending":
					if h.RetryAttempt > 0 {
						h.Stage = "retrying"
					} else {
						h.Stage = "thinking"
					}
				}
			}
		}
	}

	// Background workflows & v2 tasks/automations/off-peak queues.
	wfCnt, _ := strconv.Atoi(sqliteText(dbPath, `SELECT COUNT(*) FROM workflow_run WHERE status IN ('running','pending')`))
	idxDB := filepath.Join(home, ".zcode", "v2", "tasks-index.sqlite")
	autoCnt, _ := strconv.Atoi(sqliteText(idxDB, `SELECT COUNT(*) FROM automations WHERE running=1`))
	offPeakCnt, _ := strconv.Atoi(sqliteText(idxDB, `SELECT COUNT(*) FROM off_peak_tasks WHERE status IN ('queued','running','pending')`))
	h.BackgroundTasks = wfCnt + autoCnt + offPeakCnt
	if offPeakCnt > 0 && h.PendingSummary == "" {
		pos := sqliteText(idxDB, `SELECT COALESCE(queue_position,0) FROM off_peak_tasks WHERE status='queued' ORDER BY queued_at ASC LIMIT 1`)
		if pos != "" && pos != "0" {
			h.PendingSummary = "闲时队列第 " + pos + " 位"
		}
	}
	return h
}
