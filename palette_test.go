package main

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func solidArt(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func splitArtWithBorder(w, h, border int, top, bottom, frame color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < border || y < border || x >= w-border || y >= h-border {
				img.SetRGBA(x, y, frame)
			} else if y < h/2 {
				img.SetRGBA(x, y, top)
			} else {
				img.SetRGBA(x, y, bottom)
			}
		}
	}
	return img
}

func TestExtractPaletteBadlandsDualTone(t *testing.T) {
	// Teal sky + dusty rose lower half with thick off-white paper border.
	art := splitArtWithBorder(
		156, 156, 8,
		color.RGBA{92, 174, 182, 255},
		color.RGBA{204, 128, 152, 255},
		color.RGBA{238, 236, 232, 255},
	)
	pal := extractPalette(art)
	if !pal.hasMedia || !pal.hasArt || pal.artMix != 1 {
		t.Fatalf("expected active album palette, got %+v", pal)
	}
	h1, s1, _ := rgbToHSL(float64(pal.accent.R)/255, float64(pal.accent.G)/255, float64(pal.accent.B)/255)
	h2, s2, _ := rgbToHSL(float64(pal.accent2.R)/255, float64(pal.accent2.G)/255, float64(pal.accent2.B)/255)
	if s1 < 0.25 || s2 < 0.25 {
		t.Fatalf("expected saturated dual accents (ignored white border), got h1=%.1f s1=%.2f, h2=%.1f s2=%.2f", h1, s1, h2, s2)
	}
	diff := math.Abs(h1 - h2)
	if diff > 180 {
		diff = 360 - diff
	}
	if diff < 60 {
		t.Fatalf("expected distinct dual-tone hues, got h1=%.1f h2=%.1f (diff=%.1f)", h1, h2, diff)
	}
	if r := contrastRatio(pal.lyricLit, pal.cardBase); r < 7.0 {
		t.Fatalf("expected high-contrast lyricLit against cardBase, got %.2f", r)
	}
	if r := contrastRatio(pal.accent, pal.cardBase); r < 5.0 {
		t.Fatalf("expected readable accent against cardBase, got %.2f", r)
	}
}

func TestExtractPaletteContrastOnExtremeCovers(t *testing.T) {
	cases := []struct {
		name string
		art  *image.RGBA
	}{
		{"deep navy", solidArt(156, 156, color.RGBA{12, 22, 72, 255})},
		{"bright yellow", solidArt(156, 156, color.RGBA{252, 240, 120, 255})},
		{"pure black", solidArt(156, 156, color.RGBA{4, 4, 5, 255})},
		{"pure white", solidArt(156, 156, color.RGBA{252, 252, 252, 255})},
		{"crimson", solidArt(156, 156, color.RGBA{185, 24, 48, 255})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pal := extractPalette(tc.art)
			if !pal.hasArt {
				t.Fatal("expected hasArt=true")
			}
			litSurface := pal.cardBase.MixOklab(pal.glowA, 0.24)
			if r := contrastRatio(pal.lyricLit, litSurface); r < 6.0 {
				t.Fatalf("lyricLit contrast too low on %s: %.2f", tc.name, r)
			}
			if r := contrastRatio(pal.accent, pal.cardBase); r < 5.0 {
				t.Fatalf("accent contrast too low on %s: %.2f", tc.name, r)
			}
		})
	}
}

func TestExtractPaletteGrayscaleStaysNeutral(t *testing.T) {
	art := solidArt(156, 156, color.RGBA{130, 130, 130, 255})
	pal := extractPalette(art)
	_, s, _ := rgbToHSL(float64(pal.accent.R)/255, float64(pal.accent.G)/255, float64(pal.accent.B)/255)
	if s > 0.12 {
		t.Fatalf("expected restrained neutral saturation for grayscale cover, got %.2f (accent=%+v)", s, pal.accent)
	}
}

func TestExtractPaletteNoMediaAndNoArt(t *testing.T) {
	a := &app{}
	a.updatePalette(track{})
	pal, _, fading := a.samplePalette(time.Now())
	if pal.hasMedia || pal.hasArt || pal.artMix != 0 || fading {
		t.Fatalf("expected clean hidden glow with no media, got pal=%+v fading=%v", pal, fading)
	}
	if a.ambient != nil {
		t.Fatal("expected nil ambient bitmap with no media")
	}
	a.updatePalette(track{title: "NoCoverSong", artist: "Artist"})
	if a.paletteTo.hasArt || a.paletteTo.artMix != 0 || a.ambient != nil {
		t.Fatalf("expected no album glow when track has no artwork, got %+v", a.paletteTo)
	}
}

func TestBuildAmbientArtSmoothsEdges(t *testing.T) {
	art := splitArtWithBorder(
		156, 156, 0,
		color.RGBA{255, 80, 90, 255},
		color.RGBA{40, 180, 255, 255},
		color.RGBA{},
	)
	amb := buildAmbientArt(art)
	if amb == nil || amb.Bounds().Dx() != 64 || amb.Bounds().Dy() != 64 {
		t.Fatalf("expected 64x64 ambient image, got %v", amb)
	}
	top := amb.RGBAAt(32, 30)
	bot := amb.RGBAAt(32, 33)
	if math.Abs(float64(int(top.R)-int(bot.R))) > 90 {
		t.Fatalf("expected soft vertical transition after blur, got top=%+v bot=%+v", top, bot)
	}
}

func TestAdvanceGlowDynamicVsStatic(t *testing.T) {
	a := &app{}
	base := time.Now()
	a.advanceGlow(base, true, true, true)
	a.advanceGlow(base.Add(20*time.Millisecond), true, true, true)
	playingPhase := a.glowPhase
	if playingPhase <= 0 {
		t.Fatalf("expected glowPhase to advance while playing and expanded, got %v", playingPhase)
	}

	// Paused: glowPhase must freeze strictly (static light pose).
	a.advanceGlow(base.Add(40*time.Millisecond), false, true, true)
	a.advanceGlow(base.Add(60*time.Millisecond), false, true, true)
	if a.glowPhase != playingPhase {
		t.Fatalf("expected glowPhase frozen while paused: got %v want %v", a.glowPhase, playingPhase)
	}

	// No media / inactive: glowPhase must stay frozen.
	a.advanceGlow(base.Add(80*time.Millisecond), true, true, false)
	if a.glowPhase != playingPhase {
		t.Fatalf("expected glowPhase frozen when inactive: got %v want %v", a.glowPhase, playingPhase)
	}
}

func TestLerpPaletteEndpoints(t *testing.T) {
	p0 := defaultSongPalette(false)
	p1 := extractPalette(solidArt(80, 80, color.RGBA{220, 90, 120, 255}))
	if got := lerpPalette(p0, p1, 0); got != p0 {
		t.Fatal("expected t=0 to return source palette")
	}
	if got := lerpPalette(p0, p1, 1); got != p1 {
		t.Fatal("expected t=1 to return target palette")
	}
	mid := lerpPalette(p0, p1, 0.5)
	if mid.artMix <= 0 || mid.artMix >= 1 {
		t.Fatalf("expected interpolated artMix, got %v", mid.artMix)
	}
	if mid.accent == (ui.Color{}) {
		t.Fatal("expected valid midpoint accent color")
	}
}
