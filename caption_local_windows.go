//go:build windows && (amd64 || arm64)

package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type localWhisperModel struct {
	ID       string
	Label    string
	Filename string
	SizeDesc string
	Desc     string
	URL      string
}

var localWhisperModels = []localWhisperModel{
	{
		ID:       "base",
		Label:    "Base",
		Filename: "ggml-base.bin",
		SizeDesc: "~148 MB",
		Desc:     "轻量极速 · 适合低配 CPU / 英文为主",
		URL:      "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin",
	},
	{
		ID:       "small-q5_1",
		Label:    "Small Q5_1（推荐）",
		Filename: "ggml-small-q5_1.bin",
		SizeDesc: "~190 MB",
		Desc:     "量化均衡 · 中英日多语言推荐",
		URL:      "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small-q5_1.bin",
	},
	{
		ID:       "large-v3-turbo-q5_0",
		Label:    "Large V3 Turbo Q5_0",
		Filename: "ggml-large-v3-turbo-q5_0.bin",
		SizeDesc: "~574 MB",
		Desc:     "高精度快速解码 · 推荐高性能 CPU / GPU",
		URL:      "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin",
	},
}

func findLocalModelSpec(id string) localWhisperModel {
	for _, m := range localWhisperModels {
		if m.ID == id {
			return m
		}
	}
	return localWhisperModels[1]
}

func captionLocalRoot() string {
	return filepath.Join(root, "captions")
}

func captionRuntimeDir() string {
	return filepath.Join(captionLocalRoot(), "runtime")
}

func captionRuntimeDirForBackend(backend string) string {
	if backend == captionLocalBackends[1] {
		return filepath.Join(captionRuntimeDir(), "cuda12")
	}
	return filepath.Join(captionRuntimeDir(), "cpu")
}

func hasNvidiaCUDA() bool {
	winDir := os.Getenv("WINDIR")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	_, err := os.Stat(filepath.Join(winDir, "System32", "nvcuda.dll"))
	return err == nil
}

func captionModelsDir() string {
	return filepath.Join(captionLocalRoot(), "models")
}

func resolvedWhisperBinary(cfg config) string {
	if custom := strings.TrimSpace(cfg.CaptionLocalBinaryPath); custom != "" {
		return custom
	}
	dir := captionRuntimeDirForBackend(cfg.CaptionLocalBackend)
	p := filepath.Join(dir, "whisper-server.exe")
	if fileExistsNonEmpty(p) {
		return p
	}
	// Backwards-compatible fallback for legacy flat runtime/ directory (CPU builds).
	if cfg.CaptionLocalBackend != captionLocalBackends[1] {
		legacy := filepath.Join(captionRuntimeDir(), "whisper-server.exe")
		if fileExistsNonEmpty(legacy) {
			return legacy
		}
	}
	return p
}

func resolvedWhisperModel(cfg config) string {
	if custom := strings.TrimSpace(cfg.CaptionLocalModelPath); custom != "" {
		return custom
	}
	spec := findLocalModelSpec(cfg.CaptionLocalModelID)
	return filepath.Join(captionModelsDir(), spec.Filename)
}

func fileExistsNonEmpty(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Size() > 0
}

type localDownloadState struct {
	Active     bool
	Target     string // "runtime" or model ID
	Status     string
	Downloaded int64
	Total      int64
	Error      string
}

type localAssetManager struct {
	mu     sync.Mutex
	state  localDownloadState
	cancel context.CancelFunc
}

func newLocalAssetManager() *localAssetManager {
	return &localAssetManager{}
}

func (m *localAssetManager) getState() localDownloadState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *localAssetManager) cancelDownload() {
	m.mu.Lock()
	c := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if c != nil {
		c()
	}
}

func (m *localAssetManager) runtimeReady(cfg config) bool {
	return fileExistsNonEmpty(resolvedWhisperBinary(cfg))
}

