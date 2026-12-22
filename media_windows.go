//go:build windows && (amd64 || arm64)

package main

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/image/draw"
	"golang.org/x/sys/windows"
)

// All WinRT interfaces stay on one locked MTA thread. Slots follow the
// IInspectable interfaces in Windows.Media.Control and Windows.Storage.Streams.
var (
	com          = windows.NewLazySystemDLL("combase.dll")
	initRo       = com.NewProc("RoInitialize")
	uninitRo     = com.NewProc("RoUninitialize")
	createString = com.NewProc("WindowsCreateString")
	deleteString = com.NewProc("WindowsDeleteString")
	stringBuffer = com.NewProc("WindowsGetStringRawBuffer")
	activation   = com.NewProc("RoGetActivationFactory")
)

var copyString = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")

type object struct{ vt *[64]uintptr }

func (o *object) release() {
	if o != nil {
		syscall.SyscallN(o.vt[2], uintptr(unsafe.Pointer(o)))
	}
}
func (o *object) get(slot int) *object {
	if o == nil {
		return nil
	}
	var v *object
	hr, _, _ := syscall.SyscallN(o.vt[slot], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return nil
	}
	return v
}

//go:uintptrescapes
func (o *object) with(slot int, arg uintptr) *object {
	if o == nil {
		return nil
	}
	var v *object
	hr, _, _ := syscall.SyscallN(o.vt[slot], uintptr(unsafe.Pointer(o)), arg, uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return nil
	}
	return v
}
func (o *object) number(slot int) int64 {
	if o == nil {
		return 0
	}
	var n int64
	hr, _, _ := syscall.SyscallN(o.vt[slot], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&n)))
	if int32(hr) < 0 {
		return 0
	}
	return n
}
func (o *object) text(slot int) string {
	h := uintptr(o.number(slot))
	if h == 0 {
		return ""
	}
	defer deleteString.Call(h)
	var n uint32
	p, _, _ := stringBuffer.Call(h, uintptr(unsafe.Pointer(&n)))
	if n == 0 || p == 0 || n > 65536 {
		return ""
	}
	b := make([]uint16, n)
	copyString.Call(uintptr(unsafe.Pointer(&b[0])), p, uintptr(n)*2)
	return strings.TrimSpace(windows.UTF16ToString(b))
}
func (o *object) query(id string) *object {
	iid, _ := windows.GUIDFromString(id)
	return o.with(0, uintptr(unsafe.Pointer(&iid)))
}
func factory(class, id string) *object {
	s, _ := windows.UTF16FromString(class)
	var h uintptr
	createString.Call(uintptr(unsafe.Pointer(&s[0])), uintptr(len(s)-1), uintptr(unsafe.Pointer(&h)))
	defer deleteString.Call(h)
	iid, _ := windows.GUIDFromString(id)
	var v *object
	hr, _, _ := activation.Call(h, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return nil
	}
	return v
}
func (op *object) wait() bool {
	info := op.query("{00000036-0000-0000-C000-000000000046}")
	if info == nil {
		return false
	}
	defer info.release()
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		switch info.number(7) {
		case 0:
			time.Sleep(5 * time.Millisecond)
		case 1:
			return true
		default:
			return false
		}
	}
	syscall.SyscallN(info.vt[9], uintptr(unsafe.Pointer(info)))
	return false
}
func (op *object) result() *object {
	defer op.release()
	if op.wait() {
		return op.get(8)
	}
	return nil
}
func (op *object) count() int64 {
	defer op.release()
	if op.wait() {
		return op.number(8)
	}
	return 0
}

func manager() *object {
	f := factory("Windows.Media.Control.GlobalSystemMediaTransportControlsSessionManager", "{2050c4ee-11a0-57de-aed7-c97c70338245}")
	defer f.release()
	return f.get(6).result()
}
func cover(props *object) image.Image {
	thumb := props.get(15)
	defer thumb.release()
	data := thumb.get(6).result()
	defer data.release()
	stream := data.query("{905a0fe1-bc53-11df-8c49-001e4fc686da}")
	defer stream.release()
	size := stream.number(6)
	if size <= 0 || size > 12<<20 {
		return nil
	}
	input := stream.with(8, 0)
	defer input.release()
	f := factory("Windows.Storage.Streams.DataReader", "{d7527847-57da-4e15-914c-06806699a098}")
	defer f.release()
	reader := f.with(6, uintptr(unsafe.Pointer(input)))
	defer reader.release()
	n := reader.with(29, uintptr(size)).count()
	if n <= 0 || n > size {
		return nil
	}
	b := make([]byte, n)
	hr, _, _ := syscall.SyscallN(reader.vt[14], uintptr(unsafe.Pointer(reader)), uintptr(n), uintptr(unsafe.Pointer(&b[0])))
	if int32(hr) < 0 {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || config.Width > 5000 || config.Height > 5000 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, 156, 156))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

