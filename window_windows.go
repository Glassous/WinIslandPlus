package main

import (
	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
	"math"
	"unsafe"
)

var (
	user32     = windows.NewLazySystemDLL("user32.dll")
	gdi32      = windows.NewLazySystemDLL("gdi32.dll")
	getDPI     = user32.NewProc("GetDpiForWindow")
	getStyle   = user32.NewProc("GetWindowLongPtrW")
	setStyle   = user32.NewProc("SetWindowLongPtrW")
	setRegion  = user32.NewProc("SetWindowRgn")
	makeRegion = gdi32.NewProc("CreateRoundRectRgn")
	combine    = gdi32.NewProc("CombineRgn")
	freeRegion = gdi32.NewProc("DeleteObject")
)

func (a *app) prepare() {
	h := a.win.NativeHandle()
	const exstyle = ^uintptr(19)
	style, _, _ := getStyle.Call(h, exstyle)
	setStyle.Call(h, exstyle, style|0x08000000) // WS_EX_NOACTIVATE
	none := uint32(0xfffffffe)
	windows.DwmSetWindowAttribute(windows.HWND(h), 34, unsafe.Pointer(&none), 4)
}

// A shaped HWND excludes the desktop around the island even during a fast
// pointer jump. Windows owns the region only after SetWindowRgn succeeds.
func (a *app) shape() {
	h := a.win.NativeHandle()
	dpi, _, _ := getDPI.Call(h)
	px := func(v int) uintptr { return uintptr(math.Round(float64(v) * float64(dpi) / 96)) }
	makeRound := func(r mygo.Rectangle) uintptr {
		if r.Width == 0 {
			return 0
		}
		diameter := px(min(56, r.Height))
		region, _, _ := makeRegion.Call(px(r.X), px(r.Y), px(r.X+r.Width)+1, px(r.Y+r.Height)+1, diameter, diameter)
		return region
	}
	region, other := makeRound(a.region), makeRound(a.sideRegion)
	if region == 0 {
		region = other
	} else if other != 0 {
		combine.Call(region, region, other, 2) // RGN_OR
		freeRegion.Call(other)
	}
	if region != 0 {
		if ok, _, _ := setRegion.Call(h, region, 1); ok == 0 {
			freeRegion.Call(region)
		}
	}
}
