//go:build windows && (amd64 || arm64)

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32                      = windows.NewLazySystemDLL("ole32.dll")
	oleaut32                   = windows.NewLazySystemDLL("oleaut32.dll")
	coInitializeEx             = ole32.NewProc("CoInitializeEx")
	coUninitialize             = ole32.NewProc("CoUninitialize")
	coCreateInstance           = ole32.NewProc("CoCreateInstance")
	coTaskMemFree              = ole32.NewProc("CoTaskMemFree")
	sysAllocString             = oleaut32.NewProc("SysAllocString")
	sysFreeString              = oleaut32.NewProc("SysFreeString")
	sysStringLen               = oleaut32.NewProc("SysStringLen")
	isWindowProc               = user32.NewProc("IsWindow")
	postMessageW               = user32.NewProc("PostMessageW")
	setLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
)

const (
	clsctxInprocServer     = 0x1
	clsctxAll              = 0x17
	coinitMultithreaded    = 0x0
	uiaAutomationIDPropID  = 30011
	uiaTreeScopeDescendant = 0x4
	vtBSTR                 = 8
	gwlExStyle             = ^uintptr(19)
	wsExLayered            = 0x00080000
	wsExTransparent        = 0x00000020
	wsExToolWindow         = 0x00000080
	wsExNoActivate         = 0x08000000
	lwaAlpha               = 0x2
	wmCloseMsg             = 0x0010
	lcOffscreenCoord       = int32(-32000)
)

type comVariant struct {
	vt   uint16
	r1   uint16
	r2   uint16
	r3   uint16
	val  uintptr
	pad2 uintptr
}

func bstrToString(bstr uintptr) string {
	if bstr == 0 {
		return ""
	}
	n, _, _ := sysStringLen.Call(bstr)
	if n == 0 || n > 1<<18 {
		return ""
	}
	buf := make([]uint16, int(n))
	rtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), bstr, uintptr(n)*2)
	return windows.UTF16ToString(buf)
}

func liveCaptionsExePath() string {
	winDir := os.Getenv("WINDIR")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	return filepath.Join(winDir, "System32", "LiveCaptions.exe")
}

func liveCaptionsAvailable() bool {
	_, err := os.Stat(liveCaptionsExePath())
	return err == nil
}

func findLiveCaptionsWindow() uintptr {
	cls, _ := windows.UTF16PtrFromString("LiveCaptionsDesktopWindow")
	hwnd, _, _ := findWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	return hwnd
}

func launchLiveCaptions() error {
	exe := liveCaptionsExePath()
	if _, err := os.Stat(exe); err != nil {
		return errors.New("系统未安装 Win11 实时字幕组件 (LiveCaptions.exe)")
	}
	cmd := exec.Command(exe)
	return cmd.Start()
}

func createUIAutomation() *object {
	clsid, _ := windows.GUIDFromString("{ff48dba4-60ef-4201-aa87-54103eef594e}")
	iid, _ := windows.GUIDFromString("{30cbe57d-d9d0-452a-ab13-7ac5ac4825ee}")
	var uia *object
	hr, _, _ := coCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsid)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&uia)),
	)
	if int32(hr) < 0 {
		return nil
	}
	return uia
}

func uiaElementFromHandle(uia *object, hwnd uintptr) *object {
	if uia == nil || hwnd == 0 {
		return nil
	}
	var elem *object
	hr, _, _ := syscall.SyscallN(uia.vt[6], uintptr(unsafe.Pointer(uia)), hwnd, uintptr(unsafe.Pointer(&elem)))
	if int32(hr) < 0 {
		return nil
	}
	return elem
}

