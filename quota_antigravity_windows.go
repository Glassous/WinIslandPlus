package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

type agyDaemon struct {
	PID   uint32 `json:"pid"`
	Port  uint16 `json:"httpPort"`
	Token string `json:"csrfToken"`
}

// Hub files survive restarts. Reject dead processes and recycled PIDs before
// sending a daemon's CSRF token to its advertised loopback port.
func (d agyDaemon) live(modified time.Time) bool {
	if d.Port == 0 || d.PID == 0 || d.Token == "" {
		return false
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, d.PID)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(proc)
	var start, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(proc, &start, &exit, &kernel, &user) != nil || start.Nanoseconds() > modified.UnixNano() {
		return false
	}
	var buf [1024]uint16
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(proc, 0, &buf[0], &n) != nil {
		return false
	}
	return strings.EqualFold(filepath.Base(windows.UTF16ToString(buf[:n])), "language_server.exe")
}

func findAgyDaemon(dir string) (agyDaemon, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return agyDaemon{}, false
	}
	var files []os.FileInfo
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "hub_") || filepath.Ext(e.Name()) != ".json" || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, info)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	for _, f := range files {
		var d agyDaemon
		if readJSON(filepath.Join(dir, f.Name()), 4096, &d) && d.live(f.ModTime()) {
			return d, true
		}
	}
	return agyDaemon{}, false
}

func fetchAntigravityQuota(ctx context.Context, client *http.Client, dir string) (quotaSnapshot, int, bool) {
	d, ok := findAgyDaemon(dir)
	if !ok {
		return quotaSnapshot{}, 0, false
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary", d.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		return quotaSnapshot{}, 0, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("X-Codeium-Csrf-Token", d.Token)
	return requestQuota(client, req, parseAntigravityQuota)
}

func parseAntigravityQuota(body []byte) (quotaSnapshot, bool) {
	type bucket struct {
		ID        string          `json:"bucketId"`
		Window    string          `json:"window"`
		Remaining float64         `json:"remainingFraction"`
		Amount    json.RawMessage `json:"remainingAmount"`
		Reset     string          `json:"resetTime"`
		Disabled  bool            `json:"disabled"`
	}
	var data struct {
		Response struct {
			Groups []struct {
				Buckets []bucket `json:"buckets"`
			} `json:"groups"`
		} `json:"response"`
	}
	if json.Unmarshal(body, &data) != nil {
		return quotaSnapshot{}, false
	}
	q := quotaSnapshot{FetchedAt: time.Now()}
	for _, group := range data.Response.Groups {
		for _, b := range group.Buckets {
			// ProtoJSON omits the zero fraction on exhausted buckets.
			// Amount-based quotas have no percentage.
			if b.Disabled || b.Amount != nil || b.Remaining < 0 || b.Remaining > 1 {
				continue
			}
			// Use explicit bucket IDs. Group order, labels and reset times
			// cannot identify a window or distinguish the two pools.
			pool, window, _ := strings.Cut(b.ID, "-")
			w := &q.quotaWindows
			switch pool {
			case "3p":
				w = &q.thirdParty
			case "gemini":
			default:
				continue
			}
			if b.Window != "" && b.Window != window {
				continue
			}
			used := 100 - b.Remaining*100
			switch window {
			case "5h":
				w.set(fiveHours, &used, quotaReset(b.Reset))
			case "weekly":
				w.set(oneWeek, &used, quotaReset(b.Reset))
			}
		}
	}
	return q, q.hasQuota() || q.thirdParty.hasQuota()
}

func (h *harness) applyAntigravityQuota(q quotaSnapshot) {
	model := strings.ToLower(h.Model)
	third := strings.Contains(model, "claude") || strings.Contains(model, "gpt")
	if !q.hasQuota() && !q.thirdParty.hasQuota() {
		return
	}
	h.quotaGroup, h.otherGroup = "Gemini", "Claude/GPT"
	h.quotaWindows, h.otherQuota = q.quotaWindows, q.thirdParty
	if (third && q.thirdParty.hasQuota()) || !q.hasQuota() {
		h.quotaWindows, h.otherQuota = h.otherQuota, h.quotaWindows
		h.quotaGroup, h.otherGroup = h.otherGroup, h.quotaGroup
	}
}
