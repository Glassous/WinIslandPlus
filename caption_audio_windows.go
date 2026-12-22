//go:build windows && (amd64 || arm64)

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wasapiRender             = 0
	wasapiConsole            = 0
	wasapiShareModeShared    = 0
	wasapiStreamFlagLoopback = 0x00020000
	wasapiBufferFlagSilent   = 0x2
	waveFormatPCM            = 1
	waveFormatIEEEFloat      = 3
	waveFormatExtensible     = 0xFFFE
	targetSampleRate         = 16000
	vadFrameSamples          = targetSampleRate * 20 / 1000 // 20ms @ 16kHz = 320 samples
	vadStartThreshold        = 0.008
	vadContinueThreshold     = 0.005
	vadMinSpeechMs           = 300
	vadPreRollFrames         = 8                              // 160ms pre-roll
	vadOverlapSamples        = targetSampleRate * 240 / 1000  // 240ms overlap on forced max-chunk cut
	vadFirstChunkSamples     = targetSampleRate * 1200 / 1000 // first API request
	vadPreviewSamples        = targetSampleRate * 800 / 1000
	vadPreviewStep           = targetSampleRate * 600 / 1000
	defaultCaptionSilenceMs  = 320
	defaultCaptionChunkSec   = 2.4
)

var guidKSDATAFORMATSubTypeFloat = windows.GUID{
	Data1: 0x00000003,
	Data2: 0x0000,
	Data3: 0x0010,
	Data4: [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71},
}

// encodeWav16kMono encodes normalized float32 mono samples in [-1, 1] at 16kHz into a standard 16-bit PCM WAV.
func encodeWav16kMono(samples []float32) []byte {
	dataSize := len(samples) * 2
	var buf bytes.Buffer
	buf.Grow(44 + dataSize)
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))               // PCM chunk size
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))                // PCM format
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))                // Mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(targetSampleRate)) // 16kHz
	_ = binary.Write(&buf, binary.LittleEndian, uint32(targetSampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))  // BlockAlign
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16)) // BitsPerSample
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	pcm := make([]byte, dataSize)
	for i, s := range samples {
		if s > 1 {
			s = 1
		} else if s < -1 {
			s = -1
		}
		v := int16(math.Round(float64(s * 32767)))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	buf.Write(pcm)
	return buf.Bytes()
}

// mixDownAndResample converts interleaved raw audio frames into mono 16kHz float32 samples.
func mixDownAndResample(raw []byte, frames, channels, bitsPerSample, srcRate int, isFloat bool) []float32 {
	if frames <= 0 || channels <= 0 || srcRate <= 0 {
		return nil
	}
	bytesPerSample := bitsPerSample / 8
	if bytesPerSample <= 0 || len(raw) < frames*channels*bytesPerSample {
		return nil
	}
	mono := make([]float32, frames)
	for i := 0; i < frames; i++ {
		var sum float32
		base := i * channels * bytesPerSample
		for ch := 0; ch < channels; ch++ {
			off := base + ch*bytesPerSample
			var s float32
			switch {
			case isFloat && bitsPerSample == 32:
				s = math.Float32frombits(binary.LittleEndian.Uint32(raw[off : off+4]))
			case !isFloat && bitsPerSample == 16:
				s = float32(int16(binary.LittleEndian.Uint16(raw[off:off+2]))) / 32768.0
			case !isFloat && bitsPerSample == 24:
				v := int32(raw[off]) | int32(raw[off+1])<<8 | int32(raw[off+2])<<16
				if v&0x800000 != 0 {
					v |= ^0xFFFFFF
				}
				s = float32(v) / 8388608.0
			case !isFloat && bitsPerSample == 32:
				s = float32(int32(binary.LittleEndian.Uint32(raw[off:off+4]))) / 2147483648.0
			}
			sum += s
		}
		mono[i] = sum / float32(channels)
	}
	if srcRate == targetSampleRate {
		return mono
	}
	outLen := int(math.Round(float64(frames) * float64(targetSampleRate) / float64(srcRate)))
	if outLen <= 0 {
		return nil
	}
	out := make([]float32, outLen)
	ratio := float64(frames-1) / float64(max(1, outLen-1))
	for i := 0; i < outLen; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		frac := float32(pos - float64(idx))
		if idx+1 < frames {
			out[i] = mono[idx]*(1-frac) + mono[idx+1]*frac
		} else {
			out[i] = mono[idx]
		}
	}
	return out
}

