package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type quickPromptState struct {
	source    string
	sessionID string
	cwd       string
	label     string
	text      string
	status    string
	sending   bool
}

func (a *app) openQuickPrompt(h *harness) {
	if h == nil || !supportsQuickPrompt(h.Source) {
		return
	}
	if a.promptWin != nil {
		a.promptWin.Close()
		a.promptWin = nil
	}
	st := &quickPromptState{
		source:    h.Source,
		sessionID: h.SessionID,
		cwd:       h.Cwd,
		label:     h.sourceLabel(),
	}
	if h.SessionTitle != "" {
		st.label += " · " + sanitizeSummary(h.SessionTitle, 24)
	}
	// Position compact activatable floating bar near the main island.
	pos := a.win.Bounds()
	pw, ph := 420, 112
	px := pos.X + (width-pw)/2
	py := pos.Y + height - 8
	if a.isBottomAnchoredNow(a.layout()) {
		py = pos.Y - ph - 8
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         "快捷追问 - " + h.sourceLabel(),
		Width:         pw,
		Height:        ph,
		Frameless:     true,
		AlwaysOnTop:   true,
		DisableResize: true,
		SkipTaskbar:   true,
		Content:       ui.View(func(c *ui.Context) { a.renderQuickPrompt(c, st) }),
	})
	win.SetPosition(px, py)
	win.OnClosed(func() {
		if a.promptWin == win {
			a.promptWin = nil
		}
	})
	a.promptWin = win
	win.Show()
	win.Focus()
}

func (a *app) renderQuickPrompt(c *ui.Context, st *quickPromptState) {
	dark := c.Theme().Dark
	bg := ui.Hex("#1a1a1f")
	stroke := ui.RGBA(255, 255, 255, 0.12)
	sub := ui.Hex("#9a9aa4")
	if !dark {
		bg = ui.Hex("#fbfbfb")
		stroke = ui.RGBA(0, 0, 0, 0.12)
		sub = ui.Hex("#666670")
	}
	c.Root().Background(bg)

	submit := func() {
		txt := strings.TrimSpace(st.text)
		if txt == "" || st.sending {
			return
		}
		st.sending = true
		st.status = "发送中…"
		if a.promptWin != nil {
			a.promptWin.Invalidate()
		}
		go func() {
			err := dispatchQuickPrompt(st.source, st.sessionID, st.cwd, txt)
			a.win.Update(func() {
				st.sending = false
				if err != nil {
					st.status = err.Error()
					if a.promptWin != nil {
						a.promptWin.Invalidate()
					}
					return
				}
				a.toastMsg = "已发送给 " + st.label
				a.toastUntil = time.Now().Add(2500 * time.Millisecond)
				if a.promptWin != nil {
					a.promptWin.Close()
				}
				a.win.Invalidate()
			})
		}()
	}

	ui.Column(c).Fill().Background(bg).Border(1, stroke).Radius(12).Padding(12, 14).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).DragWindow().Children(func() {
			ui.Text(c, "快捷追问 · "+st.label).FontSize(12).Bold().TextColor(sub)
			ui.Spacer(c)
			if st.status != "" {
				ui.Text(c, sanitizeSummary(st.status, 24)).FontSize(11).TextColor(ui.Hex("#ffbf70"))
			}
		})
		in := ui.TextInput(c, &st.text).FillWidth().Placeholder("输入后续指令，回车发送…").Disabled(st.sending)
		if in.Submitted() {
			submit()
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if ui.Button(c, "终端续聊").Clicked() {
				_ = launchTerminalResume(st.source, st.sessionID, st.cwd)
				if a.promptWin != nil {
					a.promptWin.Close()
				}
			}
			ui.Spacer(c)
			if ui.Button(c, "取消").Clicked() {
				if a.promptWin != nil {
					a.promptWin.Close()
				}
			}
			if ui.PrimaryButton(c, "发送").Disabled(st.sending || strings.TrimSpace(st.text) == "").Clicked() {
				submit()
			}
		})
	})
}

func dispatchQuickPrompt(source, sessionID, cwd, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	switch source {
	case sourceOpenCode:
		return sendOpenCodePrompt(ctx, sessionID, text)
	case sourceAntigravity:
		if _, err := exec.LookPath("agy"); err != nil {
			return fmt.Errorf("未找到 agy 命令")
		}
		args := []string{"-p", text, "--output-format", "text"}
		if sessionID != "" {
			args = append([]string{"--conversation", sessionID}, args...)
		}
		cmd := exec.Command("agy", args...)
		if cwd != "" {
			cmd.Dir = cwd
		}
		return cmd.Start()
	case sourceClaude:
		if _, err := exec.LookPath("claude"); err != nil {
			return fmt.Errorf("未找到 claude 命令")
		}
		args := []string{"-p", text}
		if sessionID != "" {
			args = append([]string{"--resume", sessionID}, args...)
		}
		cmd := exec.Command("claude", args...)
		if cwd != "" {
			cmd.Dir = cwd
		}
		return cmd.Start()
	case sourceCodex:
		if _, err := exec.LookPath("codex"); err != nil {
			return fmt.Errorf("未找到 codex 命令")
		}
		args := []string{"exec", text}
		if sessionID != "" {
			args = []string{"exec", "resume", sessionID, text}
		}
		cmd := exec.Command("codex", args...)
		if cwd != "" {
			cmd.Dir = cwd
		}
		return cmd.Start()
	default:
		return fmt.Errorf("该工具暂不支持快捷追问")
	}
}

func safeSessionID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func launchTerminalResume(source, sessionID, cwd string) error {
	sessionID = safeSessionID(sessionID)
	var cmdStr string
	switch source {
	case sourceClaude:
		if sessionID != "" {
			cmdStr = fmt.Sprintf("claude --resume %s", sessionID)
		} else {
			cmdStr = "claude -c"
		}
	case sourceCodex:
		if sessionID != "" {
			cmdStr = fmt.Sprintf("codex resume %s", sessionID)
		} else {
			cmdStr = "codex"
		}
	case sourceAntigravity:
		if sessionID != "" {
			cmdStr = fmt.Sprintf("agy --conversation %s", sessionID)
		} else {
			cmdStr = "agy -c"
		}
	case sourceOpenCode:
		if cwd != "" {
			cmdStr = fmt.Sprintf(`opencode "%s"`, cwd)
		} else {
			cmdStr = "opencode"
		}
	default:
		return fmt.Errorf("不支持终端续聊")
	}
	if cwd != "" {
		cmdStr = fmt.Sprintf(`cd /d "%s" && %s`, cwd, cmdStr)
	}
	cmd := exec.Command("cmd.exe", "/c", "start", "", "cmd.exe", "/k", cmdStr)
	return cmd.Start()
}
