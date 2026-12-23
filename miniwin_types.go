package main

import (
	"math"
	"net/url"
	"strings"
)

const (
	miniMaxWindows            = 6
	miniHeaderH               = 0  // True borderless card: webpage fills 100% of the rounded card
	miniTopGutter             = 32 // Transparent top space above the card for the external floating handle
	miniHandleHitW            = 76
	miniHandleHitH            = 22
	miniCornerRadius          = 20
	miniCompactRadius         = 15
	miniShadowPad             = 16
	miniMinContentW           = 260
	miniMinContentH           = 190
	miniCompactArea           = 21200.0
	miniCompactMinW           = 110
	miniCompactMaxW           = 200
	miniCompactMinH           = 100
	miniCompactMaxH           = 204
	miniCompactSnapEnterRatio = 0.78
	miniCompactSnapExitRatio  = 0.86
	miniCornerHitSize         = 26
	miniCornerLongMs          = 260
	miniDragThreshold         = 5.0
	miniWorkAreaMargin        = 18
	miniIslandAvoidTop        = 56
	miniDesktopRefWidth       = 1120.0
	miniMobileRefWidth        = 410.0
	miniMobileUserAgent       = "Mozilla/5.0 (Linux; Android 15; Pixel 9 Pro) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Mobile Safari/537.36"
)

type miniRatioPreset struct {
	ID       string
	Label    string
	W        float64
	H        float64
	Portrait bool
	Widths   [3]int // content widths for 小 / 中 / 大
}

func (p miniRatioPreset) ratio() float64 {
	if p.H <= 0 {
		return 1.6
	}
	return p.W / p.H
}

var miniRatioPresets = []miniRatioPreset{
	{ID: "16:10", Label: "16:10", W: 16, H: 10, Portrait: false, Widths: [3]int{440, 560, 720}},
	{ID: "16:9", Label: "16:9", W: 16, H: 9, Portrait: false, Widths: [3]int{460, 600, 760}},
	{ID: "4:3", Label: "4:3", W: 4, H: 3, Portrait: false, Widths: [3]int{420, 540, 680}},
	{ID: "9:16", Label: "9:16", W: 9, H: 16, Portrait: true, Widths: [3]int{300, 360, 420}},
}

var (
	miniSizeTiers     = []string{"小", "中", "大"}
	miniUAModes       = []string{"自动", "桌面", "移动"}
	miniSearchEngines = []string{"Google", "Bing", "百度"}
)

type miniSearchEngine struct {
	Name        string `json:"name"`
	URLTemplate string `json:"urlTemplate"`
}

func builtinMiniSearchEngines() []miniSearchEngine {
	return []miniSearchEngine{
		{Name: "Google", URLTemplate: "https://www.google.com/search?q=%s"},
		{Name: "Bing", URLTemplate: "https://www.bing.com/search?q=%s"},
		{Name: "百度", URLTemplate: "https://www.baidu.com/s?wd=%s"},
	}
}

// allMiniSearchEngines merges built-in engines (Google default first) with valid user custom engines.
func allMiniSearchEngines(custom []miniSearchEngine) []miniSearchEngine {
	out := builtinMiniSearchEngines()
	seen := make(map[string]bool, len(out)+len(custom))
	for _, e := range out {
		seen[strings.ToLower(e.Name)] = true
	}
	for _, e := range custom {
		name := strings.TrimSpace(e.Name)
		tpl := strings.TrimSpace(e.URLTemplate)
		if name == "" || tpl == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, miniSearchEngine{Name: name, URLTemplate: tpl})
	}
	return out
}

func allMiniSearchEngineNames(custom []miniSearchEngine) []string {
	all := allMiniSearchEngines(custom)
	names := make([]string, len(all))
	for i, e := range all {
		names[i] = e.Name
	}
	return names
}

func cloneMiniSearchEngines(src []miniSearchEngine) []miniSearchEngine {
	if len(src) == 0 {
		return nil
	}
	return append([]miniSearchEngine(nil), src...)
}

type miniWinSite struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// miniWinSiteSize remembers the last expanded aspect ratio and dimensions for a website host.
type miniWinSiteSize struct {
	RatioID string `json:"ratioId"`
	W       int    `json:"w"`
	H       int    `json:"h"`
}