func (m *localAssetManager) modelReady(modelID string) bool {
	spec := findLocalModelSpec(modelID)
	return fileExistsNonEmpty(filepath.Join(captionModelsDir(), spec.Filename))
}

func (m *localAssetManager) deleteModel(modelID string) error {
	spec := findLocalModelSpec(modelID)
	p := filepath.Join(captionModelsDir(), spec.Filename)
	err := os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func newDownloadClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = quotaProxy
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{
		Transport: transport,
	}
}

func (m *localAssetManager) startDownloadRuntime(backend string, onUpdate func(), onReady func()) {
	m.mu.Lock()
	if m.state.Active {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	target := "runtime-cpu"
	label := "CPU 运行时"
	if backend == captionLocalBackends[1] {
		target = "runtime-cuda"
		label = "CUDA 12.4 运行时"
	}
	m.state = localDownloadState{Active: true, Target: target, Status: "正在查询最新 " + label + "…"}
	m.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}
	go func() {
		succeeded := false
		defer func() {
			m.mu.Lock()
			m.cancel = nil
			m.state.Active = false
			m.mu.Unlock()
			if onUpdate != nil {
				onUpdate()
			}
			if succeeded && onReady != nil {
				onReady()
			}
		}()
		url, err := fetchLatestWhisperRuntimeURL(ctx, backend)
		if err != nil {
			m.setErr(err)
			return
		}
		tmpZip := filepath.Join(captionLocalRoot(), target+".zip.part")
		if err := m.downloadFile(ctx, url, tmpZip, "正在下载 "+label+"…", onUpdate); err != nil {
			_ = os.Remove(tmpZip)
			m.setErr(err)
			return
		}
		m.mu.Lock()
		m.state.Status = "正在解压 " + label + "…"
		m.mu.Unlock()
		if onUpdate != nil {
			onUpdate()
		}
		if err := extractWhisperRuntimeZip(tmpZip, captionRuntimeDirForBackend(backend)); err != nil {
			_ = os.Remove(tmpZip)
			m.setErr(err)
			return
		}
		_ = os.Remove(tmpZip)
		m.mu.Lock()
		m.state.Status = label + " 已就绪"
		m.state.Error = ""
		m.mu.Unlock()
		succeeded = true
	}()
}

func (m *localAssetManager) startDownloadModel(modelID string, onUpdate func(), onReady func()) {
	spec := findLocalModelSpec(modelID)
	m.mu.Lock()
	if m.state.Active {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.state = localDownloadState{Active: true, Target: spec.ID, Status: "准备下载 " + spec.Label + "…"}
	m.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}
	go func() {
		succeeded := false
		defer func() {
			m.mu.Lock()
			m.cancel = nil
			m.state.Active = false
			m.mu.Unlock()
			if onUpdate != nil {
				onUpdate()
			}
			if succeeded && onReady != nil {
				onReady()
			}
		}()
		dst := filepath.Join(captionModelsDir(), spec.Filename)
		part := dst + ".part"
		if err := m.downloadFile(ctx, spec.URL, part, "正在下载 "+spec.Label+"…", onUpdate); err != nil {
			_ = os.Remove(part)
			m.setErr(err)
			return
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			_ = os.Remove(part)
			m.setErr(err)
			return
		}
		if err := os.Rename(part, dst); err != nil {
			_ = os.Remove(part)
			m.setErr(err)
			return
		}
		m.mu.Lock()
		m.state.Status = spec.Label + " 已就绪"
		m.state.Error = ""
		m.mu.Unlock()
		succeeded = true
	}()
}

func (m *localAssetManager) setErr(err error) {
	m.mu.Lock()
	if errors.Is(err, context.Canceled) {
		m.state.Status = "已取消"
		m.state.Error = ""
	} else {
		m.state.Status = "下载失败"
		m.state.Error = sanitizeSummary(err.Error(), 160)
	}
	m.mu.Unlock()
}

