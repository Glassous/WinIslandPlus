package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/windows"
)

type harness struct {
	Running                                            *bool
	Stage, StageLabel, Tool, Model, Provider, AuthMode string
	InputTokens, OutputTokens, CacheReadTokens         int64
	Balance, SessionCost                               *float64
	Currency, BalanceCurrency                          string
	UpdatedAtMs                                        int64
}

func (h harness) label() string {
	if h.StageLabel != "" {
		return h.StageLabel
	}
	switch h.Stage {
	case "waiting":
		return "等待确认"
	case "thinking":
		return "思考中"
	case "tool":
		return "调用工具"
	case "done":
		return "已完成"
	}
	return "空闲"
}
func (h harness) tokens() int64 { return h.InputTokens + h.OutputTokens + h.CacheReadTokens }
func (h harness) money() string {
	part := func(value *float64, currency string) string {
		if value == nil {
			return ""
		}
		if currency == "" {
			currency = "CNY"
		}
		return fmt.Sprintf("%.2f %s", *value, currency)
	}
	var items []string
	if h.SessionCost != nil {
		items = append(items, "会话 "+part(h.SessionCost, h.Currency))
	}
	if h.Balance != nil && (h.AuthMode == "official" || h.AuthMode == "web") {
		items = append(items, "余额 "+part(h.Balance, h.BalanceCurrency))
	}
	return strings.Join(items, "    ")
}
func harnessRunning() bool {
	snap, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for e = windows.Process32First(snap, &p); e == nil; e = windows.Process32Next(snap, &p) {
		switch strings.ToLower(windows.UTF16ToString(p.ExeFile[:])) {
		case "deepseek harness.exe", "dsh.exe", "dsh":
			return true
		}
	}
	return false
}
func readJSON(path string, limit int64, target any) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, limit)).Decode(target) == nil
}
func statusFile(home string, now time.Time) *harness {
	for _, path := range []string{filepath.Join(root, "dsh-status.json"), filepath.Join(home, "winisland-status.json")} {
		var h harness
		if !readJSON(path, 128<<10, &h) {
			continue
		}
		if h.Running != nil && !*h.Running {
			return nil
		}
		if h.UpdatedAtMs == 0 {
			if i, e := os.Stat(path); e == nil {
				h.UpdatedAtMs = i.ModTime().UnixMilli()
			}
		}
		if now.UnixMilli()-h.UpdatedAtMs > 120000 {
			return nil
		}
		return &h
	}
	return nil
}

type sessionTail struct {
	path  string
	size  int64
	mtime time.Time
	seq   int64
	state harness
}

