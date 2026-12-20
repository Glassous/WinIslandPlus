//go:build windows

package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type wizardStep int

const (
	stepConfig wizardStep = iota
	stepProgress
	stepDone
)

type setupApp struct {
	win       *mygo.Window
	logo      *ui.Bitmap
	uninstall bool
	step      wizardStep

	existingDir string
	opts        installOptions
	removeData  bool

	progress    float64
	status      string
	errMsg      string
	selfDelExe  string
	selfDelDir  string
}

func main() {
	uninstFlag := flag.Bool("uninstall", false, "launch in uninstall mode")
	quietFlag := flag.Bool("quiet", false, "run quietly without GUI")
	flag.Parse()

	exePath, _ := os.Executable()
	baseName := strings.ToLower(filepath.Base(exePath))
	isUninstall := *uninstFlag || strings.Contains(baseName, "uninstall")

	existing := detectExistingInstallDir()
	installDir := existing
	if installDir == "" {
		installDir = defaultInstallDir()
	}

	if *quietFlag && isUninstall {
		uninstExe, _ := runUninstall(installDir, false, func(float64, string) {})
		scheduleSelfDelete(installDir, uninstExe)
		return
	}

	autoStart := true
	if existing != "" {
		autoStart = isAutostartEnabledFor(filepath.Join(existing, appExeName))
	}

	s := &setupApp{
		uninstall:   isUninstall,
		step:        stepConfig,
		existingDir: existing,
		opts: installOptions{
			Dir:             installDir,
			StartMenu:       true,
			DesktopShortcut: false,
			AutoStart:       autoStart,
			LaunchAfter:     true,
		},
	}

	if len(embeddedIcon) > 0 {
		if img, _, err := image.Decode(bytes.NewReader(embeddedIcon)); err == nil {
			s.logo = ui.NewBitmap(img)
		}
	}

	title := "WinIslandPlus 安装向导"
	if isUninstall {
		title = "WinIslandPlus 卸载程序"
	}

	mygo.App.WhenReady(func() {
		s.win = mygo.NewWindow(mygo.WindowOptions{
			Title:          title,
			Width:          520,
			Height:         548,
			DisableResize:  true,
			TitleBarStyle:  mygo.TitleBarHidden,
			TitleBarHeight: 42,
			Content:        ui.View(s.view),
		})
		s.win.OnClosed(func() {
			if s.uninstall && s.step == stepDone && s.selfDelExe != "" {
				scheduleSelfDelete(s.selfDelDir, s.selfDelExe)
			}
			mygo.App.Quit()
		})
		s.win.Focus()
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
