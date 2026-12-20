package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows/registry"
)

const (
	appName      = "WinIslandPlus"
	runPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

var root = filepath.Join(os.Getenv("LOCALAPPDATA"), appName)
var placements = []string{"顶部居中", "左上角", "右上角", "底部居中", "自定义"}
var styles = []string{"歌词", "频谱", "进度环"}
var agentModes = []string{"状态与用量", "上下文长度", "额度 (5h/周)", "简化额度", "精简图标"}

type config struct {
	DshEnabled, CodexEnabled, AntigravityEnabled, ClaudeEnabled   bool
	GrokBuildEnabled, WorkBuddyEnabled, TraeEnabled, QoderEnabled bool
	CodeBuddyEnabled, OpenCodeEnabled, ZCodeEnabled               bool
	AutoExpandAlerts, NotifyToast, NotifySound, PreferDeepLink    bool
	HookBridgeEnabled                                             bool
	NotifyDismissSeconds                                          float64
	ApprovalTimeoutSeconds                                        float64
	AgentMode                                                     string
	PillWidth, AnchorX, AnchorY                                   float64
	Monitor                                                       int64
	Placement, Style                                              string
	Persistent, PauseCollapse, IdleCollapse, Highlight, Online    bool
	IdleSeconds                                                   float64
	Offset                                                        map[string]int
}

func load() (config, error) {
	cfg := config{
		DshEnabled:             true,
		CodexEnabled:           true,
		AntigravityEnabled:     true,
		ClaudeEnabled:          true,
		GrokBuildEnabled:       true,
		WorkBuddyEnabled:       true,
		CodeBuddyEnabled:       true,
		TraeEnabled:            true,
		QoderEnabled:           true,
		OpenCodeEnabled:        true,
		ZCodeEnabled:           true,
		AutoExpandAlerts:       true,
		NotifyDismissSeconds:   25,
		NotifyToast:            false,
		NotifySound:            false,
		PreferDeepLink:         false,
		HookBridgeEnabled:      true,
		ApprovalTimeoutSeconds: 60,
		AgentMode:              agentModes[0],
		PillWidth:              68,
		AnchorX:                0.5,
		Placement:              placements[0],
		Style:                  styles[0],
		Persistent:             true,
		PauseCollapse:          true,
		IdleCollapse:           true,
		Highlight:              true,
		Online:                 true,
		IdleSeconds:            8,
		Offset:                 map[string]int{},
	}
	b, e := os.ReadFile(filepath.Join(root, "settings-mygo.json"))
	if errors.Is(e, os.ErrNotExist) {
		return migrate(cfg)
	}
	if e == nil {
		e = json.Unmarshal(b, &cfg)
	}
	if cfg.Offset == nil {
		cfg.Offset = map[string]int{}
	}
	validMode := false
	for _, m := range agentModes {
		if cfg.AgentMode == m {
			validMode = true
			break
		}
	}
	if !validMode {
		cfg.AgentMode = agentModes[0]
	}
	cfg.PillWidth = min(96, max(60, cfg.PillWidth))
	cfg.IdleSeconds = min(60, max(2, cfg.IdleSeconds))
	if cfg.NotifyDismissSeconds <= 0 {
		cfg.NotifyDismissSeconds = 25
	}
	cfg.NotifyDismissSeconds = min(120, max(5, cfg.NotifyDismissSeconds))
	if cfg.ApprovalTimeoutSeconds <= 0 {
		cfg.ApprovalTimeoutSeconds = 60
	}
	cfg.ApprovalTimeoutSeconds = min(120, max(15, cfg.ApprovalTimeoutSeconds))
	return cfg, e
}
func atomicSave(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".tmp-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func startupCommand() string { exe, _ := os.Executable(); return `"` + exe + `" --autostart` }
func startup() (bool, error) {
	k, e := registry.OpenKey(registry.CURRENT_USER, runPath, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer k.Close()
	cmd, _, e := k.GetStringValue(appName)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !strings.EqualFold(cmd, startupCommand()) {
		return false, nil
	}
	key, e := registry.OpenKey(registry.CURRENT_USER, approvedPath, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return true, nil
	}
	if e != nil {
		return false, e
	}
	defer key.Close()
	b, _, e := key.GetBinaryValue(appName)
	if e != nil && !errors.Is(e, registry.ErrNotExist) {
		return false, e
	}
	if len(b) > 0 && (b[0] == 3 || b[0] == 7) {
		return false, errors.New("请先在任务管理器的启动应用中启用 MyGo")
	}
	return true, nil
}
func setStartup(on bool) error {
	k, _, e := registry.CreateKey(registry.CURRENT_USER, runPath, registry.SET_VALUE)
	if e != nil {
		return e
	}
	defer k.Close()
	if on {
		e = k.SetStringValue(appName, startupCommand())
	} else {
		e = k.DeleteValue(appName)
		if errors.Is(e, registry.ErrNotExist) {
			e = nil
		}
	}
	if e != nil {
		return e
	}
	got, e := startup()
	if e != nil {
		return e
	}
	if got != on {
		return errors.New("开机启动状态未生效")
	}
	return nil
}

type draft struct {
	cfg           config
	auto, wasAuto bool
	player, song  int
	key           string
	warning       string
}

func (a *app) openSettings() {
	if a.settings != nil {
		a.settings.Show()
		a.settings.Focus()
		return
	}
	on, err := startup()
	d := &draft{cfg: a.cfg, auto: on, wasAuto: on}
	a.draft = d
	a.visibility()
	a.win.Invalidate()
	if err != nil {
		d.warning = err.Error()
	}
	if a.loadErr != nil {
		d.warning = "配置读取失败，保存将重建试用版配置"
	}
	a.settings = mygo.NewWindow(mygo.WindowOptions{
		Title:          "WinIslandPlus 设置",
		Width:          492,
		Height:         740,
		DisableResize:  true,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(func(c *ui.Context) { a.preferences(c, d) }),
	})
	a.settings.OnFocus(func() {
		if d.auto == d.wasAuto {
			if state, e := startup(); e == nil {
				d.auto = state
				d.wasAuto = state
			} else {
				d.warning = e.Error()
			}
		}
	})
	a.settings.OnClosed(func() {
		a.settings = nil
		a.draft = nil
		a.drag = nil
		a.visibility()
		a.place()
		a.win.Invalidate()
	})
	a.settings.Focus()
}
func (a *app) save(d *draft) error {
	if d.auto != d.wasAuto {
		if e := setStartup(d.auto); e != nil {
			return e
		}
	}
	if e := atomicSave(filepath.Join(root, "settings-mygo.json"), d.cfg); e != nil {
		if d.auto != d.wasAuto {
			return errors.Join(e, setStartup(d.wasAuto))
		}
		return e
	}
	harnessChanged := d.cfg.DshEnabled != a.cfg.DshEnabled ||
		d.cfg.CodexEnabled != a.cfg.CodexEnabled ||
		d.cfg.AntigravityEnabled != a.cfg.AntigravityEnabled ||
		d.cfg.ClaudeEnabled != a.cfg.ClaudeEnabled
	for _, agent := range desktopAgents {
		harnessChanged = harnessChanged || *agent.enabled(&d.cfg) != *agent.enabled(&a.cfg)
	}
	onlineChanged := d.cfg.Online != a.cfg.Online
	bridgeChanged := d.cfg.HookBridgeEnabled != a.cfg.HookBridgeEnabled
	a.cfg = d.cfg
	a.loadErr = nil
	if bridgeChanged && a.bridge != nil {
		if a.cfg.HookBridgeEnabled {
			_ = a.bridge.start()
		} else {
			a.bridge.stop()
		}
	}
	if harnessChanged {
		a.monitorHarness()
	}
	a.place()
	a.visibility()
	if onlineChanged {
		a.lookup(false)
	}
	a.win.Invalidate()
	return nil
}
func (a *app) preferences(c *ui.Context, d *draft) {
	t := a.track
	if d.key != t.key() {
		d.key = t.key()
		d.player = a.cfg.playerOffset(t)
		d.song = a.cfg.songOffset(t)
	}
	dark := c.Theme().Dark
	pageBg := ui.Hex("#f3f3f3")
	cardBg := ui.Hex("#fbfbfb")
	cardStroke := ui.RGBA(0, 0, 0, 0.06)
	footerBg := ui.Hex("#f6f6f6")
	textPrimary := ui.Hex("#1b1b1b")
	textSecondary := ui.RGBA(0, 0, 0, 0.61)
	badgeBg := ui.RGBA(0, 0, 0, 0.06)
	warnColor := ui.Hex("#b45309")
	if dark {
		pageBg = ui.Hex("#202020")
		cardBg = ui.Hex("#2c2c2c")
		cardStroke = ui.RGBA(255, 255, 255, 0.07)
		footerBg = ui.Hex("#272727")
		textPrimary = ui.Hex("#ffffff")
		textSecondary = ui.RGBA(255, 255, 255, 0.72)
		badgeBg = ui.RGBA(255, 255, 255, 0.09)
		warnColor = ui.Hex("#fbbf24")
	}

	c.Root().Background(pageBg)

	section := func(title string) {
		ui.Text(c, title).FontSize(12).Bold().TextColor(textSecondary).Padding(8, 4, 2, 4)
	}
	card := func(body func()) {
		ui.Column(c).FillWidth().Background(cardBg).Border(1, cardStroke).Radius(8).Padding(12, 16).Gap(10).Children(body)
	}
	row := func(label string, body func()) {
		ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, label).FontSize(13.5).TextColor(textPrimary)
			ui.Spacer(c)
			body()
		})
	}
	toggle := func(label string, v *bool) { row(label, func() { ui.Switch(c, v) }) }
	agentToggle := func(source, label string, v *bool) {
		ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Gap(8).Children(func() {
			if ico := a.agentIcon(source); ico != nil {
				ui.Image(c, ico).Width(16).Height(16).Radius(4)
			}
			ui.Text(c, label).FontSize(13.5).TextColor(textPrimary)
			ui.Spacer(c)
			ui.Switch(c, v)
		})
	}
	offset := func(label string, n *int) {
		row(label, func() {
			if ui.Button(c, "-").MinWidth(40).Disabled(t.title == "").Clicked() {
				*n = max(-5000, *n-100)
			}
			if ui.Button(c, fmt.Sprintf("%+d ms", *n)).MinWidth(92).Disabled(t.title == "").Clicked() {
				*n = 0
			}
			if ui.Button(c, "+").MinWidth(40).Disabled(t.title == "").Clicked() {
				*n = min(5000, *n+100)
			}
		})
	}

	bar := c.TitleBar()
	titleH := max(bar.Height, 40)

	ui.Column(c).Fill().Background(pageBg).Children(func() {
		// Integrated draggable title bar blending seamlessly into the settings window.
		ui.Row(c).FillWidth().Height(titleH).Padding(0, bar.Right+12, 0, bar.Left+18).AlignItems(ui.Center).Gap(8).Background(pageBg).DragWindow().Children(func() {
			if a.logo != nil {
				ui.Image(c, a.logo).Width(18).Height(18).Radius(4)
			}
			ui.Text(c, "WinIslandPlus 设置").FontSize(13).Bold().TextColor(textPrimary)
			ui.Row(c).Background(badgeBg).Radius(4).Padding(2, 6).Children(func() {
				ui.Text(c, "MyGo").FontSize(10.5).TextColor(textSecondary)
			})
			ui.Spacer(c)
			ui.Text(c, "打开时可拖动灵动岛").FontSize(11).TextColor(textSecondary)
		})

		// Scrollable grouped card content
		ui.Scroll(c).FillWidth().Grow(1).Children(func() {
			ui.Column(c).FillWidth().Padding(4, 20, 14, 20).Gap(6).Children(func() {
				oldPlacement, oldStyle, oldWidth := d.cfg.Placement, d.cfg.Style, d.cfg.PillWidth

				section("常规与外观")
				card(func() {
					row("显示内容", func() { ui.Select(c, &d.cfg.Style, styles).Width(160) })
					row("屏幕位置", func() { ui.Select(c, &d.cfg.Placement, placements).Width(160) })
					row("胶囊尺寸", func() {
						ui.Slider(c, &d.cfg.PillWidth, 60, 96).Width(134)
						ui.Text(c, fmt.Sprintf("%.0f", d.cfg.PillWidth)).FontSize(12).TextColor(textSecondary).Width(22)
					})
					toggle("开机启动", &d.auto)
				})
				if oldPlacement != d.cfg.Placement || oldWidth != d.cfg.PillWidth || oldStyle != d.cfg.Style {
					a.place()
					a.win.Invalidate()
				}

				section("AI 状态岛")
				oldMode := d.cfg.AgentMode
				card(func() {
					row("折叠显示", func() { ui.Select(c, &d.cfg.AgentMode, agentModes).Width(160) })
					agentToggle(sourceDsh, "DeepSeek Harness", &d.cfg.DshEnabled)
					agentToggle(sourceCodex, "Codex (ChatGPT Work)", &d.cfg.CodexEnabled)
					agentToggle(sourceAntigravity, "Antigravity", &d.cfg.AntigravityEnabled)
					agentToggle(sourceClaude, "Claude Code", &d.cfg.ClaudeEnabled)
					for _, agent := range desktopAgents {
						agentToggle(agent.id, agent.label, agent.enabled(&d.cfg))
					}
				})
				if oldMode != d.cfg.AgentMode {
					a.win.Invalidate()
				}

				section("通知与交互")
				card(func() {
					toggle("通知/待确认自动展开", &d.cfg.AutoExpandAlerts)
					row("自动忽略时长", func() {
						ui.Slider(c, &d.cfg.NotifyDismissSeconds, 5, 120).Width(120)
						ui.Text(c, fmt.Sprintf("%.0f 秒", d.cfg.NotifyDismissSeconds)).FontSize(12).TextColor(textSecondary).Width(42)
					})
					toggle("Windows 系统通知", &d.cfg.NotifyToast)
					toggle("轻提示音", &d.cfg.NotifySound)
					toggle("优先深链直达会话", &d.cfg.PreferDeepLink)
					toggle("启用实时审批服务", &d.cfg.HookBridgeEnabled)
					row("审批超时回退", func() {
						ui.Slider(c, &d.cfg.ApprovalTimeoutSeconds, 15, 120).Width(120)
						ui.Text(c, fmt.Sprintf("%.0f 秒", d.cfg.ApprovalTimeoutSeconds)).FontSize(12).TextColor(textSecondary).Width(42)
					})
					ui.Text(c, "超时或点「原窗口」一律交回原工具确认，绝不自动放行。").FontSize(11).TextColor(textSecondary)
				})

				section("实时审批联动（可选）")
				card(func() {
					for _, ht := range hookTargets() {
						target := ht
						installed := isHookInstalled(target)
						ui.Row(c).FillWidth().Height(34).AlignItems(ui.Center).Gap(8).Children(func() {
							if ico := a.agentIcon(target.ID); ico != nil {
								ui.Image(c, ico).Width(18).Height(18).Radius(4)
							}
							ui.Column(c).Grow(1).Gap(1).Children(func() {
								ui.Text(c, target.Label).FontSize(13).TextColor(textPrimary)
								ui.Text(c, target.Note).FontSize(10.5).TextColor(textSecondary)
							})
							status := "未接入"
							if installed {
								status = "已接入"
							}
							ui.Badge(c, status)
							btnLbl := "接入"
							if installed {
								btnLbl = "卸载"
							}
							if ui.Button(c, btnLbl).MinWidth(60).Clicked() {
								var err error
								if installed {
									err = uninstallHookTarget(target)
								} else {
									err = installHookTarget(target)
								}
								if err != nil {
									d.warning = target.Label + " 操作失败：" + err.Error()
								} else {
									d.warning = ""
								}
								a.settings.Invalidate()
							}
						})
					}
					ui.Text(c, "写入前自动生成 .winisland.bak 备份，卸载时仅移除本程序添加的项。").FontSize(11).TextColor(textSecondary)
				})

				section("今日统计")
				card(func() {
					summary := "暂无数据"
					if a.stats != nil {
						summary = a.stats.summaryLine()
					}
					ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, summary).FontSize(12.5).TextColor(textPrimary).Grow(1)
						if ui.Button(c, "清零").MinWidth(60).Clicked() {
							if a.stats != nil {
								a.stats.reset()
							}
							a.settings.Invalidate()
						}
					})
				})

				section("交互行为")
				card(func() {
					toggle("没有媒体时仍显示", &d.cfg.Persistent)
					toggle("暂停时收起", &d.cfg.PauseCollapse)
					row("自动收起", func() {
						if d.cfg.IdleCollapse {
							ui.Slider(c, &d.cfg.IdleSeconds, 2, 60).Width(110)
							ui.Text(c, fmt.Sprintf("%.0f 秒", d.cfg.IdleSeconds)).FontSize(12).TextColor(textSecondary).Width(36)
						}
						ui.Switch(c, &d.cfg.IdleCollapse)
					})
				})

				section("歌词设置")
				card(func() {
					toggle("在线匹配歌词", &d.cfg.Online)
					toggle("逐字高亮", &d.cfg.Highlight)
					offset("播放器偏移", &d.player)
					offset("本曲偏移", &d.song)
					note := "正值提前，负值延后，点击数值归零"
					noteColor := textSecondary
					if d.warning != "" {
						note = d.warning
						noteColor = warnColor
					}
					ui.Text(c, note).FontSize(11.5).TextColor(noteColor).Padding(2, 0, 0, 0)
				})
			})
		})

		// Pinned bottom action bar with subtle top divider.
		ui.Column(c).FillWidth().Background(footerBg).Children(func() {
			ui.Row(c).FillWidth().Height(1).Background(cardStroke)
			ui.Row(c).FillWidth().Padding(12, 20).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "刷新歌词").Disabled(t.title == "").Clicked() {
					a.lookup(true)
				}
				ui.Spacer(c)
				if ui.Button(c, "取消").Clicked() {
					a.settings.Close()
					return
				}
				if ui.PrimaryButton(c, "保存").Clicked() {
					d.cfg.Offset = copyOffsets(a.cfg.Offset)
					if t.title != "" {
						if d.player != a.cfg.playerOffset(t) {
							d.cfg.Offset[t.player] = d.player
						}
						if d.song != a.cfg.songOffset(t) {
							d.cfg.Offset[t.song()] = d.song
						}
					}
					if e := a.save(d); e != nil {
						d.warning = e.Error()
						return
					}
					a.settings.Close()
				}
			})
		})
	})
}
func copyOffsets(src map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range src {
		out[k] = v
	}
	return out
}