func cloneMiniWinSiteSizes(src map[string]miniWinSiteSize) map[string]miniWinSiteSize {
	if len(src) == 0 {
		return map[string]miniWinSiteSize{}
	}
	dst := make(map[string]miniWinSiteSize, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func defaultMiniWinSites() []miniWinSite {
	return []miniWinSite{
		{Name: "Bing", URL: "https://www.bing.com"},
		{Name: "B站", URL: "https://www.bilibili.com"},
		{Name: "GitHub", URL: "https://github.com"},
		{Name: "知乎", URL: "https://www.zhihu.com"},
	}
}

func miniRatioPresetByID(id string) miniRatioPreset {
	for _, p := range miniRatioPresets {
		if p.ID == id {
			return p
		}
	}
	return miniRatioPresets[0]
}

func miniSizeTierIndex(tier string) int {
	for i, s := range miniSizeTiers {
		if s == tier {
			return i
		}
	}
	return 1
}

func effectiveMiniMobileUA(uaMode, ratioID string) bool {
	switch uaMode {
	case miniUAModes[1]: // 桌面
		return false
	case miniUAModes[2]: // 移动
		return true
	default: // 自动
		return miniRatioPresetByID(ratioID).Portrait
	}
}

type miniCorner int

const (
	cornerNone miniCorner = iota
	cornerTL
	cornerTR
	cornerBL
	cornerBR
)

type miniSlot string

const (
	slotTopLeft     miniSlot = "top-left"
	slotTopRight    miniSlot = "top-right"
	slotCenter      miniSlot = "center"
	slotBottomLeft  miniSlot = "bottom-left"
	slotBottomRight miniSlot = "bottom-right"
)

type miniSlotItem struct {
	ID    miniSlot
	Label string
}

var miniSlots = []miniSlotItem{
	{ID: slotTopLeft, Label: "左上"},
	{ID: slotTopRight, Label: "右上"},
	{ID: slotCenter, Label: "居中"},
	{ID: slotBottomLeft, Label: "左下"},
	{ID: slotBottomRight, Label: "右下"},
}

// miniRect represents a screen-space card rectangle in DIPs (excluding outer shadow gutter).
type miniRect struct {
	X, Y, W, H int
}

// clampContentSize clamps content width/height while strictly preserving contentRatio.
func clampContentSize(contentW, contentRatio float64, workArea miniRect) (int, int) {
	if contentRatio <= 0.1 {
		contentRatio = 1.6
	}
	maxW := float64(workArea.W) * 0.86
	maxH := float64(workArea.H)*0.86 - miniHeaderH
	if maxW < miniMinContentW {
		maxW = miniMinContentW
	}
	if maxH < miniMinContentH {
		maxH = miniMinContentH
	}
	// Derive valid width range [minW, hiW] such that both W and W/ratio satisfy bounds.
	minW := math.Max(miniMinContentW, miniMinContentH*contentRatio)
	hiW := math.Min(maxW, maxH*contentRatio)
	if hiW < minW {
		hiW = minW
	}
	w := math.Max(minW, math.Min(hiW, contentW))
	h := w / contentRatio
	return int(math.Round(w)), int(math.Round(h))
}

func calcMiniWinCardSize(ratioID, sizeTier string, workArea miniRect) (int, int) {
	p := miniRatioPresetByID(ratioID)
	idx := miniSizeTierIndex(sizeTier)
	cw, ch := clampContentSize(float64(p.Widths[idx]), p.ratio(), workArea)
	return cw, ch + miniHeaderH
}

func clampMiniCardToWorkArea(r, workArea miniRect) miniRect {
	if workArea.W <= 0 || workArea.H <= 0 {
		return r
	}
	minX := workArea.X + 8
	maxX := workArea.X + workArea.W - r.W - 8
	// Leave enough room above the card so the external floating handle stays inside the work area.
	minY := workArea.Y + miniTopGutter
	maxY := workArea.Y + workArea.H - r.H - 8
	if maxX < minX {
		r.X = workArea.X + (workArea.W-r.W)/2
	} else {
		r.X = max(minX, min(maxX, r.X))
	}
	if maxY < minY {
		r.Y = workArea.Y + (workArea.H-r.H)/2
	} else {
		r.Y = max(minY, min(maxY, r.Y))
	}
	return r
}

// calcMiniCompactSize computes the tiny Android-style floating mini-window dimensions
// for ratioID, keeping consistent visual area while strictly preserving the aspect ratio.
func calcMiniCompactSize(ratioID string) (int, int) {
	p := miniRatioPresetByID(ratioID)
	r := p.ratio()
	w := math.Sqrt(miniCompactArea * r)
	minW := math.Max(miniCompactMinW, miniCompactMinH*r)
	maxW := math.Min(miniCompactMaxW, miniCompactMaxH*r)
	if maxW < minW {
		maxW = minW
	}
	w = math.Max(minW, math.Min(maxW, w))
	h := w / r
	return int(math.Round(w)), int(math.Round(h))
}

// clampMiniCompactToWorkArea clamps a compact mini-window freely anywhere inside workArea
// without locking to screen corners or reserving top handle gutter space.
func clampMiniCompactToWorkArea(r, workArea miniRect) miniRect {
	if workArea.W <= 0 || workArea.H <= 0 {
		return r
	}
	const margin = 10
	minX := workArea.X + margin
	maxX := workArea.X + workArea.W - r.W - margin
	minY := workArea.Y + margin
	maxY := workArea.Y + workArea.H - r.H - margin
	if maxX < minX {
		r.X = workArea.X + (workArea.W-r.W)/2
	} else {
		r.X = max(minX, min(maxX, r.X))
	}
	if maxY < minY {
		r.Y = workArea.Y + (workArea.H-r.H)/2
	} else {
		r.Y = max(minY, min(maxY, r.Y))
	}
	return r
}

// calcMiniCompactCardCentered shrinks cur around its center into compact mode.
func calcMiniCompactCardCentered(cur miniRect, ratioID string, workArea miniRect) miniRect {
	cw, ch := calcMiniCompactSize(ratioID)
	cx := cur.X + cur.W/2
	cy := cur.Y + cur.H/2
	return clampMiniCompactToWorkArea(miniRect{
		X: cx - cw/2,
		Y: cy - ch/2,
		W: cw,
		H: ch,
	}, workArea)
}

// calcMiniCompactCardAtAnchor places the compact mini-window anchored at the opposite corner
// during corner-shrink auto-snap.
func calcMiniCompactCardAtAnchor(c miniCorner, anchorX, anchorY float64, ratioID string, workArea miniRect) miniRect {
	cw, ch := calcMiniCompactSize(ratioID)
	ax := int(math.Round(anchorX))
	ay := int(math.Round(anchorY))
	var r miniRect
	switch c {
	case cornerTL:
		r = miniRect{X: ax - cw, Y: ay - ch, W: cw, H: ch}
	case cornerTR:
		r = miniRect{X: ax, Y: ay - ch, W: cw, H: ch}
	case cornerBL:
		r = miniRect{X: ax - cw, Y: ay, W: cw, H: ch}
	default: // cornerBR
		r = miniRect{X: ax, Y: ay, W: cw, H: ch}
	}
	return clampMiniCompactToWorkArea(r, workArea)
}

// calcMiniExpandCardFromCompact restores the pre-compact card dimensions centered around
// the compact window's current free position on screen.
func calcMiniExpandCardFromCompact(compactCard, preCompactCard miniRect, ratioID string, workArea miniRect) miniRect {
	p := miniRatioPresetByID(ratioID)
	wantW := float64(preCompactCard.W)
	if wantW < miniMinContentW {
		wantW = float64(p.Widths[1])
	}
	cw, ch := clampContentSize(wantW, p.ratio(), workArea)
	newW, newH := cw, ch+miniHeaderH
	cx := compactCard.X + compactCard.W/2
	cy := compactCard.Y + compactCard.H/2
	return clampMiniCardToWorkArea(miniRect{
		X: cx - newW/2,
		Y: cy - newH/2,
		W: newW,
		H: newH,
	}, workArea)
}

// calcMiniWinRatioSwitchBounds switches the card to newRatioID while preserving approximate visual area
// and keeping the card center anchored cleanly inside workArea.
func calcMiniWinRatioSwitchBounds(cur miniRect, newRatioID string, workArea miniRect) miniRect {
	p := miniRatioPresetByID(newRatioID)
	curCW := max(miniMinContentW, cur.W)
	curCH := max(miniMinContentH, cur.H-miniHeaderH)
	area := float64(curCW) * float64(curCH)
	targetCW := math.Sqrt(area * p.ratio())
	cw, ch := clampContentSize(targetCW, p.ratio(), workArea)
	newW, newH := cw, ch+miniHeaderH
	cx := cur.X + cur.W/2
	cy := cur.Y + cur.H/2
	next := miniRect{
		X: cx - newW/2,
		Y: cy - newH/2,
		W: newW,
		H: newH,
	}
	return clampMiniCardToWorkArea(next, workArea)
}

// calcMiniWinSizeTierBounds resizes the card to a named size tier while preserving its center.
func calcMiniWinSizeTierBounds(cur miniRect, ratioID, sizeTier string, workArea miniRect) miniRect {
	newW, newH := calcMiniWinCardSize(ratioID, sizeTier, workArea)
	cx := cur.X + cur.W/2
	cy := cur.Y + cur.H/2
	next := miniRect{
		X: cx - newW/2,
		Y: cy - newH/2,
		W: newW,
		H: newH,
	}
	return clampMiniCardToWorkArea(next, workArea)
}

// calcMiniWinSlotCard computes the target card rect for one of the 5 screen preset slots.
func calcMiniWinSlotCard(slot miniSlot, cardW, cardH int, workArea miniRect, avoidTopCenter bool) miniRect {
	m := miniWorkAreaMargin
	topM := m
	if avoidTopCenter && (slot == slotCenter || slot == slotTopLeft || slot == slotTopRight) {
		if slot == slotTopLeft || slot == slotTopRight {
			topM = m
		}
	}
	var x, y int
	switch slot {
	case slotTopLeft:
		x = workArea.X + m
		y = workArea.Y + topM
	case slotTopRight:
		x = workArea.X + workArea.W - cardW - m
		y = workArea.Y + topM
	case slotBottomLeft:
		x = workArea.X + m
		y = workArea.Y + workArea.H - cardH - m
	case slotBottomRight:
		x = workArea.X + workArea.W - cardW - m
		y = workArea.Y + workArea.H - cardH - m
	default: // slotCenter
		x = workArea.X + (workArea.W-cardW)/2
		y = workArea.Y + (workArea.H-cardH)/2
		if avoidTopCenter && y < workArea.Y+miniIslandAvoidTop {
			y = workArea.Y + miniIslandAvoidTop
		}
	}
	return clampMiniCardToWorkArea(miniRect{X: x, Y: y, W: cardW, H: cardH}, workArea)
}

// cornerAnchor returns the opposite corner screen point that stays fixed during corner resizing.
func cornerAnchor(card miniRect, c miniCorner) (float64, float64) {
	switch c {
	case cornerTL:
		return float64(card.X + card.W), float64(card.Y + card.H)
	case cornerTR:
		return float64(card.X), float64(card.Y + card.H)
	case cornerBL:
		return float64(card.X + card.W), float64(card.Y)
	case cornerBR:
		return float64(card.X), float64(card.Y)
	default:
		return float64(card.X), float64(card.Y)
	}
}

// solveCornerResize calculates the new card rect when dragging corner c with its opposite corner
// anchored at (anchorX, anchorY), strictly preserving contentRatio = contentW / contentH.
func solveCornerResize(c miniCorner, anchorX, anchorY, cursorX, cursorY float64, contentRatio float64, workArea miniRect) miniRect {
	if contentRatio <= 0.1 {
		contentRatio = 1.6
	}
	var rawW, rawH float64
	switch c {
	case cornerTL:
		rawW = anchorX - cursorX
		rawH = anchorY - cursorY - miniHeaderH
	case cornerTR:
		rawW = cursorX - anchorX
		rawH = anchorY - cursorY - miniHeaderH
	case cornerBL:
		rawW = anchorX - cursorX
		rawH = cursorY - anchorY - miniHeaderH
	case cornerBR:
		rawW = cursorX - anchorX
		rawH = cursorY - anchorY - miniHeaderH
	default:
		return miniRect{}
	}
	if rawW < 1 {
		rawW = 1
	}
	if rawH < 1 {
		rawH = 1
	}
	// Project (rawW, rawH) onto the unit direction vector along aspect ratio (ratio, 1).
	// This yields smooth proportional response whether dragging horizontally, vertically, or diagonally.
	denom := contentRatio*contentRatio + 1.0
	projH := (rawW*contentRatio + rawH) / denom
	projW := projH * contentRatio

	// Also respect the workArea distance available from the anchor in the drag direction.
	availW := float64(workArea.W) * 0.86
	availH := float64(workArea.H)*0.86 - miniHeaderH
	if workArea.W > 0 && workArea.H > 0 {
		switch c {
		case cornerTL:
			availW = math.Min(availW, anchorX-float64(workArea.X+8))
			availH = math.Min(availH, anchorY-float64(workArea.Y+miniTopGutter)-miniHeaderH)
		case cornerTR:
			availW = math.Min(availW, float64(workArea.X+workArea.W-8)-anchorX)
			availH = math.Min(availH, anchorY-float64(workArea.Y+miniTopGutter)-miniHeaderH)
		case cornerBL:
			availW = math.Min(availW, anchorX-float64(workArea.X+8))
			availH = math.Min(availH, float64(workArea.Y+workArea.H-8)-anchorY-miniHeaderH)
		case cornerBR:
			availW = math.Min(availW, float64(workArea.X+workArea.W-8)-anchorX)
			availH = math.Min(availH, float64(workArea.Y+workArea.H-8)-anchorY-miniHeaderH)
		}
	}
	minW := math.Max(miniMinContentW, miniMinContentH*contentRatio)
	maxW := math.Min(availW, availH*contentRatio)
	if maxW < minW {
		maxW = minW
	}
	cw := math.Max(minW, math.Min(maxW, projW))
	ch := cw / contentRatio

	cardW := int(math.Round(cw))
	cardH := int(math.Round(ch)) + miniHeaderH

	ax := int(math.Round(anchorX))
	ay := int(math.Round(anchorY))
	switch c {
	case cornerTL:
		return miniRect{X: ax - cardW, Y: ay - cardH, W: cardW, H: cardH}
	case cornerTR:
		return miniRect{X: ax, Y: ay - cardH, W: cardW, H: cardH}
	case cornerBL:
		return miniRect{X: ax - cardW, Y: ay, W: cardW, H: cardH}
	default: // cornerBR
		return miniRect{X: ax, Y: ay, W: cardW, H: cardH}
	}
}

// solveCornerResizeWithCompact extends fixed-aspect corner resizing with tactile rubber-band
// resistance below the normal minimum size and magnetic auto-snap into compact mode with hysteresis.
func solveCornerResizeWithCompact(c miniCorner, anchorX, anchorY, cursorX, cursorY float64, ratioID string, workArea miniRect, currentlySnapped bool) (miniRect, bool, bool) {
	contentRatio := miniRatioPresetByID(ratioID).ratio()
	if contentRatio <= 0.1 {
		contentRatio = 1.6
	}
	var rawW, rawH float64
	switch c {
	case cornerTL:
		rawW = anchorX - cursorX
		rawH = anchorY - cursorY - miniHeaderH
	case cornerTR:
		rawW = cursorX - anchorX
		rawH = anchorY - cursorY - miniHeaderH
	case cornerBL:
		rawW = anchorX - cursorX
		rawH = cursorY - anchorY - miniHeaderH
	case cornerBR:
		rawW = cursorX - anchorX
		rawH = cursorY - anchorY - miniHeaderH
	default:
		return miniRect{}, false, false
	}
	if rawW < 1 {
		rawW = 1
	}
	if rawH < 1 {
		rawH = 1
	}
	denom := contentRatio*contentRatio + 1.0
	projH := (rawW*contentRatio + rawH) / denom
	projW := projH * contentRatio

	minW := math.Max(miniMinContentW, miniMinContentH*contentRatio)
	enterSnapW := minW * miniCompactSnapEnterRatio
	exitSnapW := minW * miniCompactSnapExitRatio

	snapCompact := false
	if currentlySnapped {
		snapCompact = projW < exitSnapW
	} else {
		snapCompact = projW <= enterSnapW
	}
	if snapCompact {
		return calcMiniCompactCardAtAnchor(c, anchorX, anchorY, ratioID, workArea), false, true
	}

	if projW < minW {
		// Gentle rubber-band resistance between normal minW and compact snap threshold.
		cw := minW - (minW-projW)*0.38
		compactW, _ := calcMiniCompactSize(ratioID)
		if cw < float64(compactW)+16 {
			cw = float64(compactW) + 16
		}
		ch := cw / contentRatio
		cardW := int(math.Round(cw))
		cardH := int(math.Round(ch)) + miniHeaderH
		ax := int(math.Round(anchorX))
		ay := int(math.Round(anchorY))
		var r miniRect
		switch c {
		case cornerTL:
			r = miniRect{X: ax - cardW, Y: ay - cardH, W: cardW, H: cardH}
		case cornerTR:
			r = miniRect{X: ax, Y: ay - cardH, W: cardW, H: cardH}
		case cornerBL:
			r = miniRect{X: ax - cardW, Y: ay, W: cardW, H: cardH}
		default:
			r = miniRect{X: ax, Y: ay, W: cardW, H: cardH}
		}
		return r, true, false
	}

	return solveCornerResize(c, anchorX, anchorY, cursorX, cursorY, contentRatio, workArea), false, false
}

// calcMiniCompactZoom computes a miniature live-preview zoom factor for compact mode.
func calcMiniCompactZoom(contentW int, mobile bool) float64 {
	if contentW <= 0 {
		return 0.25
	}
	ref := miniDesktopRefWidth
	if mobile {
		ref = miniMobileRefWidth
	}
	z := float64(contentW) / ref
	if z < 0.25 {
		z = 0.25
	}
	if z > 1.0 {
		z = 1.0
	}
	return math.Round(z*100) / 100
}

// calcMiniAdaptiveZoom computes an automatic page zoom factor so desktop and mobile sites
// fit comfortably inside compact mini-window widths without overflowing horizontally.
func calcMiniAdaptiveZoom(contentW int, mobile bool) float64 {
	if contentW <= 0 {
		return 1.0
	}
	var ref, lo float64
	if mobile {
		ref = miniMobileRefWidth
		lo = 0.72
	} else {
		ref = miniDesktopRefWidth
		lo = 0.50
	}
	z := float64(contentW) / ref
	if z < lo {
		z = lo
	}
	if z > 1.0 {
		z = 1.0
	}
	return math.Round(z*100) / 100
}

// closestMiniSizeTier returns the label ("小"/"中"/"大") nearest to contentW for ratioID.
func closestMiniSizeTier(ratioID string, contentW int) string {
	p := miniRatioPresetByID(ratioID)
	best := 1
	bestDiff := math.MaxInt
	for i, w := range p.Widths {
		d := contentW - w
		if d < 0 {
			d = -d
		}
		if d < bestDiff {
			bestDiff = d
			best = i
		}
	}
	return miniSizeTiers[best]
}

// looksLikeMiniURL reports whether raw user input should be navigated directly as a URL/domain
// rather than dispatched as a search engine query.
func looksLikeMiniURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return true
	}
	if strings.HasPrefix(low, "localhost") || strings.HasPrefix(low, "127.0.0.1") || strings.HasPrefix(low, "[::1]") {
		return true
	}
	hostPart := s
	if idx := strings.IndexAny(hostPart, "/?#"); idx >= 0 {
		hostPart = hostPart[:idx]
	}
	return strings.Contains(hostPart, ".") && !strings.HasPrefix(hostPart, ".") && !strings.HasSuffix(hostPart, ".")
}

