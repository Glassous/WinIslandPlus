package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	shell32                    = windows.NewLazySystemDLL("shell32.dll")
	shQueryUserNotification    = shell32.NewProc("SHQueryUserNotificationState")
	findWindowW                = user32.NewProc("FindWindowW")
	getForegroundWindow        = user32.NewProc("GetForegroundWindow")
	getClassNameW              = user32.NewProc("GetClassNameW")
	getWindowThreadProcessId   = user32.NewProc("GetWindowThreadProcessId")
	setWindowPos               = user32.NewProc("SetWindowPos")
	getWindowLongPtrW          = user32.NewProc("GetWindowLongPtrW")
	getNextWindow              = user32.NewProc("GetWindow")
)

const (
	qunsBusy                 = 2
	qunsRunningD3DFullscreen = 3
	qunsPresentationMode     = 4

	hwndTopMost       = ^uintptr(0) // (HWND)-1
	swpNoSize         = 0x0001
	swpNoMove         = 0x0002
	swpNoAct          = 0x0010
	swpNoSendChanging = 0x0400
	swpAsyncWindowPos = 0x4000

	gwHwndPrev = 3
	wsCaption  = 0x00C00000
	wsThick    = 0x00040000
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
	TaskbarTop          int
	TaskbarH            int
	WidgetsEnabled      bool
	CenteredIcons       bool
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

func matchDisplayForRect(wr winRect, dpiScale float64) (mygo.Display, bool) {
	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		return mygo.Screen.PrimaryDisplay(), false
	}
	cx := float64(wr.Left+wr.Right) / 2
	cy := float64(wr.Top+wr.Bottom) / 2
	for _, d := range displays {
		s := d.ScaleFactor
		if s <= 0 {
			s = dpiScale
		}
		if s <= 0 {
			s = 1
		}
		// Display bounds in mygo are DIPs; compare against physical pixels or DIPs tolerantly.
		bx, by := float64(d.Bounds.X), float64(d.Bounds.Y)
		bw, bh := float64(d.Bounds.Width), float64(d.Bounds.Height)
		if (cx >= bx && cx <= bx+bw && cy >= by && cy <= by+bh) ||
			(cx/s >= bx && cx/s <= bx+bw && cy/s >= by && cy/s <= by+bh) {
			return d, true
		}
	}
	return mygo.Screen.PrimaryDisplay(), false
}

func rectCoversBounds(wr winRect, b mygo.Rectangle, scale float64) bool {
	if scale <= 0 {
		scale = 1
	}
	const tol = 4.0
	covers := func(l, t, r, bt float64) bool {
		return l <= float64(b.X)+tol &&
			t <= float64(b.Y)+tol &&
			r >= float64(b.X+b.Width)-tol &&
			bt >= float64(b.Y+b.Height)-tol
	}
	if covers(float64(wr.Left), float64(wr.Top), float64(wr.Right), float64(wr.Bottom)) {
		return true
	}
	return covers(float64(wr.Left)/scale, float64(wr.Top)/scale, float64(wr.Right)/scale, float64(wr.Bottom)/scale)
}

func detectFullscreen(ownHWNDs []uintptr, ignoreList string) fullscreenInfo {
	primary := mygo.Screen.PrimaryDisplay()
	fg, _, _ := getForegroundWindow.Call()
	if fg == 0 {
		return fullscreenInfo{Monitor: primary}
	}
	for _, own := range ownHWNDs {
		if own != 0 && fg == own {
			return fullscreenInfo{Monitor: primary}
		}
	}
	cls := windowClassName(fg)
	switch cls {
	case "", "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd",
		"Windows.UI.Core.CoreWindow", "TopLevelWindowForOverflowXamlIsland", "DV2ControlHost":
		return fullscreenInfo{Monitor: primary}
	}

	var pid uint32
	getWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
	exe := processExeName(pid)
	if isIgnoredExe(exe, ignoreList) {
		return fullscreenInfo{Monitor: primary}
	}

	var state uint32
	hr, _, _ := shQueryUserNotification.Call(uintptr(unsafe.Pointer(&state)))
	exclusive := hr == 0 && state == qunsRunningD3DFullscreen

	var wr winRect
	if ok, _, _ := getWindowRect.Call(fg, uintptr(unsafe.Pointer(&wr))); ok == 0 {
		return fullscreenInfo{Monitor: primary}
	}
	dpi, _, _ := getDPI.Call(fg)
	if dpi == 0 {
		dpi = 96
	}
	scale := float64(dpi) / 96.0
	disp, _ := matchDisplayForRect(wr, scale)
	if disp.ScaleFactor > 0 {
		scale = disp.ScaleFactor
	}

	covers := rectCoversBounds(wr, disp.Bounds, scale)
	if !covers && !exclusive {
		return fullscreenInfo{Monitor: disp}
	}
	// Extra check: avoid treating a normal windowed app that merely touches edges as fullscreen.
	if !exclusive {
		const gwlStyle = ^uintptr(15) // -16
		style, _, _ := getWindowLongPtrW.Call(fg, gwlStyle)
		if (style&wsCaption) == wsCaption && (style&wsThick) == wsThick {
			// Window still has a caption + sizing border: check strictly against full Bounds (past taskbar).
			if disp.Bounds.Height <= disp.WorkArea.Height {
				return fullscreenInfo{Monitor: disp}
			}
		}
	}
	return fullscreenInfo{
		Active:    true,
		Exclusive: exclusive,
		HWND:      fg,
		PID:       pid,
		ExeName:   exe,
		Monitor:   disp,
	}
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
	b := d.Bounds
	wa := d.WorkArea
	tbTop := wa.Y + wa.Height
	tbH := (b.Y + b.Height) - tbTop
	if tbH < 24 || tbH > 120 {
		// Fallback for auto-hidden or top/side taskbar.
		if wa.Y > b.Y {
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
	if !widgetsOn && cfg.TaskbarLeftOffset == 156 {
		leftOff = 12
	}
	maxW := int(cfg.TaskbarMaxWidth)
	if maxW < 160 {
		maxW = 160
	}
	avail := b.Width - leftOff - 12
	if avail > maxW {
		avail = maxW
	}
	if avail < 120 {
		avail = max(120, b.Width-24)
	}
	return taskbarSlot{
		X:              b.X + leftOff,
		Y:              tbTop,
		Width:          avail,
		Height:         tbH,
		TaskbarTop:     tbTop,
		TaskbarH:       tbH,
		WidgetsEnabled: widgetsOn,
		CenteredIcons:  centered,
	}
}

func isTransientSwitchWindow(cls string) bool {
	switch cls {
	case "", "TaskSwitcherWnd", "MultitaskingViewFrame", "ForegroundStaging",
		"XamlExplorerHostIslandWindow", "TopLevelWindowForOverflowXamlIsland",
		"Windows.UI.Core.CoreWindow":
		return true
	}
	return false
}

func detectFullscreenChecked(ownHWNDs []uintptr, ignoreList string) (fullscreenInfo, bool) {
	primary := mygo.Screen.PrimaryDisplay()
	fg, _, _ := getForegroundWindow.Call()
	if fg == 0 {
		return fullscreenInfo{Monitor: primary}, true
	}
	for _, own := range ownHWNDs {
		if own != 0 && fg == own {
			return fullscreenInfo{Monitor: primary}, true
		}
	}
	cls := windowClassName(fg)
	if isTransientSwitchWindow(cls) {
		return fullscreenInfo{Monitor: primary}, true
	}
	return detectFullscreen(ownHWNDs, ignoreList), false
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
