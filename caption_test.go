package main

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCaptionMediaLinkage(t *testing.T) {
	cfg := defaultConfig()
	cfg.CaptionEnabled = true
	cfg.CaptionHideWithLyrics = true
	cfg.CaptionHideWhenIdle = false

	withLyrics := lyrics{Lines: []verse{{At: 0, Text: "Hello"}}}
	noLyrics := lyrics{}

	// Case 1: Playing + art + lyrics => hide captions
	a := &app{
		cfg:    cfg,
		track:  track{title: "Song", playing: true, art: nil},
		lyrics: withLyrics,
	}
	if !a.captionSuppressedByLyrics(cfg) {
		t.Fatal("expected playing track with lyrics (no art) to suppress captions")
	}
	if a.shouldShowCaption(cfg) {
		t.Fatal("expected captions hidden when playing with lyrics (no art)")
	}
	if a.forceMediaCoverOnly(cfg) {
		t.Fatal("expected media NOT forced cover-only when lyrics exist")
	}

	// Case 2: Playing + no lyrics + fresh speech => show captions, force media cover-only circle
	a.lyrics = noLyrics
	a.captionSnap.Live = captionSegment{Original: "Hello", UpdatedAt: time.Now()}
	if a.captionSuppressedByLyrics(cfg) {
		t.Fatal("expected playing track without lyrics NOT to suppress captions")
	}
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected captions visible when playing without lyrics and has fresh text")
	}
	if !a.forceMediaCoverOnly(cfg) {
		t.Fatal("expected media forced cover-only circle when playing without lyrics")
	}

	// Case 3: Paused + lyrics + has text => keep showing last recognized sentence persistently
	a.track.playing = false
	a.lyrics = withLyrics
	a.captionSnap.Live.UpdatedAt = time.Now().Add(-time.Minute)
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected paused media with recognized text to keep showing last sentence")
	}

	// Case 4: No media + no text => hidden in standby
	a.track = track{}
	a.lyrics = noLyrics
	a.captionSnap.Live = captionSegment{}
	if a.shouldShowCaption(cfg) {
		t.Fatal("expected standby captions hidden when no text")
	}

	// Case 5: Disable hide-with-lyrics => show captions even when playing with lyrics (when text exists)
	cfg.CaptionHideWithLyrics = false
	a.track = track{title: "Song", playing: true}
	a.lyrics = withLyrics
	a.captionSnap.Live = captionSegment{Original: "Hello", UpdatedAt: time.Now()}
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected captions visible when CaptionHideWithLyrics is false")
	}

	// Case 6: Standby / idle auto-hide defaults
	cfg = defaultConfig()
	cfg.CaptionEnabled = true
	if cfg.CaptionShowNativeOverlay {
		t.Fatal("expected native overlay hidden by default")
	}
	if !cfg.CaptionHideWhenIdle {
		t.Fatal("expected idle auto-hide enabled by default")
	}
	a = &app{cfg: cfg}
	if a.shouldShowCaption(cfg) {
		t.Fatal("expected standby caption hidden when no live text")
	}
	// Fresh speech while playing => visible
	a.track = track{title: "Talk", playing: true}
	a.captionSnap.Live = captionSegment{Original: "Hello", UpdatedAt: time.Now()}
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected fresh live caption visible")
	}
	// Stale speech (>8s) while playing => hidden again
	a.captionSnap.Live.UpdatedAt = time.Now().Add(-captionIdleTimeout - time.Second)
	if a.shouldShowCaption(cfg) {
		t.Fatal("expected stale live caption hidden during active silence")
	}
	// Paused with stale text => stays visible persistently showing last sentence!
	a.track.playing = false
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected paused media to keep showing last recognized sentence even after idle timeout")
	}
	// Manual pause in caption card while playing => stays visible showing last sentence!
	a.track.playing = true
	a.captionSnap.Paused = true
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected manually paused caption card to keep showing last sentence")
	}
	// Expanded card stays visible even when empty
	a.captionSnap.Live = captionSegment{}
	a.captionSnap.Paused = false
	a.captionOpen = true
	if !a.shouldShowCaption(cfg) {
		t.Fatal("expected caption visible while expanded card is open")
	}
}

func TestCaptionSingleLayerDisplay(t *testing.T) {
	seg := captionSegment{
		Original:   "Hello world",
		Translated: "你好世界",
	}

	txt, isTrans := captionDisplayText(seg, config{CaptionTranslateEnabled: true}, true)
	if !isTrans || txt != "你好世界" {
		t.Fatalf("expected translated layer only, got %q (isTrans=%v)", txt, isTrans)
	}
	if strings.Contains(txt, seg.Original) {
		t.Fatalf("must not concatenate original and translated: %q", txt)
	}

	txt, isTrans = captionDisplayText(seg, config{CaptionTranslateEnabled: true}, false)
	if isTrans || txt != "Hello world" {
		t.Fatalf("expected original layer only when toggled, got %q (isTrans=%v)", txt, isTrans)
	}

	txt, isTrans = captionDisplayText(seg, config{}, true)
	if isTrans || txt != "Hello world" {
		t.Fatalf("expected original layer when translation disabled, got %q (isTrans=%v)", txt, isTrans)
	}

	// Missing translation falls back gracefully to original.
	pending := captionSegment{Original: "One moment", Translated: ""}
	txt, isTrans = captionDisplayText(pending, config{CaptionTranslateEnabled: true}, true)
	if isTrans || txt != "One moment" {
		t.Fatalf("expected fallback to original while pending, got %q (isTrans=%v)", txt, isTrans)
	}
}