func (s *sessionTail) attach(home string) {
	paths, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "session-*", "session.v4.jsonl.zstd"))
	var latest string
	var newest time.Time
	for _, path := range paths {
		if info, e := os.Stat(path); e == nil && info.ModTime().After(newest) {
			latest = path
			newest = info.ModTime()
		}
	}
	if latest == s.path {
		return
	}
	*s = sessionTail{path: latest}
	if latest == "" {
		return
	}
	id := strings.TrimPrefix(filepath.Base(filepath.Dir(latest)), "session-")
	var cache struct {
		Record struct {
			Rows struct {
				TokenUsage struct {
					Seq int64
					Val struct {
						Totals struct{ UncachedInputTokens, OutputTokens, CacheReadTokens int64 }
					}
				}
				ModelSelection struct {
					Val struct{ LastUsed struct{ Model string } }
				}
			}
		}
	}
	if readJSON(filepath.Join(home, "storages", "session_projcache", "sessions", id+".json"), 16<<20, &cache) {
		rows := cache.Record.Rows
		u := rows.TokenUsage.Val.Totals
		s.seq = rows.TokenUsage.Seq
		s.state.InputTokens = u.UncachedInputTokens
		s.state.OutputTokens = u.OutputTokens
		s.state.CacheReadTokens = u.CacheReadTokens
		s.state.Model = rows.ModelSelection.Val.LastUsed.Model
	}
}
func (s *sessionTail) event(line []byte) {
	var ev struct {
		Type string
		Seq  int64
		Time float64
		Data struct {
			Name    string
			Usage   struct{ InputTokens, OutputTokens, CacheReadTokens int64 }
			Message struct {
				Source struct{ Model, Provider string }
			}
		}
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	h := &s.state
	switch ev.Type {
	case "assistant/message":
		if ev.Seq > s.seq {
			u := ev.Data.Usage
			h.InputTokens += u.InputTokens
			h.OutputTokens += u.OutputTokens
			h.CacheReadTokens += u.CacheReadTokens
			s.seq = ev.Seq
		}
		if m := ev.Data.Message.Source; m.Model != "" {
			h.Model = m.Model
			h.Provider = m.Provider
		}
		h.Stage = "thinking"
	case "tool/call":
		h.Stage = "tool"
		h.Tool = ev.Data.Name
	case "approval/asked":
		h.Stage = "waiting"
	case "turn/end":
		h.Stage = "done"
	case "tool/result", "turn/start", "user/message", "step/start", "step/end", "request/header":
		h.Stage = "thinking"
	default:
		return
	}
	h.UpdatedAtMs = int64(ev.Time)
	if h.UpdatedAtMs <= 0 {
		h.UpdatedAtMs = s.mtime.UnixMilli()
	}
}

// A session appends independent zstd frames. Keep a partial last frame for
// the next poll. Only metadata fields are decoded into the view model.
func (s *sessionTail) pump(dec *zstd.Decoder) {
	f, e := os.Open(s.path)
	if e != nil {
		return
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || st.Size() == s.size {
		return
	}
	if st.Size() < s.size {
		*s = sessionTail{}
		return
	}
	s.mtime = st.ModTime()
	start := max(s.size, st.Size()-(2<<20))
	b := make([]byte, st.Size()-start)
	if _, e = f.ReadAt(b, start); e != nil {
		return
	}
	magic := []byte{0x28, 0xb5, 0x2f, 0xfd}
	i := bytes.Index(b, magic)
	for i >= 0 && i < len(b) {
		j := bytes.Index(b[i+4:], magic)
		if j < 0 {
			j = len(b)
		} else {
			j += i + 4
		}
		raw, err := dec.DecodeAll(b[i:j], nil)
		if err != nil && j == len(b) {
			break
		}
		if err == nil {
			for _, line := range bytes.Split(raw, []byte{'\n'}) {
				s.event(line)
			}
		}
		s.size = start + int64(j)
		i = j
	}
}
func (s *sessionTail) snapshot(now time.Time) harness {
	h := s.state
	age := now.UnixMilli() - h.UpdatedAtMs
	if h.Stage == "done" && age > 120000 || age > 300000 {
		h.Stage = "idle"
	}
	if h.Stage != "tool" {
		h.Tool = ""
	}
	return h
}
func (a *app) monitorHarness() {
	if a.stopHarness != nil {
		a.stopHarness()
		a.stopHarness = nil
	}
	if !a.cfg.DshEnabled {
		a.dsh = nil
		a.dshOpen = false
		a.visibility()
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stopHarness = stop
	go func() {
		home := filepath.Join(os.Getenv("USERPROFILE"), ".dsh")
		dec, e := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(32<<20))
		if e != nil {
			return
		}
		defer dec.Close()
		var session sessionTail
		var scan time.Time
		var active bool
		for ctx.Err() == nil {
			now := time.Now()
			if now.Sub(scan) >= 2*time.Second {
				scan = now
				active = harnessRunning()
				if active {
					session.attach(home)
				} else {
					session = sessionTail{}
				}
			}
			h := statusFile(home, now)
			if active {
				if session.path != "" {
					session.pump(dec)
				}
				base := session.snapshot(now)
				if h == nil {
					h = &base
				} else {
					if h.Model == "" {
						h.Model = base.Model
					}
					if h.tokens() == 0 {
						h.InputTokens = base.InputTokens
						h.OutputTokens = base.OutputTokens
						h.CacheReadTokens = base.CacheReadTokens
					}
				}
			}
			a.win.Update(func() {
				if ctx.Err() != nil {
					return
				}
				a.dsh = h
				if h == nil {
					a.dshOpen = false
				}
				a.visibility()
			})
			wait := 2 * time.Second
			if active || h != nil {
				wait = 550 * time.Millisecond
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}
func (a *app) drawHarness(p *ui.Painter) {
	h, r := a.dsh, a.dshRect
	if h == nil {
		return
	}
	radius := min(r.H/2, 25)
	p.Fill(r, black, radius)
	p.Clip(r, radius, func() {
		x, y := r.X+15, r.Y+9
		dot := mint
		if h.Stage == "waiting" {
			dot = ui.Hex("#ffbf70")
		}
		p.Fill(rect(x, y+5, 8, 8), dot, 4)
		p.Text(x+17, y, h.label(), 13, white)
		p.Text(x+94, y, fmt.Sprintf("%d tokens", h.tokens()), 12, dim)
		if !a.dshOpen {
			return
		}
		p.Text(x, y+30, "DeepSeek Harness", 17, white)
		p.Text(x, y+59, strings.TrimSpace(h.Tool+"  "+h.Model), 13, mint)
		p.Text(x, y+88, fmt.Sprintf("输入 %d    输出 %d    缓存 %d", h.InputTokens, h.OutputTokens, h.CacheReadTokens), 12, dim)
		p.Text(x, y+116, h.money(), 13, white)
	})
}
