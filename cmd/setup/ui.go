//go:build windows

package main

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type palette struct {
	pageBg, cardBg, cardStroke, footerBg ui.Color
	textPrimary, textSecondary, badgeBg  ui.Color
	accent, okColor, warnColor, errColor ui.Color
}

func themePalette(dark bool) palette {
	if dark {
		return palette{
			pageBg:        ui.Hex("#202020"),
			cardBg:        ui.Hex("#2c2c2c"),
			cardStroke:    ui.RGBA(255, 255, 255, 0.08),
			footerBg:      ui.Hex("#272727"),
			textPrimary:   ui.Hex("#fafafa"),
			textSecondary: ui.RGBA(255, 255, 255, 0.72),
			badgeBg:       ui.RGBA(255, 255, 255, 0.09),
			accent:        ui.Hex("#4cc2ff"),
			okColor:       ui.Hex("#6ee7b7"),
			warnColor:     ui.Hex("#fbbf24"),
			errColor:      ui.Hex("#f87171"),
		}
	}
	return palette{
		pageBg:        ui.Hex("#f3f3f3"),
		cardBg:        ui.Hex("#fbfbfb"),
		cardStroke:    ui.RGBA(0, 0, 0, 0.07),
		footerBg:      ui.Hex("#f6f6f6"),
		textPrimary:   ui.Hex("#1b1b1b"),
		textSecondary: ui.RGBA(0, 0, 0, 0.62),
		badgeBg:       ui.RGBA(0, 0, 0, 0.06),
		accent:        ui.Hex("#0078d4"),
		okColor:       ui.Hex("#059669"),
		warnColor:     ui.Hex("#b45309"),
		errColor:      ui.Hex("#dc2626"),
	}
}

func (s *setupApp) pickDirectory() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      s.win,
			Title:       "选择 WinIslandPlus 安装目录",
			DefaultPath: s.opts.Dir,
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := cleanDir(paths[0])
		if chosen == "" {
			return
		}
		// Keep a dedicated WinIslandPlus subfolder if user selected a parent directory.
		if !strings.EqualFold(filepath.Base(chosen), appName) {
			chosen = filepath.Join(chosen, appName)
		}
		s.win.Update(func() {
			s.opts.Dir = chosen
			s.errMsg = ""
		})
	}()
}

func (s *setupApp) startInstall() {
	s.opts.Dir = cleanDir(s.opts.Dir)
	s.errMsg = ""
	s.progress = 0.05
	s.status = "准备安装…"
	s.step = stepProgress
	opts := s.opts
	go func() {
		err := runInstall(opts, func(p float64, msg string) {
			s.win.Update(func() {
				s.progress = p
				s.status = msg
			})
		})
		s.win.Update(func() {
			if err != nil {
				s.errMsg = err.Error()
				s.step = stepConfig
				return
			}
			s.step = stepDone
		})
	}()
}

func (s *setupApp) startUninstall() {
	s.errMsg = ""
	s.progress = 0.05
	s.status = "准备卸载…"
	s.step = stepProgress
	dir := s.opts.Dir
	removeData := s.removeData
	go func() {
		uninstExe, err := runUninstall(dir, removeData, func(p float64, msg string) {
			s.win.Update(func() {
				s.progress = p
				s.status = msg
			})
		})
		s.win.Update(func() {
			if err != nil {
				s.errMsg = err.Error()
				s.step = stepConfig
				return
			}
			s.selfDelDir = dir
			s.selfDelExe = uninstExe
			s.step = stepDone
		})
	}()
}

func (s *setupApp) view(c *ui.Context) {
	pal := themePalette(c.Theme().Dark)
	c.Root().Background(pal.pageBg)

	card := func(body func()) {
		ui.Column(c).FillWidth().Background(pal.cardBg).Border(1, pal.cardStroke).Radius(8).Padding(12, 16).Gap(8).Children(body)
	}
	bar := c.TitleBar()
	titleH := max(bar.Height, 42)
	modeLabel := "安装向导"
	if s.uninstall {
		modeLabel = "卸载程序"
	}

	ui.Column(c).Fill().Background(pal.pageBg).Children(func() {
		// Integrated draggable title bar
		ui.Row(c).FillWidth().Height(titleH).Padding(0, bar.Right+12, 0, bar.Left+18).AlignItems(ui.Center).Gap(8).Background(pal.pageBg).DragWindow().Children(func() {
			if s.logo != nil {
				ui.Image(c, s.logo).Width(18).Height(18).Radius(4)
			}
			ui.Text(c, appName+" "+modeLabel).FontSize(13).Bold().TextColor(pal.textPrimary)
			ui.Row(c).Background(pal.badgeBg).Radius(4).Padding(2, 6).Children(func() {
				ui.Text(c, "v"+appVersion).FontSize(10.5).TextColor(pal.textSecondary)
			})
			ui.Spacer(c)
		})

		// Main content area
		ui.Column(c).FillWidth().Grow(1).Padding(8, 22, 16, 22).Gap(12).Children(func() {
			switch s.step {
			case stepConfig:
				if s.uninstall {
					s.uninstallConfigView(c, pal, card)
				} else {
					s.installConfigView(c, pal, card)
				}
			case stepProgress:
				s.progressView(c, pal, card)
			case stepDone:
				s.doneView(c, pal, card)
			}
		})

		// Pinned bottom action bar
		ui.Column(c).FillWidth().Background(pal.footerBg).Children(func() {
			ui.Row(c).FillWidth().Height(1).Background(pal.cardStroke)
			ui.Row(c).FillWidth().Padding(12, 22).Gap(8).AlignItems(ui.Center).Children(func() {
				s.footerView(c, pal)
			})
		})
	})
}