func TestCaptionDiffSegmentation(t *testing.T) {
	var diff captionDiffTracker
	f, live, changed := diff.feed("Hello everyone")
	if !changed || len(f) != 0 || live != "Hello everyone" {
		t.Fatalf("unexpected initial feed: f=%v live=%q changed=%v", f, live, changed)
	}

	// Same text => no change.
	_, _, changed = diff.feed("Hello everyone")
	if changed {
		t.Fatal("expected unchanged for identical text")
	}

	// Scrolls to second line => first finalized.
	f, live, changed = diff.feed("Hello everyone\nWelcome back")
	if !changed || len(f) != 1 || f[0] != "Hello everyone" || live != "Welcome back" {
		t.Fatalf("unexpected second feed: f=%v live=%q changed=%v", f, live, changed)
	}

	// Scrolls again => only second finalized, first not duplicated.
	f, live, changed = diff.feed("Hello everyone\nWelcome back\nLet us begin")
	if !changed || len(f) != 1 || f[0] != "Welcome back" || live != "Let us begin" {
		t.Fatalf("unexpected third feed: f=%v live=%q changed=%v", f, live, changed)
	}

	// Window drops oldest line => still no duplicate.
	f, live, changed = diff.feed("Welcome back\nLet us begin\nNext topic")
	if !changed || len(f) != 1 || f[0] != "Let us begin" || live != "Next topic" {
		t.Fatalf("unexpected sliding window feed: f=%v live=%q changed=%v", f, live, changed)
	}
}

func TestCaptionTranslateNormalizeAndCache(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com":                       "https://api.deepseek.com/v1",
		"https://api.openai.com/v1/":                     "https://api.openai.com/v1",
		"http://127.0.0.1:11434/v1/chat/completions":     "http://127.0.0.1:11434/v1",
		"https://example.com/proxy/audio/transcriptions": "https://example.com/proxy",
	}
	for in, want := range cases {
		if got := normOpenAIBaseURL(in); got != want {
			t.Fatalf("normOpenAIBaseURL(%q) = %q, want %q", in, got, want)
		}
	}

	if !isMostlySameScript("今天天气真不错啊", "简体中文") {
		t.Fatal("expected Chinese text detected as same script for 简体中文")
	}
	if isMostlySameScript("This is an English subtitle", "简体中文") {
		t.Fatal("expected English text NOT detected as same script for 简体中文")
	}
	if !isMostlySameScript("This is an English subtitle", "English") {
		t.Fatal("expected English text detected as same script for English")
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test-key-123" {
			t.Errorf("unexpected auth header: %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "实时字幕已就绪。"}},
			},
		})
	}))
	defer srv.Close()

	cfg := defaultConfig()
	cfg.CaptionTranslateEnabled = true
	cfg.CaptionTranslateBaseURL = srv.URL
	cfg.CaptionTranslateAPIKey = "sk-test-key-123"
	cfg.CaptionTranslateModel = "test-model"
	cfg.CaptionTargetLang = "简体中文"

	out, _, err := testCaptionTranslate(context.Background(), cfg)
	if err != nil {
		t.Fatalf("testCaptionTranslate failed: %v", err)
	}
	if out != "实时字幕已就绪。" {
		t.Fatalf("unexpected translation: %q", out)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", calls.Load())
	}

	// Verify LRU cache hit avoids second call.
	done := make(chan string, 1)
	tr := newCaptionTranslator(func(_ uint64, translated, state, _ string) {
		if state == "ok" {
			done <- translated
		}
	})
	tr.updateConfig(cfg)
	tr.submit(1, "Hello there", true)
	select {
	case got := <-done:
		if got != "实时字幕已就绪。" {
			t.Fatalf("unexpected result: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for translation")
	}
	if got, ok := tr.lookupCache("Hello there"); !ok || got != "实时字幕已就绪。" {
		t.Fatalf("expected cache hit, got %q ok=%v", got, ok)
	}
	tr.submit(2, "Hello there", true)
	if calls.Load() != 2 {
		t.Fatalf("expected cached submit to skip HTTP (total 2 calls), got %d", calls.Load())
	}
}