func frameRMS(samples []float32) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, s := range samples {
		v := float64(s)
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(samples)))
}

// Previews and the final result share the start of an utterance. The
// recognizer can revise incomplete words without adding them to history.
type captionAudio struct {
	samples []float32
	final   bool
}

type vadChunker struct {
	silenceFramesMax, maxChunkSamples        int
	previews                                 bool
	pending, preRoll, utterance              []float32
	silentFrames, speechSamples, nextPreview int
	continuing                               bool
}

func newVADChunker(silenceMs, maxChunkSec float64) *vadChunker {
	if silenceMs < 200 {
		silenceMs = defaultCaptionSilenceMs
	}
	if maxChunkSec < 1.5 {
		maxChunkSec = defaultCaptionChunkSec
	}
	return &vadChunker{
		silenceFramesMax: int(math.Round(silenceMs / 20)),
		maxChunkSamples:  int(math.Round(maxChunkSec * targetSampleRate)),
	}
}

func (v *vadChunker) push(samples []float32) []captionAudio {
	v.pending = append(v.pending, samples...)
	var out []captionAudio
	for len(v.pending) >= vadFrameSamples {
		frame := v.pending[:vadFrameSamples]
		v.pending = v.pending[vadFrameSamples:]
		rms := frameRMS(frame)
		if len(v.utterance) == 0 {
			if rms < vadStartThreshold {
				if len(v.preRoll) == vadPreRollFrames*vadFrameSamples {
					v.preRoll = v.preRoll[:copy(v.preRoll, v.preRoll[vadFrameSamples:])]
				}
				v.preRoll = append(v.preRoll, frame...)
				continue
			}
			v.utterance = append(v.utterance, v.preRoll...)
			v.preRoll = v.preRoll[:0]
			v.nextPreview = vadPreviewSamples
		}
		v.utterance = append(v.utterance, frame...)
		if rms < vadContinueThreshold {
			v.silentFrames++
		} else {
			v.silentFrames = 0
			v.speechSamples += vadFrameSamples
		}
		limit := v.maxChunkSamples
		if !v.previews && !v.continuing {
			limit = min(limit, vadFirstChunkSamples)
		}
		quiet := v.silentFrames >= v.silenceFramesMax
		if !quiet && len(v.utterance) < limit {
			if v.previews && len(v.utterance) >= v.nextPreview && v.silentFrames <= 5 && v.silentFrames+5 < v.silenceFramesMax &&
				limit-len(v.utterance) >= targetSampleRate/5 && v.speechSamples >= targetSampleRate*vadMinSpeechMs/1000 {
				out = append(out, captionAudio{samples: append([]float32(nil), v.utterance...)})
				v.nextPreview = len(v.utterance) + vadPreviewStep
			}
			continue
		}
		// Do not transcribe the overlap again when the stream stops at a cut.
		if v.speechSamples >= targetSampleRate/10 && len(v.utterance) >= targetSampleRate*vadMinSpeechMs/1000 {
			out = append(out, captionAudio{samples: v.utterance, final: true})
		}
		v.continuing = !quiet && v.silentFrames == 0
		if v.continuing {
			v.utterance = append([]float32(nil), v.utterance[len(v.utterance)-vadOverlapSamples:]...)
			v.nextPreview = vadPreviewSamples
		} else {
			v.utterance = nil
		}
		v.silentFrames, v.speechSamples = 0, 0
	}
	return out
}

// A loopback endpoint can stop delivering packets altogether on pause.
// End the last utterance even if no silent buffer ever arrives.
func (v *vadChunker) flush() []captionAudio {
	if len(v.utterance) == 0 {
		return nil
	}
	return v.push(make([]float32, (v.silenceFramesMax-v.silentFrames)*vadFrameSamples))
}