func buildMiniSearchURL(query, engineName string, custom []miniSearchEngine) string {
	q := url.QueryEscape(strings.TrimSpace(query))
	all := allMiniSearchEngines(custom)
	selected := all[0] // Google by default
	for _, e := range all {
		if strings.EqualFold(e.Name, strings.TrimSpace(engineName)) {
			selected = e
			break
		}
	}
	tpl := strings.TrimSpace(selected.URLTemplate)
	if !strings.HasPrefix(strings.ToLower(tpl), "http://") && !strings.HasPrefix(strings.ToLower(tpl), "https://") {
		tpl = "https://" + tpl
	}
	switch {
	case strings.Contains(tpl, "%s"):
		return strings.ReplaceAll(tpl, "%s", q)
	case strings.Contains(tpl, "{q}"):
		return strings.ReplaceAll(tpl, "{q}", q)
	default:
		return tpl + q
	}
}

// normalizeMiniURLWithEngines turns a user-entered URL, bare domain, localhost address, or search query
// into a valid http(s) URL using built-in or user-defined custom search engines.
func normalizeMiniURLWithEngines(raw, searchEngine string, custom []miniSearchEngine) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return searchEngineHomeWithEngines(searchEngine, custom)
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return s
	}
	if looksLikeMiniURL(s) {
		if strings.HasPrefix(low, "localhost") || strings.HasPrefix(low, "127.0.0.1") || strings.HasPrefix(low, "[::1]") {
			return "http://" + s
		}
		return "https://" + s
	}
	return buildMiniSearchURL(s, searchEngine, custom)
}

