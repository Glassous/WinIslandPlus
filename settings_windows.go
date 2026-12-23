package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows/registry"
)

const (
	appName      = "WinIslandPlus"
	runPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

var root = filepath.Join(os.Getenv("LOCALAPPDATA"), appName)
var placements = []string{"顶部居中", "左上角", "右上角", "底部居中", "自定义", "任务栏模式"}
var taskbarThemes = []string{"跟随系统", "深色", "浅色"}
var styles = []string{"歌词", "频谱", "进度环"}
var agentModes = []string{"状态与用量", "上下文长度", "额度 (5h/周)", "简化额度", "精简图标", "堆叠模式", "自定义组合"}
var quotaStyles = []string{"双环", "双线"}
var fpsModes = []string{"常驻不显示", "仅全屏应用", "常驻显示"}
var fpsFormats = []string{"数值 + FPS", "仅数值", "FPS + 帧时间"}
var stackExpandModes = []string{"精简图标", "简化额度", "状态与用量", "自定义组合"}
var captionEngines = []string{"原生 (Win11)", "本地模型", "API 接口"}
var captionLocalBackends = []string{"CPU", "CUDA 12.4 (NVIDIA GPU)"}
var captionTargetLangs = []string{"简体中文", "繁体中文", "English", "日本語", "한국어"}

type pillSpec struct {
	Icon       bool `json:"icon"`
	Dot        bool `json:"dot"`
	Stage      bool `json:"stage"`
	Tokens     bool `json:"tokens"`
	Context    bool `json:"context"`
	QuotaText  bool `json:"quotaText"`
	QuotaGraph bool `json:"quotaGraph"`
	Badges     bool `json:"badges"`
}

func presetPillSpec(mode string) pillSpec {
	switch mode {
	case agentModes[1]: // 上下文长度
		return pillSpec{Icon: true, Context: true}
	case agentModes[2]: // 额度 (5h/周)
		return pillSpec{Icon: true, QuotaText: true}
	case agentModes[3]: // 简化额度
		return pillSpec{Icon: true, QuotaGraph: true}
	case agentModes[4]: // 精简图标
		return pillSpec{Icon: true}
	default: // 状态与用量
		return pillSpec{Icon: true, Dot: true, Stage: true, Tokens: true, QuotaGraph: true, Badges: true}
	}
}

func resolvePillSpec(mode string, cfg config) pillSpec {
	if mode == agentModes[6] { // 自定义组合
		return cfg.PillSpec
	}
	if mode == agentModes[5] { // 堆叠模式展开后
		if cfg.StackExpandMode == agentModes[6] {
			return cfg.PillSpec
		}
		return presetPillSpec(cfg.StackExpandMode)
	}
	return presetPillSpec(mode)
}

func (s pillSpec) isEmpty() bool {
	return !s.Icon && !s.Dot && !s.Stage && !s.Tokens && !s.Context && !s.QuotaText && !s.QuotaGraph && !s.Badges
}

func (s pillSpec) summary() string {
	var items []string
	if s.Icon {
		items = append(items, "图标")
	}
	if s.Dot {
		items = append(items, "点")
	}
	if s.Stage {
		items = append(items, "状态")
	}
	if s.Tokens {
		items = append(items, "用量")
	}
	if s.Context {
		items = append(items, "上下文")
	}
	if s.QuotaText {
		items = append(items, "额度文字")
	}
	if s.QuotaGraph {
		items = append(items, "额度图")
	}
	if s.Badges {
		items = append(items, "徽标")
	}
	if len(items) == 0 {
		return "无内容"
	}
	return strings.Join(items, " + ")
}

type config struct {
	DshEnabled, CodexEnabled, AntigravityEnabled, ClaudeEnabled                  bool
	GrokBuildEnabled, WorkBuddyEnabled, TraeEnabled, QoderEnabled                bool
	CodeBuddyEnabled, OpenCodeEnabled, ZCodeEnabled                              bool
	AutoExpandAlerts, AutoExpandOnDone, NotifyToast, NotifySound, PreferDeepLink bool
	HookBridgeEnabled                                                            bool
	NotifyDismissSeconds                                                         float64
	ApprovalTimeoutSeconds                                                       float64
	AgentMode                                                                    string
	PillSpec                                                                     pillSpec
	PillSpecInit                                                                 bool
	IdleCompactIcon                                                              bool
	QuotaStyle                                                                   string
	QuotaBarWidth                                                                float64
	StackOverlap                                                                 float64
	StackMaxIcons                                                                float64
	StackExpandMode                                                              string
	KeepFullMediaPill                                                            bool
	PillWidth, AnchorX, AnchorY                                                  float64
	PillGap                                                                      float64
	PillOpacity                                                                  float64
	AmbientGlow                                                                  bool
	GlowIntensity                                                                float64
	TwoLineLyrics                                                                bool
	Monitor                                                                      int64
	Placement, Style                                                             string
	Persistent, PauseCollapse, IdleCollapse, Highlight, Online                   bool
	IdleSeconds                                                                  float64
	FPSMode                                                                      string
	FPSFormat                                                                    string
	FPSWarnLow                                                                   float64
	FPSWarnMid                                                                   float64
	FPSIgnoreList                                                                string
	FPSIntervalMs                                                                float64
	FullscreenCustomEnabled                                                      bool
	FullscreenAnchorX                                                            float64
	FullscreenAnchorY                                                            float64
	FullscreenClickThrough                                                       bool
	FullscreenKeepOnTop                                                          bool
	TaskbarLeftOffset                                                            float64
	TaskbarMaxWidth                                                              float64
	TaskbarBgMatch                                                               bool
	TaskbarTheme                                                                 string
	CaptionEnabled                                                               bool
	CaptionEngine                                                                string
	CaptionAutoLaunchWin                                                         bool
	CaptionShowNativeOverlay                                                     bool
	CaptionHideWithLyrics                                                        bool
	CaptionHideWhenIdle                                                          bool
	CaptionMaxWidth                                                              float64
	CaptionSTTLanguage                                                           string
	CaptionChineseScript                                                         string
	CaptionSilenceMs                                                             float64
	CaptionMaxChunkSec                                                           float64
	CaptionLocalBackend                                                          string
	CaptionLocalModelID                                                          string
	CaptionLocalBinaryPath                                                       string
	CaptionLocalModelPath                                                        string
	CaptionLocalThreads                                                          float64
	CaptionPerfV2                                                                bool
	CaptionPerfV3                                                                bool
	CaptionForceVideoApps                                                        string
	CaptionForceMusicApps                                                        string
	CaptionSTTBaseURL                                                            string
	CaptionSTTAPIKey                                                             string
	CaptionSTTModel                                                              string
	CaptionTranslateEnabled                                                      bool
	CaptionTranslateBaseURL                                                      string
	CaptionTranslateAPIKey                                                       string
	CaptionTranslateModel                                                        string
	CaptionTargetLang                                                            string
	CaptionCustomPrompt                                                          string
	MiniWinEnabled                                                               bool
	MiniWinInit                                                                  bool
	MiniWinDefaultRatio                                                          string
	MiniWinDefaultSize                                                           string
	MiniWinDefaultTopmost                                                        bool
	MiniWinUseSystemProxy                                                        bool
	MiniWinProxyInit                                                             bool
	MiniWinDefaultUAMode                                                         string
	MiniWinSearchEngine                                                          string
	MiniWinSearchInit                                                            bool
	MiniWinCustomEngines                                                         []miniSearchEngine
	MiniWinQuickSites                                                            []miniWinSite
	MiniWinSiteSizes                                                             map[string]miniWinSiteSize
	Offset                                                                       map[string]int
}

func containsStr(slice []string, val string) bool {
	for _, s := range slice {
		if s == val {
			return true
		}
	}
	return false
}

func defaultConfig() config {
	return config{
		DshEnabled:               true,
		CodexEnabled:             true,
		AntigravityEnabled:       true,
		ClaudeEnabled:            true,
		GrokBuildEnabled:         true,
		WorkBuddyEnabled:         true,
		CodeBuddyEnabled:         true,
		TraeEnabled:              true,
		QoderEnabled:             true,
		OpenCodeEnabled:          true,
		ZCodeEnabled:             true,
		AutoExpandAlerts:         true,
		AutoExpandOnDone:         false,
		NotifyDismissSeconds:     25,
		NotifyToast:              false,
		NotifySound:              false,
		PreferDeepLink:           false,
		HookBridgeEnabled:        true,
		ApprovalTimeoutSeconds:   60,
		AgentMode:                agentModes[0],
		PillSpec:                 presetPillSpec(agentModes[0]),
		PillSpecInit:             true,
		IdleCompactIcon:          false,
		QuotaStyle:               quotaStyles[0],
		QuotaBarWidth:            56,
		StackOverlap:             14,
		StackMaxIcons:            5,
		StackExpandMode:          agentModes[0],
		KeepFullMediaPill:        false,
		PillWidth:                68,
		PillGap:                  8,
		PillOpacity:              1.0,
		AmbientGlow:              true,
		GlowIntensity:            1.0,
		TwoLineLyrics:            true,
		AnchorX:                  0.5,
		Placement:                placements[0],
		Style:                    styles[0],
		Persistent:               true,
		PauseCollapse:            true,
		IdleCollapse:             true,
		Highlight:                true,
		Online:                   true,
		IdleSeconds:              8,
		FPSMode:                  fpsModes[1], // 仅全屏应用
		FPSFormat:                fpsFormats[0],
		FPSWarnLow:               30,
		FPSWarnMid:               60,
		FPSIgnoreList:            "vlc.exe,potplayermini64.exe",
		FPSIntervalMs:            500,
		FullscreenCustomEnabled:  false,
		FullscreenAnchorX:        0.06,
		FullscreenAnchorY:        0.03,
		FullscreenClickThrough:   false,
		FullscreenKeepOnTop:      true,
		TaskbarLeftOffset:        156,
		TaskbarMaxWidth:          520,
		TaskbarBgMatch:           true,
		TaskbarTheme:             taskbarThemes[0],
		CaptionEnabled:           false,
		CaptionEngine:            captionEngines[0],
		CaptionAutoLaunchWin:     true,
		CaptionShowNativeOverlay: false,
		CaptionHideWithLyrics:    true,
		CaptionHideWhenIdle:      true,
		CaptionMaxWidth:          360,
		CaptionChineseScript:     captionSimplified,
		CaptionSilenceMs:         defaultCaptionSilenceMs,
		CaptionMaxChunkSec:       defaultCaptionChunkSec,
		CaptionLocalBackend:      captionLocalBackends[0],
		CaptionLocalModelID:      "small-q5_1",
		CaptionLocalThreads:      defaultWhisperThreads(),
		CaptionPerfV2:            true,
		CaptionPerfV3:            true,
		CaptionSTTBaseURL:        "https://api.openai.com/v1",
		CaptionSTTModel:          "whisper-1",
		CaptionTranslateEnabled:  false,
		CaptionTargetLang:        captionTargetLangs[0],
		MiniWinEnabled:           true,
		MiniWinInit:              true,
		MiniWinDefaultRatio:      miniRatioPresets[0].ID,
		MiniWinDefaultSize:       miniSizeTiers[1],
		MiniWinDefaultTopmost:    true,
		MiniWinUseSystemProxy:    true,
		MiniWinProxyInit:         true,
		MiniWinDefaultUAMode:     miniUAModes[0],
		MiniWinSearchEngine:      miniSearchEngines[0], // Google
		MiniWinSearchInit:        true,
		MiniWinQuickSites:        defaultMiniWinSites(),
		MiniWinSiteSizes:         map[string]miniWinSiteSize{},
		Offset:                   map[string]int{},
	}
}

func normalizeConfig(cfg *config) {
	if cfg.Offset == nil {
		cfg.Offset = map[string]int{}
	}
	if cfg.Placement == "系统底栏" || cfg.Placement == "底栏模式" || cfg.Placement == "系统底栏模式" {
		cfg.Placement = placements[5]
	}
	if !containsStr(placements, cfg.Placement) {
		cfg.Placement = placements[0]
	}
	if !containsStr(styles, cfg.Style) {
		cfg.Style = styles[0]
	}
	if !containsStr(agentModes, cfg.AgentMode) {
		cfg.AgentMode = agentModes[0]
	}
	if !containsStr(quotaStyles, cfg.QuotaStyle) {
		cfg.QuotaStyle = quotaStyles[0]
	}
	switch cfg.FPSMode {
	case "常驻关":
		cfg.FPSMode = fpsModes[0]
	case "常驻开":
		cfg.FPSMode = fpsModes[2]
	case "仅全屏应用时显示":
		cfg.FPSMode = fpsModes[1]
	}
	if !containsStr(fpsModes, cfg.FPSMode) {
		cfg.FPSMode = fpsModes[1]
	}
	if !containsStr(fpsFormats, cfg.FPSFormat) {
		cfg.FPSFormat = fpsFormats[0]
	}
	if !containsStr(stackExpandModes, cfg.StackExpandMode) {
		cfg.StackExpandMode = agentModes[0]
	}
	if !cfg.PillSpecInit && cfg.PillSpec.isEmpty() {
		cfg.PillSpec = presetPillSpec(cfg.AgentMode)
		cfg.PillSpecInit = true
	}
	if cfg.PillSpec.isEmpty() {
		cfg.PillSpec.Icon = true
	}
	cfg.QuotaBarWidth = min(92, max(40, cfg.QuotaBarWidth))
	cfg.StackOverlap = min(22, max(10, cfg.StackOverlap))
	cfg.StackMaxIcons = min(8, max(2, cfg.StackMaxIcons))
	cfg.PillWidth = min(96, max(60, cfg.PillWidth))
	if cfg.PillGap <= 0 {
		cfg.PillGap = 8
	}
	cfg.PillGap = min(16, max(4, cfg.PillGap))
	if cfg.PillOpacity <= 0 {
		cfg.PillOpacity = 1.0
	}
	cfg.PillOpacity = min(1.0, max(0.55, cfg.PillOpacity))
	if cfg.GlowIntensity <= 0 {
		cfg.GlowIntensity = 1.0
	}
	cfg.GlowIntensity = min(1.0, max(0.2, cfg.GlowIntensity))
	cfg.IdleSeconds = min(60, max(2, cfg.IdleSeconds))
	if cfg.NotifyDismissSeconds <= 0 {
		cfg.NotifyDismissSeconds = 25
	}
	cfg.NotifyDismissSeconds = min(120, max(5, cfg.NotifyDismissSeconds))
	if cfg.ApprovalTimeoutSeconds <= 0 {
		cfg.ApprovalTimeoutSeconds = 60
	}
	cfg.ApprovalTimeoutSeconds = min(120, max(15, cfg.ApprovalTimeoutSeconds))
	if cfg.FPSWarnLow <= 0 {
		cfg.FPSWarnLow = 30
	}
	cfg.FPSWarnLow = min(120, max(10, cfg.FPSWarnLow))
	if cfg.FPSWarnMid <= cfg.FPSWarnLow {
		cfg.FPSWarnMid = max(60, cfg.FPSWarnLow+15)
	}
	cfg.FPSWarnMid = min(240, max(cfg.FPSWarnLow+5, cfg.FPSWarnMid))
	if cfg.FPSIntervalMs <= 0 {
		cfg.FPSIntervalMs = 500
	}
	cfg.FPSIntervalMs = min(2000, max(250, cfg.FPSIntervalMs))
	cfg.FullscreenAnchorX = min(1, max(0, cfg.FullscreenAnchorX))
	cfg.FullscreenAnchorY = min(1, max(0, cfg.FullscreenAnchorY))
	cfg.TaskbarLeftOffset = min(600, max(0, cfg.TaskbarLeftOffset))
	if cfg.TaskbarMaxWidth <= 0 {
		cfg.TaskbarMaxWidth = 520
	}
	cfg.TaskbarMaxWidth = min(900, max(160, cfg.TaskbarMaxWidth))
	if !containsStr(taskbarThemes, cfg.TaskbarTheme) {
		cfg.TaskbarTheme = taskbarThemes[0]
	}
	if !containsStr(captionEngines, cfg.CaptionEngine) {
		cfg.CaptionEngine = captionEngines[0]
	}
	cfg.CaptionSTTLanguage = captionLanguageCode(cfg.CaptionSTTLanguage)
	if !containsStr(captionScripts, cfg.CaptionChineseScript) {
		cfg.CaptionChineseScript = captionSimplified
	}
	if cfg.CaptionMaxWidth <= 0 {
		cfg.CaptionMaxWidth = 360
	}
	cfg.CaptionMaxWidth = min(560, max(220, cfg.CaptionMaxWidth))
	if cfg.CaptionSilenceMs <= 0 {
		cfg.CaptionSilenceMs = defaultCaptionSilenceMs
	}
	cfg.CaptionSilenceMs = min(2000, max(250, cfg.CaptionSilenceMs))
	if cfg.CaptionMaxChunkSec <= 0 {
		cfg.CaptionMaxChunkSec = defaultCaptionChunkSec
	}
	cfg.CaptionMaxChunkSec = min(10, max(1.5, cfg.CaptionMaxChunkSec))
	if !containsStr(captionLocalBackends, cfg.CaptionLocalBackend) {
		cfg.CaptionLocalBackend = captionLocalBackends[0]
	}
	if !containsStr([]string{"base", "small-q5_1", "large-v3-turbo-q5_0"}, cfg.CaptionLocalModelID) {
		cfg.CaptionLocalModelID = "small-q5_1"
	}
	if cfg.CaptionLocalThreads <= 0 {
		cfg.CaptionLocalThreads = defaultWhisperThreads()
	}
	cfg.CaptionLocalThreads = min(16, max(1, cfg.CaptionLocalThreads))
	// Upgrade only known pairs of defaults, once. Keep custom timing,
	// thread counts and an explicit automatic language choice intact.
	if !cfg.CaptionPerfV3 {
		if (cfg.CaptionSilenceMs == 700 && cfg.CaptionMaxChunkSec == 6) ||
			(cfg.CaptionSilenceMs == 480 && cfg.CaptionMaxChunkSec == 3) {
			cfg.CaptionSilenceMs = defaultCaptionSilenceMs
			cfg.CaptionMaxChunkSec = defaultCaptionChunkSec
		}
		cfg.CaptionPerfV3 = true
	}
	if !cfg.CaptionPerfV2 {
		if cfg.CaptionLocalThreads == 4 {
			cfg.CaptionLocalThreads = defaultWhisperThreads()
		}
		cfg.CaptionPerfV2 = true
	}
	if strings.TrimSpace(cfg.CaptionSTTBaseURL) == "" {
		cfg.CaptionSTTBaseURL = "https://api.openai.com/v1"
	}
	if strings.TrimSpace(cfg.CaptionSTTModel) == "" {
		cfg.CaptionSTTModel = "whisper-1"
	}
	if !containsStr(captionTargetLangs, cfg.CaptionTargetLang) {
		cfg.CaptionTargetLang = captionTargetLangs[0]
	}
	if !cfg.MiniWinInit {
		cfg.MiniWinEnabled = true
		cfg.MiniWinDefaultTopmost = true
		cfg.MiniWinInit = true
	}
	if !cfg.MiniWinProxyInit {
		cfg.MiniWinUseSystemProxy = true
		cfg.MiniWinProxyInit = true
	}
	cfg.MiniWinDefaultRatio = miniRatioPresetByID(cfg.MiniWinDefaultRatio).ID
	if !containsStr(miniSizeTiers, cfg.MiniWinDefaultSize) {
		cfg.MiniWinDefaultSize = miniSizeTiers[1]
	}
	if !containsStr(miniUAModes, cfg.MiniWinDefaultUAMode) {
		cfg.MiniWinDefaultUAMode = miniUAModes[0]
	}
	if !cfg.MiniWinSearchInit {
		cfg.MiniWinSearchEngine = miniSearchEngines[0] // Google default
		cfg.MiniWinSearchInit = true
	}
	// Deduplicate and sanitize custom search engines.
	if len(cfg.MiniWinCustomEngines) > 0 {
		clean := make([]miniSearchEngine, 0, len(cfg.MiniWinCustomEngines))
		seen := make(map[string]bool, len(cfg.MiniWinCustomEngines))
		for _, e := range cfg.MiniWinCustomEngines {
			n := strings.TrimSpace(e.Name)
			t := strings.TrimSpace(e.URLTemplate)
			if n == "" || t == "" {
				continue
			}
			k := strings.ToLower(n)
			if seen[k] || containsStr(miniSearchEngines, n) {
				continue
			}
			seen[k] = true
			clean = append(clean, miniSearchEngine{Name: n, URLTemplate: t})
		}
		cfg.MiniWinCustomEngines = clean
	}
	if !containsStr(allMiniSearchEngineNames(cfg.MiniWinCustomEngines), cfg.MiniWinSearchEngine) {
		cfg.MiniWinSearchEngine = miniSearchEngines[0]
	}
	if len(cfg.MiniWinQuickSites) == 0 {
		cfg.MiniWinQuickSites = defaultMiniWinSites()
	}
	if cfg.MiniWinSiteSizes == nil {
		cfg.MiniWinSiteSizes = map[string]miniWinSiteSize{}
	}
}

func load() (config, error) {
	cfg := defaultConfig()
	b, e := os.ReadFile(filepath.Join(root, "settings-mygo.json"))
	if errors.Is(e, os.ErrNotExist) {
		migrated, me := migrate(cfg)
		normalizeConfig(&migrated)
		return migrated, me
	}
	if e == nil {
		// Unmarshal leaves missing keys untouched. Do not let the new
		// default marker skip timing migration for existing installations.
		cfg.CaptionPerfV3 = false
		cfg.MiniWinInit = false
		cfg.MiniWinProxyInit = false
		cfg.MiniWinSearchInit = false
		e = json.Unmarshal(b, &cfg)
	}
	normalizeConfig(&cfg)
	return cfg, e
}

func atomicSave(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".tmp-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}

func startupCommand() string { exe, _ := os.Executable(); return `"` + exe + `" --autostart` }

func startup() (bool, error) {
	k, e := registry.OpenKey(registry.CURRENT_USER, runPath, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer k.Close()
	cmd, _, e := k.GetStringValue(appName)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !strings.EqualFold(cmd, startupCommand()) {
		return false, nil
	}
	key, e := registry.OpenKey(registry.CURRENT_USER, approvedPath, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return true, nil
	}
	if e != nil {
		return false, e
	}
	defer key.Close()
	b, _, e := key.GetBinaryValue(appName)
	if e != nil && !errors.Is(e, registry.ErrNotExist) {
		return false, e
	}
	if len(b) > 0 && (b[0] == 3 || b[0] == 7) {
		return false, errors.New("请先在任务管理器的启动应用中启用 MyGo")
	}
	return true, nil
}

func setStartup(on bool) error {
	k, _, e := registry.CreateKey(registry.CURRENT_USER, runPath, registry.SET_VALUE)
	if e != nil {
		return e
	}
	defer k.Close()
	if on {
		e = k.SetStringValue(appName, startupCommand())
	} else {
		e = k.DeleteValue(appName)
		if errors.Is(e, registry.ErrNotExist) {
			e = nil
		}
	}
	if e != nil {
		return e
	}
	got, e := startup()
	if e != nil {
		return e
	}
	if got != on {
		return errors.New("开机启动状态未生效")
	}
	return nil
}

type draft struct {
	cfg            config
	auto, wasAuto  bool
	player, song   int
	key            string
	warning        string
	page           string
	previewUnstack bool
	fsBoxRect      ui.Rect
	capTestBusy     bool
	capTestResult   string
	miniNewName     string
	miniNewURL      string
	miniNewEngName  string
	miniNewEngURL   string
	miniClearStatus string
}

func (a *app) openSettings() {
	if a.settings != nil {
		a.settings.Show()
		a.settings.Focus()
		return
	}
	on, err := startup()
	d := &draft{cfg: a.cfg, auto: on, wasAuto: on, page: "home"}
	d.cfg.MiniWinQuickSites = append([]miniWinSite(nil), a.cfg.MiniWinQuickSites...)
	d.cfg.MiniWinCustomEngines = cloneMiniSearchEngines(a.cfg.MiniWinCustomEngines)
	d.cfg.MiniWinSiteSizes = cloneMiniWinSiteSizes(a.cfg.MiniWinSiteSizes)
	a.draft = d
	a.visibility()
	a.updateClickThrough()
	a.win.Invalidate()
	if err != nil {
		d.warning = err.Error()
	}
	if a.loadErr != nil {
		d.warning = "配置读取失败，保存将重建试用版配置"
	}
	a.settings = mygo.NewWindow(mygo.WindowOptions{
		Title:          "WinIslandPlus 设置",
		Width:          520,
		Height:         700,
		DisableResize:  true,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 42,
		Content:        ui.View(func(c *ui.Context) { a.preferences(c, d) }),
	})
	a.settings.OnFocus(func() {
		if d.auto == d.wasAuto {
			if state, e := startup(); e == nil {
				d.auto = state
				d.wasAuto = state
			} else {
				d.warning = e.Error()
			}
		}
	})
	a.settings.OnClosed(func() {
		a.settings = nil
		a.draft = nil
		a.drag = nil
		a.syncFPSState()
		a.visibility()
		a.place()
		a.updateClickThrough()
		a.win.Invalidate()
	})
	a.settings.Focus()
}

func (a *app) save(d *draft) error {
	if d.auto != d.wasAuto {
		if e := setStartup(d.auto); e != nil {
			return e
		}
	}
	normalizeConfig(&d.cfg)
	if len(a.cfg.MiniWinSiteSizes) > 0 {
		merged := cloneMiniWinSiteSizes(a.cfg.MiniWinSiteSizes)
		for k, v := range d.cfg.MiniWinSiteSizes {
			merged[k] = v
		}
		d.cfg.MiniWinSiteSizes = merged
	}
	if e := atomicSave(filepath.Join(root, "settings-mygo.json"), d.cfg); e != nil {
		if d.auto != d.wasAuto {
			return errors.Join(e, setStartup(d.wasAuto))
		}
		return e
	}
	harnessChanged := d.cfg.DshEnabled != a.cfg.DshEnabled ||
		d.cfg.CodexEnabled != a.cfg.CodexEnabled ||
		d.cfg.AntigravityEnabled != a.cfg.AntigravityEnabled ||
		d.cfg.ClaudeEnabled != a.cfg.ClaudeEnabled
	for _, agent := range desktopAgents {
		harnessChanged = harnessChanged || *agent.enabled(&d.cfg) != *agent.enabled(&a.cfg)
	}
	onlineChanged := d.cfg.Online != a.cfg.Online
	bridgeChanged := d.cfg.HookBridgeEnabled != a.cfg.HookBridgeEnabled
	modeChanged := d.cfg.AgentMode != a.cfg.AgentMode
	captionChanged := captionServiceChanged(a.cfg, d.cfg)
	transTurnedOn := !a.cfg.CaptionTranslateEnabled && d.cfg.CaptionTranslateEnabled
	a.cfg = d.cfg
	a.loadErr = nil
	if a.miniWins != nil {
		a.miniWins.invalidateNewTabs()
	}
	if modeChanged {
		a.stackOpen = false
	}
	if transTurnedOn {
		a.captionShowTrans = true
	}
	if !a.cfg.CaptionEnabled {
		a.setCaptionExpanded(false)
	}
	if !a.shouldShowMiniWin(a.cfg) {
		a.setMiniWinExpanded(false)
	}
	if bridgeChanged && a.bridge != nil {
		if a.cfg.HookBridgeEnabled {
			_ = a.bridge.start()
		} else {
			a.bridge.stop()
		}
	}
	if harnessChanged {
		a.monitorHarness()
	}
	needCaptionRestart := captionChanged || (a.cfg.CaptionEnabled && a.captions != nil && !a.captions.snapshot().Running)
	if needCaptionRestart {
		a.syncCaptionService()
	} else if a.captions != nil {
		a.captions.updateCaptionConfig(a.cfg)
	}
	a.syncFPSState()
	a.place()
	a.visibility()
	a.updateClickThrough()
	if onlineChanged {
		a.lookup(false)
	}
	a.win.Invalidate()
	return nil
}

type settingsTheme struct {
	dark          bool
	pageBg        ui.Color
	cardBg        ui.Color
	cardHover     ui.Color
	cardStroke    ui.Color
	footerBg      ui.Color
	textPrimary   ui.Color
	textSecondary ui.Color
	accent        ui.Color
	accentSoft    ui.Color
	warnColor     ui.Color
	previewBg     ui.Color
}

func makeSettingsTheme(dark bool) settingsTheme {
	if dark {
		return settingsTheme{
			dark:          true,
			pageBg:        ui.Hex("#1e1e20"),
			cardBg:        ui.Hex("#2a2a2e"),
			cardHover:     ui.Hex("#323238"),
			cardStroke:    ui.RGBA(255, 255, 255, 0.08),
			footerBg:      ui.Hex("#252528"),
			textPrimary:   ui.Hex("#f5f5f7"),
			textSecondary: ui.RGBA(255, 255, 255, 0.65),
			accent:        ui.Hex("#6ee7b7"),
			accentSoft:    ui.RGBA(110, 231, 183, 0.14),
			warnColor:     ui.Hex("#fbbf24"),
			previewBg:     ui.Hex("#121215"),
		}
	}
	return settingsTheme{
		dark:          false,
		pageBg:        ui.Hex("#f3f3f5"),
		cardBg:        ui.Hex("#fbfbfc"),
		cardHover:     ui.Hex("#f0f0f4"),
		cardStroke:    ui.RGBA(0, 0, 0, 0.07),
		footerBg:      ui.Hex("#f6f6f8"),
		textPrimary:   ui.Hex("#1b1b1e"),
		textSecondary: ui.RGBA(0, 0, 0, 0.58),
		accent:        ui.Hex("#059669"),
		accentSoft:    ui.RGBA(5, 150, 105, 0.10),
		warnColor:     ui.Hex("#b45309"),
		previewBg:     ui.Hex("#18181c"),
	}
}

func pageTitle(page string) string {
	switch page {
	case "appearance":
		return "外观与位置"
	case "collapse":
		return "折叠显示"
	case "ai":
		return "AI 状态岛与工具"
	case "fps":
		return "帧率显示"
	case "notify":
		return "通知与实时审批"
	case "behavior":
		return "交互与全屏行为"
	case "lyrics":
		return "歌词与媒体"
	case "captions":
		return "实时字幕"
	case "miniwin":
		return "小窗模式"
	case "stats":
		return "今日统计与数据"
	default:
		return "WinIslandPlus 设置"
	}
}

func (a *app) preferences(c *ui.Context, d *draft) {
	t := a.track
	if d.key != t.key() {
		d.key = t.key()
		d.player = a.cfg.playerOffset(t)
		d.song = a.cfg.songOffset(t)
	}
	if d.page == "" {
		d.page = "home"
	}
	th := makeSettingsTheme(c.Theme().Dark)
	c.Root().Background(th.pageBg)

	bar := c.TitleBar()
	titleH := max(bar.Height, 42)

	ui.Column(c).Fill().Background(th.pageBg).Children(func() {
		// Integrated draggable title bar with back button for subpages.
		ui.Row(c).FillWidth().Height(titleH).Padding(0, bar.Right+12, 0, bar.Left+14).AlignItems(ui.Center).Gap(8).Background(th.pageBg).DragWindow().Children(func() {
			if d.page != "home" {
				back := ui.Row(c).Padding(5, 10).Radius(6).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer)
				if back.Hovered() {
					back.Background(th.cardHover)
				}
				back.Children(func() {
					ui.Text(c, "← 返回").FontSize(12.5).TextColor(th.textPrimary)
				})
				if back.Clicked() {
					d.page = "home"
					a.settings.Invalidate()
				}
				ui.Text(c, pageTitle(d.page)).FontSize(13.5).Bold().TextColor(th.textPrimary)
			} else {
				if a.logo != nil {
					ui.Image(c, a.logo).Width(18).Height(18).Radius(4)
				}
				ui.Text(c, "WinIslandPlus 设置").FontSize(13.5).Bold().TextColor(th.textPrimary)
			}
			ui.Spacer(c)
			if d.page == "home" {
				ui.Text(c, "打开时可拖动灵动岛").FontSize(11).TextColor(th.textSecondary)
			} else if d.page == "collapse" {
				ui.Text(c, "上方实时预览").FontSize(11).TextColor(th.textSecondary)
			}
		})

		// Scrollable active page content.
		ui.Scroll(c).FillWidth().Grow(1).Children(func() {
			ui.Column(c).FillWidth().Padding(4, 20, 14, 20).Gap(8).Children(func() {
				switch d.page {
				case "appearance":
					a.renderAppearancePage(c, d, th)
				case "collapse":
					a.renderCollapsePage(c, d, th)
				case "ai":
					a.renderAIToolsPage(c, d, th)
				case "fps":
					a.renderFPSPage(c, d, th)
				case "notify":
					a.renderNotifyPage(c, d, th)
				case "behavior":
					a.renderBehaviorPage(c, d, th)
				case "lyrics":
					a.renderLyricsPage(c, d, th, t)
				case "captions":
					a.renderCaptionsPage(c, d, th)
				case "miniwin":
					a.renderMiniWinPage(c, d, th)
				case "stats":
					a.renderStatsPage(c, d, th)
				default:
					a.renderSettingsHome(c, d, th)
				}
			})
		})

		// Pinned bottom action bar.
		ui.Column(c).FillWidth().Background(th.footerBg).Children(func() {
			ui.Row(c).FillWidth().Height(1).Background(th.cardStroke)
			ui.Row(c).FillWidth().Padding(11, 20).Gap(8).AlignItems(ui.Center).Children(func() {
				if d.warning != "" {
					ui.Text(c, d.warning).FontSize(11).TextColor(th.warnColor).Grow(1)
				} else if ui.Button(c, "刷新歌词").Disabled(t.title == "").Clicked() {
					a.lookup(true)
				}
				ui.Spacer(c)
				if ui.Button(c, "取消").Clicked() {
					a.settings.Close()
					return
				}
				if ui.PrimaryButton(c, "保存").Clicked() {
					d.cfg.Offset = copyOffsets(a.cfg.Offset)
					if t.title != "" {
						if d.player != a.cfg.playerOffset(t) {
							d.cfg.Offset[t.player] = d.player
						}
						if d.song != a.cfg.songOffset(t) {
							d.cfg.Offset[t.song()] = d.song
						}
					}
					if e := a.save(d); e != nil {
						d.warning = e.Error()
						return
					}
					a.settings.Close()
				}
			})
		})
	})
}

func copyOffsets(src map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range src {
		out[k] = v
	}
	return out
}