func parseWaveFormat(ptr uintptr) (rate, channels, bits int, isFloat bool, ok bool) {
	if ptr == 0 {
		return 0, 0, 0, false, false
	}
	var head [18]byte
	rtlMoveMemory.Call(uintptr(unsafe.Pointer(&head[0])), ptr, uintptr(len(head)))
	tag := binary.LittleEndian.Uint16(head[0:2])
	channels = int(binary.LittleEndian.Uint16(head[2:4]))
	rate = int(binary.LittleEndian.Uint32(head[4:8]))
	bits = int(binary.LittleEndian.Uint16(head[14:16]))
	switch tag {
	case waveFormatIEEEFloat:
		isFloat = true
	case waveFormatPCM:
		isFloat = false
	case waveFormatExtensible:
		var raw [40]byte
		rtlMoveMemory.Call(uintptr(unsafe.Pointer(&raw[0])), ptr, uintptr(len(raw)))
		var g windows.GUID
		g.Data1 = binary.LittleEndian.Uint32(raw[24:28])
		g.Data2 = binary.LittleEndian.Uint16(raw[28:30])
		g.Data3 = binary.LittleEndian.Uint16(raw[30:32])
		copy(g.Data4[:], raw[32:40])
		isFloat = g == guidKSDATAFORMATSubTypeFloat
	default:
		return 0, 0, 0, false, false
	}
	return rate, channels, bits, isFloat, rate > 0 && channels > 0 && bits > 0
}

// runWASAPILoopback captures system output audio until ctx is cancelled, emitting 16kHz mono PCM chunks.
func runWASAPILoopback(ctx context.Context, cfg config, stream *captionStream, onChunk func(captionJob), onStatus func(string)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := coInitializeEx.Call(0, coinitMultithreaded)
	if int32(hr) >= 0 {
		defer coUninitialize.Call()
	}

	clsidEnum, _ := windows.GUIDFromString("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidEnum, _ := windows.GUIDFromString("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	iidAudioClient, _ := windows.GUIDFromString("{1CB9AD4C-DBFA-4c32-B178-C2F568A703B2}")
	iidCaptureClient, _ := windows.GUIDFromString("{C8ADBD64-E71E-48a0-A4DE-185C395CD317}")

	for ctx.Err() == nil {
		vad := newVADChunker(cfg.CaptionSilenceMs, cfg.CaptionMaxChunkSec)
		vad.previews = cfg.CaptionEngine == captionEngines[1]
		err := captureLoopOnce(ctx, clsidEnum, iidEnum, iidAudioClient, iidCaptureClient, vad, stream, onChunk, onStatus)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			onStatus("音频重连中…")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(1200 * time.Millisecond):
		}
	}
	return nil
}