func TestCaptionAudioWavAndVAD(t *testing.T) {
	// Generate 48kHz stereo float32 sine wave (0.1s).
	const srcRate = 48000
	const frames = 4800
	raw := make([]byte, frames*2*4)
	for i := 0; i < frames; i++ {
		s := float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/srcRate))
		binary.LittleEndian.PutUint32(raw[i*8:], math.Float32bits(s))
		binary.LittleEndian.PutUint32(raw[i*8+4:], math.Float32bits(s))
	}
	mono := mixDownAndResample(raw, frames, 2, 32, srcRate, true)
	if len(mono) != 1600 {
		t.Fatalf("expected 1600 resampled samples, got %d", len(mono))
	}
	wav := encodeWav16kMono(mono)
	if len(wav) != 44+len(mono)*2 {
		t.Fatalf("unexpected wav length: %d", len(wav))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid WAV header: %q", string(wav[0:12]))
	}
	if gotRate := binary.LittleEndian.Uint32(wav[24:28]); gotRate != 16000 {
		t.Fatalf("expected sample rate 16000, got %d", gotRate)
	}

	// VAD: 0.5s speech + 0.8s silence should produce 1 chunk.
	vad := newVADChunker(700, 6)
	loud := make([]float32, targetSampleRate/2)
	for i := range loud {
		loud[i] = 0.25
	}
	silent := make([]float32, targetSampleRate*4/5)
	if chunks := vad.push(loud); len(chunks) != 0 {
		t.Fatalf("expected no chunk yet during continuous speech, got %d", len(chunks))
	}
	chunks := vad.push(silent)
	if len(chunks) != 1 {
		t.Fatalf("expected 1 chunk after silence threshold, got %d", len(chunks))
	}
}

func TestCaptionLocalZipSafetyAndPaths(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "runtime.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, content string) {
		w, e := zw.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = w.Write([]byte(content))
	}
	add("bin/whisper-server.exe", "server")
	add("bin/ggml.dll", "dll")
	add("../../evil.exe", "nope")
	add("README.txt", "ignore")
	_ = zw.Close()
	_ = f.Close()

	dst := filepath.Join(tmp, "out")
	if err := extractWhisperRuntimeZip(zipPath, dst); err != nil {
		t.Fatalf("extractWhisperRuntimeZip failed: %v", err)
	}
	if !fileExistsNonEmpty(filepath.Join(dst, "whisper-server.exe")) {
		t.Fatal("expected whisper-server.exe extracted")
	}
	if !fileExistsNonEmpty(filepath.Join(dst, "ggml.dll")) {
		t.Fatal("expected ggml.dll extracted")
	}
	if fileExistsNonEmpty(filepath.Join(tmp, "evil.exe")) {
		t.Fatal("unexpected path traversal file written")
	}
	if fileExistsNonEmpty(filepath.Join(dst, "README.txt")) {
		t.Fatal("expected README.txt ignored")
	}
}

func TestCaptionLayoutAndCrowding(t *testing.T) {
	a := &app{track: track{title: "Podcast", playing: true}}
	cfg := defaultConfig()
	cfg.CaptionEnabled = true
	cfg.CaptionMaxWidth = 360
	cfg.KeepFullMediaPill = true // even with KeepFullMediaPill, forceCoverOnly should shrink media to circle

	tgt := a.computeTargetsMultiWithCaption(cfg, 68, 220, false, "", nil, nil, 0, true, 240, false, true)
	if !tgt.mediaCircle {
		t.Fatal("expected mediaCircle=true when forceCoverOnly=true")
	}
	if tgt.media.W != tgt.media.H {
		t.Fatalf("expected circular media pill, got %vx%v", tgt.media.W, tgt.media.H)
	}
	if tgt.caption.W != 240 || tgt.caption.H != 34 {
		t.Fatalf("unexpected caption pill size: %vx%v", tgt.caption.W, tgt.caption.H)
	}
	if tgt.caption.X <= tgt.media.X+tgt.media.W {
		t.Fatalf("expected caption pill to the right of media circle")
	}

	// Expanded caption control card stays within window bounds.
	open := a.computeTargetsMultiWithCaption(cfg, 68, 220, false, "", nil, nil, 0, true, 240, true, true)
	if open.captionMorph != 1 || open.caption.W != captionCardWidth {
		t.Fatalf("expected expanded caption card, got %+v", open.caption)
	}
	if open.caption.X < 0 || open.caption.X+open.caption.W > width || open.caption.Y+open.caption.H > height {
		t.Fatalf("expanded caption card out of window bounds: %+v", open.caption)
	}

	// Bottom-anchored expanded card opens upward.
	cfg.Placement = placements[3]
	bot := a.computeTargetsMultiWithCaption(cfg, 68, 120, false, "", nil, nil, 0, true, 240, true, true)
	if bot.caption.Y+bot.caption.H >= bot.media.Y {
		t.Fatalf("expected bottom-anchored caption card above pill row: card=%+v media=%+v", bot.caption, bot.media)
	}
}

