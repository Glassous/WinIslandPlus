package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type mediaSourceKind int

const (
	mediaKindUnknown mediaSourceKind = iota
	mediaKindVideo
	mediaKindMusic
)

type sourceRule struct {
	needle string
	label  string
}

var builtinMusicRules = []sourceRule{
	// Web music services first so "YouTube Music" beats "YouTube".
	{needle: "music.youtube.com", label: "YouTube Music"},
	{needle: "youtube music", label: "YouTube Music"},
	{needle: "music.163.com", label: "网易云音乐"},
	{needle: "y.qq.com", label: "QQ音乐"},
	{needle: "open.spotify.com", label: "Spotify"},
	{needle: "music.apple.com", label: "Apple Music"},
	{needle: "soundcloud", label: "SoundCloud"},
	// Desktop music players.
	{needle: "qqmusic", label: "QQ音乐"},
	{needle: "qq音乐", label: "QQ音乐"},
	{needle: "cloudmusic", label: "网易云音乐"},
	{needle: "163music", label: "网易云音乐"},
	{needle: "netease", label: "网易云音乐"},
	{needle: "网易云", label: "网易云音乐"},
	{needle: "kugou", label: "酷狗音乐"},
	{needle: "酷狗", label: "酷狗音乐"},
	{needle: "kuwo", label: "酷我音乐"},
	{needle: "酷我", label: "酷我音乐"},
	{needle: "sodamusic", label: "汽水音乐"},
	{needle: "汽水音乐", label: "汽水音乐"},
	{needle: "migu", label: "咪咕音乐"},
	{needle: "咪咕音乐", label: "咪咕音乐"},
	{needle: "千千音乐", label: "千千音乐"},
	{needle: "lx-music", label: "LX Music"},
	{needle: "yesplaymusic", label: "YesPlayMusic"},
	{needle: "splayer", label: "SPlayer"},
	{needle: "saltplayer", label: "SaltPlayer"},
	{needle: "spotify", label: "Spotify"},
	{needle: "applemusic", label: "Apple Music"},
	{needle: "apple music", label: "Apple Music"},
	{needle: "tidal", label: "TIDAL"},
	{needle: "deezer", label: "Deezer"},
	{needle: "amazonmusic", label: "Amazon Music"},
	{needle: "foobar2000", label: "foobar2000"},
	{needle: "foobar", label: "foobar2000"},
	{needle: "musicbee", label: "MusicBee"},
	{needle: "aimp", label: "AIMP"},
}

var builtinVideoRules = []sourceRule{
	// Short video & social video platforms.
	{needle: "douyin", label: "抖音"},
	{needle: "抖音", label: "抖音"},
	{needle: "tiktok", label: "TikTok"},
	{needle: "bilibili", label: "哔哩哔哩"},
	{needle: "哔哩哔哩", label: "哔哩哔哩"},
	{needle: "b站", label: "哔哩哔哩"},
	{needle: "b23.tv", label: "哔哩哔哩"},
	{needle: "kuaishou", label: "快手"},
	{needle: "快手", label: "快手"},
	{needle: "ixigua", label: "西瓜视频"},
	{needle: "西瓜视频", label: "西瓜视频"},
	{needle: "xiaohongshu", label: "小红书"},
	{needle: "小红书", label: "小红书"},
	{needle: "acfun", label: "AcFun"},
	// Long video & streaming platforms.
	{needle: "youtube", label: "YouTube"},
	{needle: "iqiyi", label: "爱奇艺"},
	{needle: "爱奇艺", label: "爱奇艺"},
	{needle: "youku", label: "优酷"},
	{needle: "优酷", label: "优酷"},
	{needle: "v.qq.com", label: "腾讯视频"},
	{needle: "腾讯视频", label: "腾讯视频"},
	{needle: "qqlive", label: "腾讯视频"},
	{needle: "mgtv", label: "芒果TV"},
	{needle: "芒果tv", label: "芒果TV"},
	{needle: "douyu", label: "斗鱼"},
	{needle: "斗鱼", label: "斗鱼"},
	{needle: "huya", label: "虎牙"},
	{needle: "虎牙", label: "虎牙"},
	{needle: "twitch", label: "Twitch"},
	{needle: "netflix", label: "Netflix"},
	{needle: "disney+", label: "Disney+"},
	{needle: "prime video", label: "Prime Video"},
	{needle: "plex", label: "Plex"},
	{needle: "emby", label: "Emby"},
	{needle: "jellyfin", label: "Jellyfin"},
	// Local video players.
	{needle: "potplayer", label: "PotPlayer"},
	{needle: "vlc", label: "VLC"},
	{needle: "mpv", label: "mpv"},
	{needle: "mpc-hc", label: "MPC-HC"},
	{needle: "mpc-be", label: "MPC-BE"},
	{needle: "iina", label: "IINA"},
	{needle: "kmplayer", label: "KMPlayer"},
	{needle: "dandanplay", label: "弹弹play"},
	{needle: "弹弹play", label: "弹弹play"},
}