// normalizeMiniURL turns a user-entered URL, bare domain, localhost address, or search query
// into a valid http(s) URL using the built-in search engines.
func normalizeMiniURL(raw, searchEngine string) string {
	return normalizeMiniURLWithEngines(raw, searchEngine, nil)
}

func searchEngineHomeWithEngines(engine string, custom []miniSearchEngine) string {
	all := allMiniSearchEngines(custom)
	for _, e := range all {
		if strings.EqualFold(e.Name, strings.TrimSpace(engine)) {
			tpl := strings.TrimSpace(e.URLTemplate)
			if !strings.HasPrefix(strings.ToLower(tpl), "http://") && !strings.HasPrefix(strings.ToLower(tpl), "https://") {
				tpl = "https://" + tpl
			}
			if u, err := url.Parse(strings.ReplaceAll(tpl, "%s", "")); err == nil && u.Scheme != "" && u.Host != "" {
				return u.Scheme + "://" + u.Host
			}
		}
	}
	return "https://www.google.com"
}

func searchEngineHome(engine string) string {
	return searchEngineHomeWithEngines(engine, nil)
}

func shortMiniDomain(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return sanitizeSummary(rawURL, 26)
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	return host
}

// miniSiteSizeKey normalizes a URL into a stable per-site key for remembering window dimensions.
func miniSiteSizeKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(u.Hostname())), "www.")
}

