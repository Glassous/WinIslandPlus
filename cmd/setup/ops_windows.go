//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	appName       = "WinIslandPlus"
	appVersion    = "2.0.0"
	appPublisher  = "Glassous"
	appExeName    = "WinIslandPlus.exe"
	uninstExeName = "Uninstall.exe"
	runRegPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
	uninstRegPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\WinIslandPlus`
)

type installOptions struct {
	Dir             string
	StartMenu       bool
	DesktopShortcut bool
	AutoStart       bool
	LaunchAfter     bool
}

func defaultInstallDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
	}
	return filepath.Join(base, "Programs", appName)
}

func dataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
	}
	return filepath.Join(base, appName)
}

func startMenuShortcut() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", appName+".lnk")
}

func desktopShortcut() string {
	profile := os.Getenv("USERPROFILE")
	if profile == "" {
		return ""
	}
	return filepath.Join(profile, "Desktop", appName+".lnk")
}

func cleanDir(s string) string {
	s = strings.TrimSpace(s)
	for len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = strings.TrimSpace(s[1 : len(s)-1])
			continue
		}
		break
	}
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

func detectExistingInstallDir() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstRegPath, registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if dir, _, e := k.GetStringValue("InstallLocation"); e == nil {
			if cleaned := cleanDir(dir); cleaned != "" {
				return cleaned
			}
		}
	}
	def := defaultInstallDir()
	if _, err := os.Stat(filepath.Join(def, appExeName)); err == nil {
		return def
	}
	return ""
}

func isAutostartEnabledFor(exe string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue(appName)
	if err != nil {
		return false
	}
	return strings.EqualFold(val, fmt.Sprintf(`"%s" --autostart`, exe))
}

func setAutostart(exe string, on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runRegPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if on {
		return k.SetStringValue(appName, fmt.Sprintf(`"%s" --autostart`, exe))
	}
	err = k.DeleteValue(appName)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

func removeAutostartIfMatches(exe string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runRegPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	val, _, err := k.GetStringValue(appName)
	if err == nil && (exe == "" || strings.EqualFold(val, fmt.Sprintf(`"%s" --autostart`, exe))) {
		_ = k.DeleteValue(appName)
	}
}

func writeUninstallRegistry(dir, exe, uninst string, sizeKB uint64) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstRegPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	_ = k.SetStringValue("DisplayName", appName)
	_ = k.SetStringValue("DisplayVersion", appVersion)
	_ = k.SetStringValue("Publisher", appPublisher)
	_ = k.SetStringValue("DisplayIcon", exe)
	_ = k.SetStringValue("InstallLocation", dir)
	_ = k.SetStringValue("UninstallString", fmt.Sprintf(`"%s"`, uninst))
	_ = k.SetStringValue("QuietUninstallString", fmt.Sprintf(`"%s" --quiet`, uninst))
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	_ = k.SetDWordValue("EstimatedSize", uint32(sizeKB))
	return nil
}

func removeUninstallRegistry() {
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstRegPath)
}

func runHiddenPowerShell(script string) error {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd.Run()
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func createShortcut(lnkPath, targetExe, workDir, desc string) error {
	if lnkPath == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(lnkPath), 0755)
	script := fmt.Sprintf(
		`$s=(New-Object -ComObject WScript.Shell).CreateShortcut(%s);$s.TargetPath=%s;$s.WorkingDirectory=%s;$s.Description=%s;$s.IconLocation=%s;$s.Save()`,
		psQuote(lnkPath), psQuote(targetExe), psQuote(workDir), psQuote(desc), psQuote(targetExe+",0"),
	)
	return runHiddenPowerShell(script)
}

func removeShortcutIfExists(lnkPath string) {
	if lnkPath != "" {
		_ = os.Remove(lnkPath)
	}
}

func stopRunningInstances(targetDirs ...string) {
	selfPID := os.Getpid()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if int(pe.ProcessID) == selfPID {
			continue
		}
		name := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if name != "winislandplus.exe" && name != "winislandplus-mygo.exe" {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, 1024)
		sz := uint32(len(buf))
		match := true
		if len(targetDirs) > 0 && windows.QueryFullProcessImageName(h, 0, &buf[0], &sz) == nil {
			imgPath := strings.ToLower(windows.UTF16ToString(buf[:sz]))
			match = false
			for _, d := range targetDirs {
				if d != "" && strings.HasPrefix(imgPath, strings.ToLower(filepath.Clean(d))) {
					match = true
					break
				}
			}
			if strings.HasSuffix(imgPath, "winislandplus.exe") || strings.HasSuffix(imgPath, "winislandplus-mygo.exe") {
				match = true
			}
		}
		if match {
			_ = windows.TerminateProcess(h, 0)
		}
		_ = windows.CloseHandle(h)
	}
	time.Sleep(350 * time.Millisecond)
}

func writeFileAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

func runInstall(opts installOptions, report func(progress float64, msg string)) error {
	if len(embeddedApp) == 0 {
		return errors.New("安装包内未嵌入主程序，请使用 scripts\\build-release.ps1 构建完整安装包")
	}
	dir := cleanDir(opts.Dir)
	if dir == "" {
		return errors.New("请选择有效的安装目录")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("无效的安装目录：%w", err)
	}
	exe := filepath.Join(absDir, appExeName)
	uninst := filepath.Join(absDir, uninstExeName)

	report(0.10, "正在检测并关闭运行中的 WinIslandPlus…")
	oldDir := detectExistingInstallDir()
	stopRunningInstances(absDir, oldDir)

	report(0.30, "正在创建安装目录并写入主程序…")
	if err := writeFileAtomic(exe, embeddedApp); err != nil {
		return fmt.Errorf("写入主程序失败：%w", err)
	}

	report(0.55, "正在安装卸载程序…")
	selfExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法读取安装包路径：%w", err)
	}
	selfBytes, err := os.ReadFile(selfExe)
	if err != nil {
		return fmt.Errorf("无法复制卸载程序：%w", err)
	}
	if err := writeFileAtomic(uninst, selfBytes); err != nil {
		return fmt.Errorf("写入卸载程序失败：%w", err)
	}

	report(0.72, "正在创建快捷方式…")
	if opts.StartMenu {
		if err := createShortcut(startMenuShortcut(), exe, absDir, "WinIslandPlus 桌面灵动岛"); err != nil {
			return fmt.Errorf("创建开始菜单快捷方式失败：%w", err)
		}
	} else {
		removeShortcutIfExists(startMenuShortcut())
	}
	if opts.DesktopShortcut {
		if err := createShortcut(desktopShortcut(), exe, absDir, "WinIslandPlus 桌面灵动岛"); err != nil {
			return fmt.Errorf("创建桌面快捷方式失败：%w", err)
		}
	}

	report(0.86, "正在写入卸载信息与启动项…")
	totalKB := uint64((len(embeddedApp) + len(selfBytes)) / 1024)
	if err := writeUninstallRegistry(absDir, exe, uninst, totalKB); err != nil {
		return fmt.Errorf("写入卸载注册表失败：%w", err)
	}
	if err := setAutostart(exe, opts.AutoStart); err != nil {
		return fmt.Errorf("配置开机启动失败：%w", err)
	}

	report(1.0, "安装完成！")
	return nil
}

func launchApp(exe string) {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008} // DETACHED_PROCESS
	_ = cmd.Start()
}

func runUninstall(installDir string, removeSettings bool, report func(progress float64, msg string)) (string, error) {
	dir := cleanDir(installDir)
	if dir == "" {
		dir = detectExistingInstallDir()
	}
	if dir == "" {
		dir = defaultInstallDir()
	}
	absDir, _ := filepath.Abs(dir)
	exe := filepath.Join(absDir, appExeName)
	uninst := filepath.Join(absDir, uninstExeName)

	report(0.15, "正在关闭运行中的 WinIslandPlus…")
	stopRunningInstances(absDir)

	report(0.35, "正在移除快捷方式…")
	removeShortcutIfExists(startMenuShortcut())
	removeShortcutIfExists(desktopShortcut())

	report(0.55, "正在清理启动项与卸载信息…")
	removeAutostartIfMatches(exe)
	removeUninstallRegistry()

	report(0.75, "正在删除程序文件…")
	_ = os.Remove(exe)

	if removeSettings {
		report(0.90, "正在删除配置文件与缓存…")
		_ = os.RemoveAll(dataDir())
	}

	report(1.0, "卸载完成！")
	return uninst, nil
}

func scheduleSelfDelete(installDir, uninstExe string) {
	selfExe, err := os.Executable()
	if err != nil {
		return
	}
	if !strings.EqualFold(filepath.Clean(selfExe), filepath.Clean(uninstExe)) {
		return
	}
	args := fmt.Sprintf(`/c "ping -n 3 127.0.0.1 >nul & del /f /q ""%s"" >nul 2>&1 & rmdir ""%s"" >nul 2>&1"`, uninstExe, installDir)
	cmd := exec.Command("cmd.exe", args)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000008}
	_ = cmd.Start()
}