func (m *localAssetManager) downloadFile(ctx context.Context, url, dstPath, status string, onUpdate func()) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0700); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "WinIslandPlus/2.0")
	res, err := newDownloadClient().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("下载返回 HTTP %d", res.StatusCode)
	}
	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer f.Close()

	m.mu.Lock()
	m.state.Status = status
	m.state.Downloaded = 0
	m.state.Total = res.ContentLength
	m.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}

	buf := make([]byte, 64*1024)
	var written int64
	lastTick := time.Now()
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			wn, werr := f.Write(buf[:n])
			written += int64(wn)
			if werr != nil {
				return werr
			}
			if time.Since(lastTick) >= 180*time.Millisecond {
				lastTick = time.Now()
				m.mu.Lock()
				m.state.Downloaded = written
				m.mu.Unlock()
				if onUpdate != nil {
					onUpdate()
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	m.mu.Lock()
	m.state.Downloaded = written
	m.mu.Unlock()
	return f.Sync()
}

type whisperReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type whisperRelease struct {
	TagName string                `json:"tag_name"`
	Draft   bool                  `json:"draft"`
	Assets  []whisperReleaseAsset `json:"assets"`
}

func selectWhisperRuntimeAssetURL(releases []whisperRelease, backend string) (string, error) {
	wantCUDA := backend == captionLocalBackends[1]
	for _, rel := range releases {
		if rel.Draft || len(rel.Assets) == 0 {
			continue
		}
		if wantCUDA {
			for _, a := range rel.Assets {
				if strings.EqualFold(a.Name, "whisper-bin-win-cuda-12.4.0-x64.zip") && a.BrowserDownloadURL != "" {
					return a.BrowserDownloadURL, nil
				}
			}
			for _, a := range rel.Assets {
				low := strings.ToLower(a.Name)
				if strings.Contains(low, "cuda") && strings.Contains(low, "x64") && strings.HasSuffix(low, ".zip") &&
					!strings.Contains(low, "arm64") && a.BrowserDownloadURL != "" {
					return a.BrowserDownloadURL, nil
				}
			}
			continue
		}
		for _, a := range rel.Assets {
			if strings.EqualFold(a.Name, "whisper-bin-x64.zip") && a.BrowserDownloadURL != "" {
				return a.BrowserDownloadURL, nil
			}
		}
		for _, a := range rel.Assets {
			low := strings.ToLower(a.Name)
			if strings.Contains(low, "bin-x64") && strings.HasSuffix(low, ".zip") &&
				!strings.Contains(low, "cublas") && !strings.Contains(low, "cuda") &&
				!strings.Contains(low, "opencl") && !strings.Contains(low, "ubuntu") &&
				!strings.Contains(low, "arm64") && a.BrowserDownloadURL != "" {
				return a.BrowserDownloadURL, nil
			}
		}
	}
	if wantCUDA {
		return "", errors.New("未在近期 whisper.cpp Release 中找到 Windows CUDA x64 运行时压缩包")
	}
	return "", errors.New("未在近期 whisper.cpp Release 中找到 Windows x64 运行时压缩包")
}

func fetchLatestWhisperRuntimeURL(ctx context.Context, backend string) (string, error) {
	// /releases/latest often points to a version tag (e.g. v1.9.6) with 0 binary assets;
	// prebuilt Windows zips live on build releases (e.g. b5907) right below it.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/ggml-org/whisper.cpp/releases?per_page=15", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "WinIslandPlus/2.0")
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := newDownloadClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("查询 whisper.cpp 发布失败: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API 返回 HTTP %d", res.StatusCode)
	}
	var releases []whisperRelease
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&releases); err != nil {
		return "", err
	}
	return selectWhisperRuntimeAssetURL(releases, backend)
}

