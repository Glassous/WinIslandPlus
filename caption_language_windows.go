package main

import (
	"strings"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"
)

var captionLanguages = []struct{ label, code string }{
	{"自动", ""}, {"中文", "zh"}, {"英语", "en"}, {"日语", "ja"}, {"韩语", "ko"},
}

const (
	captionSimplified  = "简体"
	captionTraditional = "繁体"
	captionUnchanged   = "原样"
)

var captionScripts = []string{captionSimplified, captionTraditional, captionUnchanged}

func captionLanguageCode(value string) string {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "auto") {
		return ""
	}
	return value
}

var lcMapStringEx = kernel32.NewProc("LCMapStringEx")

// Use Windows NLS locally. A failed conversion must never lose a subtitle.
func mapChineseScript(text, script string) string {
	const (
		lcmapSimplified  = 0x02000000
		lcmapTraditional = 0x04000000
	)
	var flags uintptr
	switch script {
	case captionSimplified:
		flags = lcmapSimplified
	case captionTraditional:
		flags = lcmapTraditional
	default:
		return text
	}
	src, err := windows.UTF16FromString(text)
	if err != nil || len(src) <= 1 {
		return text
	}
	locale, _ := windows.UTF16PtrFromString("zh-CN")
	dst := make([]uint16, len(src))
	n, _, _ := lcMapStringEx.Call(uintptr(unsafe.Pointer(locale)), flags,
		uintptr(unsafe.Pointer(&src[0])), uintptr(len(src)-1),
		uintptr(unsafe.Pointer(&dst[0])), uintptr(len(dst)), 0, 0, 0)
	if n == 0 {
		return text
	}
	return windows.UTF16ToString(dst[:n])
}

// Keep the raw transcript and compute variants once per revision, never
// in the render loop. Native captions and some APIs omit the language.
func (seg *captionSegment) prepareScripts(language string) {
	switch strings.ToLower(strings.TrimSpace(language)) {
	// An English-dominant mixed sentence can still contain Chinese.
	// Protect Japanese and Korean even when only Han characters appear.
	case "ja", "japanese", "ja-jp", "ko", "korean", "ko-kr":
		return
	}
	hasHan := false
	for _, r := range seg.Original {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return
		}
		if unicode.Is(unicode.Han, r) {
			hasHan = true
		}
	}
	if !hasHan {
		return
	}
	seg.simplified = mapChineseScript(seg.Original, captionSimplified)
	seg.traditional = mapChineseScript(seg.Original, captionTraditional)
}

func (seg captionSegment) originalText(script string) string {
	if script == captionUnchanged || seg.simplified == "" {
		return seg.Original
	}
	if script == captionTraditional {
		return seg.traditional
	}
	return seg.simplified
}
