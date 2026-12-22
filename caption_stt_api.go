//go:build windows && (amd64 || arm64)

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

type apiSTTProvider struct{}

func (p *apiSTTProvider) Start(ctx context.Context, cfg config, stream *captionStream) error {
	status := stream.status
	base := normOpenAIBaseURL(cfg.CaptionSTTBaseURL)
	model := strings.TrimSpace(cfg.CaptionSTTModel)
	if base == "" || model == "" {
		status("配置缺失")
		return errors.New("请先在设置中填写 STT API Base URL 和模型名")
	}

	endpoint := base + "/audio/transcriptions"
	client := newCaptionHTTPClient(15 * time.Second)
	defer client.CloseIdleConnections()
	return runCaptionRecognition(ctx, cfg, stream, func() string { return "运行中" }, "STT 请求失败", nil, func(ctx context.Context, wav []byte, lang string) (captionRecognition, error) {
		return postOpenAISTT(ctx, client, endpoint, cfg.CaptionSTTAPIKey, model, lang, wav)
	})
}

func postOpenAISTT(ctx context.Context, client *http.Client, endpoint, apiKey, model, language string, wav []byte) (captionRecognition, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return captionRecognition{}, err
	}
	if _, err := fw.Write(wav); err != nil {
		return captionRecognition{}, err
	}
	_ = mw.WriteField("model", model)
	_ = mw.WriteField("response_format", "json")
	if lang := strings.TrimSpace(language); lang != "" {
		_ = mw.WriteField("language", lang)
	}
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return captionRecognition{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := client.Do(req)
	if err != nil {
		return captionRecognition{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return captionRecognition{}, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 160 {
			msg = msg[:160] + "…"
		}
		return captionRecognition{}, fmt.Errorf("STT HTTP %d: %s", res.StatusCode, sanitizeSummary(msg, 160))
	}
	var out captionRecognition
	if err := json.Unmarshal(raw, &out); err != nil {
		return captionRecognition{}, fmt.Errorf("STT 响应解析失败: %w", err)
	}
	return out, nil
}