// extractWhisperRuntimeZip extracts whisper-server.exe and companion DLLs safely (preventing Zip Slip).
func extractWhisperRuntimeZip(zipPath, dstDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return err
	}
	cleanDst := filepath.Clean(dstDir) + string(os.PathSeparator)
	extractedServer := false
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		low := strings.ToLower(base)
		// Only keep server executable and runtime DLLs flat inside dstDir.
		if low != "whisper-server.exe" && !strings.HasSuffix(low, ".dll") {
			continue
		}
		target := filepath.Clean(filepath.Join(dstDir, base))
		if !strings.HasPrefix(target, cleanDst) {
			return fmt.Errorf("压缩包包含非法路径: %s", f.Name)
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			src.Close()
			return err
		}
		// Allow up to 1 GB per DLL for CUDA runtime libraries (e.g. cublasLt64_12.dll).
		_, copyErr := io.Copy(out, io.LimitReader(src, 1<<30))
		closeErr := out.Close()
		src.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if low == "whisper-server.exe" {
			extractedServer = true
		}
	}
	if !extractedServer {
		return errors.New("运行时压缩包内未找到 whisper-server.exe")
	}
	return nil
}

// Windows Job Object ensures whisper-server.exe never leaks if WinIslandPlus exits or crashes.
var (
	createJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
)

const (
	jobObjectExtendedLimitInfo   = 9
	jobObjectLimitKillOnJobClose = 0x2000
	processCreateNoWindowFlag    = 0x08000000
)

