package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	shell32                  = windows.NewLazySystemDLL("shell32.dll")
	shQueryUserNotification  = shell32.NewProc("SHQueryUserNotificationState")
	findWindowW              = user32.NewProc("FindWindowW")
	getForegroundWindow      = user32.NewProc("GetForegroundWindow")
	getClassNameW            = user32.NewProc("GetClassNameW")
	getWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	setWindowPos             = user32.NewProc("SetWindowPos")
	monitorFromWindow        = user32.NewProc("MonitorFromWindow")
	getMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	isZoomed                 = user32.NewProc("IsZoomed")
	isIconic                 = user32.NewProc("IsIconic")
	getNextWindow            = user32.NewProc("GetWindow")
)

const (
	qunsRunningD3DFullscreen = 3

	hwndTopMost       = ^uintptr(0) // (HWND)-1
	swpNoSize         = 0x0001
	swpNoMove         = 0x0002
	swpNoAct          = 0x0010
	swpNoSendChanging = 0x0400
	swpAsyncWindowPos = 0x4000

	gwHwndPrev = 3
)

type fullscreenInfo struct {
	Active    bool
	Exclusive bool
	HWND      uintptr
	PID       uint32
	ExeName   string
	Monitor   mygo.Display
}

type taskbarSlot struct {
	X, Y, Width, Height int
	Top                 bool
}

func windowClassName(hwnd uintptr) string {
	var buf [128]uint16
	n, _, _ := getClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func processExeName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var buf [512]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:size])))
}

func parseIgnoreList(raw string) map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	}) {
		s := strings.ToLower(strings.TrimSpace(part))
		if s == "" {
			continue
		}
		out[s] = true
		if !strings.HasSuffix(s, ".exe") {
			out[s+".exe"] = true
		}
	}
	return out
}

func isIgnoredExe(exe, ignoreRaw string) bool {
	if exe == "" || strings.TrimSpace(ignoreRaw) == "" {
		return false
	}
	low := strings.ToLower(exe)
	ignore := parseIgnoreList(ignoreRaw)
	if ignore[low] {
		return true
	}
	return ignore[strings.TrimSuffix(low, ".exe")]
}

// Compare native coordinates on the same monitor. A scaled work area can be
// larger in pixels than the entire monitor in DIPs.
func coversMonitor(w, bounds winRect) bool {
	const tol = 4
	return bounds.Right > bounds.Left && bounds.Bottom > bounds.Top &&
		w.Left <= bounds.Left+tol && w.Top <= bounds.Top+tol &&
		w.Right >= bounds.Right-tol && w.Bottom >= bounds.Bottom-tol
}

func fullscreenBounds(w, bounds, work winRect, maximized bool) bool {
	if !coversMonitor(w, bounds) {
		return false
	}
	// With auto-hide, a maximized window can extend past the desktop by
	// its invisible resize borders. Real fullscreen can also report
	// IsZoomed, particularly during browser and borderless game transitions.
	if maximized && coversMonitor(work, bounds) {
		return w.Left >= bounds.Left-4 && w.Top >= bounds.Top-4 &&
			w.Right <= bounds.Right+4 && w.Bottom <= bounds.Bottom+4
	}
	return true
}

func detectFullscreenChecked(ignoreList string) (fullscreenInfo, bool) {
	fg, _, _ := getForegroundWindow.Call()
	return fullscreenForWindow(fg, uint32(os.Getpid()), ignoreList)
}

func fullscreenForWindow(fg uintptr, ownPID uint32, ignoreList string) (fullscreenInfo, bool) {
	cls := windowClassName(fg)
	if fg == 0 || isTransientSwitchWindow(cls) {
		return fullscreenInfo{}, true
	}
	switch cls {
	case "Progman", "WorkerW", "DV2ControlHost":
		return fullscreenInfo{}, false
	}
	var pid uint32
	getWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid == ownPID {
		return fullscreenInfo{}, true
	}
	if minimized, _, _ := isIconic.Call(fg); minimized != 0 {
		return fullscreenInfo{}, true
	}
	var wr winRect
	if ok, _, _ := getWindowRect.Call(fg, uintptr(unsafe.Pointer(&wr))); ok == 0 {
		return fullscreenInfo{}, true
	}
	mon, _, _ := monitorFromWindow.Call(fg, 0)
	var info struct {
		size         uint32
		bounds, work winRect
		flags        uint32
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := getMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return fullscreenInfo{}, true
	}
	var state uint32
	hr, _, _ := shQueryUserNotification.Call(uintptr(unsafe.Pointer(&state)))
	exclusive := hr == 0 && state == qunsRunningD3DFullscreen
	zoomed, _, _ := isZoomed.Call(fg)
	if !exclusive && !fullscreenBounds(wr, info.bounds, info.work, zoomed != 0) {
		return fullscreenInfo{}, false
	}
	exe := processExeName(pid)
	if cls == "Windows.UI.Core.CoreWindow" {
		switch exe {
		case "shellexperiencehost.exe", "startmenuexperiencehost.exe", "searchhost.exe", "searchapp.exe":
			return fullscreenInfo{}, true
		}
	}
	if isIgnoredExe(exe, ignoreList) {
		return fullscreenInfo{}, false
	}
	for _, d := range mygo.Screen.Displays() {
		if d.ID == int64(mon) {
			return fullscreenInfo{Active: true, Exclusive: exclusive, HWND: fg, PID: pid, ExeName: exe, Monitor: d}, false
		}
	}
	return fullscreenInfo{}, true
}