type track struct {
	weakSince                           time.Time
	suspectZero                         bool
	player, title, artist, album        string
	browserTitle                        string
	playing                             bool
	rate                                float64
	start, duration, raw, stamp, anchor int64
	at                                  time.Time
	art                                 image.Image
}

func (t track) song() string { return t.title + "\x00" + t.artist + "\x00" + t.album }
func (t track) key() string  { return t.player + "\x00" + t.song() }
func (t track) position(now time.Time) int64 {
	pos := t.anchor
	if t.playing {
		pos += int64(now.Sub(t.at).Seconds() * 1000 * t.rate)
	}
	if t.duration > 0 {
		pos = min(t.duration, pos)
	}
	return max(0, pos)
}

// Ignore transient metadata loss during player transitions. A sustained
// change still starts a new lookup, even for two versions with the same title.
func (t *track) stabilize(prev track, now time.Time) {
	if t.player != prev.player || t.title != prev.title || t.song() == prev.song() {
		return
	}
	t.weakSince = prev.weakSince
	if t.weakSince.IsZero() {
		t.weakSince = now
	}
	if now.Sub(t.weakSince) < 750*time.Millisecond {
		t.artist = prev.artist
		t.album = prev.album
	}
}
func (t *track) align(prev track, now time.Time) {
	t.at = now
	t.anchor = t.raw
	same := prev.key() == t.key() && (prev.duration <= 0 || t.duration <= 0 || math.Abs(float64(t.duration-prev.duration)) < 4000)
	if same && t.duration <= 0 {
		t.duration = prev.duration
	}
	apple := strings.Contains(strings.ReplaceAll(strings.ToLower(t.player), " ", ""), "applemusic")
	age := now.UnixMilli() - t.stamp
	correction := int64(float64(age) * t.rate)
	maxAge := t.duration
	if maxAge <= 0 {
		maxAge = 30000
	}
	if apple {
		maxAge = 1000
	}
	if t.playing && age > 0 && age <= maxAge && (t.duration <= 0 || t.raw+correction <= t.duration+1000) {
		t.anchor += correction
	}
	if !same {
		return
	}
	predicted := prev.position(now)
	drift := math.Abs(float64(t.anchor - predicted))
	t.suspectZero = t.raw == 0 && prev.raw > 2000 && (t.duration <= 0 || predicted < t.duration-1500)
	switch {
	case t.stamp > 0 && t.stamp < prev.stamp || t.suspectZero && !prev.suspectZero:
		t.raw = prev.raw
		t.stamp = prev.stamp
		t.anchor = predicted
	case t.raw == prev.raw || (t.playing && prev.playing && (drift < 350 || apple && drift <= 1000)):
		t.anchor = predicted
	}
}
func priority(player, current, last string, playing bool) int {
	n := 0
	if playing {
		n += 100
	}
	for _, app := range []string{"cloudmusic", "netease", "qqmusic", "spotify", "applemusic", "sodamusic", "kugou", "kuwo", "foobar", "musicbee", "lx-music", "163music", "music.163", "inflink", "网易云", "qq音乐", "酷狗", "汽水音乐", "apple music"} {
		if strings.Contains(strings.ToLower(player), app) {
			n += 20
			break
		}
	}
	if player == current {
		n += 5
	}
	if player == last {
		n++
	}
	return n
}
func (m *object) selectSession(last string) *object {
	best := m.get(6)
	current := best.text(6)
	list := m.get(7)
	defer list.release()
	score := -1
	count := list.number(7)
	for i := int64(0); i < count; i++ {
		s := list.with(6, uintptr(i))
		info := s.get(9)
		state := info.number(7)
		info.release()
		if state < 3 {
			s.release()
			continue
		}
		rank := priority(s.text(6), current, last, state == 4)
		if rank > score {
			best.release()
			best = s
			score = rank
		} else {
			s.release()
		}
	}
	return best
}
func (s *object) sample(prev track) track {
	props := s.get(7).result()
	defer props.release()
	info := s.get(9)
	defer info.release()
	timeline := s.get(8)
	defer timeline.release()
	rate := info.get(10)
	defer rate.release()
	t := track{player: s.text(6), title: props.text(6), artist: props.text(9), album: props.text(10), playing: info.number(7) == 4, rate: math.Float64frombits(uint64(rate.number(6)))}
	if t.artist == "" {
		t.artist = props.text(8)
	}
	if info == nil || (t.title == "" && (!t.playing || t.player == "")) {
		return track{}
	}
	if t.rate <= 0 || t.rate > 8 || math.IsNaN(t.rate) {
		t.rate = 1
	}
	t.start = timeline.number(6) / 10000
	t.duration = timeline.number(7)/10000 - t.start
	t.raw = max(0, timeline.number(10)/10000-t.start)
	t.stamp = timeline.number(11)/10000 - 11644473600000
	t.stabilize(prev, time.Now())
	if t.key() == prev.key() {
		t.art = prev.art
		if timeline == nil {
			t.raw = prev.raw
			t.stamp = prev.stamp
		}
	}
	if t.art == nil && (t.key() != prev.key() || time.Now().Unix()%5 == 0) {
		t.art = cover(props)
	}
	t.align(prev, time.Now())
	return t
}