var browserPlayers = []string{
	"chrome", "msedge", "edge", "firefox", "brave", "opera", "arc", "vivaldi",
	"qqbrowser", "360chrome", "360se", "sogouexplorer", "quark", "librewolf", "zen",
}

func isBrowserPlayer(player string) bool {
	p := strings.ToLower(filepath.Base(player))
	if strings.HasSuffix(p, ".exe") {
		p = strings.TrimSuffix(p, ".exe")
		for _, b := range browserPlayers {
			if p == b {
				return true
			}
		}
		return false
	}
	for _, b := range browserPlayers {
		if strings.Contains(p, b) {
			return true
		}
	}
	return false
}

func splitUserKeywords(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "，", ",")
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		k := strings.ToLower(strings.TrimSpace(p))
		if k != "" {
			out = append(out, k)
		}
	}
	return out
}

func classifyMediaSource(t track, browserTitle string, cfg config) (mediaSourceKind, string) {
	if t.player == "" && t.title == "" && browserTitle == "" {
		return mediaKindUnknown, ""
	}
	hay := strings.ToLower(strings.Join([]string{t.player, t.title, t.artist, t.album, browserTitle}, " \n "))

	// 1. User overrides take highest priority.
	for _, k := range splitUserKeywords(cfg.CaptionForceMusicApps) {
		if strings.Contains(hay, k) {
			return mediaKindMusic, k + "（自定义）"
		}
	}
	for _, k := range splitUserKeywords(cfg.CaptionForceVideoApps) {
		if strings.Contains(hay, k) {
			return mediaKindVideo, k + "（自定义）"
		}
	}

	// Prefer the desktop player to words in the song or video title.
	if kind, name := builtinMediaKind(strings.ToLower(t.player)); kind != mediaKindUnknown {
		return kind, name
	}
	return builtinMediaKind(hay)
}

func builtinMediaKind(hay string) (mediaSourceKind, string) {
	for _, rules := range []struct {
		kind mediaSourceKind
		list []sourceRule
	}{
		{mediaKindMusic, builtinMusicRules}, {mediaKindVideo, builtinVideoRules},
	} {
		for _, r := range rules.list {
			if strings.Contains(hay, r.needle) {
				return rules.kind, r.label
			}
		}
	}
	return mediaKindUnknown, ""
}

func defaultWhisperThreads() float64 {
	n := runtime.NumCPU() / 2
	if n < 4 {
		n = 4
	}
	if n > 8 {
		n = 8
	}
	return float64(n)
}

type browserTitleResolver struct {
	lastKey  string
	lastScan time.Time
	cached   string
}

func (r *browserTitleResolver) resolve(t track) string {
	if t.title == "" || !isBrowserPlayer(t.player) {
		return ""
	}
	key := t.key()
	if r.lastKey != key {
		r.lastKey = key
		r.cached = ""
		r.lastScan = time.Time{}
	}
	if time.Since(r.lastScan) >= time.Second {
		r.lastScan = time.Now()
		if title := findMatchingBrowserWindowTitle(t.title); title != "" {
			r.cached = title
		}
	}
	return r.cached
}

