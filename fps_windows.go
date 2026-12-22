package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	openFileMappingW  = kernel32.NewProc("OpenFileMappingW")
	mapViewOfFile     = kernel32.NewProc("MapViewOfFile")
	unmapViewOfFile   = kernel32.NewProc("UnmapViewOfFile")
	rtlMoveMemory     = kernel32.NewProc("RtlMoveMemory")
	d3dkmtOpenAdapter = gdi32.NewProc("D3DKMTOpenAdapterFromHdc")
	d3dkmtCloseAdap   = gdi32.NewProc("D3DKMTCloseAdapter")
	d3dkmtQueryStats  = gdi32.NewProc("D3DKMTQueryStatistics")
	getDC             = user32.NewProc("GetDC")
	releaseDC         = user32.NewProc("ReleaseDC")
	enumDisplaySetW   = user32.NewProc("EnumDisplaySettingsW")
)

const (
	fileMapRead       = 0x0004
	rtssSignature     = 0x52545353 // 'RTSS'
	rtssMinEntryBytes = 32
	d3dkmtVidPnSource = 7
)

func copyFromMapping(dst []byte, src uintptr) {
	if len(dst) == 0 || src == 0 {
		return
	}
	rtlMoveMemory.Call(uintptr(unsafe.Pointer(&dst[0])), src, uintptr(len(dst)))
}

type fpsSnapshot struct {
	Active  bool
	Value   int
	FrameMs float64
	Source  string // "RTSS" | "D3DKMT" | "HZ" | ""
}

func shouldShowFPS(cfg config, fsActive bool) bool {
	switch cfg.FPSMode {
	case fpsModes[0]: // 常驻不显示
		return false
	case fpsModes[2]: // 常驻显示
		return true
	default: // 仅全屏应用
		return fsActive
	}
}

func formatFPSLabel(snap fpsSnapshot, format string) string {
	val := snap.Value
	if val < 0 {
		val = 0
	}
	switch format {
	case fpsFormats[1]: // 仅数值
		return fmt.Sprintf("%d", val)
	case fpsFormats[2]: // FPS + 帧时间
		ms := snap.FrameMs
		if ms <= 0 && val > 0 {
			ms = 1000.0 / float64(val)
		}
		if ms > 0 {
			return fmt.Sprintf("%d FPS · %.1fms", val, ms)
		}
		return fmt.Sprintf("%d FPS", val)
	default: // 数值 + FPS
		return fmt.Sprintf("%d FPS", val)
	}
}

func fixedFPSPillWidth(format string) float32 {
	switch format {
	case fpsFormats[1]: // 仅数值
		return 46
	case fpsFormats[2]: // FPS + 帧时间
		return 116
	default: // 数值 + FPS
		return 68
	}
}

type fpsMonitor struct {
	mu            sync.Mutex
	enabled       bool
	last          fpsSnapshot
	lastReading   time.Time
	prevTime      time.Time
	prevFlipCount uint64
	hAdapter      uint32
	prevLuidLo    uint32
	prevLuidHi    uint32
	prevVidPn     uint32
	hasFlipBase   bool
	emaFPS        float64
	rtssPrevPID   uint32
	rtssPrevFrm   uint32
	rtssPrevTime  uint32
}

func newFPSMonitor() *fpsMonitor {
	return &fpsMonitor{}
}

func (m *fpsMonitor) closeAdapterLocked() {
	if m.hAdapter != 0 {
		h := m.hAdapter
		d3dkmtCloseAdap.Call(uintptr(unsafe.Pointer(&h)))
		m.hAdapter = 0
	}
}

func (m *fpsMonitor) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeAdapterLocked()
}

func (m *fpsMonitor) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = fpsSnapshot{}
	m.lastReading = time.Time{}
	m.prevTime = time.Time{}
	m.prevFlipCount = 0
	m.hasFlipBase = false
	m.emaFPS = 0
	m.rtssPrevPID = 0
	m.rtssPrevFrm = 0
	m.rtssPrevTime = 0
	m.closeAdapterLocked()
}