func (s *setupApp) headerBanner(c *ui.Context, pal palette, title, subtitle string) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(14).Padding(2, 0, 4, 0).Children(func() {
		if s.logo != nil {
			ui.Image(c, s.logo).Width(48).Height(48).Radius(12)
		}
		ui.Column(c).Gap(3).Children(func() {
			ui.Text(c, title).FontSize(18).Bold().TextColor(pal.textPrimary)
			ui.Text(c, subtitle).FontSize(12.5).TextColor(pal.textSecondary)
		})
	})
}

func (s *setupApp) installConfigView(c *ui.Context, pal palette, card func(func())) {
	subtitle := "原生 Go + MyGo 桌面灵动岛 · 轻量无 WebView"
	if s.existingDir != "" {
		subtitle = "检测到已安装版本，继续将覆盖更新"
	}
	s.headerBanner(c, pal, "安装 "+appName, subtitle)

	card(func() {
		ui.Text(c, "安装位置").FontSize(12.5).Bold().TextColor(pal.textSecondary)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &s.opts.Dir).Grow(1)
			if ui.Button(c, "浏览…").Width(78).Clicked() {
				s.pickDirectory()
			}
		})
		ui.Text(c, "默认安装到当前用户目录，无需管理员权限。").FontSize(11.5).TextColor(pal.textSecondary)
	})

	card(func() {
		ui.Text(c, "安装选项").FontSize(12.5).Bold().TextColor(pal.textSecondary)
		toggleRow := func(label string, v *bool) {
			ui.Row(c).FillWidth().Height(26).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(13).TextColor(pal.textPrimary)
				ui.Spacer(c)
				ui.Switch(c, v)
			})
		}
		toggleRow("创建开始菜单快捷方式", &s.opts.StartMenu)
		toggleRow("创建桌面快捷方式", &s.opts.DesktopShortcut)
		toggleRow("开机自动启动", &s.opts.AutoStart)
		toggleRow("安装完成后立即启动", &s.opts.LaunchAfter)
	})

	if s.errMsg != "" {
		ui.Text(c, s.errMsg).FontSize(12).TextColor(pal.errColor)
	}
}

func (s *setupApp) uninstallConfigView(c *ui.Context, pal palette, card func(func())) {
	s.headerBanner(c, pal, "卸载 "+appName, "将移除程序文件、快捷方式和启动项")

	card(func() {
		ui.Text(c, "当前安装目录").FontSize(12.5).Bold().TextColor(pal.textSecondary)
		ui.Text(c, s.opts.Dir).FontSize(12.5).TextColor(pal.textPrimary)
	})

	card(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "同时删除配置文件与缓存").FontSize(13).TextColor(pal.textPrimary)
				ui.Text(c, dataDir()).FontSize(11).TextColor(pal.textSecondary)
			})
			ui.Switch(c, &s.removeData)
		})
	})

	if s.errMsg != "" {
		ui.Text(c, s.errMsg).FontSize(12).TextColor(pal.errColor)
	}
}

func (s *setupApp) progressView(c *ui.Context, pal palette, card func(func())) {
	title := "正在安装 " + appName
	if s.uninstall {
		title = "正在卸载 " + appName
	}
	s.headerBanner(c, pal, title, "请稍候，即将完成")
	ui.Spacer(c)
	card(func() {
		ui.Text(c, s.status).FontSize(13).TextColor(pal.textPrimary)
		ui.Progress(c, s.progress).FillWidth().Height(8)
	})
	ui.Spacer(c)
}

func (s *setupApp) doneView(c *ui.Context, pal palette, card func(func())) {
	if s.uninstall {
		s.headerBanner(c, pal, "卸载完成", appName+" 已从你的电脑中移除")
		card(func() {
			ui.Text(c, "点击「关闭」后将自动清理卸载程序本身及空目录。").FontSize(12.5).TextColor(pal.textSecondary)
		})
		return
	}
	s.headerBanner(c, pal, "安装完成", appName+" 已准备就绪")
	card(func() {
		ui.Text(c, "安装位置").FontSize(12).Bold().TextColor(pal.textSecondary)
		ui.Text(c, s.opts.Dir).FontSize(12.5).TextColor(pal.textPrimary)
		ui.Divider(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "立即启动 "+appName).FontSize(13).TextColor(pal.textPrimary)
			ui.Spacer(c)
			ui.Switch(c, &s.opts.LaunchAfter)
		})
	})
}

func (s *setupApp) footerView(c *ui.Context, pal palette) {
	switch s.step {
	case stepConfig:
		if ui.Button(c, "取消").Clicked() {
			s.win.Close()
			return
		}
		ui.Spacer(c)
		if s.uninstall {
			if ui.PrimaryButton(c, "确认卸载").Clicked() {
				s.startUninstall()
			}
		} else {
			if ui.PrimaryButton(c, "立即安装").Clicked() {
				s.startInstall()
			}
		}
	case stepProgress:
		ui.Text(c, "正在处理中…").FontSize(12).TextColor(pal.textSecondary)
		ui.Spacer(c)
	case stepDone:
		ui.Spacer(c)
		label := "完成"
		if s.uninstall {
			label = "关闭"
		}
		if ui.PrimaryButton(c, label).Clicked() {
			if !s.uninstall && s.opts.LaunchAfter {
				launchApp(filepath.Join(s.opts.Dir, appExeName))
			}
			s.win.Close()
		}
	}
}
