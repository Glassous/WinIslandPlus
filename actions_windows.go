package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	enumWindowsProc           = user32.NewProc("EnumWindows")
	isWindowVisibleProc       = user32.NewProc("IsWindowVisible")
	getWindowTextLengthWProc  = user32.NewProc("GetWindowTextLengthW")
	getWindowTextWProc        = user32.NewProc("GetWindowTextW")
	getWindowThreadProcIDProc = user32.NewProc("GetWindowThreadProcessId")
	showWindowProc            = user32.NewProc("ShowWindow")
	isIconicProc              = user32.NewProc("IsIconic")
	setForegroundWindowProc   = user32.NewProc("SetForegroundWindow")
	bringWindowToTopProc      = user32.NewProc("BringWindowToTop")
)

var secretMaskRe = regexp.MustCompile(`(?i)(authorization\s*[=:]\s*["']?bearer\s+[^\s"',;]+|bearer\s+[a-z0-9._\-]{8,}|sk-[a-z0-9_\-]{12,}|gh[pousr]_[a-z0-9]{12,}|(?:token|api[_-]?key|password|secret|authorization)\s*[=:]\s*["']?[^\s"',;]{6,})`)

func sanitizeSummary(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	s = secretMaskRe.ReplaceAllString(s, "***")
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		r := []rune(s)
		return string(r[:maxRunes-1]) + "…"
	}
	return s
}

func summarizeToolInput(tool string, raw map[string]any) string {
	if len(raw) == 0 {
		return tool
	}
	for _, key := range []string{"command", "CommandLine", "cmd", "file_path", "path", "Path", "TargetFile", "url", "Url", "pattern", "query", "description"} {
		if v, ok := raw[key].(string); ok && strings.TrimSpace(v) != "" {
			if key == "file_path" || key == "path" || key == "Path" || key == "TargetFile" {
				return sanitizeSummary(filepath.Base(v), 72)
			}
			return sanitizeSummary(v, 80)
		}
	}
	return tool
}