// resolveMiniWinOpenSize determines the initial aspect ratio and card size for a URL,
// restoring the site's last remembered dimensions when available and clamped to workArea.
func resolveMiniWinOpenSize(targetURL, ratioOverride, defaultRatio, defaultSizeTier string, remembered map[string]miniWinSiteSize, workArea miniRect) (string, int, int) {
	key := miniSiteSizeKey(targetURL)
	saved, hasSaved := remembered[key]
	if hasSaved && saved.W >= miniMinContentW && saved.H >= miniMinContentH {
		savedRatio := miniRatioPresetByID(saved.RatioID)
		if ratioOverride == "" || miniRatioPresetByID(ratioOverride).ID == savedRatio.ID {
			cw, ch := clampContentSize(float64(saved.W), savedRatio.ratio(), workArea)
			return savedRatio.ID, cw, ch + miniHeaderH
		}
	}
	ratioID := miniRatioPresetByID(defaultRatio).ID
	if ratioOverride != "" {
		ratioID = miniRatioPresetByID(ratioOverride).ID
	}
	w, h := calcMiniWinCardSize(ratioID, defaultSizeTier, workArea)
	return ratioID, w, h
}

// moveMiniWinSite moves the quick-site tile at index from to index to while preserving relative order.
func moveMiniWinSite(sites []miniWinSite, from, to int) []miniWinSite {
	n := len(sites)
	if from < 0 || from >= n || to < 0 || to >= n || from == to {
		return sites
	}
	item := sites[from]
	if from < to {
		copy(sites[from:to], sites[from+1:to+1])
	} else {
		copy(sites[to+1:from+1], sites[to:from])
	}
	sites[to] = item
	return sites
}