func TestCaptionConfigNormalize(t *testing.T) {
	// Legacy JSON missing all caption fields.
	var cfg config
	if err := json.Unmarshal([]byte(`{"Style":"歌词","PillWidth":68}`), &cfg); err != nil {
		t.Fatal(err)
	}
	normalizeConfig(&cfg)
	if cfg.CaptionEngine != captionEngines[0] {
		t.Fatalf("expected default engine, got %q", cfg.CaptionEngine)
	}
	if cfg.CaptionMaxWidth != 360 || cfg.CaptionSilenceMs != defaultCaptionSilenceMs || cfg.CaptionMaxChunkSec != defaultCaptionChunkSec {
		t.Fatalf("unexpected defaults after normalize: maxW=%v sil=%v chunk=%v", cfg.CaptionMaxWidth, cfg.CaptionSilenceMs, cfg.CaptionMaxChunkSec)
	}
	if !cfg.CaptionPerfV2 || cfg.CaptionSTTLanguage != "" {
		t.Fatalf("expected automatic recognition, got v2=%v lang=%q", cfg.CaptionPerfV2, cfg.CaptionSTTLanguage)
	}
	// Legacy slow defaults (700ms / 6s / 4 threads / empty lang) auto-upgrade once.
	var legacy config
	if err := json.Unmarshal([]byte(`{"CaptionSilenceMs":700,"CaptionMaxChunkSec":6,"CaptionLocalThreads":4,"CaptionSTTLanguage":""}`), &legacy); err != nil {
		t.Fatal(err)
	}
	normalizeConfig(&legacy)
	if legacy.CaptionSilenceMs != defaultCaptionSilenceMs || legacy.CaptionMaxChunkSec != defaultCaptionChunkSec || legacy.CaptionSTTLanguage != "" || legacy.CaptionLocalThreads != defaultWhisperThreads() {
		t.Fatalf("expected legacy slow defaults upgraded, got sil=%v chunk=%v lang=%q thr=%v", legacy.CaptionSilenceMs, legacy.CaptionMaxChunkSec, legacy.CaptionSTTLanguage, legacy.CaptionLocalThreads)
	}
	if cfg.CaptionLocalBackend != captionLocalBackends[0] {
		t.Fatalf("expected default backend CPU, got %q", cfg.CaptionLocalBackend)
	}
	if cfg.CaptionLocalModelID != "small-q5_1" || cfg.CaptionTargetLang != captionTargetLangs[0] {
		t.Fatalf("unexpected model/lang defaults: model=%q lang=%q", cfg.CaptionLocalModelID, cfg.CaptionTargetLang)
	}

	// Clamping out-of-range values.
	cfg.CaptionMaxWidth = 9999
	cfg.CaptionSilenceMs = 5000
	cfg.CaptionMaxChunkSec = 99
	cfg.CaptionLocalThreads = 128
	normalizeConfig(&cfg)
	if cfg.CaptionMaxWidth != 560 || cfg.CaptionSilenceMs != 2000 || cfg.CaptionMaxChunkSec != 10 || cfg.CaptionLocalThreads != 16 {
		t.Fatalf("expected clamped values, got maxW=%v sil=%v chunk=%v thr=%v", cfg.CaptionMaxWidth, cfg.CaptionSilenceMs, cfg.CaptionMaxChunkSec, cfg.CaptionLocalThreads)
	}
}

func TestSelectWhisperRuntimeAssetURL(t *testing.T) {
	releases := []whisperRelease{
		{TagName: "v1.9.6", Assets: nil}, // empty version tag like GitHub /releases/latest
		{
			TagName: "b5907",
			Draft:   true,
			Assets:  []whisperReleaseAsset{{Name: "whisper-bin-x64.zip", BrowserDownloadURL: "https://example.com/draft.zip"}},
		},
		{
			TagName: "b5906",
			Assets: []whisperReleaseAsset{
				{Name: "whisper-bin-win-cuda-12.4.0-x64.zip", BrowserDownloadURL: "https://example.com/cuda12.zip"},
				{Name: "whisper-bin-ubuntu-x64.tar.gz", BrowserDownloadURL: "https://example.com/linux.tar.gz"},
				{Name: "whisper-bin-x64.zip", BrowserDownloadURL: "https://example.com/cpu.zip"},
			},
		},
	}
	got, err := selectWhisperRuntimeAssetURL(releases, captionLocalBackends[0])
	if err != nil {
		t.Fatalf("selectWhisperRuntimeAssetURL CPU failed: %v", err)
	}
	if got != "https://example.com/cpu.zip" {
		t.Fatalf("expected cpu zip url, got %q", got)
	}

	gotCUDA, err := selectWhisperRuntimeAssetURL(releases, captionLocalBackends[1])
	if err != nil {
		t.Fatalf("selectWhisperRuntimeAssetURL CUDA failed: %v", err)
	}
	if gotCUDA != "https://example.com/cuda12.zip" {
		t.Fatalf("expected cuda12 zip url, got %q", gotCUDA)
	}

	if _, err := selectWhisperRuntimeAssetURL([]whisperRelease{{TagName: "v1.9.6"}}, captionLocalBackends[0]); err == nil {
		t.Fatal("expected error when no release contains windows x64 zip")
	}
}

