//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

type miniFaviconCache struct {
	mu      sync.Mutex
	bitmaps map[string]*ui.Bitmap
	pending map[string]bool
	failed  map[string]time.Time
}

func newMiniFaviconCache() *miniFaviconCache {
	return &miniFaviconCache{
		bitmaps: make(map[string]*ui.Bitmap),
		pending: make(map[string]bool),
		failed:  make(map[string]time.Time),
	}
}

func miniSiteHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Hostname()))
}

func (fc *miniFaviconCache) getOrFetch(a *app, rawURL string) *ui.Bitmap {
	if fc == nil {
		return nil
	}
	host := miniSiteHost(rawURL)
	if host == "" {
		return nil
	}
	fc.mu.Lock()
	if bmp, ok := fc.bitmaps[host]; ok {
		fc.mu.Unlock()
		return bmp
	}
	if fc.pending[host] {
		fc.mu.Unlock()
		return nil
	}
	if failedAt, ok := fc.failed[host]; ok && time.Since(failedAt) < 10*time.Minute {
		fc.mu.Unlock()
		return nil
	}
	fc.pending[host] = true
	fc.mu.Unlock()

	useSysProxy := true
	if a != nil {
		useSysProxy = a.cfg.MiniWinUseSystemProxy
	}

	go func() {
		img := fetchSiteFaviconImage(host, useSysProxy)
		if img == nil {
			fc.mu.Lock()
			delete(fc.pending, host)
			fc.failed[host] = time.Now()
			fc.mu.Unlock()
			return
		}
		if a == nil || a.win == nil || a.win.IsDestroyed() {
			return
		}
		a.win.Update(func() {
			bmp := ui.NewBitmap(img)
			fc.mu.Lock()
			delete(fc.pending, host)
			if bmp != nil {
				fc.bitmaps[host] = bmp
			}
			fc.mu.Unlock()
			if a.win != nil && !a.win.IsDestroyed() {
				a.win.Invalidate()
			}
			if a.miniWins != nil {
				a.miniWins.invalidateNewTabs()
			}
		})
	}()
	return nil
}

func miniFaviconHTTPClient(useSysProxy bool) *http.Client {
	tr := &http.Transport{
		DisableKeepAlives: true,
	}
	if useSysProxy {
		sp := detectSystemProxy()
		if sp.Server != "" {
			raw := sp.Server
			if !strings.Contains(raw, "://") {
				raw = "http://" + raw
			}
			if pu, err := url.Parse(raw); err == nil {
				tr.Proxy = http.ProxyURL(pu)
			}
		} else {
			tr.Proxy = http.ProxyFromEnvironment
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   4 * time.Second,
	}
}

func fetchSiteFaviconImage(host string, useSysProxy bool) image.Image {
	client := miniFaviconHTTPClient(useSysProxy)
	candidates := []string{
		"https://" + host + "/favicon.ico",
		"https://www.google.com/s2/favicons?domain=" + url.QueryEscape(host) + "&sz=64",
		"https://icons.duckduckgo.com/ip3/" + url.PathEscape(host) + ".ico",
	}
	for _, endpoint := range candidates {
		req, err := http.NewRequest(http.MethodGet, endpoint, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/135.0.0.0 Safari/537.36")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || len(data) < 16 {
			continue
		}
		if img := decodeFaviconBytes(data); img != nil {
			return img
		}
	}
	return nil
}

func decodeFaviconBytes(data []byte) image.Image {
	if img, _, err := image.Decode(bytes.NewReader(data)); err == nil && img != nil {
		b := img.Bounds()
		if b.Dx() >= 8 && b.Dy() >= 8 {
			return img
		}
	}
	return decodeICOImage(data)
}

// decodeICOImage decodes Windows .ico files containing either embedded PNG frames or
// 32-bit/24-bit BGRA DIB bitmaps, selecting the largest valid entry.
func decodeICOImage(data []byte) image.Image {
	if len(data) < 6 {
		return nil
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || (typ != 1 && typ != 2) || count <= 0 || count > 64 {
		return nil
	}
	if len(data) < 6+count*16 {
		return nil
	}

	var best image.Image
	bestArea := 0
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(data[off])
		if w == 0 {
			w = 256
		}
		h := int(data[off+1])
		if h == 0 {
			h = 256
		}
		size := int(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if size <= 0 || imgOff < 0 || imgOff+size > len(data) {
			continue
		}
		chunk := data[imgOff : imgOff+size]
		var img image.Image
		if len(chunk) >= 8 && string(chunk[:8]) == "\x89PNG\r\n\x1a\n" {
			if decoded, _, err := image.Decode(bytes.NewReader(chunk)); err == nil {
				img = decoded
			}
		} else {
			img = decodeICODIB(chunk, w, h)
		}
		if img != nil {
			area := img.Bounds().Dx() * img.Bounds().Dy()
			if area > bestArea {
				best = img
				bestArea = area
			}
		}
	}
	return best
}

func decodeICODIB(chunk []byte, entryW, entryH int) image.Image {
	if len(chunk) < 40 {
		return nil
	}
	hdrSize := int(binary.LittleEndian.Uint32(chunk[0:4]))
	if hdrSize < 40 || hdrSize > len(chunk) {
		return nil
	}
	w := int(int32(binary.LittleEndian.Uint32(chunk[4:8])))
	h2 := int(int32(binary.LittleEndian.Uint32(chunk[8:12])))
	bpp := int(binary.LittleEndian.Uint16(chunk[14:16]))
	comp := binary.LittleEndian.Uint32(chunk[16:20])
	if comp != 0 || (bpp != 32 && bpp != 24) {
		return nil
	}
	if w <= 0 {
		w = entryW
	}
	h := h2 / 2
	if h < 0 {
		h = -h
	}
	if h <= 0 {
		h = entryH
	}
	if w <= 0 || h <= 0 || w > 256 || h > 256 {
		return nil
	}
	stride := ((w*bpp + 31) / 32) * 4
	pixOff := hdrSize
	if pixOff+stride*h > len(chunk) {
		return nil
	}
	rgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Check if 32-bit ICO actually contains non-zero alpha; if all 0, fall back to opaque.
	anyAlpha := false
	if bpp == 32 {
		for y := 0; y < h; y++ {
			row := chunk[pixOff+y*stride : pixOff+(y+1)*stride]
			for x := 0; x < w; x++ {
				if row[x*4+3] != 0 {
					anyAlpha = true
					break
				}
			}
			if anyAlpha {
				break
			}
		}
	}
	for y := 0; y < h; y++ {
		srcY := h - 1 - y
		row := chunk[pixOff+srcY*stride : pixOff+(srcY+1)*stride]
		for x := 0; x < w; x++ {
			if bpp == 32 {
				b, g, r, a := row[x*4], row[x*4+1], row[x*4+2], row[x*4+3]
				if !anyAlpha {
					a = 255
				}
				rgba.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
			} else {
				b, g, r := row[x*3], row[x*3+1], row[x*3+2]
				rgba.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
			}
		}
	}
	return rgba
}