var (
	browserEnumOnce   sync.Once
	browserEnumCB     uintptr
	browserEnumMu     sync.Mutex
	browserEnumNeedle string
	browserEnumMatch  string
)

func getBrowserEnumCB() uintptr {
	browserEnumOnce.Do(func() {
		browserEnumCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			if browserEnumMatch != "" {
				return 0
			}
			if vis, _, _ := isWindowVisibleProc.Call(hwnd); vis == 0 {
				return 1
			}
			tl, _, _ := getWindowTextLengthWProc.Call(hwnd)
			if tl <= 0 || tl >= 512 {
				return 1
			}
			var buf [512]uint16
			getWindowTextWProc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(tl+1))
			title := windows.UTF16ToString(buf[:tl])
			if !strings.Contains(strings.ToLower(title), browserEnumNeedle) {
				return 1
			}
			var pid uint32
			getWindowThreadProcIDProc.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if pid == 0 {
				return 1
			}
			proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
			if err != nil {
				return 1
			}
			defer windows.CloseHandle(proc)
			var pbuf [512]uint16
			sz := uint32(len(pbuf))
			if err := windows.QueryFullProcessImageName(proc, 0, &pbuf[0], &sz); err != nil {
				return 1
			}
			if isBrowserPlayer(windows.UTF16ToString(pbuf[:sz])) {
				browserEnumMatch = title
				return 0
			}
			return 1
		})
	})
	return browserEnumCB
}

func findMatchingBrowserWindowTitle(trackTitle string) string {
	needle := strings.ToLower(strings.TrimSpace(trackTitle))
	if needle == "" {
		return ""
	}
	// Match on the first 16 runes so minor browser suffixes don't break matching.
	runes := []rune(needle)
	if len(runes) > 16 {
		needle = string(runes[:16])
	}
	cb := getBrowserEnumCB()
	browserEnumMu.Lock()
	defer browserEnumMu.Unlock()
	browserEnumNeedle = needle
	browserEnumMatch = ""
	enumWindowsProc.Call(cb, 0)
	return browserEnumMatch
}

// Only inspect the focused app, including a browser's active tab. Shell
// flyouts and our own settings are temporary focus changes, not a new source.
func foregroundVideoName(cfg config, previous string) string {
	if !cfg.CaptionEnabled {
		return ""
	}
	hwnd, _, _ := getForegroundWindow.Call()
	return videoNameForWindow(hwnd, cfg, previous)
}

func videoNameForWindow(hwnd uintptr, cfg config, previous string) string {
	if hwnd == 0 || isTransientSwitchWindow(windowClassName(hwnd)) {
		return previous
	}
	var pid uint32
	getWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == uint32(os.Getpid()) {
		return previous
	}
	exe := processExeName(pid)
	var tab string
	if isBrowserPlayer(exe) {
		var buf [512]uint16
		getWindowTextWProc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		tab = windows.UTF16ToString(buf[:])
	}
	if kind, name := classifyMediaSource(track{player: exe}, tab, cfg); kind == mediaKindVideo {
		return name
	}
	return ""
}

func (a *app) currentMediaKind(cfg config) (mediaSourceKind, string) {
	if cfg.CaptionEnabled && a.foregroundVideo != "" && (!a.track.playing || a.track.title == "") {
		return mediaKindVideo, a.foregroundVideo
	}
	return classifyMediaSource(a.track, a.track.browserTitle, cfg)
}

func mediaKindLabel(kind mediaSourceKind, name string) string {
	switch kind {
	case mediaKindMusic:
		return "音乐 · " + name + "（自动隐藏字幕）"
	case mediaKindVideo:
		return "视频 · " + name + "（强制显示字幕）"
	default:
		return "未知来源（按有无歌词判断）"
	}
}