func TestCaptionSourceClassification(t *testing.T) {
	cfg := defaultConfig()

	// Music players / sites => mediaKindMusic
	for _, tc := range []struct {
		t       track
		browser string
	}{
		{track{player: "QQMusic.exe", title: "Track Without Lyrics"}, ""},
		{track{player: "cloudmusic.exe", title: "Pure Music"}, ""},
		{track{player: "Chrome", title: "Song"}, "Song - YouTube Music - Google Chrome"},
		{track{player: "MSEdge", title: "Track"}, "Open Spotify - open.spotify.com"},
		{track{player: "SodaMusic.exe", title: "Demo"}, ""},
	} {
		kind, _ := classifyMediaSource(tc.t, tc.browser, cfg)
		if kind != mediaKindMusic {
			t.Fatalf("expected music for %+v (browser=%q), got %v", tc.t, tc.browser, kind)
		}
	}

	// Video players / sites => mediaKindVideo
	for _, tc := range []struct {
		t       track
		browser string
	}{
		{track{player: "Chrome", title: "发现更多精彩视频 - 抖音搜索"}, ""},
		{track{player: "Chrome", title: "0/1背包"}, "0/1背包_哔哩哔哩_bilibili - Google Chrome"},
		{track{player: "bilibili.exe", title: "Tutorial"}, ""},
		{track{player: "PotPlayerMini64.exe", title: "movie.mkv"}, ""},
		{track{player: "MSEdge", title: "Lecture"}, "MIT Lecture - YouTube - Microsoft Edge"},
	} {
		kind, _ := classifyMediaSource(tc.t, tc.browser, cfg)
		if kind != mediaKindVideo {
			t.Fatalf("expected video for %+v (browser=%q), got %v", tc.t, tc.browser, kind)
		}
	}

	// Custom user override wins over built-in rules.
	cfg.CaptionForceMusicApps = "mylectureapp"
	cfg.CaptionForceVideoApps = "qqmusic"
	if k, _ := classifyMediaSource(track{player: "mylectureapp.exe"}, "", cfg); k != mediaKindMusic {
		t.Fatalf("expected custom music override, got %v", k)
	}
	if k, _ := classifyMediaSource(track{player: "QQMusic.exe"}, "", cfg); k != mediaKindVideo {
		t.Fatalf("expected custom video override, got %v", k)
	}
}

func loudCaptionAudio(ms int) []float32 {
	samples := make([]float32, ms*targetSampleRate/1000)
	for i := range samples {
		samples[i] = 0.25
	}
	return samples
}

func TestCaptionPreviewCadence(t *testing.T) {
	v := newVADChunker(320, 3)
	v.previews = true
	var stamps []int
	for ms := 20; ms <= 6000; ms += 20 {
		for _, c := range v.push(loudCaptionAudio(20)) {
			stamps = append(stamps, ms)
			if c.final != (ms == 3000 || ms == 5760) {
				t.Fatalf("unexpected final=%v at %d", c.final, ms)
			}
		}
	}
	if !slices.Equal(stamps, []int{800, 1400, 2000, 2600, 3000, 3560, 4160, 4760, 5360, 5760}) {
		t.Fatalf("unexpected preview timing %v", stamps)
	}
}

func TestCaptionAPIBoundedRequests(t *testing.T) {
	v := newVADChunker(320, 3)
	if len(v.push(loudCaptionAudio(1180))) != 0 {
		t.Fatal("API sent premature audio")
	}
	for _, ms := range []int{20, 2760, 2760} {
		if chunks := v.push(loudCaptionAudio(ms)); len(chunks) != 1 || !chunks[0].final {
			t.Fatal("API should send a single final segment")
		}
	}
	if c := v.flush(); len(c) != 0 {
		t.Fatal("overlap must not be transcribed by itself")
	}
}

func TestCaptionSilenceAndPacketLoss(t *testing.T) {
	v := newVADChunker(320, 3)
	v.previews = true
	for i := 0; i < 2; i++ {
		if c := v.push(loudCaptionAudio(840)); len(c) != 1 || c[0].final {
			t.Fatal("missing preview")
		}
		var chunks []captionAudio
		if i == 0 {
			chunks = v.flush()
		} else {
			chunks = v.push(make([]float32, 320*16))
		}
		if len(chunks) != 1 || !chunks[0].final || len(v.flush()) != 0 {
			t.Fatal("must finalize once on silence or an idle endpoint")
		}
	}
}

func TestCaptionWhisperLowLatencyArgs(t *testing.T) {
	args := buildWhisperServerArgs("model.bin", 18765, 8, "zh", 3.0)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-nf", "-bo 1", "-mc 0", "-nt", "-sns", "-ac 256", "-t 8", "-l zh", "--port 18765"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected flag %q in args: %s", want, joined)
		}
	}
	if got := whisperAudioCtxForChunk(6.0); got != 384 {
		t.Fatalf("expected audio-ctx 384 for 6s chunk, got %d", got)
	}
}

