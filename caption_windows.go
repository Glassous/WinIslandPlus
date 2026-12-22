package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	captionHistoryLimit = 30
	captionIdleTimeout  = 8 * time.Second
)

type captionSegment struct {
	ID                      uint64
	Original                string
	simplified, traditional string
	Translated              string
	Final                   bool
	UpdatedAt               time.Time
	TransState              string // "" | "pending" | "ok" | "error" | "skipped"
}

type captionSnapshot struct {
	Running        bool
	Paused         bool
	Engine         string
	EngineStatus   string
	Live           captionSegment
	History        []captionSegment
	LastError      string
	TranslateError string
}

type captionProvider interface {
	Start(ctx context.Context, cfg config, stream *captionStream) error
}

// A service restart replaces the stream. Within it, an epoch ends on
// pause, clear or track switch, invalidating captured and in-flight audio.
type captionStream struct {
	manager       *captionManager
	epoch         atomic.Uint64
	paused        atomic.Bool
	cancelRequest context.CancelFunc // guarded by manager.mu
}

func (s *captionStream) invalidateLocked() {
	s.epoch.Add(1)
	if s.cancelRequest != nil {
		s.cancelRequest()
		s.cancelRequest = nil
	}
}

// Interrupt a slow HTTP call on skip or pause so it cannot block the
// first request for the new video. The worker runs one request at a time.
func (s *captionStream) requestContext(ctx context.Context, epoch uint64) (context.Context, context.CancelFunc, string) {
	m := s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stream != s || m.paused || s.epoch.Load() != epoch {
		return nil, nil, ""
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancelRequest = cancel
	return ctx, cancel, m.cfg.CaptionSTTLanguage
}

// captionDisplayText strictly enforces single-layer display: either translation OR original.
func captionDisplayText(seg captionSegment, cfg config, showTrans bool) (text string, isTrans bool) {
	if cfg.CaptionTranslateEnabled && showTrans && strings.TrimSpace(seg.Translated) != "" {
		return seg.Translated, true
	}
	return seg.originalText(cfg.CaptionChineseScript), false
}

func captionServiceChanged(a, b config) bool {
	if a.CaptionEnabled != b.CaptionEnabled || a.CaptionEngine != b.CaptionEngine {
		return true
	}
	if !b.CaptionEnabled {
		return false
	}
	if b.CaptionEngine == captionEngines[0] {
		return a.CaptionAutoLaunchWin != b.CaptionAutoLaunchWin || a.CaptionShowNativeOverlay != b.CaptionShowNativeOverlay
	}
	if a.CaptionSilenceMs != b.CaptionSilenceMs || a.CaptionMaxChunkSec != b.CaptionMaxChunkSec {
		return true
	}
	if b.CaptionEngine == captionEngines[1] {
		return a.CaptionLocalBackend != b.CaptionLocalBackend || a.CaptionLocalModelID != b.CaptionLocalModelID ||
			a.CaptionLocalBinaryPath != b.CaptionLocalBinaryPath || a.CaptionLocalModelPath != b.CaptionLocalModelPath ||
			a.CaptionLocalThreads != b.CaptionLocalThreads
	}
	return a.CaptionSTTBaseURL != b.CaptionSTTBaseURL || a.CaptionSTTAPIKey != b.CaptionSTTAPIKey || a.CaptionSTTModel != b.CaptionSTTModel
}

// 音乐类软件/网站（QQ音乐、网易云等）强制隐藏字幕；视频类（抖音、B站等）强制允许字幕；未知来源按有无歌词判断。
func (a *app) captionSuppressedByLyrics(cfg config) bool {
	kind, _ := a.currentMediaKind(cfg)
	if kind == mediaKindMusic {
		return true
	}
	if kind == mediaKindVideo {
		return false
	}
	return cfg.CaptionHideWithLyrics && a.isPlaying() && len(a.lyrics.Lines) > 0
}

func (a *app) shouldShowCaption(cfg config) bool {
	if !cfg.CaptionEnabled {
		return false
	}
	if !a.captionOpen && strings.TrimSpace(a.captionSnap.Live.Original) == "" {
		return false
	}
	if a.captionSuppressedByLyrics(cfg) {
		return false
	}
	if a.captionOpen {
		return true
	}
	live := a.captionSnap.Live
	// 暂停播放或手动暂停字幕时：常驻显示上一句（最后识别到的一句）。
	if (!a.track.playing && a.track.title != "") || a.captionSnap.Paused {
		return true
	}
	if cfg.CaptionHideWhenIdle && !live.UpdatedAt.IsZero() && time.Since(live.UpdatedAt) > captionIdleTimeout {
		return false
	}
	return true
}

// 视频类或无歌词媒体且字幕显示时，保留媒体岛并强制收缩为圆形（有封面显示专辑图，无封面显示频谱占位）。
func (a *app) forceMediaCoverOnly(cfg config) bool {
	if !a.shouldShowCaption(cfg) {
		return false
	}
	kind, _ := a.currentMediaKind(cfg)
	return kind == mediaKindVideo || len(a.lyrics.Lines) == 0
}

func captionTrackChanged(old, next track) bool {
	if old.player != "" && next.player != "" && old.player != next.player {
		return true
	}
	return old.title != "" && next.title != "" && old.title != next.title
}

func cleanCaptionText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\n", " ")
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

// splitCaptionLines splits scrolling multi-line live captions into finalized older lines and the current live line.
func splitCaptionLines(raw string) (finals []string, live string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	parts := strings.Split(raw, "\n")
	var lines []string
	for _, p := range parts {
		c := cleanCaptionText(p)
		if c != "" {
			lines = append(lines, c)
		}
	}
	if len(lines) == 0 {
		return nil, ""
	}
	if len(lines) == 1 {
		return nil, lines[0]
	}
	return lines[:len(lines)-1], lines[len(lines)-1]
}

// segmentDiff tracks incremental changes from a scrolling multi-line transcript (like Win11 LiveCaptions).
type captionDiffTracker struct {
	seenFinals []string
	lastLive   string
}

func (t *captionDiffTracker) reset() {
	t.seenFinals = nil
	t.lastLive = ""
}

func (t *captionDiffTracker) feed(raw string) (newFinals []string, live string, changed bool) {
	finals, curLive := splitCaptionLines(raw)
	if len(finals) > 0 {
		// Find the longest suffix of seenFinals that matches a prefix of finals.
		overlap := 0
		maxOv := min(len(t.seenFinals), len(finals))
		for k := maxOv; k >= 1; k-- {
			match := true
			for i := 0; i < k; i++ {
				if t.seenFinals[len(t.seenFinals)-k+i] != finals[i] {
					match = false
					break
				}
			}
			if match {
				overlap = k
				break
			}
		}
		if overlap < len(finals) {
			newFinals = append(newFinals, finals[overlap:]...)
			changed = true
		}
		// Keep a bounded window of seen finalized lines.
		t.seenFinals = append([]string(nil), finals...)
		if len(t.seenFinals) > 20 {
			t.seenFinals = t.seenFinals[len(t.seenFinals)-20:]
		}
	}
	if curLive != t.lastLive {
		t.lastLive = curLive
		changed = true
	}
	return newFinals, curLive, changed
}

type captionManager struct {
	mu           sync.Mutex
	app          *app
	cancel       context.CancelFunc
	running      bool
	paused       bool
	cfg          config
	engine       string
	statusText   string
	lastErr      string
	transErr     string
	nextID       uint64
	live         captionSegment
	history      []captionSegment
	translator   *captionTranslator
	localAssets  *localAssetManager
	idleTimer    *time.Timer
	stream       *captionStream
	updateQueued bool
}

func newCaptionManager(a *app) *captionManager {
	m := &captionManager{
		app:         a,
		statusText:  "未启用",
		localAssets: newLocalAssetManager(),
	}
	m.translator = newCaptionTranslator(m.onTranslateResult)
	return m
}

func (m *captionManager) snapshotLocked() captionSnapshot {
	hist := make([]captionSegment, len(m.history))
	copy(hist, m.history)
	return captionSnapshot{
		Running:        m.running,
		Paused:         m.paused,
		Engine:         m.engine,
		EngineStatus:   m.statusText,
		Live:           m.live,
		History:        hist,
		LastError:      m.lastErr,
		TranslateError: m.transErr,
	}
}

func (m *captionManager) snapshot() captionSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *captionManager) notifyLocked() {
	a := m.app
	if a == nil || a.win == nil || m.updateQueued {
		return
	}
	m.updateQueued = true
	// Window.Update posts asynchronously and requests a frame. Read the
	// latest state on that frame so an older callback cannot undo a newer one.
	a.win.Update(func() {
		m.mu.Lock()
		m.updateQueued = false
		a.captionSnap = m.snapshotLocked()
		m.mu.Unlock()
		a.visibility()
		if a.settings != nil && a.draft != nil && a.draft.page == "captions" {
			a.settings.Invalidate()
		}
	})
}