func captureLoopOnce(
	ctx context.Context,
	clsidEnum, iidEnum, iidAudioClient, iidCaptureClient windows.GUID,
	vad *vadChunker,
	stream *captionStream,
	onChunk func(captionJob),
	onStatus func(string),
) error {
	var enumerator *object
	hr, _, _ := coCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidEnum)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidEnum)),
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if int32(hr) < 0 || enumerator == nil {
		return errors.New("无法创建音频设备枚举器")
	}
	defer enumerator.release()

	var device *object
	hr, _, _ = syscall.SyscallN(
		enumerator.vt[4], // GetDefaultAudioEndpoint
		uintptr(unsafe.Pointer(enumerator)),
		wasapiRender,
		wasapiConsole,
		uintptr(unsafe.Pointer(&device)),
	)
	if int32(hr) < 0 || device == nil {
		return errors.New("未找到默认音频输出设备")
	}
	defer device.release()

	var client *object
	hr, _, _ = syscall.SyscallN(
		device.vt[3], // Activate
		uintptr(unsafe.Pointer(device)),
		uintptr(unsafe.Pointer(&iidAudioClient)),
		clsctxAll,
		0,
		uintptr(unsafe.Pointer(&client)),
	)
	if int32(hr) < 0 || client == nil {
		return errors.New("无法激活 WASAPI 音频客户端")
	}
	defer client.release()

	var fmtPtr uintptr
	hr, _, _ = syscall.SyscallN(
		client.vt[8], // GetMixFormat
		uintptr(unsafe.Pointer(client)),
		uintptr(unsafe.Pointer(&fmtPtr)),
	)
	if int32(hr) < 0 || fmtPtr == 0 {
		return errors.New("无法读取音频混音格式")
	}
	defer coTaskMemFree.Call(fmtPtr)

	rate, channels, bits, isFloat, ok := parseWaveFormat(fmtPtr)
	if !ok {
		return errors.New("不支持的系统音频混音格式")
	}

	const hnsBuffer = 10_000_000 // 1 second in 100ns units
	hr, _, _ = syscall.SyscallN(
		client.vt[3], // Initialize
		uintptr(unsafe.Pointer(client)),
		wasapiShareModeShared,
		wasapiStreamFlagLoopback,
		hnsBuffer,
		0,
		fmtPtr,
		0,
	)
	if int32(hr) < 0 {
		return errors.New("WASAPI 回环初始化失败")
	}

	var capture *object
	hr, _, _ = syscall.SyscallN(
		client.vt[14], // GetService
		uintptr(unsafe.Pointer(client)),
		uintptr(unsafe.Pointer(&iidCaptureClient)),
		uintptr(unsafe.Pointer(&capture)),
	)
	if int32(hr) < 0 || capture == nil {
		return errors.New("无法获取 IAudioCaptureClient")
	}
	defer capture.release()

	hr, _, _ = syscall.SyscallN(client.vt[10], uintptr(unsafe.Pointer(client))) // Start
	if int32(hr) < 0 {
		return errors.New("无法启动音频回环采集")
	}
	defer syscall.SyscallN(client.vt[11], uintptr(unsafe.Pointer(client))) // Stop

	onStatus("运行中")
	bytesPerFrame := channels * (bits / 8)
	epoch := stream.epoch.Load()
	var lastPacket time.Time
	deliver := func(chunks []captionAudio) {
		for _, chunk := range chunks {
			onChunk(captionJob{captionAudio: chunk, epoch: epoch})
		}
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		for {
			var packetFrames uint32
			hr, _, _ = syscall.SyscallN(
				capture.vt[5], // GetNextPacketSize
				uintptr(unsafe.Pointer(capture)),
				uintptr(unsafe.Pointer(&packetFrames)),
			)
			if int32(hr) < 0 {
				return errors.New("音频流已断开")
			}
			if current := stream.epoch.Load(); current != epoch {
				epoch = current
				*vad = vadChunker{silenceFramesMax: vad.silenceFramesMax, maxChunkSamples: vad.maxChunkSamples, previews: vad.previews}
				lastPacket = time.Time{}
			}
			if packetFrames == 0 {
				if !lastPacket.IsZero() && time.Since(lastPacket) >= time.Duration(vad.silenceFramesMax)*20*time.Millisecond {
					deliver(vad.flush())
					lastPacket = time.Time{}
				}
				break
			}
			var (
				dataPtr    uintptr
				framesRead uint32
				flags      uint32
				devPos     uint64
				qpcPos     uint64
			)
			hr, _, _ = syscall.SyscallN(
				capture.vt[3], // GetBuffer
				uintptr(unsafe.Pointer(capture)),
				uintptr(unsafe.Pointer(&dataPtr)),
				uintptr(unsafe.Pointer(&framesRead)),
				uintptr(unsafe.Pointer(&flags)),
				uintptr(unsafe.Pointer(&devPos)),
				uintptr(unsafe.Pointer(&qpcPos)),
			)
			if int32(hr) < 0 {
				return errors.New("读取音频缓冲失败")
			}
			var mono []float32
			if flags&wasapiBufferFlagSilent != 0 || dataPtr == 0 {
				outLen := int(math.Round(float64(framesRead) * float64(targetSampleRate) / float64(rate)))
				if outLen > 0 {
					mono = make([]float32, outLen)
				}
			} else {
				rawLen := int(framesRead) * bytesPerFrame
				copied := make([]byte, rawLen)
				if rawLen > 0 {
					rtlMoveMemory.Call(uintptr(unsafe.Pointer(&copied[0])), dataPtr, uintptr(rawLen))
				}
				mono = mixDownAndResample(copied, int(framesRead), channels, bits, rate, isFloat)
			}
			syscall.SyscallN(capture.vt[4], uintptr(unsafe.Pointer(capture)), uintptr(framesRead)) // ReleaseBuffer

			if len(mono) > 0 && !stream.paused.Load() {
				lastPacket = time.Now()
				deliver(vad.push(mono))
			}
		}
	}
}
