package main

import (
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	gdi32            = windows.NewLazySystemDLL("gdi32.dll")
	getDPI           = user32.NewProc("GetDpiForWindow")
	getStyle         = user32.NewProc("GetWindowLongPtrW")
	setStyle         = user32.NewProc("SetWindowLongPtrW")
	getWindowRect    = user32.NewProc("GetWindowRect")
	getCursorPos     = user32.NewProc("GetCursorPos")
	getAsyncKeyState = user32.NewProc("GetAsyncKeyState")
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winPoint struct {
	X, Y int32
}

func mouseButtonsDown() bool {
	l, _, _ := getAsyncKeyState.Call(0x01) // VK_LBUTTON
	r, _, _ := getAsyncKeyState.Call(0x02) // VK_RBUTTON
	return (l&0x8000) != 0 || (r&0x8000) != 0
}

func cursorOutsideRects(hwnd uintptr, rects []mygo.Rectangle) bool {
	var wr winRect
	if ok, _, _ := getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); ok == 0 {
		return false
	}
	var pt winPoint
	if ok, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok == 0 {
		return false
	}
	dpi, _, _ := getDPI.Call(hwnd)
	if dpi == 0 {
		dpi = 96
	}
	scale := float64(dpi) / 96.0
	localX := float64(pt.X-wr.Left) / scale
	localY := float64(pt.Y-wr.Top) / scale
	for _, r := range rects {
		if r.Width > 0 && r.Height > 0 &&
			localX >= float64(r.X)-2 && localX <= float64(r.X+r.Width)+2 &&
			localY >= float64(r.Y)-2 && localY <= float64(r.Y+r.Height)+2 {
			return false
		}
	}
	return true
}

const (
	gwlStyle = ^uintptr(15)
	wsPopup  = 0x80000000
	// WS_CAPTION | WS_SYSMENU | WS_THICKFRAME | WS_MINIMIZEBOX | WS_MAXIMIZEBOX
	islandFrameStyles = 0x00CF0000
)

func (a *app) prepare() {
	h := a.win.NativeHandle()
	// A frameless native surface still has caption styles. On a tool window
	// DWM can paint a close button and shadow over otherwise transparent pixels.
	base, _, _ := getStyle.Call(h, gwlStyle)
	setStyle.Call(h, gwlStyle, (base&^islandFrameStyles)|wsPopup)
	const exstyle = ^uintptr(19)
	style, _, _ := getStyle.Call(h, exstyle)
	// WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW keeps overlay out of Alt+Tab and aligned with Shell_TrayWnd band semantics.
	setStyle.Call(h, exstyle, style|0x08000000|0x00000080)
	disabled := uint32(1) // DWMNCRP_DISABLED
	windows.DwmSetWindowAttribute(windows.HWND(h), windows.DWMWA_NCRENDERING_POLICY, unsafe.Pointer(&disabled), 4)
	const swpFrameChanged, swpNoZOrder = 0x0020, 0x0004
	setWindowPos.Call(h, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoAct|swpFrameChanged)
}

func islandFrameDisabled(h uintptr) bool {
	style, _, _ := getStyle.Call(h, gwlStyle)
	var enabled uint32
	err := windows.DwmGetWindowAttribute(windows.HWND(h), windows.DWMWA_NCRENDERING_ENABLED, unsafe.Pointer(&enabled), 4)
	return style&islandFrameStyles == 0 && style&wsPopup != 0 && err == nil && enabled == 0
}