func TestDouyinTaskbarMediaAlwaysVisible(t *testing.T) {
	a := &app{
		track:   track{player: "Chrome", title: "发现更多精彩视频 - 抖音搜索", playing: true},
		taskbar: taskbarSlot{X: 115, Y: 1000, Width: 496, Height: 48, Top: false},
	}
	cfg := defaultConfig()
	cfg.Placement = placements[5]
	cfg.KeepFullMediaPill = true
	cfg.CaptionEnabled = true
	sources := []*harness{
		{Source: sourceAntigravity, Stage: "idle"},
		{Source: sourceCodex, Stage: "idle"},
	}
	tgt := a.computeTargetsMultiWithCaption(cfg, 68, 220, false, "", sources, []float32{76, 76}, 0, true, 360, false, true)
	if tgt.media.W < 34 || tgt.media.H < 34 {
		t.Fatalf("expected visible media island circle on Douyin taskbar mode, got %+v", tgt.media)
	}
	if tgt.caption.W < captionPillMinW {
		t.Fatalf("expected visible caption pill on Douyin taskbar mode, got %+v", tgt.caption)
	}
}

func TestCaptionMediaWithoutSessionAcrossSettings(t *testing.T) {
	cfg := defaultConfig()
	cfg.CaptionEnabled = true
	cfg.Persistent = false
	cfg.Placement = placements[5]
	a := &app{cfg: cfg, foregroundVideo: "抖音", taskbar: taskbarSlot{Width: 285, Height: 48}}
	for _, d := range []*draft{nil, {cfg: cfg}, nil} {
		a.draft = d
		if !a.showMedia() || a.mediaLabel() != "抖音" || a.shouldShowCaption(cfg) {
			t.Fatal("missing foreground media or spurious subtitle before speech")
		}
		tgt := a.computeTargetsMultiFull(cfg, 68, 120, false, "", nil, nil, 0)
		if tgt.media.W == 0 || tgt.media.H == 0 {
			t.Fatal("no media hit area without SMTC")
		}
	}
	a.actions = make(chan command, 1)
	a.action(toggle)
	if len(a.actions) != 0 {
		t.Fatal("must not control a different player via fallback")
	}
	a.foregroundVideo = ""
	a.captionSnap.Live = captionSegment{Original: "字幕", UpdatedAt: time.Now()}
	if !a.showMedia() || !a.forceMediaCoverOnly(cfg) {
		t.Fatal("speech should bridge a missing session")
	}
	a.captionSnap.Live.UpdatedAt = time.Now().Add(-2 * captionIdleTimeout)
	if a.showMedia() || a.shouldShowCaption(cfg) {
		t.Fatal("no session must not be treated as a permanent pause")
	}
	a.cfg.CaptionEnabled = false
	a.foregroundVideo = "抖音"
	if a.showMedia() {
		t.Fatal("disabled caption fallback should respect persistent setting")
	}
}

func TestCaptionLateMetadata(t *testing.T) {
	var display mediaDisplay
	playing := track{player: "douyin.exe", playing: true}
	now := time.Now()
	got, live := display.observe(playing, now)
	if !live || !got.playing || !(&app{track: got}).showMedia() {
		t.Fatal("discarded active session missing its title")
	}
	titled := playing
	titled.title = "QQ音乐使用技巧"
	if k, _ := classifyMediaSource(titled, "", defaultConfig()); k != mediaKindVideo {
		t.Fatal("a mention of a music app should not suppress a Douyin video")
	}
	display.observe(titled, now)
	if held, live := display.observe(playing, now.Add(time.Second)); live || held.title != titled.title {
		t.Fatal("expected brief metadata gap to retain display only")
	}
	if got, live := display.observe(playing, now.Add(3*time.Second)); !live || got.title != "" || !got.playing {
		t.Fatal("did not return to titleless session")
	}
	withArtist := titled
	withArtist.artist = "author"
	if captionTrackChanged(track{}, titled) || captionTrackChanged(titled, track{}) || captionTrackChanged(playing, titled) || captionTrackChanged(titled, withArtist) {
		t.Fatal("metadata arriving or disappearing should not erase speech")
	}
	if !captionTrackChanged(titled, track{player: playing.player, title: "next"}) {
		t.Fatal("real video switch must reset speech")
	}
}

func TestCaptionStreamLifecycle(t *testing.T) {
	m := newCaptionManager(nil)
	defer m.stop()
	s := &captionStream{manager: m}
	m.stream = s
	s.emit(0, "大家", false)
	s.emit(0, "大家好", false)
	if snap := m.snapshot(); snap.Live.Original != "大家好" || len(snap.History) != 0 {
		t.Fatal("previews must replace the live text only")
	}
	s.emit(0, "大家好", true)
	s.emit(0, "大家好", true)
	if snap := m.snapshot(); !snap.Live.Final || len(snap.History) != 1 {
		t.Fatal("duplicate final")
	}
	ctx, cancel, _ := s.requestContext(context.Background(), 0)
	defer cancel()
	m.clearLive()
	if ctx.Err() == nil {
		t.Fatal("previous request still active")
	}
	s.emit(0, "late", true)
	if snap := m.snapshot(); snap.Live.Original != "" || len(snap.History) != 1 {
		t.Fatal("late result restored old video")
	}
	m.setPaused(true)
	pausedEpoch := s.epoch.Load()
	m.setPaused(false)
	s.emit(pausedEpoch, "paused", true)
	if m.snapshot().Live.Original != "" {
		t.Fatal("late paused audio appeared after resume")
	}
	s.emit(s.epoch.Load(), "next", false)
	if m.snapshot().Live.Original != "next" {
		t.Fatal("new audio was lost")
	}
	m.clearHistory()
	m.stop()
	s.status("运行中")
	s.emit(s.epoch.Load(), "stopped", true)
	if snap := m.snapshot(); snap.Live.Original != "" || len(snap.History) != 0 || snap.EngineStatus == "运行中" {
		t.Fatal("stopped stream changed state")
	}
}