func shortFolderName(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	cleaned := filepath.Clean(strings.ReplaceAll(cwd, "/", `\`))
	base := filepath.Base(cleaned)
	if base == "." || base == `\` || base == "" {
		return cleaned
	}
	return base
}

func formatDurationMs(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	sec := ms / 1000
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	rem := sec % 60
	if min < 60 {
		if rem == 0 {
			return fmt.Sprintf("%dm", min)
		}
		return fmt.Sprintf("%dm%ds", min, rem)
	}
	hr := min / 60
	return fmt.Sprintf("%dh%dm", hr, min%60)
}

func formatResetCountdown(resetUnix int64, now time.Time) string {
	if resetUnix <= 0 {
		return ""
	}
	target := time.Unix(resetUnix, 0)
	d := target.Sub(now)
	if d <= 0 {
		return "待重置"
	}
	if d < time.Minute {
		return "<1m 后"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm 后", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%dh 后", h)
		}
		return fmt.Sprintf("%dh%dm 后", h, m)
	}
	local := target.In(time.Local)
	weekdays := [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return fmt.Sprintf("%s %02d:%02d", weekdays[local.Weekday()], local.Hour(), local.Minute())
}

func formatRelativeTime(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	d := now.Sub(time.UnixMilli(ms))
	if d < 0 {
		return "刚刚"
	}
	if d < time.Minute {
		return "刚刚"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm前", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh前", int(d.Hours()))
	}
	return fmt.Sprintf("%dd前", int(d.Hours()/24))
}

func supportsQuotaRefresh(source string) bool {
	switch source {
	case sourceCodex, sourceAntigravity, sourceClaude, sourceGrok:
		return true
	}
	return false
}

func supportsQuickPrompt(source string) bool {
	switch source {
	case sourceOpenCode, sourceClaude, sourceCodex, sourceAntigravity:
		return true
	}
	return false
}

func agentProcessNames(source string) []string {
	switch source {
	case sourceDsh:
		return []string{"deepseek harness.exe", "dsh.exe"}
	case sourceCodex:
		return []string{"codex.exe", "chatgpt.exe"}
	case sourceAntigravity:
		return []string{"antigravity.exe"}
	case sourceClaude:
		return []string{"claude.exe"}
	default:
		for _, d := range desktopAgents {
			if d.id == source {
				return d.processes
			}
		}
		return nil
	}
}

func agentDeepLink(h *harness) string {
	if h == nil {
		return ""
	}
	switch h.Source {
	case sourceCodex:
		if h.SessionID != "" {
			return "codex://threads/" + url.PathEscape(h.SessionID)
		}
		return "codex://"
	case sourceDsh:
		return "dsh://"
	case sourceAntigravity:
		return "antigravity://"
	case sourceGrok:
		if h.Cwd != "" {
			return "cursor://file/" + filepath.ToSlash(h.Cwd)
		}
		return "cursor://"
	case sourceWorkBuddy:
		return "workbuddy://"
	case sourceCodeBuddy:
		return "codebuddy://"
	case sourceTrae:
		if h.Cwd != "" {
			return "trae-cn://file/" + filepath.ToSlash(h.Cwd)
		}
		return "trae-cn://"
	case sourceQoder:
		return "qoder-cn://"
	case sourceOpenCode:
		return "opencode://"
	case sourceZCode:
		return "zcode://"
	}
	return ""
}

func focusProcessWindow(exeNames []string, hint string) bool {
	if len(exeNames) == 0 {
		return false
	}
	wanted := make(map[string]bool, len(exeNames))
	for _, n := range exeNames {
		wanted[strings.ToLower(n)] = true
	}
	hint = strings.ToLower(strings.TrimSpace(hint))
	var bestHWND uintptr
	bestScore := -1
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if vis, _, _ := isWindowVisibleProc.Call(hwnd); vis == 0 {
			return 1
		}
		tl, _, _ := getWindowTextLengthWProc.Call(hwnd)
		if tl <= 0 {
			return 1
		}
		var pid uint32
		getWindowThreadProcIDProc.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 {
			return 1
		}
		proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			return 1
		}
		var buf [512]uint16
		n := uint32(len(buf))
		ok := windows.QueryFullProcessImageName(proc, 0, &buf[0], &n) == nil
		windows.CloseHandle(proc)
		if !ok {
			return 1
		}
		base := strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:n])))
		if !wanted[base] {
			return 1
		}
		tbuf := make([]uint16, tl+1)
		getWindowTextWProc.Call(hwnd, uintptr(unsafe.Pointer(&tbuf[0])), uintptr(tl+1))
		title := strings.ToLower(windows.UTF16ToString(tbuf))
		score := 1
		if hint != "" && strings.Contains(title, hint) {
			score = 10
		}
		if score > bestScore {
			bestScore = score
			bestHWND = hwnd
		}
		return 1
	})
	enumWindowsProc.Call(cb, 0)
	if bestHWND == 0 {
		return false
	}
	if icon, _, _ := isIconicProc.Call(bestHWND); icon != 0 {
		const swRestore = 9
		showWindowProc.Call(bestHWND, swRestore)
	}
	bringWindowToTopProc.Call(bestHWND)
	setForegroundWindowProc.Call(bestHWND)
	return true
}

func focusOrLaunchAgent(h *harness, preferDeepLink bool) bool {
	if h == nil {
		return false
	}
	hint := shortFolderName(h.Cwd)
	if preferDeepLink && h.Source == sourceCodex && h.SessionID != "" {
		if err := mygo.Shell.OpenExternal(agentDeepLink(h)); err == nil {
			return true
		}
	}
	if focusProcessWindow(agentProcessNames(h.Source), hint) {
		return true
	}
	if link := agentDeepLink(h); link != "" {
		if err := mygo.Shell.OpenExternal(link); err == nil {
			return true
		}
	}
	return false
}

func openAgentFolder(cwd string) bool {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return false
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return false
	}
	if err := mygo.Shell.OpenPath(cwd); err == nil {
		return true
	}
	return exec.Command("explorer.exe", cwd).Start() == nil
}

func copyAgentText(text string) {
	if text == "" {
		return
	}
	mygo.Clipboard.WriteText(text)
}

func formatAgentSummary(h *harness) string {
	if h == nil {
		return ""
	}
	var parts []string
	parts = append(parts, h.sourceLabel())
	if h.SessionTitle != "" {
		parts = append(parts, h.SessionTitle)
	}
	parts = append(parts, h.label())
	if h.Model != "" {
		parts = append(parts, h.Model)
	}
	if h.Cwd != "" {
		parts = append(parts, shortFolderName(h.Cwd))
	}
	if h.GitBranch != "" {
		parts = append(parts, "("+h.GitBranch+")")
	}
	if h.tokens() > 0 {
		parts = append(parts, fmt.Sprintf("Tokens %s", formatCompactTokens(h.tokens())))
	}
	if h.hasQuota() {
		parts = append(parts, h.quotaShort())
	}
	if m := h.money(); m != "" {
		parts = append(parts, m)
	}
	if h.SessionID != "" {
		parts = append(parts, "ID:"+h.SessionID)
	}
	return strings.Join(parts, " | ")
}