func readSystemLightTheme() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	if v, _, err := k.GetIntegerValue("SystemUsesLightTheme"); err == nil {
		return v != 0
	}
	if v, _, err := k.GetIntegerValue("AppsUseLightTheme"); err == nil {
		return v != 0
	}
	return false
}

func readTaskbarExplorerFlags() (widgetsOn, centered bool) {
	widgetsOn = true
	centered = true
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, registry.QUERY_VALUE)
	if err != nil {
		return widgetsOn, centered
	}
	defer k.Close()
	if v, _, err := k.GetIntegerValue("TaskbarDa"); err == nil {
		widgetsOn = v != 0
	}
	if v, _, err := k.GetIntegerValue("TaskbarAl"); err == nil {
		centered = v != 0
	}
	return widgetsOn, centered
}

func detectTaskbarSlot(d mygo.Display, cfg config) taskbarSlot {
	widgetsOn, centered := readTaskbarExplorerFlags()
	return taskbarSlotFor(d, cfg, widgetsOn, centered)
}

func taskbarSlotFor(d mygo.Display, cfg config, widgetsOn, centered bool) taskbarSlot {
	b := d.Bounds
	wa := d.WorkArea
	if b.Width < 160 || b.Height < 120 {
		return taskbarSlot{}
	}
	tbTop := wa.Y + wa.Height
	tbH := (b.Y + b.Height) - tbTop
	if tbH < 24 || tbH > 120 {
		// Fallback for auto-hidden or top/side taskbar.
		if wa.Y-b.Y >= 24 && wa.Y-b.Y <= 120 {
			tbTop = b.Y
			tbH = wa.Y - b.Y
		} else {
			tbH = 48
			tbTop = b.Y + b.Height - tbH
		}
	}
	leftOff := int(cfg.TaskbarLeftOffset)
	if leftOff < 0 {
		leftOff = 0
	}
	if !widgetsOn && centered && cfg.TaskbarLeftOffset == 156 {
		leftOff = 12
	}
	maxW := int(cfg.TaskbarMaxWidth)
	if maxW < 160 {
		maxW = 160
	}
	leftOff = min(leftOff, max(0, b.Width-172))
	avail := min(maxW, b.Width-leftOff-12)

	return taskbarSlot{
		X:      b.X + leftOff,
		Y:      tbTop,
		Width:  avail,
		Height: tbH,
		Top:    tbTop == b.Y,
	}
}

func isTransientSwitchWindow(cls string) bool {
	switch cls {
	case "", "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "TaskSwitcherWnd", "MultitaskingViewFrame", "ForegroundStaging",
		"XamlExplorerHostIslandWindow", "TopLevelWindowForOverflowXamlIsland":
		return true
	}
	return false
}

func isWindowCoveredBy(hwnd, target uintptr) bool {
	if hwnd == 0 || target == 0 || hwnd == target {
		return false
	}
	cur := hwnd
	for i := 0; i < 64; i++ {
		prev, _, _ := getNextWindow.Call(cur, gwHwndPrev)
		if prev == 0 {
			break
		}
		if prev == target {
			return true
		}
		cur = prev
	}
	return false
}

func ensureTopmostAboveTaskbar(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	tbName, _ := syscall.UTF16PtrFromString("Shell_TrayWnd")
	tbHwnd, _, _ := findWindowW.Call(uintptr(unsafe.Pointer(tbName)), 0)
	if tbHwnd != 0 && isWindowCoveredBy(hwnd, tbHwnd) {
		setWindowPos.Call(hwnd, hwndTopMost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoAct|swpNoSendChanging|swpAsyncWindowPos)
	}
}

func raiseWindowTopMost(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	setWindowPos.Call(hwnd, hwndTopMost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoAct|swpNoSendChanging|swpAsyncWindowPos)
}