func TestCaptionQueueBackpressure(t *testing.T) {
	q := make(captionQueue, 1)
	for n := 1; n <= 5; n++ {
		q.offer(captionJob{captionAudio: captionAudio{samples: make([]float32, n)}})
	}
	if n := len((<-q).samples); n != 5 {
		t.Fatal("queued an obsolete preview")
	}
	q.offer(captionJob{captionAudio: captionAudio{final: true}})
	q.offer(captionJob{})
	if !(<-q).final {
		t.Fatal("a preview displaced a final")
	}
	q.offer(captionJob{captionAudio: captionAudio{final: true}})
	q.offer(captionJob{epoch: 1})
	if (<-q).epoch != 1 {
		t.Fatal("old video blocked a new preview")
	}
}

func TestCaptionTimingUpgrade(t *testing.T) {
	for _, pair := range [][2]float64{{700, 6}, {480, 3}, {600, 6}} {
		cfg := defaultConfig()
		cfg.CaptionPerfV3 = false
		cfg.CaptionSTTLanguage = ""
		cfg.CaptionSilenceMs, cfg.CaptionMaxChunkSec = pair[0], pair[1]
		normalizeConfig(&cfg)
		if pair[0] != 600 {
			pair = [2]float64{320, 2.4}
		}
		if !cfg.CaptionPerfV3 || cfg.CaptionSilenceMs != pair[0] || cfg.CaptionMaxChunkSec != pair[1] || cfg.CaptionSTTLanguage != "" {
			t.Fatal("unexpected timing or language migration")
		}
		cfg.CaptionSilenceMs, cfg.CaptionMaxChunkSec = 700, 6
		normalizeConfig(&cfg)
		if cfg.CaptionSilenceMs != 700 || cfg.CaptionMaxChunkSec != 6 {
			t.Fatal("migration overwrote user settings a second time")
		}
	}
}

func TestCaptionServiceIgnoresUnrelatedSettings(t *testing.T) {
	cfg := defaultConfig()
	cfg.CaptionEnabled = true
	cfg.CaptionEngine = captionEngines[1]
	edit := cfg
	edit.CaptionSTTModel = "other"
	edit.CaptionShowNativeOverlay = true
	edit.CaptionTranslateEnabled = true
	if captionServiceChanged(cfg, edit) {
		t.Fatal("unrelated settings restarted the local model")
	}
	edit.CaptionMaxChunkSec++
	if !captionServiceChanged(cfg, edit) {
		t.Fatal("timing changes must reset capture")
	}
}

func TestCaptionLocalTranslationLifecycle(t *testing.T) {
	cfg := defaultConfig()
	cfg.CaptionEnabled = true
	cfg.CaptionEngine = captionEngines[1]
	cfg.CaptionTranslateEnabled = true
	m := newCaptionManager(nil)
	defer m.stop()
	m.engine = cfg.CaptionEngine
	m.updateCaptionConfig(cfg)
	s := &captionStream{manager: m}
	m.stream = s
	s.emit(0, "大家", false)
	if m.snapshot().Live.TransState != "" {
		t.Fatal("local preview should not trigger an HTTP translation")
	}
	s.emit(0, "大家好", true)
	snap := m.snapshot()
	if snap.Live.TransState != "skipped" || snap.Live.Translated != "大家好" {
		t.Fatal("same-language final should be available immediately")
	}
	cfg.CaptionTranslateEnabled = false
	m.updateCaptionConfig(cfg)
	m.onTranslateResult(snap.Live.ID, "late", "ok", "")
	snap = m.snapshot()
	if snap.Live.Translated != "" || snap.History[0].Translated != "" {
		t.Fatal("old translation survived configuration change")
	}
}

