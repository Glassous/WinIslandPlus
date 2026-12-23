package main

import (
	"image"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

const paletteFadeDur = 520 * time.Millisecond

type songPalette struct {
	hasMedia  bool
	hasArt    bool
	artMix    float32
	cardBase  ui.Color
	glowA     ui.Color
	glowB     ui.Color
	glowC     ui.Color
	accent    ui.Color
	accent2   ui.Color
	titleText ui.Color
	lyricLit  ui.Color
	lyricDim  ui.Color
	lyricNext ui.Color
	subText   ui.Color
	trackBg   ui.Color
	rimLight  ui.Color
	btnHover  ui.Color
	ctrlGlyph ui.Color
}

func defaultSongPalette(hasMedia bool) songPalette {
	return songPalette{
		hasMedia:  hasMedia,
		hasArt:    false,
		artMix:    0,
		cardBase:  black,
		glowA:     mint,
		glowB:     ui.Hex("#6ee7b7"),
		glowC:     ui.Hex("#a7f3d0"),
		accent:    mint,
		accent2:   ui.Hex("#b8f5e0"),
		titleText: white,
		lyricLit:  white,
		lyricDim:  dim,
		lyricNext: lyricNext,
		subText:   dim,
		trackBg:   ui.RGBA(255, 255, 255, 0.18),
		rimLight:  ui.RGBA(255, 255, 255, 0.22),
		btnHover:  white,
		ctrlGlyph: white,
	}
}

func lerpPalette(a, b songPalette, t float32) songPalette {
	t = clamp32(t, 0, 1)
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	return songPalette{
		hasMedia:  b.hasMedia,
		hasArt:    b.hasArt,
		artMix:    a.artMix + (b.artMix-a.artMix)*t,
		cardBase:  a.cardBase.MixOklab(b.cardBase, t),
		glowA:     a.glowA.MixOklab(b.glowA, t),
		glowB:     a.glowB.MixOklab(b.glowB, t),
		glowC:     a.glowC.MixOklab(b.glowC, t),
		accent:    a.accent.MixOklab(b.accent, t),
		accent2:   a.accent2.MixOklab(b.accent2, t),
		titleText: a.titleText.MixOklab(b.titleText, t),
		lyricLit:  a.lyricLit.MixOklab(b.lyricLit, t),
		lyricDim:  a.lyricDim.MixOklab(b.lyricDim, t),
		lyricNext: a.lyricNext.MixOklab(b.lyricNext, t),
		subText:   a.subText.MixOklab(b.subText, t),
		trackBg:   a.trackBg.MixOklab(b.trackBg, t),
		rimLight:  a.rimLight.MixOklab(b.rimLight, t),
		btnHover:  a.btnHover.MixOklab(b.btnHover, t),
		ctrlGlyph: a.ctrlGlyph.MixOklab(b.ctrlGlyph, t),
	}
}

func clamp32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clamp64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// rgbToHSL converts sRGB [0,1] channels to H in [0,360), S in [0,1], L in [0,1].
func rgbToHSL(r, g, b float64) (h, s, l float64) {
	hi := math.Max(r, math.Max(g, b))
	lo := math.Min(r, math.Min(g, b))
	l = (hi + lo) * 0.5
	d := hi - lo
	if d < 1e-6 {
		return 0, 0, l
	}
	if l < 0.5 {
		s = d / (hi + lo)
	} else {
		s = d / (2.0 - hi - lo)
	}
	switch hi {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	return h, s, l
}

func hslToRGB(h, s, l float64) ui.Color {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	s = clamp64(s, 0, 1)
	l = clamp64(l, 0, 1)
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c*0.5
	var r, g, b float64
	switch {
	case h < 60:
		r, g, b = c, x, 0
	case h < 120:
		r, g, b = x, c, 0
	case h < 180:
		r, g, b = 0, c, x
	case h < 240:
		r, g, b = 0, x, c
	case h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return ui.RGB(
		uint8(math.Round(clamp64(r+m, 0, 1)*255)),
		uint8(math.Round(clamp64(g+m, 0, 1)*255)),
		uint8(math.Round(clamp64(b+m, 0, 1)*255)),
	)
}

func srgbLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func relLuminance(c ui.Color) float64 {
	r := srgbLinear(float64(c.R) / 255)
	g := srgbLinear(float64(c.G) / 255)
	b := srgbLinear(float64(c.B) / 255)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func contrastRatio(a, b ui.Color) float64 {
	la, lb := relLuminance(a), relLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// ensureContrast raises c's lightness in HSL until it reaches minRatio against bg.
func ensureContrast(c, bg ui.Color, minRatio float64) ui.Color {
	if contrastRatio(c, bg) >= minRatio {
		return c
	}
	h, s, l := rgbToHSL(float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
	for i := 0; i < 18 && l < 0.96; i++ {
		l += 0.03
		if l > 0.86 && s > 0.55 {
			s *= 0.95
		}
		cand := hslToRGB(h, s, l)
		if contrastRatio(cand, bg) >= minRatio {
			return cand
		}
	}
	return c.MixOklab(white, 0.55)
}

func binDist(a, b, n int) int {
	d := a - b
	if d < 0 {
		d = -d
	}
	if n-d < d {
		return n - d
	}
	return d
}

// extractPalette analyzes album artwork and returns a harmonious, high-contrast
// palette for waveforms, lyrics, controls, and expanded ambient lighting.
func extractPalette(img image.Image) songPalette {
	if img == nil {
		return defaultSongPalette(true)
	}
	b := img.Bounds()
	bw, bh := b.Dx(), b.Dy()
	if bw <= 0 || bh <= 0 {
		return defaultSongPalette(true)
	}

	// Skip thin outer frame borders (e.g. white paper album borders) when image is large enough.
	insetX, insetY := 0, 0
	if bw >= 24 {
		insetX = int(math.Round(float64(bw) * 0.05))
	}
	if bh >= 24 {
		insetY = int(math.Round(float64(bh) * 0.05))
	}
	x0, x1 := b.Min.X+insetX, b.Max.X-insetX
	y0, y1 := b.Min.Y+insetY, b.Max.Y-insetY
	if x1 <= x0 {
		x0, x1 = b.Min.X, b.Max.X
	}
	if y1 <= y0 {
		y0, y1 = b.Min.Y, b.Max.Y
	}

	const (
		grid = 48
		bins = 24
	)
	var (
		sumW   [bins]float64
		sumR   [bins]float64
		sumG   [bins]float64
		sumB   [bins]float64
		rawW   float64
		avgR   float64
		avgG   float64
		avgB   float64
		avgCnt float64
		valid  float64
	)

	sw, sh := x1-x0, y1-y0
	for gy := 0; gy < grid; gy++ {
		py := y0 + (gy*sh)/grid
		if py >= y1 {
			py = y1 - 1
		}
		dy := (float64(gy)+0.5)/grid*2 - 1
		for gx := 0; gx < grid; gx++ {
			px := x0 + (gx*sw)/grid
			if px >= x1 {
				px = x1 - 1
			}
			r16, g16, b16, a16 := img.At(px, py).RGBA()
			if a16 < 0x4000 {
				continue
			}
			a := float64(a16) / 65535.0
			r := clamp64(float64(r16)/65535.0/a, 0, 1)
			g := clamp64(float64(g16)/65535.0/a, 0, 1)
			bl := clamp64(float64(b16)/65535.0/a, 0, 1)
			avgR += r
			avgG += g
			avgB += bl
			avgCnt++
			valid++

			h, s, l := rgbToHSL(r, g, bl)
			// Exclude near-black shadows, near-white paper borders, and neutral grays.
			if l < 0.08 || l > 0.92 || (l > 0.87 && s < 0.35) || s < 0.14 {
				continue
			}
			dx := (float64(gx)+0.5)/grid*2 - 1
			dist2 := math.Min(1, dx*dx+dy*dy)
			centerBoost := 0.72 + 0.28*(1-dist2)
			lightScore := 0.35 + 0.65*(1-math.Min(1, math.Abs(l-0.50)/0.44))
			w := math.Pow(s, 1.15) * lightScore * centerBoost

			idx := int(math.Floor(h/(360.0/bins))) % bins
			sumW[idx] += w
			sumR[idx] += r * w
			sumG[idx] += g * w
			sumB[idx] += bl * w
			rawW += w
		}
	}

	if avgCnt == 0 {
		return defaultSongPalette(true)
	}
	meanR, meanG, meanB := avgR/avgCnt, avgG/avgCnt, avgB/avgCnt
	meanH, meanS, _ := rgbToHSL(meanR, meanG, meanB)

	clusterAvg := func(center int) (h, s, l float64) {
		var w, cr, cg, cb float64
		for off := -1; off <= 1; off++ {
			k := (center + off + bins) % bins
			if off != 0 && sumW[k] < sumW[center]*0.12 {
				continue
			}
			w += sumW[k]
			cr += sumR[k]
			cg += sumG[k]
			cb += sumB[k]
		}
		if w <= 0 {
			return meanH, meanS, 0.5
		}
		return rgbToHSL(cr/w, cg/w, cb/w)
	}

	// Smooth weights across neighboring hue bins so hues on bin borders stay intact.
	var smooth [bins]float64
	for i := 0; i < bins; i++ {
		prev := (i - 1 + bins) % bins
		next := (i + 1) % bins
		smooth[i] = 0.25*sumW[prev] + 0.5*sumW[i] + 0.25*sumW[next]
	}

	// Achromatic / grayscale cover detection.
	if rawW < valid*0.025 {
		sat := math.Min(0.09, meanS*0.8)
		pH := meanH
		if sat < 0.02 {
			pH = 220 // crisp cool silver-pearl for pure grayscale
			sat = 0.04
		}
		return buildPalette(pH, sat, 0.62, math.Mod(pH+28, 360), sat*0.75, 0.50, true)
	}

	primaryBin := 0
	for i := 1; i < bins; i++ {
		if smooth[i] > smooth[primaryBin] {
			primaryBin = i
		}
	}
	pH, pS, pL := clusterAvg(primaryBin)

	secondaryBin := -1
	var secondaryScore float64
	for i := 0; i < bins; i++ {
		if binDist(i, primaryBin, bins) < 3 {
			continue
		}
		if smooth[i] > secondaryScore {
			secondaryScore = smooth[i]
			secondaryBin = i
		}
	}

	var sH, sS, sL float64
	if secondaryBin >= 0 && secondaryScore >= smooth[primaryBin]*0.16 {
		sH, sS, sL = clusterAvg(secondaryBin)
	} else {
		// Monochromatic artwork: craft a harmonious analogous companion hue.
		shift := 34.0
		if pH >= 30 && pH < 200 {
			shift = -32.0
		}
		sH = math.Mod(pH+shift+360, 360)
		sS = clamp64(pS*0.88, 0.28, 0.72)
		sL = clamp64(pL+0.08, 0.42, 0.64)
	}
	return buildPalette(pH, pS, pL, sH, sS, sL, false)
}

func buildPalette(pH, pS, pL, sH, sS, sL float64, grayscale bool) songPalette {
	var cardBase, glowA, glowB, accent, accent2 ui.Color
	if grayscale {
		cardBase = hslToRGB(pH, clamp64(pS, 0.02, 0.07), 0.055)
		glowA = hslToRGB(pH, clamp64(pS*1.1, 0.03, 0.09), 0.40)
		glowB = hslToRGB(sH, clamp64(sS, 0.02, 0.07), 0.30)
		accent = hslToRGB(pH, clamp64(pS, 0.02, 0.08), 0.84)
		accent2 = hslToRGB(sH, clamp64(sS, 0.02, 0.06), 0.68)
	} else {
		cardBase = hslToRGB(pH, clamp64(pS*0.48, 0.18, 0.42), 0.072)
		glowA = hslToRGB(pH, clamp64(pS*1.18, 0.44, 0.86), clamp64(pL, 0.38, 0.54))
		glowB = hslToRGB(sH, clamp64(sS*1.14, 0.40, 0.82), clamp64(sL, 0.35, 0.52))
		accent = hslToRGB(pH, clamp64(pS*1.20, 0.48, 0.82), clamp64(pL+0.12, 0.70, 0.82))
		accent2 = hslToRGB(sH, clamp64(sS*1.14, 0.42, 0.78), clamp64(sL+0.10, 0.67, 0.79))
	}

	accent = ensureContrast(accent, cardBase, 5.4)
	accent2 = ensureContrast(accent2, cardBase, 4.6)

	// Guard against bright ambient glow directly behind text by checking a
	// moderately lit version of cardBase for lyric contrast.
	litSurface := cardBase.MixOklab(glowA, 0.24)
	titleText := white.MixOklab(accent, 0.10)
	lyricLit := ensureContrast(white.MixOklab(accent, 0.58), litSurface, 6.4)
	lyricDim := ensureContrast(ui.Hex("#b8bac6").MixOklab(accent2, 0.26), litSurface, 4.2)
	lyricNextC := ensureContrast(ui.Hex("#9c9eae").MixOklab(accent2, 0.28), litSurface, 3.2)
	subText := ensureContrast(ui.Hex("#b8bac6").MixOklab(accent, 0.24), litSurface, 4.2)

	glowC := glowA.MixOklab(glowB, 0.52).MixOklab(accent, 0.20)
	trackBg := white.MixOklab(accent, 0.25).Alpha(0.18)
	rimLight := white.MixOklab(accent, 0.55)
	btnHover := accent.MixOklab(white, 0.38)
	ctrlGlyph := white.MixOklab(accent, 0.20)

	return songPalette{
		hasMedia:  true,
		hasArt:    true,
		artMix:    1,
		cardBase:  cardBase,
		glowA:     glowA,
		glowB:     glowB,
		glowC:     glowC,
		accent:    accent,
		accent2:   accent2,
		titleText: titleText,
		lyricLit:  lyricLit,
		lyricDim:  lyricDim,
		lyricNext: lyricNextC,
		subText:   subText,
		trackBg:   trackBg,
		rimLight:  rimLight,
		btnHover:  btnHover,
		ctrlGlyph: ctrlGlyph,
	}
}

// buildAmbientArt creates a heavily blurred, gently saturation-boosted 64x64
// texture from album artwork for silky Apple-Music-style ambient card lighting.
func buildAmbientArt(img image.Image) *image.RGBA {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	bw, bh := b.Dx(), b.Dy()
	if bw <= 0 || bh <= 0 {
		return nil
	}

	const sz = 64
	// Trim thin outer borders when large enough so paper frames don't wash out edges.
	src := b
	if bw >= 32 && bh >= 32 {
		ix := int(math.Round(float64(bw) * 0.04))
		iy := int(math.Round(float64(bh) * 0.04))
		src = image.Rect(b.Min.X+ix, b.Min.Y+iy, b.Max.X-ix, b.Max.Y-iy)
	}
	dst := image.NewRGBA(image.Rect(0, 0, sz, sz))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, src, draw.Src, nil)

	// Lift shadows softly and enrich saturation before blurring.
	for i := 0; i < len(dst.Pix); i += 4 {
		r := float64(dst.Pix[i]) / 255
		g := float64(dst.Pix[i+1]) / 255
		bl := float64(dst.Pix[i+2]) / 255
		h, s, l := rgbToHSL(r, g, bl)
		s = clamp64(s*1.42, 0, 0.92)
		l = 0.03 + 0.82*math.Pow(clamp64(l, 0, 1), 0.90)
		c := hslToRGB(h, s, l)
		dst.Pix[i] = c.R
		dst.Pix[i+1] = c.G
		dst.Pix[i+2] = c.B
		dst.Pix[i+3] = 255
	}

	// 3-pass separable box blur (radius 6) approximates a silky Gaussian blur.
	tmp := make([]uint8, len(dst.Pix))
	for pass := 0; pass < 3; pass++ {
		boxBlurPass(dst.Pix, tmp, sz, sz, 6, true)
		boxBlurPass(tmp, dst.Pix, sz, sz, 6, false)
	}
	return dst
}

func boxBlurPass(src, dst []uint8, w, h, radius int, horizontal bool) {
	span := float64(radius*2 + 1)
	if horizontal {
		for y := 0; y < h; y++ {
			row := y * w * 4
			for x := 0; x < w; x++ {
				var sr, sg, sb float64
				for k := -radius; k <= radius; k++ {
					sx := x + k
					if sx < 0 {
						sx = 0
					} else if sx >= w {
						sx = w - 1
					}
					off := row + sx*4
					sr += float64(src[off])
					sg += float64(src[off+1])
					sb += float64(src[off+2])
				}
				out := row + x*4
				dst[out] = uint8(math.Round(sr / span))
				dst[out+1] = uint8(math.Round(sg / span))
				dst[out+2] = uint8(math.Round(sb / span))
				dst[out+3] = 255
			}
		}
		return
	}
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			var sr, sg, sb float64
			for k := -radius; k <= radius; k++ {
				sy := y + k
				if sy < 0 {
					sy = 0
				} else if sy >= h {
					sy = h - 1
				}
				off := (sy*w + x) * 4
				sr += float64(src[off])
				sg += float64(src[off+1])
				sb += float64(src[off+2])
			}
			out := (y*w + x) * 4
			dst[out] = uint8(math.Round(sr / span))
			dst[out+1] = uint8(math.Round(sg / span))
			dst[out+2] = uint8(math.Round(sb / span))
			dst[out+3] = 255
		}
	}
}

func (a *app) updatePalette(t track) {
	now := time.Now()
	var target songPalette
	var nextAmb *ui.Bitmap
	switch {
	case t.title == "":
		target = defaultSongPalette(false)
	case t.art == nil:
		target = defaultSongPalette(true)
	default:
		target = extractPalette(t.art)
		if amb := buildAmbientArt(t.art); amb != nil {
			nextAmb = ui.NewBitmap(amb)
		}
	}
	if !a.paletteInit {
		a.paletteInit = true
		a.paletteFrom = target
		a.paletteTo = target
		a.paletteAt = time.Time{}
		a.ambientPrev = nil
		a.ambient = nextAmb
		return
	}
	cur, _, _ := a.samplePalette(now)
	a.paletteFrom = cur
	a.paletteTo = target
	a.paletteAt = now
	a.ambientPrev = a.ambient
	a.ambient = nextAmb
}

func (a *app) samplePalette(now time.Time) (songPalette, float32, bool) {
	if !a.paletteInit {
		return defaultSongPalette(a.track.title != ""), 1, false
	}
	if a.paletteAt.IsZero() {
		return a.paletteTo, 1, false
	}
	elapsed := now.Sub(a.paletteAt)
	if elapsed >= paletteFadeDur {
		return a.paletteTo, 1, false
	}
	if elapsed <= 0 {
		return a.paletteFrom, 0, true
	}
	raw := clamp32(float32(elapsed)/float32(paletteFadeDur), 0, 1)
	inv := 1 - raw
	t := 1 - inv*inv*inv
	return lerpPalette(a.paletteFrom, a.paletteTo, t), t, true
}

func (a *app) advanceGlow(now time.Time, playing, expanded, active bool) {
	dt := 0.0
	if !a.lastFrame.IsZero() {
		dt = now.Sub(a.lastFrame).Seconds()
		if dt < 0 {
			dt = 0
		} else if dt > 0.05 {
			dt = 0.05
		}
	}
	a.lastFrame = now
	if playing && expanded && active {
		a.glowPhase += dt
	}
}

type islandTheme struct {
	light      bool
	tint       ui.Color // white on dark, black on light for translucent overlays
	text       ui.Color
	textSub    ui.Color
	textMuted  ui.Color
	border     ui.Color
	cardBorder ui.Color
	track      ui.Color
	mint       ui.Color
	warn       ui.Color
	err        ui.Color
	quotaErr   ui.Color
	retrying   ui.Color
	compacting ui.Color
	tool       ui.Color
	done       ui.Color
	idle       ui.Color
	stackBgMix ui.Color
	badgeBg    ui.Color
	dotOutline ui.Color
}

func resolveTaskbarLight(theme string, sysLight bool) bool {
	switch theme {
	case taskbarThemes[2]: // 浅色
		return true
	case taskbarThemes[1]: // 深色
		return false
	default: // 跟随系统
		return sysLight
	}
}

func (a *app) isLightTheme(cfg config) bool {
	if !a.isTaskbarModeNow(cfg) {
		return false
	}
	return resolveTaskbarLight(cfg.TaskbarTheme, a.systemLight)
}

func (a *app) islandTheme(cfg config) islandTheme {
	return islandThemeFor(a.isLightTheme(cfg))
}

func islandThemeFor(light bool) islandTheme {
	if light {
		return islandTheme{
			light:      true,
			tint:       black,
			text:       ui.Hex("#18181b"),
			textSub:    ui.Hex("#52525b"),
			textMuted:  ui.Hex("#6c6c76"),
			border:     ui.RGBA(0, 0, 0, 0.12),
			cardBorder: ui.RGBA(0, 0, 0, 0.10),
			track:      ui.RGBA(0, 0, 0, 0.15),
			mint:       ui.Hex("#047857"),
			warn:       ui.Hex("#b45309"),
			err:        ui.Hex("#dc2626"),
			quotaErr:   ui.Hex("#dc2626"),
			retrying:   ui.Hex("#b45309"),
			compacting: ui.Hex("#7e22ce"),
			tool:       ui.Hex("#6d28d9"),
			done:       ui.Hex("#0369a1"),
			idle:       ui.Hex("#52525b"),
			stackBgMix: ui.Hex("#dfe1e6"),
			badgeBg:    ui.Hex("#e4e4e7"),
			dotOutline: ui.Hex("#f6f7f9"),
		}
	}
	return islandTheme{
		light:      false,
		tint:       white,
		text:       white,
		textSub:    dim,
		textMuted:  lyricNext,
		border:     white.Alpha(0.11),
		cardBorder: white.Alpha(0.08),
		track:      ui.Hex("#3a3a42"),
		mint:       mint,
		warn:       ui.Hex("#ffbf70"),
		err:        ui.Hex("#ff6b6b"),
		quotaErr:   ui.Hex("#ff7a7a"),
		retrying:   ui.Hex("#f59e0b"),
		compacting: ui.Hex("#c084fc"),
		tool:       ui.Hex("#a78bfa"),
		done:       ui.Hex("#7dd3fc"),
		idle:       ui.Hex("#8a8a94"),
		stackBgMix: ui.Hex("#1e1e24"),
		badgeBg:    ui.Hex("#27272d"),
		dotOutline: black,
	}
}

// ensureContrastDark lowers c's lightness in HSL until it reaches minRatio against a light bg.
func ensureContrastDark(c, bg ui.Color, minRatio float64) ui.Color {
	if contrastRatio(c, bg) >= minRatio {
		return c
	}
	h, s, l := rgbToHSL(float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
	for i := 0; i < 20 && l > 0.14; i++ {
		l -= 0.035
		if s < 0.72 && s > 0.12 {
			s = math.Min(0.85, s+0.02)
		}
		cand := hslToRGB(h, s, l)
		if contrastRatio(cand, bg) >= minRatio {
			return cand
		}
	}
	return c.MixOklab(ui.Hex("#18181b"), 0.55)
}

// lightSongPalette adapts a songPalette for readable rendering on a light surface.
func lightSongPalette(p songPalette, bg ui.Color, th islandTheme) songPalette {
	out := p
	out.cardBase = bg
	if !p.hasArt {
		out.accent = th.mint
		out.accent2 = th.mint.MixOklab(th.text, 0.18)
	} else {
		out.accent = ensureContrastDark(p.accent, bg, 4.5)
		out.accent2 = ensureContrastDark(p.accent2, bg, 4.0)
	}
	out.titleText = th.text
	out.lyricLit = th.text
	out.lyricDim = th.textSub
	out.lyricNext = th.textMuted
	out.subText = th.textSub
	out.trackBg = th.track
	out.rimLight = th.border
	out.btnHover = th.text
	out.ctrlGlyph = th.text
	return out
}
