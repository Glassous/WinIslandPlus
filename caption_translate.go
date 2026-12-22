package main

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	captionTransCacheCap   = 128
	captionTransDebounceMs = 240
)

func normOpenAIBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, "/chat/completions")
	s = strings.TrimSuffix(s, "/audio/transcriptions")
	s = strings.TrimRight(s, "/")
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		u.Path = "/v1"
		return strings.TrimRight(u.String(), "/")
	}
	return strings.TrimRight(u.String(), "/")
}

func newCaptionHTTPClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = quotaProxy
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}
}

func translatedCaptionScript(text, target string) string {
	switch target {
	case "简体中文":
		return mapChineseScript(text, captionSimplified)
	case "繁体中文":
		return mapChineseScript(text, captionTraditional)
	}
	return text
}

func isMostlySameScript(text, targetLang string) bool {
	if strings.TrimSpace(text) == "" {
		return true
	}
	var han, kana, hangul, latin, letters int
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			han++
			letters++
		case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
			kana++
			letters++
		case unicode.Is(unicode.Hangul, r):
			hangul++
			letters++
		case unicode.Is(unicode.Latin, r):
			latin++
			letters++
		}
	}
	if letters == 0 {
		return true
	}
	switch targetLang {
	case "简体中文", "繁体中文":
		return kana == 0 && hangul == 0 && float64(han)/float64(letters) >= 0.88
	case "English":
		return han == 0 && kana == 0 && hangul == 0 && float64(latin)/float64(letters) >= 0.92
	case "日本語":
		return hangul == 0 && float64(han+kana)/float64(letters) >= 0.90 && kana > 0
	case "한국어":
		return float64(hangul)/float64(letters) >= 0.85
	default:
		return false
	}
}

func captionTranslateSystemPrompt(targetLang, custom string) string {
	if strings.TrimSpace(custom) != "" {
		return strings.TrimSpace(custom)
	}
	if targetLang == "" {
		targetLang = captionTargetLangs[0]
	}
	return fmt.Sprintf("你是实时字幕翻译器。请将用户给出的口语字幕准确、自然、简洁地翻译为%s。只输出译文结果，不要解释、不要加引号、不要附加原文。", targetLang)
}

type captionTransCacheEntry struct {
	key string
	val string
}

type captionTransLRU struct {
	mu    sync.Mutex
	cap   int
	items map[string]*list.Element
	order *list.List
}

func newCaptionTransLRU(capacity int) *captionTransLRU {
	if capacity <= 0 {
		capacity = captionTransCacheCap
	}
	return &captionTransLRU{
		cap:   capacity,
		items: make(map[string]*list.Element, capacity),
		order: list.New(),
	}
}

func (c *captionTransLRU) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return el.Value.(captionTransCacheEntry).val, true
	}
	return "", false
}

func (c *captionTransLRU) set(key, val string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		el.Value = captionTransCacheEntry{key: key, val: val}
		return
	}
	el := c.order.PushFront(captionTransCacheEntry{key: key, val: val})
	c.items[key] = el
	for c.order.Len() > c.cap {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.items, back.Value.(captionTransCacheEntry).key)
	}
}

type captionTranslator struct {
	mu            sync.Mutex
	cfg           config
	client        *http.Client
	cache         *captionTransLRU
	session       context.Context
	stopSession   context.CancelFunc
	liveCancel    context.CancelFunc
	debounceTimer *time.Timer
	failCount     int
	backoffUntil  time.Time
	onResult      func(id uint64, translated, state, errMsg string)
}

func newCaptionTranslator(onResult func(id uint64, translated, state, errMsg string)) *captionTranslator {
	return &captionTranslator{
		client:   newCaptionHTTPClient(12 * time.Second),
		cache:    newCaptionTransLRU(captionTransCacheCap),
		onResult: onResult,
	}
}

func (t *captionTranslator) updateConfig(cfg config) bool {
	t.mu.Lock()
	changed := t.cfg.CaptionTranslateBaseURL != cfg.CaptionTranslateBaseURL ||
		t.cfg.CaptionTranslateAPIKey != cfg.CaptionTranslateAPIKey ||
		t.cfg.CaptionTranslateModel != cfg.CaptionTranslateModel ||
		t.cfg.CaptionTargetLang != cfg.CaptionTargetLang ||
		t.cfg.CaptionCustomPrompt != cfg.CaptionCustomPrompt
	if changed {
		t.cache = newCaptionTransLRU(captionTransCacheCap)
	}
	t.cfg = cfg
	if changed || !cfg.CaptionTranslateEnabled {
		t.failCount = 0
		t.backoffUntil = time.Time{}
		t.cancelAllLocked()
	}
	t.mu.Unlock()
	return changed
}

func (t *captionTranslator) cacheKey(text string) string {
	return t.cfg.CaptionTargetLang + "\x00" + strings.TrimSpace(text)
}

func (t *captionTranslator) lookupCache(text string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cache.get(t.cacheKey(text))
}

func (t *captionTranslator) cancelPending() {
	t.mu.Lock()
	t.cancelAllLocked()
	t.mu.Unlock()
}

func (t *captionTranslator) cancelAllLocked() {
	t.cancelLocked()
	if t.stopSession != nil {
		t.stopSession()
		t.stopSession = nil
		t.session = nil
	}
}