func uiaCreatePropertyConditionBSTR(uia *object, propID uintptr, value string) *object {
	if uia == nil {
		return nil
	}
	u16, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return nil
	}
	bstr, _, _ := sysAllocString.Call(uintptr(unsafe.Pointer(u16)))
	if bstr == 0 {
		return nil
	}
	defer sysFreeString.Call(bstr)
	v := comVariant{vt: vtBSTR, val: bstr}
	var cond *object
	// x64 Windows ABI passes >8-byte structs (VARIANT is 24 bytes) by pointer.
	hr, _, _ := syscall.SyscallN(uia.vt[23], uintptr(unsafe.Pointer(uia)), propID, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&cond)))
	if int32(hr) < 0 {
		return nil
	}
	return cond
}

func uiaFindFirst(root *object, scope uintptr, cond *object) *object {
	if root == nil || cond == nil {
		return nil
	}
	var found *object
	hr, _, _ := syscall.SyscallN(root.vt[5], uintptr(unsafe.Pointer(root)), scope, uintptr(unsafe.Pointer(cond)), uintptr(unsafe.Pointer(&found)))
	if int32(hr) < 0 {
		return nil
	}
	return found
}

func uiaCurrentName(elem *object) (string, bool) {
	if elem == nil {
		return "", false
	}
	var bstr uintptr
	hr, _, _ := syscall.SyscallN(elem.vt[23], uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&bstr)))
	if int32(hr) < 0 {
		return "", false
	}
	if bstr == 0 {
		return "", true
	}
	defer sysFreeString.Call(bstr)
	return bstrToString(bstr), true
}

type liveCaptionsWinState struct {
	hwnd      uintptr
	saved     bool
	origStyle uintptr
	origRect  winRect
	hidden    bool
}

func (s *liveCaptionsWinState) capture(hwnd uintptr) {
	if s.saved && s.hwnd == hwnd {
		return
	}
	s.hwnd = hwnd
	s.origStyle, _, _ = getStyle.Call(hwnd, gwlExStyle)
	getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&s.origRect)))
	s.saved = true
}

func (s *liveCaptionsWinState) hide() {
	if s.hwnd == 0 {
		return
	}
	s.capture(s.hwnd)
	curStyle, _, _ := getStyle.Call(s.hwnd, gwlExStyle)
	wantStyle := curStyle | wsExLayered | wsExTransparent | wsExToolWindow | wsExNoActivate
	if curStyle != wantStyle {
		setStyle.Call(s.hwnd, gwlExStyle, wantStyle)
	}
	// Alpha = 0 keeps XAML/UIA live while making the native overlay 100% invisible and click-through.
	setLayeredWindowAttributes.Call(s.hwnd, 0, 0, lwaAlpha)
	const swpNoSize, swpNoZOrder, swpNoActivate, swpFrameChanged = 0x0001, 0x0004, 0x0010, 0x0020
	var wr winRect
	getWindowRect.Call(s.hwnd, uintptr(unsafe.Pointer(&wr)))
	if !s.hidden || wr.Left > -20000 || wr.Top > -20000 {
		offX, offY := lcOffscreenCoord, lcOffscreenCoord
		setWindowPos.Call(
			s.hwnd,
			0,
			uintptr(offX),
			uintptr(offY),
			0,
			0,
			swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged,
		)
	}
	s.hidden = true
}