// miniWinTabShowsText reports whether a browser-style bottom tab is wide enough to render
// title text alongside its icon; narrower tabs gracefully collapse to centered icon-only mode.
func miniWinTabShowsText(tabW float32) bool {
	return tabW >= 92
}

// miniSiteMonogram returns a crisp single-glyph uppercase fallback icon label for a site.
func miniSiteMonogram(name, rawURL string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		s = shortMiniDomain(rawURL)
	}
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '.' {
			continue
		}
		return strings.ToUpper(string(r))
	}
	return "W"
}

// isOAuthOrPopupURL heuristically detects login/OAuth flows that legitimately expect
// a popup window sharing the same WebView2 session (window.opener / postMessage).
func isOAuthOrPopupURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.Path)
	query := strings.ToLower(u.RawQuery)
	authHosts := []string{
		"accounts.google.com",
		"login.microsoftonline.com",
		"login.live.com",
		"appleid.apple.com",
		"passport.",
		"oauth.",
		"auth.",
		"sso.",
		"open.weixin.qq.com",
		"graph.qq.com",
		"xui.ptlogin2.qq.com",
	}
	for _, h := range authHosts {
		if strings.Contains(host, h) {
			return true
		}
	}
	if strings.Contains(path, "oauth") || strings.Contains(path, "/login") || strings.Contains(path, "/signin") || strings.Contains(path, "/authorize") || strings.Contains(path, "sso") {
		return true
	}
	if strings.Contains(query, "client_id=") || strings.Contains(query, "redirect_uri=") || strings.Contains(query, "oauth") {
		return true
	}
	return false
}