func TestCaptionScriptSelection(t *testing.T) {
	cfg := defaultConfig()
	if cfg.CaptionSTTLanguage != "" || cfg.CaptionChineseScript != captionSimplified {
		t.Fatal("expected multilingual recognition and simplified Chinese")
	}
	for _, tc := range []struct{ lang, in, want string }{
		{"chinese", "今天我們來測試實時字幕。", "今天我们来测试实时字幕。"},
		{"zh", "簡體中文 API v2 🚀", "简体中文 API v2 🚀"},
		{"", "Hello！歡迎使用 Windows 11", "Hello！欢迎使用 Windows 11"},
		{"english", "Welcome to Windows 11!", "Welcome to Windows 11!"},
		{"english", "Hello, 歡迎使用 WinIslandPlus", "Hello, 欢迎使用 WinIslandPlus"},
		{"japanese", "図書館", "図書館"},
		{"", "図書館です", "図書館です"},
		{"ko", "한국어 字幕", "한국어 字幕"},
	} {
		seg := captionSegment{Original: tc.in}
		seg.prepareScripts(tc.lang)
		if got, _ := captionDisplayText(seg, cfg, false); got != tc.want {
			t.Errorf("%q => %q, want %q", tc.in, got, tc.want)
		}
		if seg.originalText(captionUnchanged) != tc.in {
			t.Fatal("raw transcript changed")
		}
	}
	if got := mapChineseScript("测试字幕", captionTraditional); got != "測試字幕" {
		t.Errorf("traditional conversion: %q", got)
	}
	cfg.CaptionSTTLanguage = " AUTO "
	normalizeConfig(&cfg)
	if cfg.CaptionSTTLanguage != "" {
		t.Fatal("auto must omit API language")
	}
	cfg.CaptionSTTLanguage = "en"
	normalizeConfig(&cfg)
	if cfg.CaptionSTTLanguage != "en" {
		t.Fatal("explicit language lost")
	}
}

func TestCaptionQuickSwitch(t *testing.T) {
	prev := root
	root = t.TempDir()
	defer func() { root = prev }()
	cfg := defaultConfig()
	cfg.CaptionEnabled = true
	cfg.CaptionEngine = captionEngines[1]
	m := newCaptionManager(nil)
	defer m.stop()
	m.engine = cfg.CaptionEngine
	m.updateCaptionConfig(cfg)
	stream := &captionStream{manager: m}
	m.stream = stream
	a := &app{cfg: cfg, captions: m, draft: &draft{cfg: cfg}, captionOpen: true}
	stream.emitLanguage(0, "我們來測試", true, "chinese")
	if got := m.formatCopyText(cfg, false); got != "我们来测试" {
		t.Fatalf("copy = %q", got)
	}
	ctx, finish, lang := stream.requestContext(context.Background(), 0)
	defer finish()
	if lang != "" {
		t.Fatal("expected automatic recognition")
	}
	a.handleCaptionAction("script:原样")
	if ctx.Err() != nil || m.formatCopyText(a.cfg, false) != "我們來測試" || a.draft.cfg.CaptionChineseScript != captionUnchanged {
		t.Fatal("script selection interrupted recognition or lost original")
	}
	a.handleCaptionAction("script:繁体")
	a.handleCaptionAction("lang:en")
	if ctx.Err() == nil || !a.captionOpen || m.stream != stream || a.draft.cfg.CaptionSTTLanguage != "en" || captionServiceChanged(cfg, a.cfg) {
		t.Fatal("switch should cancel old request and keep model loaded")
	}
	stream.emit(0, "late", true)
	if len(m.snapshot().History) != 1 {
		t.Fatal("stale request committed")
	}
	_, finish, lang = stream.requestContext(context.Background(), stream.epoch.Load())
	defer finish()
	if lang != "en" {
		t.Fatalf("request language = %q", lang)
	}
	stream.emitLanguage(stream.epoch.Load(), "English is still available.", true, lang)
	a.handleCaptionAction("lang:")
	a.handleCaptionAction("script:简体")
	saved, err := load()
	if err != nil || saved.CaptionSTTLanguage != "" || saved.CaptionChineseScript != captionSimplified {
		t.Fatal("selection did not persist")
	}
	snap := m.snapshot()
	if got, _ := captionDisplayText(snap.History[0], saved, false); got != "我们来测试" || m.formatCopyText(saved, false) != "English is still available." {
		t.Fatal("history or copy did not follow the display")
	}
}

func TestCaptionLanguageRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1024); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path == "/inference" {
			if r.FormValue("language") != "auto" || r.FormValue("response_format") != "verbose_json" {
				t.Error("Whisper needs auto and detected language metadata")
			}
		} else if _, ok := r.MultipartForm.Value["language"]; ok {
			t.Error("auto API request should omit language")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "測試", "language": "chinese"})
	}))
	defer srv.Close()
	result, err := postWhisperInference(context.Background(), srv.Client(), srv.URL+"/inference", []byte("audio"), "auto")
	if err != nil || result.Language != "chinese" || result.Text != "測試" {
		t.Fatalf("Whisper response %+v %v", result, err)
	}
	if _, err = postOpenAISTT(context.Background(), srv.Client(), srv.URL+"/transcriptions", "", "test", "", []byte("audio")); err != nil {
		t.Fatal(err)
	}
}

func TestCaptionChineseTranslationTarget(t *testing.T) {
	cfg := defaultConfig()
	cfg.CaptionTranslateEnabled = true
	tr := newCaptionTranslator(func(_ uint64, text, state, _ string) {
		if text != "我们来测试" || state != "skipped" {
			t.Errorf("expected simplified local conversion, got %q (%s)", text, state)
		}
	})
	tr.updateConfig(cfg)
	tr.submit(1, "我們來測試", true)
	if got := translatedCaptionScript("测试", "繁体中文"); got != "測試" {
		t.Errorf("traditional target changed to %q", got)
	}
}
