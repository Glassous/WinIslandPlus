package main

import (
	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
	"math"
	"unsafe"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	gdi32            = windows.NewLazySystemDLL("gdi32.dll")
	getDPI           = user32.NewProc("GetDpiForWindow")
	getStyle         = user32.NewProc("GetWindowLongPtrW")
	setStyle         = user32.NewProc("SetWindowLongPtrW")
	setRegion        = user32.NewProc("SetWindowRgn")
	getWindowRect    = user32.NewProc("GetWindowRect")
	getCursorPos     = user32.NewProc("GetCursorPos")
	getAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	makeRegion       = gdi32.NewProc("CreateRoundRectRgn")
	combine          = gdi32.NewProc("CombineRgn")
	freeRegion       = gdi32.NewProc("DeleteObject")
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

func (a *app) prepare() {
	h := a.win.NativeHandle()
	const exstyle = ^uintptr(19)
	style, _, _ := getStyle.Call(h, exstyle)
	// WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW keeps overlay out of Alt+Tab and aligned with Shell_TrayWnd band semantics.
	setStyle.Call(h, exstyle, style|0x08000000|0x00000080)
	none := uint32(0xfffffffe)
	windows.DwmSetWindowAttribute(windows.HWND(h), 34, unsafe.Pointer(&none), 4)
}

// A shaped HWND excludes the desktop around the island even during a fast
// pointer jump. Windows owns the region only after SetWindowRgn succeeds.
func (a *app) shape() {
	h := a.win.NativeHandle()
	dpi, _, _ := getDPI.Call(h)
	if dpi == 0 {
		dpi = 96
	}
	px := func(v int) uintptr { return uintptr(math.Round(float64(v) * float64(dpi) / 96)) }
	makeRound := func(r mygo.Rectangle, rad float32) uintptr {
		if r.Width <= 0 || r.Height <= 0 {
			return 0
		}
		diameter := px(int(math.Round(float64(min(float32(r.Height), rad*2)))))
		region, _, _ := makeRegion.Call(px(r.X), px(r.Y), px(r.X+r.Width)+1, px(r.Y+r.Height)+1, diameter, diameter)
		return region
	}
	var region uintptr
	addShape := func(r mygo.Rectangle, rad float32) {
		part := makeRound(r, rad)
		if part == 0 {
			return
		}
		if region == 0 {
			region = part
		} else {
			combine.Call(region, region, part, 2) // RGN_OR
			freeRegion.Call(part)
		}
	}
	addShape(a.region, a.regionRadius)
	addShape(a.fpsRegion, a.fpsRadius)
	for i := range a.agentRegions {
		var rad float32
		if i < len(a.agentRadii) {
			rad = a.agentRadii[i]
		}
		addShape(a.agentRegions[i], rad)
	}
	if region != 0 {
		// bRedraw = 0 avoids synchronous GDI erase flicker on D2D/DirectComposition overlays.
		if ok, _, _ := setRegion.Call(h, region, 0); ok == 0 {
			freeRegion.Call(region)
		}
	}
}