func (m *captionManager) armIdleTimerLocked() {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
	}
	m.idleTimer = time.AfterFunc(captionIdleTimeout+120*time.Millisecond, func() {
		m.mu.Lock()
		m.notifyLocked()
		m.mu.Unlock()
	})
}

func (m *captionManager) start(cfg config) {
	m.stop()
	normalizeConfig(&cfg)

	m.mu.Lock()
	m.cfg = cfg
	m.engine = cfg.CaptionEngine
	m.live = captionSegment{}
	m.paused = false
	m.transErr = ""
	m.lastErr = ""
	if !cfg.CaptionEnabled {
		m.running = false
		m.statusText = "未启用"
		m.translator.updateConfig(cfg)
		m.notifyLocked()
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.running = true
	m.statusText = "正在启动…"
	m.translator.updateConfig(cfg)
	provider := m.buildProviderLocked(cfg)
	stream := &captionStream{manager: m}
	m.stream = stream
	m.notifyLocked()
	m.mu.Unlock()

	go func() {
		err := provider.Start(ctx, cfg, stream)
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() != nil || m.stream != stream {
			return
		}
		m.running = false
		if err != nil {
			m.lastErr = sanitizeSummary(err.Error(), 160)
			m.statusText = "已停止（出错）"
		} else if m.statusText == "正在启动…" {
			m.statusText = "已停止"
		}
		m.notifyLocked()
	}()
}

func (m *captionManager) stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	if m.stream != nil {
		m.stream.invalidateLocked()
	}
	m.stream = nil
	wasRunning := m.running
	m.running = false
	m.translator.cancelPending()
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	if wasRunning {
		m.statusText = "已停止"
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *captionManager) buildProviderLocked(cfg config) captionProvider {
	switch cfg.CaptionEngine {
	case captionEngines[1]:
		return &localWhisperProvider{assets: m.localAssets}
	case captionEngines[2]:
		return &apiSTTProvider{}
	default:
		return &uiaLiveCaptionsProvider{}
	}
}

func (m *captionManager) updateCaptionConfig(cfg config) {
	m.mu.Lock()
	if m.stream != nil && m.engine != captionEngines[0] && cfg.CaptionSTTLanguage != m.cfg.CaptionSTTLanguage {
		// Discard old-language audio and requests without unloading Whisper.
		m.stream.invalidateLocked()
	}
	wasEnabled := m.cfg.CaptionTranslateEnabled
	m.cfg = cfg
	changed := m.translator.updateConfig(cfg)
	if changed || (wasEnabled && !cfg.CaptionTranslateEnabled) {
		m.transErr = ""
		// Invalidate outstanding IDs when the target/model changes.
		for i := range m.history {
			m.nextID++
			m.history[i].ID = m.nextID
			m.history[i].Translated, m.history[i].TransState = "", ""
		}
		if m.live.Final && len(m.history) > 0 {
			m.live = m.history[len(m.history)-1]
		} else if m.live.Original != "" {
			m.nextID++
			m.live.ID = m.nextID
			m.live.Translated, m.live.TransState = "", ""
		}
	}
	// If translation was just enabled and current live text lacks translation, queue it immediately.
	live := m.live
	needQueue := (changed || !wasEnabled) && cfg.CaptionEnabled && cfg.CaptionTranslateEnabled && live.Original != "" && live.Translated == ""
	if needQueue {
		m.live.TransState = "pending"
		live = m.live
	}
	m.notifyLocked()
	m.mu.Unlock()
	if needQueue {
		m.translator.submit(live.ID, live.Original, true)
	}
}

func (m *captionManager) setPaused(paused bool) {
	m.mu.Lock()
	m.paused = paused
	if m.stream != nil {
		m.stream.paused.Store(paused)
		m.stream.invalidateLocked()
	}
	if paused {
		m.translator.cancelPending()
		m.statusText = "已暂停"
	} else if m.running {
		m.statusText = "运行中"
	}
	m.notifyLocked()
	m.mu.Unlock()
}

func (m *captionManager) clearLive() {
	m.mu.Lock()
	if m.stream != nil {
		m.stream.invalidateLocked()
	}
	if m.live.Original == "" {
		m.mu.Unlock()
		return
	}
	m.live = captionSegment{}
	m.translator.cancelPending()
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.notifyLocked()
	m.mu.Unlock()
}

func (m *captionManager) clearHistory() {
	m.mu.Lock()
	if m.stream != nil {
		m.stream.invalidateLocked()
	}
	m.live = captionSegment{}
	m.history = nil
	m.lastErr = ""
	m.transErr = ""
	m.translator.cancelPending()
	m.notifyLocked()
	m.mu.Unlock()
}

func (stream *captionStream) status(status string) {
	m := stream.manager
	m.mu.Lock()
	if m.stream != stream || m.paused {
		m.mu.Unlock()
		return
	}
	if m.statusText == status {
		m.mu.Unlock()
		return
	}
	m.statusText = status
	if !strings.Contains(status, "错误") && !strings.Contains(status, "失败") && !strings.Contains(status, "出错") {
		m.lastErr = ""
	}
	m.notifyLocked()
	m.mu.Unlock()
}

func (stream *captionStream) emit(epoch uint64, text string, final bool) {
	stream.emitLanguage(epoch, text, final, "")
}

func (stream *captionStream) emitLanguage(epoch uint64, text string, final bool, language string) {
	m := stream.manager
	text = cleanCaptionText(text)
	if text == "" {
		return
	}
	m.mu.Lock()
	if m.stream != stream || stream.epoch.Load() != epoch || m.paused {
		m.mu.Unlock()
		return
	}
	now := time.Now()
	// Partial revisions replace the current line. Finalization promotes the
	// matching translation and records exactly one history entry.
	same := m.live.Original == text
	if same && m.live.Final == final && now.Sub(m.live.UpdatedAt) < time.Second {
		m.mu.Unlock()
		return
	}
	m.nextID++
	seg := captionSegment{ID: m.nextID, Original: text, Final: final, UpdatedAt: now}
	seg.prepareScripts(language)
	if m.cfg.CaptionTranslateEnabled {
		if same && m.live.Translated != "" {
			seg.Translated, seg.TransState = m.live.Translated, m.live.TransState
		} else if cached, ok := m.translator.lookupCache(text); ok {
			seg.Translated, seg.TransState = cached, "ok"
		} else if final || m.engine == captionEngines[0] {
			// Limit paid translation requests to completed audio chunks. Native
			// Windows captions can keep the same live line for a long time.
			seg.TransState = "pending"
		}
	}
	if final {
		m.history = append(m.history, seg)
		if len(m.history) > captionHistoryLimit {
			m.history = m.history[len(m.history)-captionHistoryLimit:]
		}
	}
	m.live = seg
	m.armIdleTimerLocked()
	m.notifyLocked()
	m.mu.Unlock()
	if seg.TransState == "pending" {
		m.translator.submit(seg.ID, text, final)
	}
}

func (m *captionManager) onTranslateResult(id uint64, translated, state, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.cfg.CaptionTranslateEnabled {
		return
	}
	changed := false
	if m.live.ID == id {
		if errMsg != "" {
			m.transErr = sanitizeSummary(errMsg, 160)
		} else if state == "ok" || state == "skipped" {
			m.transErr = ""
		}
		if translated != "" {
			m.live.Translated = translated
		}
		m.live.TransState = state
		changed = true
	}
	for i := len(m.history) - 1; i >= 0; i-- {
		if m.history[i].ID == id {
			if translated != "" {
				m.history[i].Translated = translated
			}
			m.history[i].TransState = state
			changed = true
			break
		}
	}
	if changed {
		m.notifyLocked()
	}
}

func (m *captionManager) formatCopyText(cfg config, showTrans bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(m.live.Original) != "" {
		txt, _ := captionDisplayText(m.live, cfg, showTrans)
		return txt
	}
	if len(m.history) > 0 {
		txt, _ := captionDisplayText(m.history[len(m.history)-1], cfg, showTrans)
		return txt
	}
	return ""
}