type jobBasicLimitInfo struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobExtendedLimitInfo struct {
	BasicLimitInformation jobBasicLimitInfo
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func attachKillOnCloseJob(proc *os.Process) windows.Handle {
	if proc == nil {
		return 0
	}
	job, _, _ := createJobObjectW.Call(0, 0)
	if job == 0 {
		return 0
	}
	info := jobExtendedLimitInfo{
		BasicLimitInformation: jobBasicLimitInfo{
			LimitFlags: jobObjectLimitKillOnJobClose,
		},
	}
	ok, _, _ := setInformationJobObject.Call(job, jobObjectExtendedLimitInfo, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		windows.CloseHandle(windows.Handle(job))
		return 0
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(proc.Pid))
	if err != nil {
		windows.CloseHandle(windows.Handle(job))
		return 0
	}
	defer windows.CloseHandle(hProc)
	ok, _, _ = assignProcessToJobObject.Call(job, uintptr(hProc))
	if ok == 0 {
		windows.CloseHandle(windows.Handle(job))
		return 0
	}
	return windows.Handle(job)
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

type localWhisperProvider struct {
	assets *localAssetManager
}

// whisperAudioCtxForChunk sizes Whisper's encoder context window (20ms/frame) to match maxChunkSec.
// Avoiding full 30s (1500-frame) padding delivers a ~10-17x CPU speedup on short live chunks.
func whisperAudioCtxForChunk(maxChunkSec float64) int {
	if maxChunkSec <= 0 {
		maxChunkSec = 3.0
	}
	frames := int(math.Ceil(maxChunkSec*50)) + 64
	frames = ((frames + 63) / 64) * 64
	if frames < 256 {
		frames = 256
	}
	if frames > 1500 {
		frames = 1500
	}
	return frames
}

func buildWhisperServerArgs(model string, port, threads int, lang string, maxChunkSec float64) []string {
	if lang == "" {
		lang = "auto"
	}
	ac := whisperAudioCtxForChunk(maxChunkSec)
	return []string{
		"-m", model,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"-t", strconv.Itoa(threads),
		"-l", lang,
		"-ac", strconv.Itoa(ac), // match encoder window to chunk size (~17x faster on CPU)
		"-nf",      // disable 6-pass temperature fallback storms on BGM
		"-bo", "1", // greedy decoding for real-time latency
		"-mc", "0", // drop stale cross-chunk context to prevent BGM hallucination loops
		"-nt",  // skip timestamp tokens
		"-sns", // suppress non-speech tokens
	}
}

func (p *localWhisperProvider) Start(ctx context.Context, cfg config, stream *captionStream) error {
	status := stream.status
	bin := resolvedWhisperBinary(cfg)
	model := resolvedWhisperModel(cfg)
	if !fileExistsNonEmpty(bin) {
		status("缺少本地运行时")
		return errors.New("未找到 whisper-server.exe，请在设置「实时字幕 → 本地模型」中下载")
	}
	if !fileExistsNonEmpty(model) {
		status("缺少本地模型")
		return errors.New("未找到本地 GGML 模型文件，请在设置「实时字幕 → 本地模型」中下载")
	}

	port, err := pickFreeLoopbackPort()
	if err != nil {
		return fmt.Errorf("分配本地端口失败: %w", err)
	}
	threads := max(1, min(16, int(cfg.CaptionLocalThreads)))
	if cfg.CaptionLocalThreads <= 0 {
		threads = int(defaultWhisperThreads())
	}
	lang := strings.TrimSpace(cfg.CaptionSTTLanguage)
	if lang == "" {
		lang = "auto"
	}

	args := buildWhisperServerArgs(model, port, threads, lang, cfg.CaptionMaxChunkSec)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Dir(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: processCreateNoWindowFlag,
	}
	var gpuDetected sync.Mutex
	usingGPU := false
	if stderr, err := cmd.StderrPipe(); err == nil {
		go func() {
			sc := bufio.NewScanner(stderr)
			for sc.Scan() {
				line := strings.ToLower(sc.Text())
				if !strings.Contains(line, "no gpu") && !strings.Contains(line, "found 0") &&
					(strings.Contains(line, "geforce") || strings.Contains(line, "rtx") || strings.Contains(line, "gtx") ||
						strings.Contains(line, "device 0: cuda") || strings.Contains(line, "use gpu = 1") || strings.Contains(line, "ggml_cuda")) {
					gpuDetected.Lock()
					usingGPU = true
					gpuDetected.Unlock()
				}
			}
		}()
	}
	status("正在加载本地模型…")
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 whisper-server.exe 失败: %w", err)
	}
	job := attachKillOnCloseJob(cmd.Process)
	defer func() {
		if job != 0 {
			_ = windows.CloseHandle(job)
		} else if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	prepare := func(ctx context.Context) error {
		return waitForLocalServer(ctx, addr, 35*time.Second)
	}
	runningLabel := func() string {
		gpuDetected.Lock()
		gpu := usingGPU
		gpuDetected.Unlock()
		if gpu {
			return "运行中 (GPU)"
		}
		return "运行中 (CPU)"
	}

	endpoint := "http://" + addr + "/inference"
	client := &http.Client{Timeout: 15 * time.Second}
	return runCaptionRecognition(ctx, cfg, stream, runningLabel, "识别错误", prepare, func(ctx context.Context, wav []byte, lang string) (captionRecognition, error) {
		if lang == "" {
			lang = "auto"
		}
		return postWhisperInference(ctx, client, endpoint, wav, lang)
	})
}

func waitForLocalServer(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
	}
	return errors.New("本地模型服务启动超时")
}

func postWhisperInference(ctx context.Context, client *http.Client, endpoint string, wav []byte, lang string) (captionRecognition, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return captionRecognition{}, err
	}
	if _, err := fw.Write(wav); err != nil {
		return captionRecognition{}, err
	}
	_ = mw.WriteField("temperature", "0.0")
	_ = mw.WriteField("temperature_inc", "0.0")
	_ = mw.WriteField("no_timestamps", "true")
	// verbose_json includes the detected language, so Japanese kanji
	// need not be guessed from the transcript.
	_ = mw.WriteField("response_format", "verbose_json")
	if lang != "" {
		_ = mw.WriteField("language", lang)
	}
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return captionRecognition{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := client.Do(req)
	if err != nil {
		return captionRecognition{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return captionRecognition{}, fmt.Errorf("whisper-server HTTP %d", res.StatusCode)
	}
	var out captionRecognition
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return captionRecognition{}, err
	}
	return out, nil
}