const (
	next     = 16
	previous = 17
	toggle   = 20
	seek     = 24
)

type command struct {
	slot int
	pos  int64
	key  string
}

func checkMedia() (track, bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := initRo.Call(1)
	if int32(hr) < 0 {
		return track{}, false
	}
	defer uninitRo.Call()
	m := manager()
	defer m.release()
	s := m.selectSession("")
	defer s.release()
	return s.sample(track{}), m != nil
}

// Keep a display frame independent of the timeline baseline, which is
// invalidated on skip/seek. Never issue commands against a held frame.
type mediaDisplay struct {
	last track
	seen time.Time
}

func (d *mediaDisplay) observe(t track, now time.Time) (track, bool) {
	// A playing session can provide controls but no media properties.
	if t.title != "" || t.playing && t.player != "" {
		if t.title == "" && t.player == d.last.player && d.last.title != "" && now.Sub(d.seen) < 2500*time.Millisecond {
			return d.last, false
		}
		d.last, d.seen = t, now
		return t, true
	}
	if now.Sub(d.seen) < 2500*time.Millisecond {
		return d.last, false
	}
	d.last = track{}
	return track{}, false
}

func mediaLoop(actions <-chan command, send func(track, string)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := initRo.Call(1)
	if int32(hr) < 0 {
		send(track{}, "无法初始化 Windows 媒体服务")
		return
	}
	defer uninitRo.Call()
	var m, s *object
	var last track
	var display mediaDisplay
	var browserTitles browserTitleResolver
	for {
		if m == nil {
			m = manager()
		}
		s.release()
		s = m.selectSession(last.player)
		t, live := display.observe(s.sample(last), time.Now())
		if live || t.title == "" {
			last = t
		}
		status := ""
		if !live && t.title == "" {
			m.release()
			m = nil
			status = "等待播放器提供媒体信息"
		}
		// Enumerate matching windows off the UI thread, never during paint.
		t.browserTitle = browserTitles.resolve(t)
		send(t, status)
		interval := 450 * time.Millisecond
		if !t.playing {
			interval = time.Second
		}
		select {
		case a := <-actions:
			if s == nil || !live || a.key != t.key() {
				continue
			}
			var op *object
			if a.slot == seek {
				op = s.with(seek, uintptr((a.pos+t.start)*10000))
			} else {
				op = s.get(a.slot)
			}
			if op.count() == 0 {
				send(t, "播放器不支持此操作")
			} else if a.slot == seek {
				last = track{}
			} else if a.slot == next || a.slot == previous {
				// Clear stale metadata/duration carried over from the previous track
				// and give the player a brief moment to commit the new SMTC state.
				last = track{player: t.player}
				time.Sleep(150 * time.Millisecond)
			}
		case <-time.After(interval):
		}
	}
}