// miniSystemProxy describes the detected Windows system or environment proxy.
type miniSystemProxy struct {
	Server string
	Bypass string
	PacURL string
	Source string
}

func (p miniSystemProxy) summary() string {
	switch {
	case p.Server != "":
		return p.Server + "（" + p.Source + "）"
	case p.PacURL != "":
		return "PAC（" + p.Source + "）"
	default:
		return "未开启（跟随系统直连 / TUN）"
	}
}

func quoteBrowserArgVal(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.ContainsAny(v, " \t\"") {
		return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
	}
	return v
}

// buildMiniProxyBrowserArgs formats Chromium/WebView2 command-line flags for the detected proxy.
// Includes --disable-quic when a manual/PAC proxy is active so sites like GitHub do not stall on UDP HTTP/3.
func buildMiniProxyBrowserArgs(p miniSystemProxy) string {
	var parts []string
	switch {
	case strings.TrimSpace(p.Server) != "":
		parts = append(parts, "--proxy-server="+quoteBrowserArgVal(p.Server))
		if b := strings.TrimSpace(p.Bypass); b != "" {
			parts = append(parts, "--proxy-bypass-list="+quoteBrowserArgVal(b))
		}
		parts = append(parts, "--disable-quic")
	case strings.TrimSpace(p.PacURL) != "":
		parts = append(parts, "--proxy-pac-url="+quoteBrowserArgVal(p.PacURL))
		parts = append(parts, "--disable-quic")
	}
	return strings.Join(parts, " ")
}

