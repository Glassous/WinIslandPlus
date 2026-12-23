//go:build windows

package main

import (
	"context"
	"math"
	"time"

	"github.com/egoist/mygo"
)

func displayWorkAreaForPoint(px, py int) miniRect {
	displays := mygo.Screen.Displays()
	for _, d := range displays {
		b := d.WorkArea
		if px >= b.X && py >= b.Y && px < b.X+b.Width && py < b.Y+b.Height {
			return miniRect{X: b.X, Y: b.Y, W: b.Width, H: b.Height}
		}
	}
	b := mygo.Screen.PrimaryDisplay().WorkArea
	return miniRect{X: b.X, Y: b.Y, W: b.Width, H: b.Height}
}

func displayWorkAreaForCard(card miniRect) miniRect {
	return displayWorkAreaForPoint(card.X+card.W/2, card.Y+card.H/2)
}

func cardToWindowBounds(card miniRect) mygo.Rectangle {
	return mygo.Rectangle{
		X:      card.X - miniShadowPad,
		Y:      card.Y - miniTopGutter,
		Width:  card.W + miniShadowPad*2,
		Height: card.H + miniTopGutter + miniShadowPad,
	}
}

func (mw *miniWin) syncInputRegion() {
	if mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	cardR := mygo.Rectangle{
		X:      miniShadowPad,
		Y:      miniTopGutter,
		Width:  mw.card.W,
		Height: mw.card.H,
	}
	if mw.lastInputRect == cardR && mw.lastInputCompact == mw.compact {
		return
	}
	mw.lastInputRect = cardR
	mw.lastInputCompact = mw.compact
	input := make([]mygo.Rectangle, 0, 48)
	if !mw.compact {
		handleR := mygo.Rectangle{
			X:      miniShadowPad + (mw.card.W-miniHandleHitW)/2,
			Y:      miniTopGutter - miniHandleHitH - 4,
			Width:  miniHandleHitW,
			Height: miniHandleHitH + 4,
		}
		input = appendPillInput(input, handleR)
	}
	input = appendPillInput(input, cardR)
	mw.win.SetInputRegion(input)
}

func (mw *miniWin) applyCardBounds(card miniRect) {
	mw.card = card
	if mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	wb := cardToWindowBounds(card)
	if mw.lastWinBounds != wb {
		mw.lastWinBounds = wb
		mw.win.SetBounds(wb)
	}
	mw.syncInputRegion()
}

func (mw *miniWin) stopBoundsAnim() {
	if mw.animCancel != nil {
		mw.animCancel()
		mw.animCancel = nil
	}
	mw.spring.Active = false
}

// animateToCard smoothly animates the window's screen card rectangle to target using
// our 60fps 2nd-order analytic spring solver. Mid-flight retargeting preserves velocity.
func (mw *miniWin) animateToCard(target miniRect, params springParams, injectVel bool, vx, vy float64, onDone func()) {
	if mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	if !mw.spring.Active {
		mw.spring.snap(mw.card)
	}
	if injectVel {
		mw.spring.setVelocity(vx, vy)
	}
	mw.spring.retarget(target, params)
	mw.animOnDone = onDone
	mw.animLastTick = time.Now()

	if mw.animCancel != nil {
		return // existing 60fps loop will smoothly steer toward the new target
	}

	ctx, cancel := context.WithCancel(context.Background())
	mw.animCancel = cancel
	go func() {
		ticker := time.NewTicker(16 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mw.win == nil || mw.win.IsDestroyed() {
					return
				}
				mw.win.Update(func() {
					if ctx.Err() != nil || mw.win == nil || mw.win.IsDestroyed() {
						return
					}
					now := time.Now()
					dt := now.Sub(mw.animLastTick).Seconds()
					mw.animLastTick = now
					if dt <= 0 {
						dt = 1.0 / 60.0
					}
					next, stillActive := mw.spring.step(dt)
					mw.applyCardBounds(next)
					mw.win.Invalidate()
					if !stillActive {
						done := mw.animOnDone
						mw.animOnDone = nil
						if mw.animCancel != nil {
							mw.animCancel()
							mw.animCancel = nil
						}
						if done != nil {
							done()
						}
					}
				})
			}
		}
	}()
}

func (mw *miniWin) moveToSlot(slot miniSlot) {
	wa := displayWorkAreaForCard(mw.card)
	avoidTop := mw.mgr != nil && mw.mgr.app != nil && !mw.mgr.app.isBottomAnchoredNow(mw.mgr.app.layout())
	target := calcMiniWinSlotCard(slot, mw.card.W, mw.card.H, wa, avoidTop)
	mw.animateToCard(target, springMove, false, 0, 0, nil)
}