func (s *liveCaptionsWinState) restore() {
	if !s.saved || s.hwnd == 0 || !s.hidden {
		return
	}
	if alive, _, _ := isWindowProc.Call(s.hwnd); alive == 0 {
		s.hidden = false
		return
	}
	setLayeredWindowAttributes.Call(s.hwnd, 0, 255, lwaAlpha)
	setStyle.Call(s.hwnd, gwlExStyle, s.origStyle)
	const swpNoSize, swpNoZOrder, swpNoActivate, swpFrameChanged = 0x0001, 0x0004, 0x0010, 0x0020
	x, y := s.origRect.Left, s.origRect.Top
	if x < -10000 || y < -10000 {
		x, y = 120, 80
	}
	setWindowPos.Call(s.hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
	s.hidden = false
}

type uiaLiveCaptionsProvider struct{}

func (p *uiaLiveCaptionsProvider) Start(ctx context.Context, cfg config, stream *captionStream) error {
	status := stream.status
	if !liveCaptionsAvailable() {
		status("系统不支持 Win11 实时字幕")
		return errors.New("未找到 LiveCaptions.exe，可切换至本地模型或 API 接口")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := coInitializeEx.Call(0, coinitMultithreaded)
	if int32(hr) >= 0 {
		defer coUninitialize.Call()
	}

	uia := createUIAutomation()
	if uia == nil {
		status("UIA 初始化失败")
		return errors.New("UIAutomationCore.dll 初始化失败")
	}
	defer uia.release()

	cond := uiaCreatePropertyConditionBSTR(uia, uiaAutomationIDPropID, "CaptionsTextBlock")
	if cond == nil {
		status("UIA 条件创建失败")
		return errors.New("无法创建 UIAutomation 查询条件")
	}
	defer cond.release()

	var (
		hwnd       uintptr
		textElem   *object
		launched   bool
		foundAt    time.Time
		setupShown bool
		winState   liveCaptionsWinState
		diff       captionDiffTracker
	)
	hideNative := !cfg.CaptionShowNativeOverlay
	defer func() {
		textElem.release()
		if hwnd != 0 {
			if launched {
				// Cleanly close auto-launched hidden LiveCaptions so it doesn't linger in background.
				postMessageW.Call(hwnd, wmCloseMsg, 0, 0)
			} else {
				winState.restore()
			}
		}
	}()

	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	for ctx.Err() == nil {
		if hwnd == 0 {
			hwnd = findLiveCaptionsWindow()
			if hwnd == 0 {
				if cfg.CaptionAutoLaunchWin && !launched {
					launched = true
					status("正在启动 LiveCaptions…")
					if err := launchLiveCaptions(); err != nil {
						status("启动 LiveCaptions 失败")
						return err
					}
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(350 * time.Millisecond):
					}
					continue
				}
				status("等待 LiveCaptions 启动")
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
				}
				continue
			}
			winState = liveCaptionsWinState{}
			foundAt = time.Now()
			setupShown = false
			if hideNative {
				winState.capture(hwnd)
				winState.hide()
			}
		}

		// Verify window still exists.
		if alive, _, _ := isWindowProc.Call(hwnd); alive == 0 {
			textElem.release()
			textElem = nil
			hwnd = 0
			winState = liveCaptionsWinState{}
			setupShown = false
			diff.reset()
			status("等待 LiveCaptions 启动")
			continue
		}

		if hideNative && !setupShown {
			winState.hide()
		}

		if textElem == nil {
			winElem := uiaElementFromHandle(uia, hwnd)
			if winElem != nil {
				textElem = uiaFindFirst(winElem, uiaTreeScopeDescendant, cond)
				winElem.release()
			}
			if textElem == nil {
				// First-time Win11 consent/download dialog won't expose CaptionsTextBlock.
				// Reveal the window temporarily after 4s so the user can finish one-time setup.
				if hideNative && !setupShown && time.Since(foundAt) > 4*time.Second {
					setupShown = true
					winState.restore()
					status("请先在原生窗口完成首次设置")
				} else if !setupShown {
					status("连接实时字幕文本中…")
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(400 * time.Millisecond):
				}
				continue
			}
			setupShown = false
			if hideNative {
				winState.hide()
			}
			status("运行中")
		}

		epoch := stream.epoch.Load()
		raw, ok := uiaCurrentName(textElem)
		if !ok {
			textElem.release()
			textElem = nil
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
			continue
		}
		if strings.TrimSpace(raw) == "" {
			diff.reset()
		} else {
			finals, live, changed := diff.feed(raw)
			if changed {
				for _, f := range finals {
					stream.emit(epoch, f, true)
				}
				if live != "" {
					stream.emit(epoch, live, false)
				}
			}
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}
