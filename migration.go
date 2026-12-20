package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Read existing settings only when no native configuration exists. Startup
// is intentionally absent: Windows, not the legacy JSON, owns this flag.
func migrate(cfg config) (config, error) {
	var old struct {
		Placement, PillRightStyle, Size                                                string
		CustomPillWidth, IdleCollapseSeconds, AnchorXRatio, AnchorYRatio               float64
		Persistent, AutoCollapseOnPause, IdleCollapse, DshEnabled, LyricsWordHighlight bool
	}
	old.DshEnabled = true
	old.LyricsWordHighlight = true
	old.AutoCollapseOnPause = true
	b, e := os.ReadFile(filepath.Join(root, "settings.json"))
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return cfg, e
	}
	if e == nil {
		if err := json.Unmarshal(b, &old); err != nil {
			return cfg, err
		}
		cfg.Placement = placements[map[string]int{"TopLeft": 1, "TopRight": 2, "BottomCenter": 3, "Custom": 4}[old.Placement]]
		cfg.Style = styles[map[string]int{"Spectrum": 1, "ProgressRing": 2}[old.PillRightStyle]]
		cfg.Persistent = old.Persistent
		cfg.PauseCollapse = old.AutoCollapseOnPause
		cfg.IdleCollapse = old.IdleCollapse
		cfg.IdleSeconds = max(2, min(60, old.IdleCollapseSeconds))
		cfg.DshEnabled = old.DshEnabled
		cfg.Highlight = old.LyricsWordHighlight
		cfg.AnchorX = max(0, min(1, old.AnchorXRatio))
		cfg.AnchorY = max(0, min(1, old.AnchorYRatio))
		switch old.Size {
		case "Small":
			cfg.PillWidth = 64
		case "Large":
			cfg.PillWidth = 76
		case "Custom":
			cfg.PillWidth = max(60, min(96, old.CustomPillWidth))
		}
	}
	var offsets struct {
		Players map[string]float64
		Entries map[string]struct {
			Title, Artist       string
			OffsetMs, UpdatedMs float64
		}
	}
	if readJSON(filepath.Join(root, "lyrics-offsets.json"), 4<<20, &offsets) {
		for k, n := range offsets.Players {
			cfg.Offset[k] = int(max(-5000, min(5000, n)))
		}
		latest := map[string]float64{}
		for _, v := range offsets.Entries {
			k := legacyKey(v.Title, v.Artist)
			if v.UpdatedMs >= latest[k] {
				cfg.Offset[k] = int(max(-5000, min(5000, v.OffsetMs)))
				latest[k] = v.UpdatedMs
			}
		}
	}
	return cfg, nil
}
func legacyKey(title, artist string) string { return "old\x00" + norm(title) + "\x00" + norm(artist) }
func (c config) songOffset(t track) int {
	if n, ok := c.Offset[t.song()]; ok {
		return n
	}
	return c.Offset[legacyKey(t.title, t.artist)]
}
func (c config) playerOffset(t track) int {
	if n, ok := c.Offset[t.player]; ok {
		return n
	}
	return c.Offset[strings.ToLower(t.player)]
}