// --- Exact Analytic 2nd-Order Spring Physics Solver ---

type springParams struct {
	Stiffness float64
	Damping   float64
	Mass      float64
}

var (
	springMove          = springParams{Stiffness: 270, Damping: 27, Mass: 1}
	springMorph         = springParams{Stiffness: 300, Damping: 30, Mass: 1}
	springSnap          = springParams{Stiffness: 340, Damping: 32, Mass: 1}
	springCompactEnter  = springParams{Stiffness: 315, Damping: 29, Mass: 1}
	springCompactExpand = springParams{Stiffness: 285, Damping: 26, Mass: 1}
)

type spring1D struct {
	Pos    float64
	Vel    float64
	Target float64
}

func (s *spring1D) snap(v float64) {
	s.Pos = v
	s.Vel = 0
	s.Target = v
}

func (s *spring1D) step(dt float64, p springParams) {
	if dt <= 0 {
		return
	}
	if dt > 0.05 {
		dt = 0.05
	}
	m := p.Mass
	if m <= 0 {
		m = 1
	}
	k := p.Stiffness
	c := p.Damping
	x0 := s.Pos - s.Target
	v0 := s.Vel
	w0 := math.Sqrt(k / m)
	zeta := c / (2 * math.Sqrt(k*m))

	var x, v float64
	switch {
	case zeta < 1-1e-4: // Underdamped
		wd := w0 * math.Sqrt(1-zeta*zeta)
		decay := math.Exp(-zeta * w0 * dt)
		A := x0
		B := (v0 + zeta*w0*x0) / wd
		cosT := math.Cos(wd * dt)
		sinT := math.Sin(wd * dt)
		x = decay * (A*cosT + B*sinT)
		v = decay * ((B*wd-A*zeta*w0)*cosT - (A*wd+B*zeta*w0)*sinT)
	case zeta > 1+1e-4: // Overdamped
		sRoot := math.Sqrt(zeta*zeta - 1)
		r1 := -w0 * (zeta - sRoot)
		r2 := -w0 * (zeta + sRoot)
		c2 := (v0 - r1*x0) / (r2 - r1)
		c1 := x0 - c2
		e1 := math.Exp(r1 * dt)
		e2 := math.Exp(r2 * dt)
		x = c1*e1 + c2*e2
		v = c1*r1*e1 + c2*r2*e2
	default: // Critically damped
		decay := math.Exp(-w0 * dt)
		A := x0
		B := v0 + w0*x0
		x = decay * (A + B*dt)
		v = decay * (B - w0*(A+B*dt))
	}
	s.Pos = s.Target + x
	s.Vel = v
}

func (s *spring1D) settled(posEps, velEps float64) bool {
	return math.Abs(s.Pos-s.Target) <= posEps && math.Abs(s.Vel) <= velEps
}

type boundsSpring struct {
	X, Y, W, H spring1D
	Params     springParams
	Active     bool
}

func (b *boundsSpring) snap(r miniRect) {
	b.X.snap(float64(r.X))
	b.Y.snap(float64(r.Y))
	b.W.snap(float64(r.W))
	b.H.snap(float64(r.H))
	b.Active = false
}

// retarget updates the destination bounds while preserving current position and velocity.
func (b *boundsSpring) retarget(r miniRect, p springParams) {
	b.X.Target = float64(r.X)
	b.Y.Target = float64(r.Y)
	b.W.Target = float64(r.W)
	b.H.Target = float64(r.H)
	b.Params = p
	b.Active = true
}

func (b *boundsSpring) setVelocity(vx, vy float64) {
	b.X.Vel = vx
	b.Y.Vel = vy
}

func (b *boundsSpring) step(dt float64) (miniRect, bool) {
	if !b.Active {
		return b.current(), false
	}
	b.X.step(dt, b.Params)
	b.Y.step(dt, b.Params)
	b.W.step(dt, b.Params)
	b.H.step(dt, b.Params)
	if b.X.settled(0.45, 4.0) && b.Y.settled(0.45, 4.0) && b.W.settled(0.45, 4.0) && b.H.settled(0.45, 4.0) {
		b.X.snap(b.X.Target)
		b.Y.snap(b.Y.Target)
		b.W.snap(b.W.Target)
		b.H.snap(b.H.Target)
		b.Active = false
		return b.current(), false
	}
	return b.current(), true
}

func (b *boundsSpring) current() miniRect {
	return miniRect{
		X: int(math.Round(b.X.Pos)),
		Y: int(math.Round(b.Y.Pos)),
		W: max(1, int(math.Round(b.W.Pos))),
		H: max(1, int(math.Round(b.H.Pos))),
	}
}