func (m *fpsMonitor) sample(enabled bool, fgPID uint32, now time.Time) fpsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !enabled {
		m.enabled = false
		m.last = fpsSnapshot{}
		m.lastReading = time.Time{}
		m.prevTime = time.Time{}
		m.hasFlipBase = false
		m.emaFPS = 0
		return fpsSnapshot{}
	}
	m.enabled = true

	// Keep real readings through brief source dropouts instead of flashing
	// the screen refresh rate while the driver reopens its adapter.
	hold := m.last.Active && now.Sub(m.lastReading) < 2*time.Second
	// Priority 1: RTSS Shared Memory V2 (true per-game FPS when RTSS / Afterburner is running).
	if fps, ms, ok := m.readRTSSLocked(fgPID); ok {
		if m.emaFPS <= 0 {
			m.emaFPS = fps
		} else {
			m.emaFPS = m.emaFPS*0.55 + fps*0.45
		}
		snap := fpsSnapshot{
			Active:  true,
			Value:   int(math.Round(m.emaFPS)),
			FrameMs: ms,
			Source:  "RTSS",
		}
		m.last, m.lastReading = snap, now
		return snap
	}
	if hold && m.last.Source == "RTSS" {
		return m.last
	}

	// Priority 2: D3DKMT VidPnSource flip counter (real hardware display flip rate, zero admin, zero injection).
	if fps, ms, ready, ok := m.readD3DKMTFlipLocked(now); ok {
		if !ready {
			if m.last.Active {
				return m.last
			}
			return fpsSnapshot{Active: false, Source: "D3DKMT"}
		}
		if m.emaFPS <= 0 {
			m.emaFPS = fps
		} else {
			m.emaFPS = m.emaFPS*0.55 + fps*0.45
		}
		val := int(math.Round(m.emaFPS))
		if val > 0 && ms <= 0 {
			ms = 1000.0 / float64(val)
		}
		snap := fpsSnapshot{
			Active:  true,
			Value:   val,
			FrameMs: ms,
			Source:  "D3DKMT",
		}
		m.last, m.lastReading = snap, now
		return snap
	}
	if hold {
		return m.last
	}

	// Priority 3: Monitor refresh rate fallback (EnumDisplaySettingsW).
	if hz := currentDisplayRefreshHz(); hz > 0 {
		snap := fpsSnapshot{
			Active:  true,
			Value:   hz,
			FrameMs: 1000.0 / float64(hz),
			Source:  "HZ",
		}
		m.last = snap
		return snap
	}

	if m.last.Active {
		return m.last
	}
	return fpsSnapshot{}
}

func (m *fpsMonitor) readRTSSLocked(targetPID uint32) (fps, frameMs float64, ok bool) {
	name, _ := syscall.UTF16PtrFromString("RTSSSharedMemoryV2")
	hMap, _, _ := openFileMappingW.Call(fileMapRead, 0, uintptr(unsafe.Pointer(name)))
	if hMap == 0 {
		return 0, 0, false
	}
	defer windows.CloseHandle(windows.Handle(hMap))

	ptr, _, _ := mapViewOfFile.Call(hMap, fileMapRead, 0, 0, 0)
	if ptr == 0 {
		return 0, 0, false
	}
	defer unmapViewOfFile.Call(ptr)

	var header [32]byte
	copyFromMapping(header[:], ptr)
	sig := binary.LittleEndian.Uint32(header[0:4])
	ver := binary.LittleEndian.Uint32(header[4:8])
	entrySize := binary.LittleEndian.Uint32(header[8:12])
	arrOffset := binary.LittleEndian.Uint32(header[12:16])
	arrCount := binary.LittleEndian.Uint32(header[16:20])
	if sig != rtssSignature || ver < 0x00020000 || entrySize < rtssMinEntryBytes || arrCount == 0 || arrCount > 2048 || arrOffset < 20 {
		return 0, 0, false
	}
	totalLen := uint64(arrOffset) + uint64(entrySize)*uint64(arrCount)
	if totalLen > 16<<20 {
		return 0, 0, false
	}
	buf := make([]byte, int(totalLen))
	copyFromMapping(buf, ptr)

	var bestFPS, bestMs float64
	var bestTime uint32
	for i := uint32(0); i < arrCount; i++ {
		off := int(arrOffset + i*entrySize)
		if off+296 > len(buf) {
			break
		}
		pid := binary.LittleEndian.Uint32(buf[off : off+4])
		if pid == 0 {
			continue
		}
		t0 := binary.LittleEndian.Uint32(buf[off+268 : off+272])
		t1 := binary.LittleEndian.Uint32(buf[off+272 : off+276])
		frames := binary.LittleEndian.Uint32(buf[off+276 : off+280])
		frameTimeUs := binary.LittleEndian.Uint32(buf[off+280 : off+284])
		if t1 == 0 && frames == 0 {
			continue
		}
		var candFPS, candMs float64
		if t1 > t0 && frames > 0 {
			candFPS = float64(frames) * 1000.0 / float64(t1-t0)
		} else if frameTimeUs > 0 {
			candFPS = 1_000_000.0 / float64(frameTimeUs)
		}
		if frameTimeUs > 0 {
			candMs = float64(frameTimeUs) / 1000.0
		} else if candFPS > 0 {
			candMs = 1000.0 / candFPS
		}
		if candFPS <= 0 || candFPS > 2000 {
			continue
		}
		if targetPID != 0 && pid == targetPID {
			m.rtssPrevPID = pid
			m.rtssPrevFrm = frames
			m.rtssPrevTime = t1
			return candFPS, candMs, true
		}
		if t1 > bestTime {
			bestTime = t1
			bestFPS = candFPS
			bestMs = candMs
		}
	}
	if bestFPS > 0 && targetPID == 0 {
		return bestFPS, bestMs, true
	}
	return 0, 0, false
}

