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
		a.setExpanded(a.expanded, false)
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
				if h == nil && a.dshOpen {
					a.setExpanded(a.expanded, false)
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
func (a *app) drawHarness(p *ui.Painter, r ui.Rect, radius, morph float32) {
	h := a.dsh
	if h == nil || r.W <= 1 || r.H <= 1 {
		return
	}
	rad := min(r.H/2, radius)
	p.Fill(r, black, rad)
	p.Clip(r, rad, func() {
		dot := mint
		if h.Stage == "waiting" {
			dot = ui.Hex("#ffbf70")
		} else if h.Stage == "done" {
			dot = ui.Hex("#7dd3fc")
		}
		// Compact pill layer (fades out as morph increases).
		if morph < 0.7 {
			alpha := max(0, min(1, 1-morph/0.55))
			px, py := r.X+13, r.Y+(r.H-16)/2
			p.Fill(rect(px, py+4, 8, 8), dot.Alpha(alpha), 4)
			p.Text(px+15, py-1, h.label(), 12.5, white.Alpha(alpha))
			shortTok := fmt.Sprintf("%dk", h.tokens()/1000)
			if h.tokens() < 1000 {
				shortTok = fmt.Sprintf("%d", h.tokens())
			}
			tw := measure(p, shortTok, 11)
			if r.W > 96 {
				p.Text(r.X+r.W-tw-12, py, shortTok, 11, dim.Alpha(alpha))
			}
		}
		// Compact 88px expanded card layer (fades in as morph approaches 1).
		if morph > 0.3 {
			alpha := max(0, min(1, (morph-0.3)/0.5))
			x, y := r.X+18, r.Y+16
			// Header row: status dot + stage + optional tool chip
			p.Fill(rect(x, y+6, 10, 10), dot.Alpha(alpha), 5)
			title := h.label()
			p.Text(x+18, y, title, 15.5, white.Alpha(alpha))
			tw := measure(p, title, 15.5)
			if h.Tool != "" {
				toolW := min(132, measure(p, h.Tool, 10.5)+12)
				chip := rect(x+26+tw, y+2, toolW, 18)
				p.Fill(chip, white.Alpha(0.09*alpha), 5)
				p.Clip(chip, 5, func() {
					p.Text(chip.X+6, chip.Y+2, h.Tool, 10.5, ui.Hex("#c4c4ca").Alpha(alpha))
				})
			} else if h.Model != "" {
				p.Text(x+26+tw, y+3, h.Model, 11.5, ui.Hex("#6e6e76").Alpha(alpha))
			}
			// Metrics row
			by := y + 32
			metrics := fmt.Sprintf("输入 %d · 输出 %d · 缓存 %d", h.InputTokens, h.OutputTokens, h.CacheReadTokens)
			p.Text(x+18, by, metrics, 11.5, dim.Alpha(alpha))
			if money := h.money(); money != "" {
				mw := measure(p, money, 11.5)
				if x+18+measure(p, metrics, 11.5)+16+mw < r.X+r.W-16 {
					p.Text(r.X+r.W-18-mw, by, money, 11.5, white.Alpha(0.88*alpha))
				} else {
					p.Text(x+18, by+18, money, 11, white.Alpha(0.82*alpha))
				}
			}
		}
	})
}