func (mw *miniWin) switchRatioAnimated(newRatioID string) {
	p := miniRatioPresetByID(newRatioID)
	if mw.ratioID == p.ID {
		return
	}
	oldMobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	mw.ratioID = p.ID
	wa := displayWorkAreaForCard(mw.card)
	target := calcMiniWinRatioSwitchBounds(mw.card, p.ID, wa)
	mw.sizeTier = closestMiniSizeTier(p.ID, target.W)
	mw.ratioMorphAt = time.Now()
	if mw.isNewTab {
		mw.ntpUserResized = true
	}
	mw.rememberSize(mw.ratioID, target.W, target.H)
	mw.animateToCard(target, springMorph, false, 0, 0, func() {
		mw.syncAdaptiveZoom()
	})

	newMobile := effectiveMiniMobileUA(mw.uaMode, mw.ratioID)
	if newMobile != oldMobile {
		mw.applyEffectiveUA(true)
	}
	mw.syncAdaptiveZoomForWidth(target.W)
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

func (mw *miniWin) switchSizeTierAnimated(sizeTier string) {
	mw.sizeTier = sizeTier
	wa := displayWorkAreaForCard(mw.card)
	target := calcMiniWinSizeTierBounds(mw.card, mw.ratioID, sizeTier, wa)
	mw.rememberSize(mw.ratioID, target.W, target.H)
	mw.syncAdaptiveZoomForWidth(target.W)
	mw.animateToCard(target, springMorph, false, 0, 0, func() {
		mw.syncAdaptiveZoom()
	})
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

// settleAfterDrag applies gentle velocity projection and spring-clamps the card cleanly
// inside the display's work area after the user releases a drag (freely positioned, no corner lock).
func (mw *miniWin) settleAfterDrag(vx, vy float64) {
	// Light deceleration projection so flicks feel crisp without flying across the screen.
	const projTime = 0.085
	projX := mw.card.X + int(math.Round(vx*projTime))
	projY := mw.card.Y + int(math.Round(vy*projTime))
	wa := displayWorkAreaForPoint(projX+mw.card.W/2, projY+mw.card.H/2)
	cand := miniRect{X: projX, Y: projY, W: mw.card.W, H: mw.card.H}
	var target miniRect
	if mw.compact {
		target = clampMiniCompactToWorkArea(cand, wa)
	} else {
		target = clampMiniCardToWorkArea(cand, wa)
	}
	if target == mw.card && math.Hypot(vx, vy) < 40 {
		return
	}
	// Cap initial spring velocity so fast flicks settle cleanly without excessive bounce.
	const maxVel = 1600.0
	if spd := math.Hypot(vx, vy); spd > maxVel {
		scale := maxVel / spd
		vx *= scale
		vy *= scale
	}
	mw.animateToCard(target, springSnap, true, vx*0.45, vy*0.45, nil)
}

// enterCompactMode smoothly shrinks the mini-window into Android-style non-interactive compact mode.
// When fromCorner is true, preCompactCard is preserved from the pre-resize dimensions and targetOverride
// keeps the window cleanly anchored where the user snapped it.
func (mw *miniWin) enterCompactMode(fromCorner bool, targetOverride *miniRect) {
	if mw.compact || mw.closing || mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	mw.cardOpen = false
	mw.stopDragWatch()
	mw.cancelCornerResize()

	wa := displayWorkAreaForCard(mw.card)
	if !fromCorner {
		mw.preCompactCard = mw.card
	}
	if mw.preCompactCard.W < miniMinContentW {
		w, h := calcMiniWinCardSize(mw.ratioID, mw.sizeTier, wa)
		mw.preCompactCard = miniRect{X: mw.card.X, Y: mw.card.Y, W: w, H: h}
	}

	var target miniRect
	if targetOverride != nil && targetOverride.W > 0 && targetOverride.H > 0 {
		target = clampMiniCompactToWorkArea(*targetOverride, wa)
	} else {
		target = calcMiniCompactCardCentered(mw.card, mw.ratioID, wa)
	}

	mw.compact = true
	mw.compactHovered = false
	mw.compactDragging = false
	mw.syncInputRegion()
	mw.syncAdaptiveZoomForWidth(target.W)
	mw.animateToCard(target, springCompactEnter, false, 0, 0, func() {
		mw.syncAdaptiveZoom()
	})
	mw.win.Invalidate()
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

// expandFromCompactMode smoothly springs a compact mini-window back to its full interactive size
// centered around its current free screen position.
func (mw *miniWin) expandFromCompactMode() {
	if !mw.compact || mw.closing || mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	mw.stopDragWatch()
	mw.stopCompactWatch()
	mw.cancelCornerResize()

	wa := displayWorkAreaForCard(mw.card)
	target := calcMiniExpandCardFromCompact(mw.card, mw.preCompactCard, mw.ratioID, wa)

	mw.compact = false
	mw.compactHovered = false
	mw.compactDragging = false
	mw.savedCard = target
	mw.syncInputRegion()
	mw.syncAdaptiveZoomForWidth(target.W)
	mw.animateToCard(target, springCompactExpand, false, 0, 0, func() {
		mw.syncAdaptiveZoom()
		if mw.win != nil && !mw.win.IsDestroyed() {
			mw.win.Focus()
		}
		if mw.webView != nil && !mw.webView.IsDestroyed() {
			mw.webView.Focus()
		}
	})
	mw.win.Invalidate()
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

func (mw *miniWin) islandAnchorOffset() (float32, float32) {
	if mw.mgr == nil || mw.mgr.app == nil || mw.mgr.app.win == nil {
		return 0, -18
	}
	ib := mw.mgr.app.win.Bounds()
	icx := float64(ib.X + ib.Width/2)
	icy := float64(ib.Y + 32)
	if mw.mgr.app.isBottomAnchoredNow(mw.mgr.app.layout()) {
		icy = float64(ib.Y + ib.Height - 32)
	}
	mcx := float64(mw.card.X + mw.card.W/2)
	mcy := float64(mw.card.Y + mw.card.H/2)
	dx := icx - mcx
	dy := icy - mcy
	dist := math.Hypot(dx, dy)
	if dist < 1 {
		return 0, -18
	}
	// Subtle directional pull toward the main island (clamped to ~38 DIP so it stays inside the window canvas).
	pull := math.Min(36.0, dist*0.14)
	return float32(dx / dist * pull), float32(dy / dist * pull)
}

func (mw *miniWin) minimizeToIsland() {
	if mw.hidden || mw.closing || mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	mw.cardOpen = false
	mw.stopDragWatch()
	mw.stopCompactWatch()
	mw.cancelCornerResize()
	mw.stopBoundsAnim()
	mw.savedCard = mw.card
	mw.visState = miniVisHiding
	mw.win.Invalidate()

	dx, dy := mw.islandAnchorOffset()
	nudge := miniRect{
		X: mw.card.X + int(math.Round(float64(dx)*1.3)),
		Y: mw.card.Y + int(math.Round(float64(dy)*1.3)),
		W: mw.card.W,
		H: mw.card.H,
	}
	mw.animateToCard(nudge, springParams{Stiffness: 320, Damping: 32, Mass: 1}, false, 0, 0, nil)

	time.AfterFunc(200*time.Millisecond, func() {
		if mw.win == nil || mw.win.IsDestroyed() {
			return
		}
		mw.win.Update(func() {
			if mw.visState != miniVisHiding || mw.closing {
				return
			}
			mw.stopBoundsAnim()
			mw.hidden = true
			mw.visState = miniVisHidden
			mw.applyCardBounds(mw.savedCard)
			mw.win.Hide()
			if mw.mgr != nil {
				mw.mgr.notifyIsland()
			}
		})
	})
}

func (mw *miniWin) restoreFromIsland() {
	if mw.closing || mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	if !mw.hidden && mw.visState == miniVisShown {
		if mw.compact {
			mw.expandFromCompactMode()
		}
		mw.focusWithPulse()
		return
	}
	mw.stopBoundsAnim()
	target := mw.savedCard
	if target.W <= 0 || target.H <= 0 {
		target = mw.card
	}
	if mw.compact {
		target = clampMiniCompactToWorkArea(target, displayWorkAreaForCard(target))
	} else {
		target = clampMiniCardToWorkArea(target, displayWorkAreaForCard(target))
	}
	mw.card = target

	dx, dy := mw.islandAnchorOffset()
	start := miniRect{
		X: target.X + int(math.Round(float64(dx)*0.8)),
		Y: target.Y + int(math.Round(float64(dy)*0.8)),
		W: target.W,
		H: target.H,
	}
	mw.applyCardBounds(start)
	mw.hidden = false
	mw.visState = miniVisEntering
	mw.win.Show()
	mw.win.Focus()
	mw.win.Invalidate()
	mw.animateToCard(target, springMove, false, 0, 0, nil)

	time.AfterFunc(24*time.Millisecond, func() {
		if mw.win == nil || mw.win.IsDestroyed() {
			return
		}
		mw.win.Update(func() {
			if mw.visState == miniVisEntering {
				mw.visState = miniVisShown
				mw.win.Invalidate()
			}
		})
	})
	if mw.mgr != nil {
		mw.mgr.notifyIsland()
	}
}

func (mw *miniWin) focusWithPulse() {
	if mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	mw.pulseAt = time.Now()
	mw.win.Show()
	mw.win.Focus()
	mw.win.Invalidate()
}

func (mw *miniWin) closeAnimated() {
	if mw.closing || mw.win == nil || mw.win.IsDestroyed() {
		return
	}
	mw.rememberCurrentSize()
	mw.closing = true
	mw.cardOpen = false
	mw.stopDragWatch()
	mw.stopCompactWatch()
	mw.cancelCornerResize()
	mw.stopBoundsAnim()
	if mw.hidden {
		mw.destroyImmediate()
		return
	}
	mw.visState = miniVisClosing
	mw.win.Invalidate()
	time.AfterFunc(185*time.Millisecond, func() {
		if mw.win == nil || mw.win.IsDestroyed() {
			return
		}
		mw.win.Update(mw.destroyImmediate)
	})
}