// readD3DKMTFlipLocked queries the WDDM VidPnSource presented flip count.
// Unlike DwmGetCompositionTimingInfo (which returns stub +1/call counters on
// Windows 11), D3DKMTQueryStatistics(VIDPNSOURCE) reports real hardware flip
// counts without administrator rights or DLL injection.
func (m *fpsMonitor) openAdapterLocked() (uint32, uint32, uint32, bool) {
	if m.hAdapter != 0 {
		return m.prevLuidLo, m.prevLuidHi, m.prevVidPn, true
	}
	hdc, _, _ := getDC.Call(0)
	if hdc == 0 {
		return 0, 0, 0, false
	}
	defer releaseDC.Call(0, hdc)

	var oa [24]byte
	binary.LittleEndian.PutUint64(oa[0:8], uint64(hdc))
	st, _, _ := d3dkmtOpenAdapter.Call(uintptr(unsafe.Pointer(&oa[0])))
	if st != 0 {
		return 0, 0, 0, false
	}
	hAdap := binary.LittleEndian.Uint32(oa[8:12])
	luidLo := binary.LittleEndian.Uint32(oa[12:16])
	luidHi := binary.LittleEndian.Uint32(oa[16:20])
	vidpn := binary.LittleEndian.Uint32(oa[20:24])
	m.hAdapter = hAdap
	m.prevLuidLo = luidLo
	m.prevLuidHi = luidHi
	m.prevVidPn = vidpn
	return luidLo, luidHi, vidpn, true
}

func (m *fpsMonitor) readD3DKMTFlipLocked(now time.Time) (fps, frameMs float64, ready, ok bool) {
	luidLo, luidHi, vidpn, opened := m.openAdapterLocked()
	if !opened {
		return 0, 0, false, false
	}

	var buf [2048]byte
	binary.LittleEndian.PutUint32(buf[0:4], d3dkmtVidPnSource)
	binary.LittleEndian.PutUint32(buf[4:8], luidLo)
	binary.LittleEndian.PutUint32(buf[8:12], luidHi)
	binary.LittleEndian.PutUint32(buf[800:804], vidpn)
	qst, _, _ := d3dkmtQueryStats.Call(uintptr(unsafe.Pointer(&buf[0])))
	if qst != 0 {
		// Re-open adapter once next tick (e.g. display topology change / sleep resume).
		m.closeAdapterLocked()
		m.hasFlipBase = false
		return 0, 0, false, false
	}
	flips := binary.LittleEndian.Uint64(buf[24:32])

	if !m.hasFlipBase || flips < m.prevFlipCount {
		m.hasFlipBase = true
		m.prevFlipCount = flips
		m.prevTime = now
		return 0, 0, false, true
	}

	dt := now.Sub(m.prevTime).Seconds()
	if dt < 0.12 {
		return 0, 0, false, true
	}
	delta := flips - m.prevFlipCount
	m.prevFlipCount = flips
	m.prevTime = now

	fps = float64(delta) / dt
	if fps > 1000 {
		fps = 1000
	}
	if fps > 0 {
		frameMs = 1000.0 / fps
	}
	return fps, frameMs, true, true
}

func currentDisplayRefreshHz() int {
	const enumCurrentSettings = ^uintptr(0) // -1
	var devmode [220]byte
	binary.LittleEndian.PutUint16(devmode[68:70], 220)
	ok, _, _ := enumDisplaySetW.Call(0, enumCurrentSettings, uintptr(unsafe.Pointer(&devmode[0])))
	if ok == 0 {
		return 0
	}
	hz := int(binary.LittleEndian.Uint32(devmode[184:188]))
	if hz < 15 || hz > 1000 {
		return 0
	}
	return hz
}

// Reserve the same space throughout warm-up and sampling.
func fpsPill(cfg config, fullscreen bool, snap fpsSnapshot) (float32, string) {
	if !shouldShowFPS(cfg, fullscreen) {
		return 0, ""
	}
	label := "-- FPS"
	if snap.Active {
		label = formatFPSLabel(snap, cfg.FPSFormat)
	} else if cfg.FPSFormat == fpsFormats[1] {
		label = "--"
	}
	return fixedFPSPillWidth(cfg.FPSFormat), label
}