func (t *captionTranslator) cancelLocked() {
	if t.debounceTimer != nil {
		t.debounceTimer.Stop()
		t.debounceTimer = nil
	}
	if t.liveCancel != nil {
		t.liveCancel()
		t.liveCancel = nil
	}
}

func (t *captionTranslator) submit(id uint64, text string, final bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	t.mu.Lock()
	cfg := t.cfg
	if !cfg.CaptionTranslateEnabled {
		t.mu.Unlock()
		return
	}
	if isMostlySameScript(trimmed, cfg.CaptionTargetLang) {
		t.mu.Unlock()
		if t.onResult != nil {
			t.onResult(id, translatedCaptionScript(trimmed, cfg.CaptionTargetLang), "skipped", "")
		}
		return
	}
	key := cfg.CaptionTargetLang + "\x00" + trimmed
	if cached, ok := t.cache.get(key); ok {
		t.mu.Unlock()
		if t.onResult != nil {
			t.onResult(id, cached, "ok", "")
		}
		return
	}
	if strings.TrimSpace(cfg.CaptionTranslateBaseURL) == "" || strings.TrimSpace(cfg.CaptionTranslateModel) == "" {
		t.mu.Unlock()
		if t.onResult != nil {
			t.onResult(id, "", "error", "请先填写翻译 API Base URL 和模型名")
		}
		return
	}
	if time.Now().Before(t.backoffUntil) {
		t.mu.Unlock()
		if t.onResult != nil {
			t.onResult(id, "", "error", "翻译服务暂不可用")
		}
		return
	}
	if t.session == nil {
		t.session, t.stopSession = context.WithCancel(context.Background())
	}
	session := t.session

	if !final {
		if t.debounceTimer != nil {
			t.debounceTimer.Stop()
		}
		t.debounceTimer = time.AfterFunc(captionTransDebounceMs*time.Millisecond, func() {
			t.dispatch(session, id, trimmed, key, cfg, false)
		})
		t.mu.Unlock()
		return
	}
	t.cancelLocked()
	t.mu.Unlock()
	go t.dispatch(session, id, trimmed, key, cfg, true)
}

func (t *captionTranslator) dispatch(session context.Context, id uint64, text, key string, cfg config, final bool) {
	ctx, cancel := context.WithTimeout(session, 12*time.Second)
	t.mu.Lock()
	if ctx.Err() != nil || !t.cfg.CaptionTranslateEnabled {
		t.mu.Unlock()
		cancel()
		return
	}
	cache := t.cache
	if !final {
		if t.liveCancel != nil {
			t.liveCancel()
		}
		t.liveCancel = cancel
	}
	client := t.client
	t.mu.Unlock()
	defer cancel()

	out, err := callOpenAIChatTranslate(ctx, client, cfg, text)
	if err != nil {
		if errors.Is(err, context.Canceled) || session.Err() != nil {
			return
		}
		t.mu.Lock()
		t.failCount++
		switch {
		case t.failCount >= 3:
			t.backoffUntil = time.Now().Add(15 * time.Second)
		case t.failCount == 2:
			t.backoffUntil = time.Now().Add(5 * time.Second)
		default:
			t.backoffUntil = time.Now().Add(2 * time.Second)
		}
		t.mu.Unlock()
		if t.onResult != nil {
			t.onResult(id, "", "error", sanitizeSummary(err.Error(), 160))
		}
		return
	}

	t.mu.Lock()
	t.failCount = 0
	t.backoffUntil = time.Time{}
	t.mu.Unlock()
	out = translatedCaptionScript(out, cfg.CaptionTargetLang)
	cache.set(key, out)
	if t.onResult != nil {
		t.onResult(id, out, "ok", "")
	}
}

func callOpenAIChatTranslate(ctx context.Context, client *http.Client, cfg config, text string) (string, error) {
	base := normOpenAIBaseURL(cfg.CaptionTranslateBaseURL)
	if base == "" {
		return "", errors.New("翻译 API Base URL 为空")
	}
	model := strings.TrimSpace(cfg.CaptionTranslateModel)
	if model == "" {
		return "", errors.New("翻译模型为空")
	}
	if client == nil {
		client = newCaptionHTTPClient(12 * time.Second)
	}
	body := map[string]any{
		"model":       model,
		"temperature": 0.1,
		"stream":      false,
		"messages": []map[string]string{
			{"role": "system", "content": captionTranslateSystemPrompt(cfg.CaptionTargetLang, cfg.CaptionCustomPrompt)},
			{"role": "user", "content": text},
		},
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(cfg.CaptionTranslateAPIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 160 {
			msg = msg[:160] + "…"
		}
		return "", fmt.Errorf("翻译接口 HTTP %d: %s", res.StatusCode, sanitizeSummary(msg, 160))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("翻译响应解析失败: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("翻译接口返回为空")
	}
	out := cleanCaptionText(parsed.Choices[0].Message.Content)
	out = strings.Trim(out, "\"'“”‘’")
	if out == "" {
		return "", errors.New("翻译结果为空")
	}
	return out, nil
}

func testCaptionTranslate(ctx context.Context, cfg config) (string, time.Duration, error) {
	start := time.Now()
	client := newCaptionHTTPClient(12 * time.Second)
	out, err := callOpenAIChatTranslate(ctx, client, cfg, "Hello, live captions are working.")
	return out, time.Since(start), err
}
