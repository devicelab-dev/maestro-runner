package devicelab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
)

// ============================================================================
// Tap Commands
// ============================================================================

// unansweredTap ends a tap whose find-and-click got no answer from the agent.
// The agent may have tapped before the answer was lost, so the tap is not sent
// again: polling on would tap a second time. nil for any other outcome.
func unansweredTap(step *flow.TapOnStep, err error) *core.CommandResult {
	if err == nil || !errors.Is(err, core.ErrUnanswered) {
		return nil
	}
	return errorResult(err, fmt.Sprintf("Tap on %s not confirmed: the agent did not answer, and the tap is not repeated because it may already have happened: %v",
		step.Selector.Describe(), err))
}

func (d *Driver) tapOn(step *flow.TapOnStep) *core.CommandResult {
	// Check if using Point WITHOUT selector (screen-relative tap)
	if step.Point != "" && step.Selector.IsEmpty() {
		return d.tapOnPointWithCoords(step.Point)
	}

	wasInput := d.consumeInputFlag()

	// Quick check: if previous step was input and keyboard is blocking, fail
	// fast. A text or id tap goes to the agent, which taps the part of the
	// element the keyboard leaves showing, so only a fully covered element
	// fails there; every other tap aims at the centre.
	agentPlaced := (step.Selector.Text != "" || step.Selector.ID != "") && step.Point == "" &&
		!step.Selector.HasRelativeSelector() && !step.Selector.HasIndex() && !d.isBrowserMode()
	covering := keyboardStillCovering
	if agentPlaced {
		covering = keyboardCoversAll
	}
	if result := d.checkKeyboardBlockingFor(wasInput, step.Selector, covering); result != nil {
		return result
	}

	// For text- AND id-based taps, use FindAndClick —
	// single atomic Java call: find node + coordinate click at center.
	// No stale nodes, no performAction, no parent walk-up. Routing id
	// selectors through this path gives them the same tree-signature
	// settle that text selectors get (agent's findAndClick → findElement
	// with settle=true), so id taps don't fire mid-animation. The agent taps
	// a match of its own choosing, clickable ones first, so a written index
	// goes to the page-source lookup below, which counts matches by position
	// (#260), index 0 included (#306). In a browser the page is asked over
	// CDP, which reads the index itself; only a non-zero one leaves here.
	indexByPosition := step.Selector.HasIndex()
	if d.isBrowserMode() {
		indexByPosition = step.Selector.HasNonZeroIndex()
	}
	if (step.Selector.Text != "" || step.Selector.ID != "") && step.Point == "" &&
		!step.Selector.HasRelativeSelector() && !indexByPosition {
		// Browser mode: find via CDP and click via CDP
		if d.isBrowserMode() {
			return d.tapOnBrowser(step)
		}

		// Clickable-first: prefer buttons over labels. The agent promotes a text
		// match to its nearest clickable ancestor when .clickable(true) is set,
		// so "tapOn: SIGN IN" hits the clickable login-button ViewGroup even
		// when the text lives on a non-clickable TextView child.
		clickableStrategies, _ := buildClickableOnlyStrategies(step.Selector)
		allStrategies, err := buildSelectors(step.Selector, 0)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Failed to build selectors: %v", err))
		}
		// Clickable-first promotes a text/label match to its nearest clickable
		// ancestor, which is right for native buttons whose label sits on a
		// non-clickable child. But inside a WebView that ancestor is often a
		// large container whose centre misses the real input: a hosted form
		// field (e.g. Shopify checkout's card iframe) then never receives focus
		// and the key events that follow go nowhere. When a WebView is present,
		// tap the matched element's OWN centre first — the same
		// coordinate-tap-at-element-centre upstream Maestro uses, which lands on
		// the field and focuses it. Clickable strategies stay as a fallback.
		var strategies []LocatorStrategy
		if d.webView != nil && d.webView.isConnected() {
			strategies = append(allStrategies, clickableStrategies...)
			// Remember the label so a following inputText can find+focus the
			// matching cross-origin iframe input over CDP if the native tap
			// didn't reach it (hosted card fields). The label may arrive as a
			// plain text, a regex ("^Card number$"), or a substring — the CDP
			// side normalises to alphanumerics, so pass whichever is set.
			switch {
			case step.Selector.Text != "":
				d.lastWebTapText = step.Selector.Text
			case step.Selector.TextRegex != "":
				d.lastWebTapText = step.Selector.TextRegex
			case step.Selector.TextContains != "":
				d.lastWebTapText = step.Selector.TextContains
			}
		} else {
			strategies = append(clickableStrategies, allStrategies...)
		}

		timeout := d.calculateTimeout(step.IsOptional(), step.TimeoutMs)
		ctx, cancel := context.WithTimeout(d.parentContext(), timeout)
		defer cancel()

		// Read once: cached after the first call, and the agent needs it on
		// every attempt. Zero on failure, which tells the agent to click
		// unconditionally — the pre-#162 behaviour.
		guardW, guardH, guardErr := d.tappableScreenSize()
		if guardErr != nil {
			guardW, guardH = 0, 0
		}
		// Hit-testing costs one tree walk per attempt and only ever turns a
		// tap that would have been swallowed into a re-poll. Off switch for a
		// tree pathological enough that the walk is not worth it.
		hitTest := os.Getenv("MAESTRO_DISABLE_HIT_TEST") == ""

		// The system file picker ignores the agent's injected tap: DocumentsUI
		// acknowledges the DOWN/UP and never opens the row, while the same tap
		// through `input tap` does (#87, and again on the #167 picker flow —
		// uiautomator2 selects the file, devicelab does not). The foreground
		// check costs ~120ms, so it only runs when the selector reads like a
		// file name, which is what a picker flow taps.
		if d.device != nil && looksLikeFileName(step.Selector.Text) && d.isDocumentsUIForeground() {
			return d.tapViaInputTap(ctx, step, strategies)
		}

		var lastErr error
		for {
			select {
			case <-ctx.Done():
				// WebView control the native tap can't reach (e.g. Shopify checkout's
				// "Review order" / "Pay now" — a11y exposes the label on a non-clickable
				// node, so no clickable node matches). Fall back to a CDP click of the
				// element whose text matches, in the WebView's own context.
				if os.Getenv("MAESTRO_CDP_IFRAME_FILL") != "" && d.webView != nil && d.webView.isConnected() {
					if p := webTextPattern(step.Selector); p != "" {
						if ok, _ := d.webView.clickIframeElementByText(p, false); ok {
							return successResult(fmt.Sprintf("Tapped on: %s (CDP)", step.Selector.Describe()), nil)
						}
					}
				}
				if lastErr != nil {
					return errorResult(fmt.Errorf("%s: %w", ctx.Err(), lastErr), fmt.Sprintf("Element not found: %v", lastErr))
				}
				return errorResult(ctx.Err(), fmt.Sprintf("Element not found: %v", ctx.Err()))
			default:
				d.ensureWebViewConnection()

				// Re-check: browser mode may have been detected after ensureWebViewConnection
				if d.isBrowserMode() {
					return d.tapOnBrowser(step)
				}

				// Capture the pre-tap tree hash so a later failing assertion
				// can detect "tap had no effect" and retry.
				d.recordTap(step.Selector)

				// One call tries every form on one read of the screen; an
				// agent without it gets one call per form.
				if !d.noFindFirstAndClick {
					pairs := make([]string, 0, 2*len(strategies))
					for _, s := range strategies {
						pairs = append(pairs, s.Strategy, s.Value)
					}
					elem, clicked, blockedBy, idx, err := d.client.FindFirstAndClickChecked(pairs, guardW, guardH, hitTest)
					if res := unansweredTap(step, err); res != nil {
						return res
					}
					if err == nil && idx >= 0 && idx < len(strategies) {
						if res, retry := d.tapHit(step, strategies[idx], elem, clicked, blockedBy, guardW, guardH); res != nil {
							return res
						} else {
							lastErr = retry
						}
						continue
					}
					if err != nil && strings.Contains(err.Error(), "Unknown method") {
						d.noFindFirstAndClick = true
					} else {
						if err != nil {
							lastErr = err
						}
						time.Sleep(snapshotPollGap)
						continue
					}
				}

				for _, s := range strategies {
					d.recordTap(step.Selector)
					elem, clicked, blockedBy, err := d.client.FindAndClickChecked(s.Strategy, s.Value, guardW, guardH, hitTest)
					if res := unansweredTap(step, err); res != nil {
						return res
					}
					if err == nil {
						if res, retry := d.tapHit(step, s, elem, clicked, blockedBy, guardW, guardH); res != nil {
							return res
						} else {
							lastErr = retry
						}
						break
					}
					lastErr = err
				}
			}
		}
	}

	// Browser mode: all selectors go through CDP find + CDP click
	if d.isBrowserMode() {
		return d.tapOnBrowser(step)
	}

	_, info, err := d.findElementForTap(step.Selector, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		err = d.notFoundOrCrash(err)
		return errorResult(err, fmt.Sprintf("Element not found: %v", err))
	}
	if info == nil {
		return errorResult(fmt.Errorf("nil element info"), "Element info is nil")
	}

	logger.Info("[devicelab] tap target for %s: bounds=[%d,%d][%d,%d] (w=%d h=%d)",
		step.Selector.Describe(),
		info.Bounds.X, info.Bounds.Y,
		info.Bounds.X+info.Bounds.Width, info.Bounds.Y+info.Bounds.Height,
		info.Bounds.Width, info.Bounds.Height)

	// If Point is specified WITH selector, tap at relative position within element bounds
	if step.Point != "" && info.Bounds.Width > 0 {
		x, y, parseErr := core.ParsePointCoords(step.Point, info.Bounds.Width, info.Bounds.Height)
		if parseErr != nil {
			return errorResult(parseErr, fmt.Sprintf("Invalid point coordinates: %v", parseErr))
		}
		x += info.Bounds.X
		y += info.Bounds.Y
		if bad := d.guardTapInjection(step.Selector.Describe(), info.Bounds, x, y); bad != nil {
			return bad
		}
		if err := d.clickTarget(x, y, info.Bounds, step.Selector.Describe()); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to tap at relative point: %v", err))
		}
		return successResult(fmt.Sprintf("Tapped at relative point (%d, %d) on element", x, y), info)
	}

	x, y := info.Bounds.Center()
	if bad := d.guardTapInjection(step.Selector.Describe(), info.Bounds, x, y); bad != nil {
		return bad
	}

	// If duration is set (or longPress: true), hold the press for that long.
	if step.DurationMs > 0 || step.LongPress {
		duration := core.LongPressMs(step.DurationMs)
		if err := d.client.LongClick(x, y, duration); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to press for %dms: %v", duration, err))
		}
		return successResult("Pressed on element", info)
	}

	// Always use coordinate-based tap (not accessibility performAction).
	// Coordinate taps simulate real touch events, which work reliably for
	// repeated taps on the same button and custom click handlers.
	if err := d.clickTarget(x, y, info.Bounds, step.Selector.Describe()); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to tap at coordinates: %v", err))
	}

	return successResult("Tapped on element", info)
}

// windowCheckingClicker is a client whose coordinate tap can also report
// another window over the tap point (maestro.Adapter). Optional, so the
// DeviceLabClient interface and its fakes stay as they are.
type windowCheckingClicker interface {
	ClickChecked(x, y int, target core.Bounds) (coveredBy string, err error)
}

// windowCheckingToucher adds the same report for a double tap and a long
// press (maestro.Adapter).
type windowCheckingToucher interface {
	DoubleClickChecked(x, y int, target core.Bounds) (coveredBy string, err error)
	LongClickChecked(x, y, durationMs int, target core.Bounds) (coveredBy string, err error)
}

// clickTarget taps (x, y) for the element at target and warns when the agent
// finds another window over the point: Android sends a touch to the topmost
// window there, so a keyboard, dialog or overlay would take the tap instead
// of the element. Only a warning: the tap has gone out, and the find-and-click
// path, which can refuse or move a tap, has its own hit test.
// MAESTRO_DISABLE_HIT_TEST turns the check off, as it does that one.
func (d *Driver) clickTarget(x, y int, target core.Bounds, what string) error {
	c, ok := d.client.(windowCheckingClicker)
	if !ok || os.Getenv("MAESTRO_DISABLE_HIT_TEST") != "" {
		return d.client.Click(x, y)
	}
	coveredBy, err := c.ClickChecked(x, y, target)
	warnCovered("tap", what, x, y, coveredBy, err)
	return err
}

// doubleClickTarget double-taps (x, y) for the element at target, warning as
// clickTarget does.
func (d *Driver) doubleClickTarget(x, y int, target core.Bounds, what string) error {
	c, ok := d.client.(windowCheckingToucher)
	if !ok || os.Getenv("MAESTRO_DISABLE_HIT_TEST") != "" {
		return d.client.DoubleClick(x, y)
	}
	coveredBy, err := c.DoubleClickChecked(x, y, target)
	warnCovered("double tap", what, x, y, coveredBy, err)
	return err
}

// longClickTarget long-presses (x, y) for the element at target, warning as
// clickTarget does.
func (d *Driver) longClickTarget(x, y, durationMs int, target core.Bounds, what string) error {
	c, ok := d.client.(windowCheckingToucher)
	if !ok || os.Getenv("MAESTRO_DISABLE_HIT_TEST") != "" {
		return d.client.LongClick(x, y, durationMs)
	}
	coveredBy, err := c.LongClickChecked(x, y, durationMs, target)
	warnCovered("long press", what, x, y, coveredBy, err)
	return err
}

func warnCovered(gesture, what string, x, y int, coveredBy string, err error) {
	if err == nil && coveredBy != "" {
		logger.Warn("[devicelab] %s on %s at (%d,%d): the point is under %s, which may receive the %s instead of the element", gesture, what, x, y, coveredBy, gesture)
	}
}

// tapHit handles a find-and-click that found an element for step via s. It
// returns the step's result when the tap went out, or the reason to poll
// again when the agent declined to tap (covered point, untappable rect).
func (d *Driver) tapHit(step *flow.TapOnStep, s LocatorStrategy, elem *uiautomator2.Element, clicked bool, blockedBy string, guardW, guardH int) (*core.CommandResult, error) {
	var lastErr error
	info := &core.ElementInfo{
		Visible: true,
		Enabled: true,
	}
	if t, err := elem.Text(); err == nil {
		info.Text = t
	}
	rectOK := false
	if rect, err := elem.Rect(); err == nil {
		info.Bounds = core.Bounds{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}
		rectOK = true
	}
	logger.Info("[devicelab] FindAndClick hit for %s via %s=%s: bounds=[%d,%d][%d,%d] (w=%d h=%d) center=(%d,%d)",
		step.Selector.Describe(), s.Strategy, s.Value,
		info.Bounds.X, info.Bounds.Y,
		info.Bounds.X+info.Bounds.Width, info.Bounds.Y+info.Bounds.Height,
		info.Bounds.Width, info.Bounds.Height,
		info.Bounds.X+info.Bounds.Width/2, info.Bounds.Y+info.Bounds.Height/2)

	// #94: reject a tap whose rect is malformed (non-positive
	// width/height) or whose centre lies off-screen, and keep
	// polling. The agent's id-find path applies no on-screen
	// filter, so a just-opened bottom sheet's first laid-out
	// frame yields a clipped rect (top>bottom) and FindAndClick
	// injects the tap off-screen — a no-op that leaves the flow
	// desynced. A settled frame a moment later taps the real
	// target. (Mirrors the assert-side viewport check from #39.)
	// The agent declined to tap. Nothing was injected,
	// so just keep polling for a settled frame.
	if !clicked {
		// blockedBy is set when the hit test found something
		// over the point; otherwise the rect itself was bad.
		if blockedBy != "" {
			logger.Info("[devicelab] tap skipped before injection for %s: point covered by %s — re-polling",
				step.Selector.Describe(), blockedBy)
			lastErr = fmt.Errorf("tap point is covered by %s", blockedBy)
		} else {
			logger.Info("[devicelab] tap skipped before injection (untappable rect) for %s: w=%d h=%d center=(%d,%d) screen=%dx%d — re-polling",
				step.Selector.Describe(), info.Bounds.Width, info.Bounds.Height,
				info.Bounds.X+info.Bounds.Width/2, info.Bounds.Y+info.Bounds.Height/2, guardW, guardH)
			lastErr = fmt.Errorf("element rect not tappable (w=%d h=%d center=(%d,%d) screen=%dx%d)",
				info.Bounds.Width, info.Bounds.Height,
				info.Bounds.X+info.Bounds.Width/2, info.Bounds.Y+info.Bounds.Height/2, guardW, guardH)
		}
		time.Sleep(50 * time.Millisecond)
		return nil, lastErr
	}

	// Fallback for an agent predating the guard above: it
	// has already clicked, so this only stops a second tap.
	if rectOK {
		// Validate against the FULL physical display (same coordinate
		// space as info.Bounds, which come from the accessibility
		// hierarchy). screenSize() can report the USABLE height (minus
		// the status bar), which wrongly condemns on-screen bottom
		// buttons/FABs whose centre sits in the bottom band.
		if sw, sh, serr := d.tappableScreenSize(); serr == nil && !boundsTappable(info.Bounds, sw, sh) {
			logger.Info("[devicelab] tap rejected (off-screen/malformed rect) for %s: w=%d h=%d center=(%d,%d) screen=%dx%d — re-polling",
				step.Selector.Describe(), info.Bounds.Width, info.Bounds.Height,
				info.Bounds.X+info.Bounds.Width/2, info.Bounds.Y+info.Bounds.Height/2, sw, sh)
			lastErr = fmt.Errorf("element rect not tappable (w=%d h=%d center=(%d,%d) screen=%dx%d)",
				info.Bounds.Width, info.Bounds.Height,
				info.Bounds.X+info.Bounds.Width/2, info.Bounds.Y+info.Bounds.Height/2, sw, sh)
			time.Sleep(50 * time.Millisecond)
			return nil, lastErr
		}
	}

	// Post-tap verification candidates (all wired but
	// NOT called — empirically none reliably distinguish
	// "tap had effect" from "tap fired ripple only" on
	// the React Navigation showcase app):
	//   d.tapHadEffectViaWindowUpdate("")  // Maestro's isWindowUpdating
	//   d.tapHadEffect()                   // element-presence check
	// Both produce false positives (ripples count) and
	// false negatives (buttons persist across screens).
	return successResult("Tapped on element", info), nil
}

// tapPointInjectable reports whether a resolved tap point may be injected: the
// element must be a real rectangle, and the point must land on the display.
//
// Both halves matter and catch different things. The centre of a clipped rect
// (top > bottom, so a negative height) can still be on-screen — in #162 it was
// (540,2109) on a 1080x2400 display — so the on-screen test alone would pass
// it; only the malformed-rect test rejects it. Conversely a well-formed rect
// scrolled off the bottom needs the on-screen test.
func tapPointInjectable(b core.Bounds, x, y, screenW, screenH int) bool {
	if b.Width <= 0 || b.Height <= 0 {
		return false
	}
	return x >= 0 && x < screenW && y >= 0 && y < screenH
}

// guardTapInjection returns a failing result when a tap must not be injected,
// or nil to proceed.
//
// The coordinate paths resolve (x, y) here and inject them directly, so the
// agent-side guard in findAndClick never sees them — the check has to happen
// here or nowhere. Injecting anyway is worse than failing: a clipped rect's
// point lands outside the element, and on a screen with a bottom tab bar that
// is a tab, so the tap navigates and every later step runs on the wrong
// screen (#162).
//
// Unlike the findAndClick path this does not re-poll for a settled frame: the
// element has already been resolved by a find that polls, and these paths
// (point:, relative, index, duration) have no surrounding retry loop to hook
// into. Failing with the rect in the message is the honest outcome — the flow
// stops where the problem is instead of drifting.
//
// A screen size we cannot read disables the check rather than blocking a tap
// that would otherwise have worked.
func (d *Driver) guardTapInjection(desc string, b core.Bounds, x, y int) *core.CommandResult {
	sw, sh, err := d.tappableScreenSize()
	if err != nil || sw <= 0 || sh <= 0 {
		return nil
	}
	if tapPointInjectable(b, x, y, sw, sh) {
		return nil
	}
	logger.Info("[devicelab] tap skipped before injection for %s: bounds w=%d h=%d point=(%d,%d) screen=%dx%d",
		desc, b.Width, b.Height, x, y, sw, sh)
	e := fmt.Errorf("element rect not tappable (w=%d h=%d point=(%d,%d) screen=%dx%d)",
		b.Width, b.Height, x, y, sw, sh)
	return errorResult(e, fmt.Sprintf("Element not tappable: %v", e))
}

// boundsTappable reports whether b is a real on-screen rectangle whose centre
// can be tapped. It rejects a malformed rect (non-positive width/height — e.g.
// a clipped first-frame rect with top>bottom) and one whose centre falls
// outside the display. Used to avoid injecting a lost off-screen tap (#94).
func boundsTappable(b core.Bounds, screenW, screenH int) bool {
	if b.Width <= 0 || b.Height <= 0 {
		return false
	}
	cx := b.X + b.Width/2
	cy := b.Y + b.Height/2
	return cx >= 0 && cx < screenW && cy >= 0 && cy < screenH
}

// tapOnBrowser handles tapOn entirely via CDP for Chrome browser mode.
func (d *Driver) tapOnBrowser(step *flow.TapOnStep) *core.CommandResult {
	return d.tapOnBrowserWith(step, d.webView.findWebOnce)
}

// tapOnBrowserWith is tapOnBrowser with the page lookup given.
func (d *Driver) tapOnBrowserWith(step *flow.TapOnStep, findOnPage func(flow.Selector) (core.Element, error)) *core.CommandResult {
	timeout := d.calculateTimeout(step.IsOptional(), step.TimeoutMs)
	deadline := time.Now().Add(timeout)

	var lastErr error
	var streak pageMissStreak
	for time.Now().Before(deadline) {
		d.ensureWebViewConnection()
		// The browser is gone (back in the app): find there, in the time left.
		if !d.isBrowserMode() {
			rest := *step
			rest.TimeoutMs = msUntil(deadline)
			return d.tapOn(&rest)
		}
		webElem, err := findOnPage(step.Selector)
		if err == nil {
			we, ok := webElem.(*WebElement)
			if !ok {
				return errorResult(fmt.Errorf("unexpected element type"), "Failed to tap via CDP")
			}
			if clickErr := we.Click(); clickErr != nil {
				return errorResult(clickErr, "Failed to tap via CDP")
			}
			return successResult("Tapped on element", webElem.Info())
		}
		lastErr = err
		// The page has kept answering that it does not hold it: the
		// browser's own UI (address bar, tabs, menus). A page that could not
		// be asked, or one that said so only just now, is waited on.
		if streak.held(err) {
			if info, uiErr := d.findBrowserUIOnce(step.Selector); uiErr == nil {
				return d.tapBrowserUI(step, info)
			} else if checksBySnapshot(step.Selector) {
				lastErr = uiErr
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if lastErr != nil {
		return errorResult(fmt.Errorf("timeout: %w", lastErr), fmt.Sprintf("Element not found: %v", lastErr))
	}
	return errorResult(fmt.Errorf("element not found"), "Element not found")
}

// tapBrowserUI taps an element of the browser's own UI at its centre, or at
// the step's point within it.
func (d *Driver) tapBrowserUI(step *flow.TapOnStep, info *core.ElementInfo) *core.CommandResult {
	desc := step.Selector.Describe()
	x, y, err := core.PointInBounds(step.Point, info.Bounds)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid point coordinates: %v", err))
	}
	if bad := d.guardTapInjection(desc, info.Bounds, x, y); bad != nil {
		return bad
	}
	if step.DurationMs > 0 || step.LongPress {
		duration := core.LongPressMs(step.DurationMs)
		if err := d.client.LongClick(x, y, duration); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to press for %dms: %v", duration, err))
		}
		return successResult("Pressed on element (browser UI)", info)
	}
	if err := d.clickTarget(x, y, info.Bounds, desc); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to tap at coordinates: %v", err))
	}
	return successResult("Tapped on element (browser UI)", info)
}

// msUntil is the time left before deadline as a step timeout, at least 1ms so
// it is not read as "no timeout set".
func msUntil(deadline time.Time) int {
	if ms := int(time.Until(deadline) / time.Millisecond); ms > 0 {
		return ms
	}
	return 1
}

// tapOnPointWithCoords handles point-based tap with either percentage or absolute coordinates.
func (d *Driver) tapOnPointWithCoords(point string) *core.CommandResult {
	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to get screen size: %v", err))
	}

	x, y, err := core.ParsePointCoords(point, width, height)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid point coordinates: %v", err))
	}

	if err := d.client.Click(x, y); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to tap at point: %v", err))
	}

	return successResult(fmt.Sprintf("Tapped at (%d, %d)", x, y), nil)
}

func (d *Driver) dragAndDrop(step *flow.DragAndDropStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "dragAndDrop requires device access")
	}

	fromX, fromY, info, err := d.resolveGesturePoint(step.From, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("dragAndDrop: from: %v", err))
	}
	toX, toY, _, err := d.resolveGesturePoint(step.To, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("dragAndDrop: to: %v", err))
	}

	// The agent has no drag RPC, so the gesture goes through Android's own
	// `input draganddrop`, which long-presses (the system long-press timeout)
	// before moving — the lift reorder UIs need. That timeout is fixed by the
	// system: a custom holdDuration beyond it is not controllable on this
	// driver. The trailing argument is the move duration.
	cmd := fmt.Sprintf("input draganddrop %d %d %d %d %d", fromX, fromY, toX, toY, step.Duration)
	if out, err := d.device.Shell(cmd); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to drag (input draganddrop needs Android 12+): %v — %s", err, out))
	}
	return successResult(fmt.Sprintf("Dragged from (%d, %d) to (%d, %d)", fromX, fromY, toX, toY), info)
}

// resolveGesturePoint turns a drag endpoint — a bare point, a selector, or a
// selector plus a point inside it — into screen coordinates, following the
// same percentage/absolute rules as tapOn.
func (d *Driver) resolveGesturePoint(sel flow.Selector, optional bool, stepTimeoutMs int) (int, int, *core.ElementInfo, error) {
	if sel.IsEmpty() {
		width, height, err := d.screenSize()
		if err != nil {
			return 0, 0, nil, err
		}
		x, y, err := core.ParsePointCoords(sel.Point, width, height)
		return x, y, nil, err
	}

	_, info, err := d.findElementForTap(sel, optional, stepTimeoutMs)
	if err != nil {
		return 0, 0, nil, err
	}
	if info == nil {
		return 0, 0, nil, fmt.Errorf("nil element info")
	}
	x, y, err := core.PointInBounds(sel.Point, info.Bounds)
	return x, y, info, err
}

func (d *Driver) doubleTapOn(step *flow.DoubleTapOnStep) *core.CommandResult {
	// A bare point has no element to be relative to: it is a place on the
	// screen, as it is for tapOn, so it returns before the keyboard check.
	if step.Selector.IsEmpty() && step.Selector.Point != "" {
		x, y, _, err := d.resolveGesturePoint(step.Selector, step.IsOptional(), step.TimeoutMs)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Invalid point coordinates: %v", err))
		}
		if err := d.client.DoubleClick(x, y); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to double tap at coordinates: %v", err))
		}
		return successResult(fmt.Sprintf("Double tapped at (%d, %d)", x, y), nil)
	}

	wasInput := d.consumeInputFlag()

	if result := d.checkKeyboardBlocking(wasInput, step.Selector); result != nil {
		return result
	}

	_, info, err := d.findElementForTap(step.Selector, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		err = d.notFoundOrCrash(err)
		return errorResult(err, fmt.Sprintf("Element not found: %v", err))
	}

	x, y, perr := core.PointInBounds(step.Selector.Point, info.Bounds)
	if perr != nil {
		return errorResult(perr, fmt.Sprintf("Invalid point coordinates: %v", perr))
	}
	if bad := d.guardTapInjection(step.Selector.Describe(), info.Bounds, x, y); bad != nil {
		return bad
	}
	if err := d.doubleClickTarget(x, y, info.Bounds, step.Selector.Describe()); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to double tap at coordinates: %v", err))
	}

	return successResult("Double tapped on element", info)
}

func (d *Driver) longPressOn(step *flow.LongPressOnStep) *core.CommandResult {
	// A bare point has no element to be relative to: it is a place on the
	// screen, as it is for tapOn, so it returns before the keyboard check.
	if step.Selector.IsEmpty() && step.Selector.Point != "" {
		x, y, _, err := d.resolveGesturePoint(step.Selector, step.IsOptional(), step.TimeoutMs)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Invalid point coordinates: %v", err))
		}
		if err := d.client.LongClick(x, y, core.LongPressMs(step.DurationMs)); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to long press at coordinates: %v", err))
		}
		return successResult(fmt.Sprintf("Long pressed at (%d, %d)", x, y), nil)
	}

	wasInput := d.consumeInputFlag()

	if result := d.checkKeyboardBlocking(wasInput, step.Selector); result != nil {
		return result
	}

	_, info, err := d.findElementForTap(step.Selector, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		err = d.notFoundOrCrash(err)
		return errorResult(err, fmt.Sprintf("Element not found: %v", err))
	}

	duration := core.LongPressMs(step.DurationMs)

	x, y, perr := core.PointInBounds(step.Selector.Point, info.Bounds)
	if perr != nil {
		return errorResult(perr, fmt.Sprintf("Invalid point coordinates: %v", perr))
	}
	if bad := d.guardTapInjection(step.Selector.Describe(), info.Bounds, x, y); bad != nil {
		return bad
	}
	if err := d.longClickTarget(x, y, duration, info.Bounds, step.Selector.Describe()); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to long press at coordinates: %v", err))
	}

	return successResult("Long pressed on element", info)
}

func (d *Driver) tapOnPoint(step *flow.TapOnPointStep) *core.CommandResult {
	x, y := step.X, step.Y

	if step.Point != "" {
		width, height, err := d.screenSize()
		if err != nil {
			return errorResult(err, fmt.Sprintf("Failed to get screen size: %v", err))
		}

		x, y, err = core.ParsePointCoords(step.Point, width, height)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Invalid point coordinates: %v", err))
		}
	}

	if x == 0 && y == 0 {
		return errorResult(fmt.Errorf("no point specified"), "Either point or x/y coordinates required")
	}

	if step.DurationMs > 0 || step.LongPress {
		duration := core.LongPressMs(step.DurationMs)
		if err := d.client.LongClick(x, y, duration); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to press at point for %dms: %v", duration, err))
		}
		return successResult(fmt.Sprintf("Pressed at (%d, %d)", x, y), nil)
	}

	if err := d.client.Click(x, y); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to tap at point: %v", err))
	}

	return successResult(fmt.Sprintf("Tapped at (%d, %d)", x, y), nil)
}

// ============================================================================
// Assert Commands
// ============================================================================

func (d *Driver) assertVisible(step *flow.AssertVisibleStep) *core.CommandResult {
	wasInput := d.consumeInputFlag()

	if result := d.checkKeyboardBlocking(wasInput, step.Selector); result != nil {
		return result
	}

	// Browser mode: use JS RAF-based polling (60fps in-browser, single CDP call).
	if d.isBrowserMode() && d.webView != nil && d.webView.isConnected() {
		if step.Count != "" {
			err := fmt.Errorf("count is not supported in browser mode")
			return errorResult(err, "assertVisible count: not supported in browser mode")
		}
		timeout := step.TimeoutMs
		if timeout <= 0 {
			timeout = 5000
		}
		deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
		if res := d.assertVisibleBrowser(step.Selector, timeout); res != nil {
			return res
		}
		// The browser is gone (back in the app): look there, in the time left.
		rest := *step
		rest.TimeoutMs = msUntil(deadline)
		step = &rest
	}

	// A count assertion needs every match, not the first one — route to the
	// page-source path, which is the only enumerator we have.
	if step.Count != "" {
		return d.assertVisibleCount(step)
	}

	// Hosted WebView content — Shopify checkout's card-field values and the
	// order-confirmation text — isn't in the a11y tree and the JS helper can't
	// reach cross-origin frames, so a plain `visible: text` assert can't see it
	// even though it's on screen. When enabled and a WebView is connected, poll
	// native and a direct CDP text search together.
	if os.Getenv("MAESTRO_CDP_IFRAME_FILL") != "" && d.webView != nil && d.webView.isConnected() && webTextPattern(step.Selector) != "" {
		return d.assertVisibleWithWebViewText(step)
	}

	var info *core.ElementInfo
	var err error
	if checksBySnapshot(step.Selector) {
		info, err = d.findVisible(step.Selector, step.IsOptional(), step.TimeoutMs)
	} else {
		_, info, err = d.findElementFastWithLazyRetry(step.Selector, step.IsOptional(), step.TimeoutMs)
	}
	if err != nil {
		err = d.notFoundOrCrash(err)
		return errorResult(err, fmt.Sprintf("Element not visible: %v", err))
	}

	if info != nil && info.Visible {
		return successResult("Element is visible", info)
	}

	return errorResult(fmt.Errorf("element not visible"), "Element exists but is not visible")
}

// webTextPattern returns a JS regex source for the selector's text, or "" if the
// selector isn't text-based. A regex selector is used verbatim; a plain text /
// substring selector is matched literally.
func webTextPattern(sel flow.Selector) string {
	switch {
	case sel.TextRegex != "":
		return sel.TextRegex
	case sel.Text != "":
		return sel.Text
	case sel.TextContains != "":
		return regexp.QuoteMeta(sel.TextContains)
	}
	return ""
}

// assertVisibleWithWebViewText polls, each round, a fast native find and a direct
// CDP text search of the WebView (main frame + iframes) — so hosted values and
// the order-confirmation text that the a11y tree can't expose still satisfy a
// `visible: text` assert once they're on screen.
func (d *Driver) assertVisibleWithWebViewText(step *flow.AssertVisibleStep) *core.CommandResult {
	timeout := step.TimeoutMs
	if timeout <= 0 {
		timeout = 5000
	}
	pattern := webTextPattern(step.Selector)
	deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
	for {
		cdpMatch := d.webView != nil && d.webView.isConnected() && d.webView.webViewMatchesText(pattern)
		_, info, ferr := d.findElementFast(step.Selector, true, 400)
		nativeMatch := ferr == nil && info != nil && info.Visible
		if cdpMatch {
			return successResult("Element is visible (webview text)", nil)
		}
		if nativeMatch {
			return successResult("Element is visible", info)
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(400 * time.Millisecond)
	}
	// Not visible. Return a failure even when the step is optional — matching the
	// non-WebView assertVisible path, whose caller (the executor) makes an optional
	// miss non-fatal. Returning success here instead would make a `when: visible`
	// condition (which reads result.Success) treat a missing element as present,
	// running the wrong branch (e.g. tapping a nonexistent "Review order" button).
	return errorResult(fmt.Errorf("element not visible"), "Element not visible")
}

// assertVisibleCount asserts that the selector matches exactly the requested
// number of visible elements. Polls until the count is right or the assert
// timeout runs out, reporting the last observed count on failure.
func (d *Driver) assertVisibleCount(step *flow.AssertVisibleStep) *core.CommandResult {
	want, _, err := step.ExpectedCount()
	if err != nil {
		return errorResult(err, err.Error())
	}
	if step.Selector.HasRelativeSelector() {
		err := fmt.Errorf("count cannot be combined with relative selectors (childOf/below/...)")
		return errorResult(err, err.Error())
	}

	timeout := d.calculateTimeout(step.IsOptional(), step.TimeoutMs)
	ctx, cancel := context.WithTimeout(d.parentContext(), timeout)
	defer cancel()

	desc := step.Selector.Describe()
	observed := -1
	var lastErr error
	for {
		select {
		case <-ctx.Done():
			if observed < 0 {
				if lastErr != nil {
					return errorResult(lastErr, fmt.Sprintf("Failed to count matches of '%s': %v", desc, lastErr))
				}
				return errorResult(ctx.Err(), fmt.Sprintf("Expected %d visible matches of '%s' but no observation completed: %v", want, desc, ctx.Err()))
			}
			err := fmt.Errorf("expected %d visible matches of '%s', last observed %d", want, desc, observed)
			return errorResult(err, err.Error())
		default:
			n, err := d.countVisibleMatches(step.Selector)
			if err != nil {
				lastErr = err
				continue // page-source round-trip is the natural rate limit
			}
			observed = n
			if n == want {
				return successResult(fmt.Sprintf("%d elements visible", n), nil)
			}
		}
	}
}

// countVisibleMatches reads the page source once and counts visible matches.
func (d *Driver) countVisibleMatches(sel flow.Selector) (int, error) {
	pageSource, err := d.screenXML()
	if err != nil {
		return 0, fmt.Errorf("failed to get page source: %w", err)
	}

	allElements, err := ParsePageSource(pageSource)
	if err != nil {
		return 0, fmt.Errorf("failed to parse page source: %w", err)
	}

	return CountDisplayedMatches(allElements, sel), nil
}

// assertVisibleBrowser uses the injected __maestro.waitForVisible() JS helper.
// RAF-based polling runs inside the browser at ~60fps — resolves within ~16ms of
// element appearing, with a single CDP roundtrip.
func (d *Driver) assertVisibleBrowser(sel flow.Selector, timeoutMs int) *core.CommandResult {
	selectorType, selectorValue := browserSelectorTypeValue(sel)
	desc := sel.DescribeQuoted()

	if d.pageWait != nil {
		return d.waitVisibleInBrowser(sel, timeoutMs, func(waitMs int) (bool, error) {
			return d.pageWait("waitForVisible", sel, waitMs)
		})
	}
	page := d.webView.rodPage()
	if page == nil {
		return errorResult(fmt.Errorf("no CDP connection"), fmt.Sprintf("Element %s not visible: no CDP", desc))
	}
	onPage := func(waitMs int) (bool, error) {
		result, err := page.Timeout(time.Duration(waitMs+1000) * time.Millisecond).Evaluate(
			rod.Eval(`async (type, value, timeout) => (await window.__maestro.waitForVisible(type, value, timeout)) || (`+pageReadyJS+` ? false : null)`,
				selectorType, selectorValue, waitMs).ByPromise(),
		)
		if err != nil {
			return false, err
		}
		if result.Value.Nil() {
			return false, errPageNotReady
		}
		return result.Value.Bool(), nil
	}
	return d.waitVisibleInBrowser(sel, timeoutMs, onPage)
}

// waitVisibleInBrowser passes once onPage sees sel on the page or, after the
// page has kept answering for browserUIAfterMiss that it does not hold sel,
// the screen shows it in the browser's own UI (Chrome's address bar). A page
// that could not be asked (loading) is waited on and the screen is not read.
// A text or id waits on the page in slices and reads the screen between
// them; other selectors are the page's alone.
func (d *Driver) waitVisibleInBrowser(sel flow.Selector, timeoutMs int, onPage func(waitMs int) (bool, error)) *core.CommandResult {
	desc := sel.DescribeQuoted()
	if !checksBySnapshot(sel) {
		seen, err := onPage(timeoutMs)
		if d.leftBrowser(err) {
			return nil
		}
		if err != nil {
			return errorResult(err, fmt.Sprintf("Element %s not visible: %v", desc, err))
		}
		if seen {
			return successResult(fmt.Sprintf("Element %s is visible", desc), nil)
		}
	} else {
		deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
		var streak pageMissStreak
		for {
			seen, err := onPage(min(browserUISliceMs, msUntil(deadline)))
			if seen {
				return successResult(fmt.Sprintf("Element %s is visible", desc), nil)
			}
			if d.leftBrowser(err) {
				return nil
			}
			// Only a page that has kept answering "not here" lets the screen
			// answer.
			pageErr := err
			if pageErr == nil {
				pageErr = errNotOnPage
			}
			if streak.held(pageErr) {
				if info, uiErr := d.findBrowserUIOnce(sel); uiErr == nil {
					return successResult(fmt.Sprintf("Element %s is visible (browser UI)", desc), info)
				}
			}
			if !time.Now().Before(deadline) {
				break
			}
			if err != nil {
				// The page did not answer (navigating): do not spin on it.
				time.Sleep(snapshotPollGap)
			}
		}
	}
	return errorResult(
		fmt.Errorf("element not visible within %dms", timeoutMs),
		fmt.Sprintf("Element %s not visible within %dms", desc, timeoutMs),
	)
}

// browserUISliceMs is how long a browser-mode visibility check waits on the
// page before it reads the screen for the browser's own UI.
const browserUISliceMs = 300

func (d *Driver) assertNotVisible(step *flow.AssertNotVisibleStep) *core.CommandResult {
	timeout := step.TimeoutMs
	if timeout <= 0 {
		timeout = 5000
	}

	// Browser mode: use JS RAF-based polling (60fps in-browser, single CDP call).
	deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
	if d.isBrowserMode() && d.webView != nil && d.webView.isConnected() {
		if res := d.assertNotVisibleBrowser(step.Selector, timeout); res != nil {
			return res
		}
		// The browser is gone (back in the app): look there, in the time left.
	}

	pollInterval := 500 * time.Millisecond
	bySnapshot := checksBySnapshot(step.Selector)
	if bySnapshot {
		pollInterval = snapshotPollGap
	}

	idleSeen := false
	for {
		var info *core.ElementInfo
		var err error
		if bySnapshot {
			info, err = d.findVisibleOnce(step.Selector)
		} else {
			_, info, err = d.findElementQuick(step.Selector, 0)
		}
		if err != nil || info == nil {
			return successResult("Element is not visible", nil)
		}

		// A when:/while: check with the agent inside the app: once the app
		// reports idle and the element is still there, it is not about to go.
		if step.Optional && d.apksimFast() {
			if idleSeen {
				return errorResult(fmt.Errorf("element is visible"), "Element should not be visible but was found")
			}
			idleSeen = true
			d.settleFor(1000, 0, "condition")
			continue
		}

		if time.Now().After(deadline) {
			return errorResult(fmt.Errorf("element is visible"), "Element should not be visible but was found")
		}

		time.Sleep(pollInterval)
	}
}

// assertNotVisibleBrowser uses the injected __maestro.waitForNotVisible() JS helper.
// RAF-based polling runs inside the browser at ~60fps — resolves within ~16ms of
// element disappearing, with a single CDP roundtrip.
func (d *Driver) assertNotVisibleBrowser(sel flow.Selector, timeoutMs int) *core.CommandResult {
	selectorType, selectorValue := browserSelectorTypeValue(sel)

	ask := d.pageWait
	if ask == nil {
		page := d.webView.rodPage()
		if page == nil {
			// Fallback to native polling
			return nil
		}
		ask = func(_ string, _ flow.Selector, waitMs int) (bool, error) {
			result, err := page.Timeout(time.Duration(waitMs+1000) * time.Millisecond).Evaluate(
				rod.Eval(`(type, value, timeout) => window.__maestro.waitForNotVisible(type, value, timeout)`,
					selectorType, selectorValue, waitMs).ByPromise(),
			)
			if err != nil {
				return false, err
			}
			return result.Value.Bool(), nil
		}
	}
	goneFromPage := func(waitMs int) (gone, left bool) {
		gone, err := ask("waitForNotVisible", sel, waitMs)
		if err != nil {
			// The browser was left: the element may well be on the app's
			// screen. Otherwise a failed evaluation (the page navigated)
			// means the element is gone.
			if d.browserGone() {
				return false, true
			}
			return true, false
		}
		return gone, false
	}
	return d.waitGoneInBrowser(sel, timeoutMs, goneFromPage)
}

// browserGone looks again at what is in front and reports whether the driver
// has left browser mode.
func (d *Driver) browserGone() bool {
	d.ensureWebViewConnection()
	return !d.isBrowserMode()
}

// leftBrowser reports whether a page wait failed (pageErr) because the browser
// is no longer there: the flow went back to the app and the page's connection
// is closed. A page that is only still loading has not been left.
func (d *Driver) leftBrowser(pageErr error) bool {
	return pageErr != nil && !errors.Is(pageErr, errPageNotReady) && d.browserGone()
}

// waitGoneInBrowser passes once sel is gone from the page and, for a text or
// id, from the browser's own UI too (Chrome's address bar). A screen that
// could not be read does not count as gone. It returns nil when goneFromPage
// reports the browser was left, for the caller to look in the app instead.
func (d *Driver) waitGoneInBrowser(sel flow.Selector, timeoutMs int, goneFromPage func(waitMs int) (gone, left bool)) *core.CommandResult {
	desc := sel.DescribeQuoted()
	if !checksBySnapshot(sel) {
		gone, left := goneFromPage(timeoutMs)
		if left {
			return nil
		}
		if gone {
			return successResult(fmt.Sprintf("Element %s is not visible", desc), nil)
		}
	} else {
		deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
		for {
			gone, left := goneFromPage(min(browserUISliceMs, msUntil(deadline)))
			if left {
				return nil
			}
			if gone {
				if _, uiErr := d.findBrowserUIOnce(sel); errors.Is(uiErr, errNotInBrowserUI) {
					return successResult(fmt.Sprintf("Element %s is not visible", desc), nil)
				}
				if time.Now().Before(deadline) {
					time.Sleep(snapshotPollGap)
				}
			}
			if !time.Now().Before(deadline) {
				break
			}
		}
	}
	return errorResult(
		fmt.Errorf("element is still visible after %dms", timeoutMs),
		fmt.Sprintf("Element %s is still visible", desc),
	)
}

// ============================================================================
// Input Commands
// ============================================================================

// focusWaitForTyping is how long inputText without a selector waits for a
// field to take focus before typing blind. It returns as soon as a field has
// focus. At 1s, duckduckgo's address bar, focused a little later after
// onboarding, was typed into one key at a time: ~80ms a character, 3.4s
// for a URL, where setting the focused field's text takes ~0.1s.
const focusWaitForTyping = 3 * time.Second

// waitForFocused polls for the focused element for up to wait, returning nil
// when nothing takes focus in that time.
func (d *Driver) waitForFocused(wait time.Duration) core.Element {
	deadline := time.Now().Add(wait)
	for {
		if focused, err := d.findFocused(); err == nil && focused != nil {
			return focused
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// delayedKeySender is an agent client that can pause between typed characters.
type delayedKeySender interface {
	SendKeyActionsWithDelay(text string, delayMs int) error
}

// sendKeys types text as key events, at the typing frequency when one is set.
func (d *Driver) sendKeys(text string) error {
	if d.typingDelayMs > 0 {
		if s, ok := d.client.(delayedKeySender); ok {
			return s.SendKeyActionsWithDelay(text, d.typingDelayMs)
		}
	}
	return d.client.SendKeyActions(text)
}

// SetTypingFrequency implements core.TypingFrequencyConfigurer. freq is in
// keys per second and becomes a pause of 1000/freq ms after each character
// typed as key events, for apps that drop keys typed faster than a person
// would. freq <= 0 clears it.
func (d *Driver) SetTypingFrequency(freq int) error {
	if freq <= 0 {
		d.typingDelayMs = 0
		return nil
	}
	d.typingDelayMs = 1000 / freq
	return nil
}

// focusOnTappedWait bounds the wait for a tapped field to take focus. Focus
// normally moves within a few hundred milliseconds of the tap.
const focusOnTappedWait = 1500 * time.Millisecond

// waitForTypingTarget returns the field keystrokes should go to. After a tap on
// an element that is the tapped element, or a field inside it: a tap that
// landed while the screen was still moving (a bottom sheet sliding in) did
// nothing, the previous field kept its focus, and typing went into it (#189).
// Typing starts as soon as the tapped field has focus, so a tap that worked
// costs nothing extra. When a tapped text field never takes focus it is tapped
// once more. Without a preceding tap, any focused field will do, as before.
func (d *Driver) waitForTypingTarget() core.Element {
	tapped := d.lastTapped
	if tapped == nil {
		return d.waitForFocused(focusWaitForTyping)
	}
	if focused := d.waitForFocusOn(tapped.Bounds, focusOnTappedWait); focused != nil {
		return focused
	}
	if isTextField(tapped.Class) {
		b := tapped.Bounds
		logger.Info("[devicelab] inputText: the tapped field did not take focus; tapping it again")
		if err := d.client.Click(b.X+b.Width/2, b.Y+b.Height/2); err == nil {
			if focused := d.waitForFocusOn(b, focusOnTappedWait); focused != nil {
				return focused
			}
		}
	}
	// The tap aimed at something that moves focus elsewhere (a label, a
	// button that opens a field): type into whatever has focus, as before.
	logger.Debug("[devicelab] inputText: focus is not on the tapped element; typing into the focused field")
	return d.waitForFocused(focusWaitForTyping)
}

// waitForFocusOn waits for a focused field that lies on the tapped bounds, or
// on the tapped element where it is now: the keyboard coming up pushes a form
// up, the field that took focus is then no longer where it was tapped, and the
// whole wait was spent on every first field of a form.
func (d *Driver) waitForFocusOn(tapped core.Bounds, wait time.Duration) core.Element {
	deadline := time.Now().Add(wait)
	for {
		if focused, err := d.findFocused(); err == nil && focused != nil {
			if focusIsOn(focused.Info(), tapped) {
				return focused
			}
			if now, moved := d.tappedBoundsNow(tapped); moved && focusIsOn(focused.Info(), now) {
				logger.Debug("[devicelab] inputText: the tapped field moved from y=%d to y=%d and has focus", tapped.Y, now.Y)
				return focused
			}
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// tappedBoundsNow reads the screen for the element the last tap aimed at, by
// the tap's own selector, and reports its bounds when they differ from the
// ones it was tapped at. A field that kept focus because the tap did nothing
// (#189) is not the element the selector finds, wherever that element is now.
func (d *Driver) tappedBoundsNow(tapped core.Bounds) (core.Bounds, bool) {
	sel := d.lastTappedSel
	if sel == nil || sel.HasRelativeSelector() || sel.CSS != "" {
		return core.Bounds{}, false
	}
	info, err := d.findElementByPageSourceOnceInternal(*sel)
	if err != nil || info.Bounds == tapped || core.ZeroArea(info.Bounds) {
		return core.Bounds{}, false
	}
	return info.Bounds, true
}

// focusIsOn reports whether a focused field is the tapped element or lies
// within it (a wrapper view tapped around its input), or holds its centre. A
// field whose bounds are unknown is accepted: there is nothing to compare.
func focusIsOn(focused *core.ElementInfo, tapped core.Bounds) bool {
	if focused == nil {
		return false
	}
	f := focused.Bounds
	if f.Width <= 0 || f.Height <= 0 || tapped.Width <= 0 || tapped.Height <= 0 {
		return true
	}
	fx, fy := f.X+f.Width/2, f.Y+f.Height/2
	tx, ty := tapped.X+tapped.Width/2, tapped.Y+tapped.Height/2
	return contains(tapped, fx, fy) || contains(f, tx, ty)
}

func contains(b core.Bounds, x, y int) bool {
	return x >= b.X && x < b.X+b.Width && y >= b.Y && y < b.Y+b.Height
}

// isTextField reports whether an Android class name is an editable text field,
// the only kind a second tap is sure to focus.
func isTextField(class string) bool {
	c := strings.ToLower(class)
	return strings.Contains(c, "edittext") || strings.Contains(c, "textfield") || strings.Contains(c, "autocompletetextview")
}

func (d *Driver) inputText(step *flow.InputTextStep) *core.CommandResult {
	text := step.Text
	// Empty text (often a blank line from a script-split value) types
	// nothing and passes, as in Maestro.
	if text == "" {
		return successResult("Nothing to input (empty text)", nil)
	}

	unicodeWarning := ""
	if core.HasNonASCII(text) {
		unicodeWarning = " (warning: non-ASCII characters may not input correctly)"
	}

	// Browser mode: all input goes through CDP — native setText doesn't work for Chrome
	if d.isBrowserMode() {
		return d.inputTextBrowser(step, text, unicodeWarning)
	}

	if step.KeyPress {
		// Resolve and read the focused field first: after typing, "unchanged"
		// is the only thing that separates a hint from a lost keystroke.
		target, before := d.focusedFieldBefore()
		if err := d.sendKeys(text); err != nil {
			return errorResult(err, "Failed to input text via key press")
		}
		invalidateText(target)
		// Per-character key events are the path that loses characters when the
		// app janks — the reason this verification exists at all.
		note := core.ConfirmTypedText(target, text, before, step.Retypes(), logger.Warn)
		return successResult(fmt.Sprintf("Entered text (keyPress): %s%s%s", text, unicodeWarning, note), nil)
	}

	var typedInto core.TextField
	var beforeText string
	if !step.Selector.IsEmpty() {
		elem, _, err := d.findElementWithLazyRetry(step.Selector, step.IsOptional(), step.TimeoutMs)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Element not found: %v", err))
		}
		if elem != nil {
			before, _ := elem.Text()
			if err := elem.SendKeys(text); err != nil {
				// The element reference can go stale between the find and the
				// write — a Compose recomposition is enough — and the write is
				// then rejected for a field that is perfectly typeable. Key
				// events go to whatever holds focus, which after a tap is that
				// same field, so they get the text in without a second lookup.
				logger.Warn("inputText: send-keys failed (%v), falling back to key events", err)
				if keyErr := d.sendKeys(text); keyErr != nil {
					return errorResult(err, fmt.Sprintf("Failed to input text: %v (key events also failed: %v)", err, keyErr))
				}
			}
			typedInto, beforeText = core.TextFieldFuncs(elem.Text, elem.SendKeys, elem.Clear), before
		} else if d.webView != nil && d.webView.isConnected() {
			// Web element was found by Rod during polling — re-find for interaction
			webElem, webErr := d.webView.findWebOnce(step.Selector)
			if webErr != nil {
				return errorResult(webErr, "Web element found but cannot interact")
			}
			if inputErr := webElem.Input(text); inputErr != nil {
				return errorResult(inputErr, fmt.Sprintf("Failed to input text: %v", inputErr))
			}
		}
	} else {
		// Cross-origin WebView iframe inputs — e.g. Shopify checkout's hosted PCI
		// card fields (checkout.pci.shopifyinc.com) — live in their own execution
		// context that the main-frame JS helper and native key events can't reach,
		// so setText fails and blind keys go nowhere. When enabled, fill the input
		// matching the last tapped label inside a cross-origin iframe directly over
		// CDP, appending so a field typed in parts (expiry MM/YY) accumulates.
		//
		// Opt-in: proven to fill and read hosted card fields in isolation, but
		// mid-journey the shared CDP connection is congested by the helper-refresh
		// loop and the evals stall, so it is gated behind a flag until that
		// connection-health issue is fixed (see fillIframeInput).
		if os.Getenv("MAESTRO_CDP_IFRAME_FILL") != "" && d.webView != nil && d.webView.isConnected() {
			// Focus the iframe input over CDP, then type with REAL hardware key events.
			// Setting .value programmatically bypasses the checkout's own formatter (the
			// expiry field inserts " / " only on genuine keystrokes), so we drive the keys
			// and let the page format. The flow chunks input (expiry as "1","2","3","0"),
			// so the formatter runs between chunks.
			if ok, _ := d.webView.typeIntoIframeInput(d.lastWebTapText, text); ok {
				return successResult(fmt.Sprintf("Entered text: %s%s", text, unicodeWarning), nil)
			}
		}
		// No selector — type into whatever has focus. findFocused prefers
		// the WebView's DOM activeElement over the native ActiveElement,
		// which matters after a CDP tap: the DOM input has focus but blind
		// native key events never reach it, while the call still reports
		// success (#122). Element-scoped native typing likewise fixes
		// WebView inputs reached via a11y focus. Fall back to raw key
		// events when nothing reports focus.
		//
		// History: acea0c7 removed an ActiveElement path here because it
		// dragged a fragile focused=true selector-search fallback with it.
		// This reintroduction is a single findFocused round-trip with a
		// plain key-events fallback — no selector search.
		//
		// Focus can still be on its way when the step starts: an app that
		// focuses its input a moment after a screen appears (duckduckgo's
		// address bar after onboarding) reported nothing focused, the text
		// went out as blind key events, and the first keystrokes arrived
		// before the field did — "https://…" landed as "tps://…". Wait
		// briefly for focus, as Maestro's settle-before-command does.
		typed := false
		if focused := d.waitForTypingTarget(); focused != nil {
			before, _ := focused.Text()
			if fieldHoldsText(focused, before) {
				// Maestro types at the cursor, so text already in the field
				// stays: "1", Enter, "2" builds two lines. Setting the field
				// replaced it, and a rich-text editor lost everything typed
				// before (enriched-html: 21 flows). Key events go to the
				// focused field at its cursor. An empty field is still set in
				// one call, which is faster and the same result.
				if err := d.sendKeys(text); err == nil {
					typed = true
					invalidateText(focused)
					typedInto, beforeText = focused, before
				}
			} else if typesPerKey(text) {
				// Maestro types every character as its own key event. Apps
				// that react per keystroke — a one-time-code box that moves to
				// the next box, an input mask, search as you type — see one
				// change when the field is set in one call, so short text is
				// typed key by key here too. Long text is still set: per-key
				// typing is slow, and such fields hold short values.
				if err := d.sendKeys(text); err == nil {
					typed = true
					invalidateText(focused)
					if d.focusStayedOn(focused) {
						typedInto, beforeText = focused, before
					}
					// Otherwise the app moved focus while the text went in (a
					// code box advancing), so the first field holds only part
					// of it by design; retyping it there would undo that.
				}
			} else if err := focused.Input(text); err == nil {
				typed = true
				typedInto, beforeText = focused, before
			}
		}
		if !typed {
			if err := d.sendKeys(text); err != nil {
				return errorResult(err, fmt.Sprintf("Failed to input text: %v", err))
			}
			// The key events went wherever focus landed. Read that field back
			// so characters lost before it took focus are retyped; without a
			// field to read, this path used to pass with no check at all.
			if focused, err := d.findFocused(); err == nil && focused != nil {
				typedInto = focused
			}
		}
	}

	note := core.ConfirmTypedText(typedInto, text, beforeText, step.Retypes(), logger.Warn)
	return successResult(fmt.Sprintf("Entered text: %s%s%s", text, unicodeWarning, note), nil)
}

// textInvalidator is a field whose cached text can be marked stale.
type textInvalidator interface{ InvalidateText() }

// invalidateText tells field its cached text is out of date after it was typed
// into by a route it did not see. Fields that always read live need nothing.
func invalidateText(field core.TextField) {
	if f, ok := field.(textInvalidator); ok {
		f.InvalidateText()
	}
}

// fieldHoldsText reports whether field's value is known to be text, rather
// than nothing. Android reports an empty field's hint as its text; the agent
// says which in the field's showingHintText. A field that does not say (an
// agent without it, or a field that is not native) counts as empty and is set,
// as before. A whole-tree snapshot used to decide this, and taking one at the
// wrong moment in a rich-text editor took the agent down.
func fieldHoldsText(field core.Element, value string) bool {
	if value == "" {
		return false
	}
	native, ok := field.(*NativeElement)
	if !ok || native.elem == nil {
		return false
	}
	showing, known := native.elem.ShowingHint()
	return known && !showing
}

// perKeyMaxChars is the longest text an empty field is typed into key by key.
// One-time codes, PINs and masked dates fit; longer text is set in one call,
// since each key waits for the app (about 90 ms on a React Native field).
const perKeyMaxChars = 8

// typesPerKey reports whether text for an empty field goes in as key events.
// Characters outside ASCII are set instead: key events cannot type them all.
func typesPerKey(text string) bool {
	return utf8.RuneCountInString(text) <= perKeyMaxChars && !core.HasNonASCII(text)
}

// focusStayedOn reports whether field still has focus after typing. A field
// whose bounds are unknown counts as kept: there is nothing to compare.
func (d *Driver) focusStayedOn(field core.Element) bool {
	info := field.Info()
	if info == nil {
		return true
	}
	now, err := d.findFocused()
	if err != nil || now == nil {
		return true
	}
	nb, fb := now.Info(), info.Bounds
	if nb == nil || fb.Width <= 0 || fb.Height <= 0 {
		return true
	}
	return nb.Bounds == fb
}

// focusedFieldBefore resolves the element that key events will reach and reads
// it, so the value can be compared once typing is done.
func (d *Driver) focusedFieldBefore() (core.TextField, string) {
	focused, err := d.findFocused()
	if err != nil || focused == nil {
		return nil, ""
	}
	before, _ := focused.Text()
	return focused, before
}

// inputTextBrowser handles inputText entirely via CDP for Chrome browser mode.
// A non-empty selector means "find the element and type into it"; an empty
// one means "type into the focused element". The parser has already stripped
// the `text:` value from the selector (flow.InputTextStep.UnmarshalYAML).
func (d *Driver) inputTextBrowser(step *flow.InputTextStep, text, unicodeWarning string) *core.CommandResult {
	if !step.Selector.IsEmpty() {
		// Real selector: find element via CDP and type into it
		timeout := d.calculateTimeout(step.IsOptional(), step.TimeoutMs)
		deadline := time.Now().Add(timeout)
		var webElem core.Element
		var err error
		for time.Now().Before(deadline) {
			d.ensureWebViewConnection()
			// The browser is gone (back in the app): type there, in the time left.
			if !d.isBrowserMode() {
				rest := *step
				rest.TimeoutMs = msUntil(deadline)
				return d.inputText(&rest)
			}
			if d.webView.isConnected() {
				webElem, err = d.webView.findWebOnce(step.Selector)
				if err == nil {
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if webElem == nil {
			if err != nil {
				return errorResult(err, fmt.Sprintf("Element not found via CDP: %v", err))
			}
			return errorResult(fmt.Errorf("no CDP connection"), "No CDP connection for element input")
		}
		if inputErr := webElem.Input(text); inputErr != nil {
			return errorResult(inputErr, fmt.Sprintf("Failed to input text via CDP: %v", inputErr))
		}
		return successResult(fmt.Sprintf("Entered text: %s%s", text, unicodeWarning), nil)
	}

	// No real selector: type into focused element via CDP keyboard
	// Wait for CDP connection if not yet established
	if !d.webView.isConnected() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			d.ensureWebViewConnection()
			if !d.isBrowserMode() {
				return d.inputText(step)
			}
			if d.webView.isConnected() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	page := d.webView.rodPage()
	if page == nil {
		return errorResult(fmt.Errorf("no CDP connection"), "No CDP connection for text input")
	}
	if err := page.InsertText(text); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to input text via CDP: %v", err))
	}
	return successResult(fmt.Sprintf("Entered text: %s%s", text, unicodeWarning), nil)
}

func (d *Driver) eraseText(step *flow.EraseTextStep) *core.CommandResult {
	chars := step.Characters
	if chars <= 0 {
		chars = 50
	}

	// Browser mode: use CDP keyboard for backspace
	if d.isBrowserMode() {
		if res := d.eraseTextBrowser(chars); res != nil {
			return res
		}
	}

	// Try using Element interface (supports both web and native)
	focused, err := d.findFocused()
	if err == nil {
		currentText, textErr := focused.Text()
		if textErr == nil {
			textLen := len([]rune(currentText))

			if chars >= textLen || textLen == 0 {
				if clearErr := focused.Clear(); clearErr == nil {
					return successResult(fmt.Sprintf("Cleared %d characters", textLen), nil)
				}
			} else {
				runes := []rune(currentText)
				remaining := string(runes[:textLen-chars])

				if clearErr := focused.Clear(); clearErr == nil {
					if remaining != "" {
						if sendErr := focused.Input(remaining); sendErr == nil {
							return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
						}
					} else {
						return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
					}
				}
			}
		}
	}

	// Fallback: delete key presses (native only)
	for i := 0; i < chars; i++ {
		if err := d.client.PressKeyCode(uiautomator2.KeyCodeDelete); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to erase text: %v", err))
		}
	}

	return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
}

// eraseTextBrowser handles eraseText via CDP keyboard backspace presses. nil
// when the browser is gone while waiting for it: the caller erases in the app.
func (d *Driver) eraseTextBrowser(chars int) *core.CommandResult {
	// Wait for CDP connection if not yet established
	if !d.webView.isConnected() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			d.ensureWebViewConnection()
			if !d.isBrowserMode() {
				return nil
			}
			if d.webView.isConnected() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	page := d.webView.rodPage()
	if page == nil {
		return errorResult(fmt.Errorf("no CDP connection"), "No CDP connection for erase")
	}
	kb := page.Keyboard
	for i := 0; i < chars; i++ {
		if err := kb.Type(input.Backspace); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to erase text via CDP: %v", err))
		}
	}
	return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
}

func (d *Driver) hideKeyboard(_ *flow.HideKeyboardStep) *core.CommandResult {
	// While the keyboard is shown for the focused window, BACK is taken by the
	// keyboard and the app never sees it. ESC is not: most keyboards pass it
	// on, and the app can act on it, closing a dialog for example (#303). So
	// BACK is the key, sent once and only after confirming the keyboard is up
	// and belongs to the window that has focus; with no keyboard BACK would
	// navigate (#42).
	if !d.isKeyboardVisible() {
		return successResult("Keyboard not visible", nil)
	}
	if d.imeServesFocusedWindow() {
		if err := d.client.PressKeyCode(uiautomator2.KeyCodeBack); err == nil && d.waitKeyboardHidden() {
			return successResult("Keyboard hidden", nil)
		}
		return successResult("Hide keyboard (dismissal not confirmed)", nil)
	}
	// The keyboard reads as shown but not for the focused window: right after
	// an app switch the previous app's keyboard can linger. BACK would go to
	// the app in front and navigate it, so the agent sends ESC instead, which
	// some keyboards honour.
	logger.Info("[devicelab] hideKeyboard: the keyboard does not belong to the focused window — not pressing back")
	_ = d.client.HideKeyboard()
	if d.waitKeyboardHidden() {
		return successResult("Keyboard hidden", nil)
	}
	return successResult("Hide keyboard (the keyboard is not the focused app's)", nil)
}

var (
	// Android 14 prints "mPid=4242", Android 13 "pid=4242".
	imeClientPid = regexp.MustCompile(`mCurClient=ClientState\{[^}]*\b(?:mPid|pid)=(\d+)`)
	focusWindow  = regexp.MustCompile(`mCurrentFocus=Window\{\S+ u\d+ ([^/\s}]+)`)
)

// imeServesFocusedWindow reports whether the shown keyboard belongs to the
// window that has focus, the one a BACK key goes to: the input method's client
// process is the focused window's app. Only then does the keyboard take the
// BACK and the app never see it. Anything unreadable answers false.
func (d *Driver) imeServesFocusedWindow() bool {
	if d.device == nil {
		return false
	}
	ime, err := d.device.Shell("dumpsys input_method")
	if err != nil || !strings.Contains(ime, "mInputShown=true") {
		return false
	}
	m := imeClientPid.FindStringSubmatch(ime)
	if m == nil {
		return false
	}
	cmdline, err := d.device.Shell("cat /proc/" + m[1] + "/cmdline")
	if err != nil {
		return false
	}
	client := strings.TrimRight(strings.TrimSpace(cmdline), "\x00")
	if i := strings.IndexAny(client, ":\x00"); i >= 0 {
		client = client[:i] // "com.app:remote" runs in com.app
	}
	return client != "" && d.focusedWindowPackage() == client
}

// focusedWindowPackage reads the package of the window that has focus now.
// A plain `dumpsys window` opens with the state saved at the last ANR, whose
// focus line names the app that hung, so only the sections holding the
// current state are read: "displays" on Android 10 and later, "windows"
// before that. Empty when it cannot be read.
func (d *Driver) focusedWindowPackage() string {
	for _, section := range []string{"displays", "windows"} {
		out, err := d.device.Shell("dumpsys window " + section + " | grep mCurrentFocus")
		if err != nil {
			continue
		}
		if f := focusWindow.FindStringSubmatch(out); f != nil {
			return f[1]
		}
	}
	return ""
}

// waitKeyboardHidden waits for the keyboard's close animation (~300ms).
func (d *Driver) waitKeyboardHidden() bool {
	deadline := time.Now().Add(600 * time.Millisecond)
	for {
		if !d.isKeyboardVisible() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (d *Driver) inputRandom(step *flow.InputRandomStep) *core.CommandResult {
	length := step.Length
	if length <= 0 {
		length = 10
	}

	var text string
	dataType := strings.ToUpper(step.DataType)
	switch dataType {
	case "EMAIL":
		text = core.RandomEmail()
	case "NUMBER":
		text = core.RandomNumber(length)
	case "PERSON_NAME":
		text = core.RandomPersonName()
	default:
		text = core.RandomString(length)
	}

	focused, err := d.findFocused()
	if err != nil {
		return errorResult(err, "No focused element to type into")
	}
	if err := focused.Input(text); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to input text: %v", err))
	}

	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Entered random %s: %s", dataType, text),
		Data:    text,
	}
}

// ============================================================================
// Scroll/Swipe Commands
// ============================================================================

func (d *Driver) scroll(step *flow.ScrollStep) *core.CommandResult {
	direction := strings.ToLower(step.Direction)
	if direction == "" {
		direction = "down"
	}

	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, "Failed to get screen size")
	}

	if err := d.performScroll(direction, width, height, step.Engine, 0.5, core.ScrollDurationOrDefault(step.Speed, scrollDurationMs)); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to scroll: %v", err))
	}
	return successResult(fmt.Sprintf("Scrolled %s", direction), nil)
}

// scrollContainerOf returns the bounds of the nearest scrollable ancestor of
// the element occupying b. scrollUntilVisible measures the element against it
// as well as the screen: a part hanging past the container's edge isn't shown,
// and a part flush with its leading edge may have been clipped (#164).
//
// Costs one page-source fetch for each match that passes the screen geometry
// check. It answers false when the element has no scrollable ancestor, and on
// any failure to establish the ancestry: an unverifiable tree must not block a
// match that the geometry accepted.
func (d *Driver) scrollContainerOf(b core.Bounds) (core.Bounds, bool) {
	src, err := d.screenXML()
	if err != nil {
		return core.Bounds{}, false
	}
	elems, err := ParsePageSource(src)
	if err != nil {
		return core.Bounds{}, false
	}
	for _, e := range elems {
		if e.Bounds != b {
			continue
		}
		for p := e.Parent; p != nil; p = p.Parent {
			if p.Scrollable {
				return p.Bounds, true
			}
		}
	}
	return core.Bounds{}, false
}

// How far from the container edge still counts as flush. Rounding between the
// hierarchy's integer bounds and the container's own edge leaves a pixel or
// two; anything larger is a real gap.
const scrollEdgeTolerancePx = 2

func (d *Driver) scrollUntilVisible(step *flow.ScrollUntilVisibleStep) *core.CommandResult {
	direction := strings.ToLower(step.Direction)
	if direction == "" {
		direction = "down"
	}

	maxScrolls := core.ScrollUntilVisibleDefaultMaxScrolls
	if step.MaxScrolls > 0 {
		maxScrolls = step.MaxScrolls
	} else if core.ScrollLooksUntilTimeout(step) {
		// The step's own timeout is its budget, as in Maestro and on the iOS
		// drivers: the default count, which could end the step before that
		// timeout, does not apply.
		maxScrolls = math.MaxInt
	}
	timeout := core.ScrollUntilVisibleDefaultTimeout
	if step.TimeoutMs > 0 {
		timeout = time.Duration(step.TimeoutMs) * time.Millisecond
	}
	deadline := time.Now().Add(timeout)

	// `speed:` is a Maestro speed, not a duration — invert it once here.
	// It used to be parsed and dropped, so a flow asking to scroll slowly
	// scrolled at whatever the constant happened to be (#165).
	scrollMs := core.ScrollDurationOrDefault(step.Speed, scrollDurationMs)

	// Use the FULL physical display (same coordinate space as the hierarchy bounds). An element
	// in the bottom system-bar band — e.g. the last nav-drawer item, centre y in
	// (usableHeight, physicalHeight] — is genuinely on screen and tappable (see boundsTappable),
	// so isElementOnScreen must NOT treat it as off-screen; otherwise scrollUntilVisible loops to
	// the scroll cap on a last item that is already shown. Falls back to screenSize().
	width, height, err := d.tappableScreenSize()
	if err != nil {
		return errorResult(err, "Failed to get screen size")
	}

	// `from:` confines the gesture to one container. Resolved once, before the
	// loop: re-finding it on every iteration would cost a lookup per scroll,
	// and a container that moves while its own content scrolls is not a case
	// worth paying for.
	var container *core.Bounds
	if !step.From.IsEmpty() {
		_, info, findErr := d.findElement(step.From, false, step.TimeoutMs)
		if findErr != nil || info == nil {
			return errorResult(findErr, fmt.Sprintf("Scroll container not found: %s", step.From.Describe()))
		}
		bounds := info.Bounds
		container = &bounds
	}

	// Height of a flush candidate awaiting confirmation, or -1 for none.
	pendingHeight := -1

	// Stop early when the surface stops moving — a target that is not in the
	// list should not cost every scroll the step allows.
	var progress core.ScrollProgress

	// centerElement: a visible element keeps the scroll going until it is
	// near the middle. shown is the last match that was already visible
	// enough, accepted if the list ends or the scrolls run out first.
	var centering core.Centering
	var shown *core.ElementInfo
	// hanging is this pass's match if it is on screen but past its scroll
	// container's leading edge, accepted if the list ends or the scrolls run
	// out first; hangingScrolls counts the scrolls it has had in a row.
	var hanging *core.ElementInfo
	hangingScrolls := 0

	// The app the step scrolls in. If that app goes away and the home screen
	// comes up (a crash, a Back too many), the scrolls would go to the
	// launcher until the step's time ran out. The front app is only trusted
	// once it has been read twice: right after a launch or a tap that opens
	// another app, the one in front is still the previous one.
	scrollsIn, seenTwice := "", false
	if d.device != nil {
		scrollsIn = d.focusedWindowPackage()
	}

	for i := 0; i < maxScrolls && time.Now().Before(deadline); i++ {
		wasHanging := hanging
		hanging = nil
		// A cancelled run stops here: with a timeout of its own the step
		// would otherwise swipe on a still screen until that timeout.
		if err := d.parentContext().Err(); err != nil {
			return errorResult(fmt.Errorf("scroll cancelled: %w", err), "")
		}
		findMs := 1000
		if d.apksimFast() {
			// The agent is in the app: once the app reports idle, an element
			// that is not there is not about to appear, so do not wait for it.
			d.settleFor(1000, 0, "scroll")
			findMs = 50
		}
		_, info, err := d.findElement(step.Element, true, findMs)
		targetSeen := err == nil && info != nil
		if err == nil && info != nil {
			if decided, done := centering.Check(step.CenterElement, info.Bounds, direction, width, height); decided {
				if done {
					return successResult(fmt.Sprintf("Element centred after %d scrolls", i), info)
				}
				if core.MeetsVisibility(info.Bounds, width, height, step.VisibilityPercentage) {
					shown = info
				}
			} else if core.MeetsVisibility(info.Bounds, width, height, step.VisibilityPercentage) {
				// The DeviceLab agent returns matches from the full view hierarchy,
				// including items below the fold in a ScrollView — and a match
				// half-hidden at the screen edge is no better, because the tap that
				// follows lands wrong. Stop only when the element meets the flow's
				// visibility requirement (default: fully inside the viewport, which
				// here is the full physical display — see tappableScreenSize above).
				scroller, inContainer := d.scrollContainerOf(info.Bounds)
				switch {
				case inContainer && core.HangsPastScrollEdge(info.Bounds, scroller, direction, step.VisibilityPercentage, scrollEdgeTolerancePx):
					// On screen, but past its scroll container's leading edge, where
					// the container doesn't show it: scroll it in. A scroll that
					// leaves it where it was means the list has ended, and two that
					// don't bring it in are enough: accept it as it is.
					if wasHanging == nil {
						hangingScrolls = 0
					}
					if wasHanging != nil && (wasHanging.Bounds == info.Bounds || hangingScrolls >= 2) {
						return successResult(fmt.Sprintf("Element found after %d scrolls", i), info)
					}
					hanging = info
					hangingScrolls++
				// The geometry says fully visible, but it is computed from a
				// rect the hierarchy may already have clipped to the scroll
				// container — a sliver at the fold scores 100% (#164). A rect
				// flush with the container's leading edge might be truncated,
				// so scroll once and look again: a sliver grows, an element
				// resting at the end of the list does not.
				case pendingHeight >= 0 && info.Bounds.Height <= pendingHeight:
					return successResult(fmt.Sprintf("Element found after %d scrolls", i), info)
				case !inContainer || !core.ClippedAtScrollEdge(info.Bounds, scroller, direction, scrollEdgeTolerancePx):
					return successResult(fmt.Sprintf("Element found after %d scrolls", i), info)
				default:
					pendingHeight = info.Bounds.Height
				}
			}
		} else if err != nil && !isElementNotFoundError(err) {
			// Infrastructure failure (dead session, connection refused, etc.):
			// surface immediately rather than silently looping through all scrolls.
			return errorResult(err, "Failed to find element")
		}

		if sig, ok := d.scrollSurfaceSignature(); ok && progress.Observe(sig) {
			if shown != nil {
				return successResult(fmt.Sprintf("Element visible after %d scrolls (end of content before centring)", i), shown)
			}
			if hanging != nil {
				return successResult(fmt.Sprintf("Element visible after %d scrolls (end of content, partly past its scroll container)", i), hanging)
			}
			// A step with its own timeout looks until it passes, as in Maestro:
			// a list still filling reads as stuck too.
			if !core.ScrollLooksUntilTimeout(step) {
				return errorResult(fmt.Errorf("element not found"), fmt.Sprintf("Element not found: scrolling %s made no progress after %d scrolls (end of content?)", direction, i))
			}
		}

		// An unreadable focus (between two windows) answers "" and is not a change.
		if d.device != nil && i > 0 {
			switch now := d.focusedWindowPackage(); {
			case now == "":
			case now == scrollsIn:
				seenTwice = true
			case seenTwice && now == d.homePackage():
				return errorResult(fmt.Errorf("element not found"), fmt.Sprintf("Element not found: %s left the screen after %d scrolls and the home screen (%s) is in front, so scrolling stopped", scrollsIn, i, now))
			default:
				scrollsIn, seenTwice = now, false
			}
		}

		scrollErr := error(nil)
		// With the agent inside the app and the target nowhere on screen, ask
		// the list to scroll itself: no finger drag, and it cannot fling.
		// Once the target is partly in view the measured gesture takes over.
		actionScrolled := false
		if container == nil && !targetSeen && d.apksimFast() {
			if sa, ok := d.client.(interface {
				ScrollAction(direction string) (bool, error)
			}); ok {
				if done, aerr := sa.ScrollAction(direction); aerr == nil && done {
					actionScrolled = true
				}
			}
		}
		if actionScrolled {
			// nothing more to do
		} else if container != nil {
			scrollErr = d.performScrollInRect(direction, *container, step.Engine, 0.3, scrollMs)
		} else {
			scrollErr = d.performScroll(direction, width, height, step.Engine, 0.3, scrollMs)
		}
		if scrollErr != nil {
			return errorResult(scrollErr, fmt.Sprintf("Failed to scroll: %v", scrollErr))
		}

		if !d.apksimFast() { // the next round settles on the app's own idle signal
			time.Sleep(300 * time.Millisecond)
		}
	}

	if shown != nil {
		return successResult("Element visible (scrolls ran out before centring)", shown)
	}
	if hanging != nil {
		return successResult("Element visible (scrolls ran out, partly past its scroll container)", hanging)
	}
	// A step with its own timeout that ran out of it fails in Maestro's
	// words; one without keeps its message, however its loop ended.
	if core.ScrollLooksUntilTimeout(step) && !time.Now().Before(deadline) {
		return errorResult(fmt.Errorf("element not found"), core.ScrollTimeoutMessage(step.Element.Describe(), direction, timeout))
	}
	return errorResult(fmt.Errorf("element not found"), fmt.Sprintf("Element not found after %d scrolls", maxScrolls))
}

// homePackage names the app that answers the Home key, or "" when it cannot
// be read. The last line of the answer is "package/activity".
func (d *Driver) homePackage() string {
	out, err := d.device.Shell("cmd package resolve-activity --brief -c android.intent.category.HOME -a android.intent.action.MAIN")
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	pkg, _, ok := strings.Cut(strings.TrimSpace(lines[len(lines)-1]), "/")
	if !ok {
		return ""
	}
	return pkg
}

// scrollSurfaceSignature reduces the current page source to a key for
// core.ScrollProgress. A capture that cannot be read reports ok=false and is
// not observed, so a hiccup never passes for the end of the content. It stays
// on the active window: the status bar's clock and notifications in the
// all-window snapshot would change the key with no scroll progress.
func (d *Driver) scrollSurfaceSignature() (string, bool) {
	source, err := d.client.Source()
	if err != nil || source == "" {
		return "", false
	}
	return core.ScrollSignature(source), true
}

// performScroll dispatches a scroll gesture using the engine selected by the
// step. Default ("" or "adb") uses adb input swipe (matches upstream Maestro
// and is the most reliable path across Android skins). "agent" uses the
// on-device DeviceLab agent's MotionEvent injection. ADB falls back to the
// agent (with a warning) when no shell executor is available.
// percent controls the swipe distance as a fraction of screen dimension.
func (d *Driver) performScroll(direction string, width, height int, engine string, percent float64, durationMs int) error {
	useAgent := strings.EqualFold(engine, "agent") || d.inApksimApp() // apksim: no `input swipe` over adb
	if !useAgent {
		if d.device != nil {
			return d.scrollByAdb(direction, width, height, percent, durationMs)
		}
		logger.Warn("scroll: ADB shell unavailable, falling back to agent gesture (may be unreliable on some Android skins)")
	}
	area := uiautomator2.NewRect(0, height/8, width, height*3/4)
	return d.client.ScrollInArea(area, direction, percent, durationMs)
}

// performScrollInRect scrolls inside one container rather than the screen. The
// inset keeps the gesture off the container's own edges, where a swipe is as
// likely to be read by the parent list as by the container itself.
func (d *Driver) performScrollInRect(direction string, bounds core.Bounds, engine string, percent float64, durationMs int) error {
	inset := bounds.Height / 8
	x, y := bounds.X, bounds.Y+inset
	w, h := bounds.Width, bounds.Height-2*inset
	if h <= 0 {
		x, y, w, h = bounds.X, bounds.Y, bounds.Width, bounds.Height
	}

	useAgent := strings.EqualFold(engine, "agent") || d.inApksimApp() // apksim: no `input swipe` over adb
	if !useAgent && d.device != nil {
		return d.scrollByAdbInRect(direction, x, y, w, h, percent, durationMs)
	}
	return d.client.ScrollInArea(uiautomator2.NewRect(x, y, w, h), direction, percent, durationMs)
}

// scrollByAdb issues `adb shell input swipe` over the local shell executor.
// percent is the swipe distance as a fraction of the screen dimension along
// the scroll axis. Direction uses Maestro scroll semantics (what becomes
// visible — "down" reveals content below by swiping the finger UP).
func (d *Driver) scrollByAdb(direction string, screenWidth, screenHeight int, percent float64, durationMs int) error {
	return d.scrollByAdbInRect(direction, 0, 0, screenWidth, screenHeight, percent, durationMs)
}

// scrollByAdbInRect is scrollByAdb over an arbitrary rectangle, so a scroll can
// be confined to one container rather than the whole screen. The gesture is
// centred in the rectangle and spans `percent` of its height or width.
func (d *Driver) scrollByAdbInRect(direction string, rectX, rectY, rectW, rectH int, percent float64, durationMs int) error {
	fromX, fromY, toX, toY := scrollPointsInRect(direction, rectX, rectY, rectW, rectH, percent)
	cmd := fmt.Sprintf("input swipe %d %d %d %d %d", fromX, fromY, toX, toY, durationMs)
	_, err := d.device.Shell(cmd)
	return err
}

// scrollPointsInRect returns the swipe endpoints for a scroll centred in a
// rectangle and spanning `percent` of it along the scroll axis. Pure, so the
// geometry can be checked without a device.
//
// Direction follows Maestro semantics — it names what becomes visible, so
// "down" reveals content below by dragging the finger up the screen.
func scrollPointsInRect(direction string, rectX, rectY, rectW, rectH int, percent float64) (fromX, fromY, toX, toY int) {
	centerX := rectX + rectW/2
	centerY := rectY + rectH/2
	halfV := int(float64(rectH) * percent / 2)
	halfH := int(float64(rectW) * percent / 2)
	switch direction {
	case "up":
		return centerX, centerY - halfV, centerX, centerY + halfV
	case "left":
		return centerX - halfH, centerY, centerX + halfH, centerY
	case "right":
		return centerX + halfH, centerY, centerX - halfH, centerY
	default: // "down" and anything unrecognised
		return centerX, centerY + halfV, centerX, centerY - halfV
	}
}

// scrollDurationMs is the swipe duration (in ms) passed to the DeviceLab
// agent for scroll gestures. The agent uses it as the total MotionEvent
// duration; values that are too low (including 0) emit events too fast for
// Android's input pipeline to register as a scroll.
const scrollDurationMs = 300

// isElementNotFoundError distinguishes expected "not on screen yet" errors
// (which scrollUntilVisible should swallow and keep scrolling) from real
// infrastructure failures that should propagate immediately.
func isElementNotFoundError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, phrase := range []string{
		"not found",
		"no elements match",
		"no such element",
		"could not be located",
		"context deadline exceeded",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

func (d *Driver) swipe(step *flow.SwipeStep) *core.CommandResult {
	if step.Start != "" && step.End != "" {
		return d.swipeWithCoordinates(step.Start, step.End, step.Duration)
	}

	if step.StartX > 0 || step.StartY > 0 || step.EndX > 0 || step.EndY > 0 {
		return d.swipeWithAbsoluteCoords(step.StartX, step.StartY, step.EndX, step.EndY, step.Duration)
	}

	direction, err := core.NormalizeSwipeDirection(step.Direction)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid swipe direction: %s", step.Direction))
	}

	// If a from:/selector element is specified, derive swipe coordinates from
	// the element's bounds and route through the same ADB `input swipe` path
	// used by screen-percentage swipes. `SwipeInArea` (the previous path) does
	// not honor `step.Duration`, producing a fast flick — too fast for native
	// drag targets (sliders, drag handles), which discard the gesture. This
	// mirrors the uiautomator2 fix for #114.
	if step.Selector != nil && !step.Selector.IsEmpty() {
		_, info, err := d.findElement(*step.Selector, step.IsOptional(), step.TimeoutMs)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Element not found for swipe: %v", err))
		}
		if info != nil && info.Bounds.Width > 0 {
			screenW, screenH, _ := d.screenSize() // (0,0) when unknown → far-edge clamp skipped
			startX, startY, endX, endY, err := core.SwipeCoordsForElement(
				direction, info.Bounds, screenW, screenH, step.Distance, step.Selector.Point)
			if err != nil {
				return errorResult(err, fmt.Sprintf("Invalid swipe direction: %s", step.Direction))
			}
			return d.swipeWithAbsoluteCoords(startX, startY, endX, endY, step.Duration)
		}
	}

	// No selector — use screen coordinates directly (matches Maestro behavior)
	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, "Failed to get screen size")
	}
	// An explicit `distance:` controls how far the centered swipe travels.
	if step.Distance > 0 {
		sx, sy, ex, ey, derr := core.DirectionSwipeScreenCoords(direction, width, height, step.Distance)
		if derr != nil {
			return errorResult(derr, fmt.Sprintf("Invalid swipe direction: %s", step.Direction))
		}
		return d.swipeWithAbsoluteCoords(sx, sy, ex, ey, step.Duration)
	}
	return d.swipeWithMaestroCoordinates(direction, width, height, step.Duration)
}

// findScrollableElement waits for and finds a scrollable element. It reads
// the active window only: across every window the largest scrollable is often
// the screen behind a sheet or dialog, and a swipe at its centre would land
// on the dimmed area and dismiss the sheet.
func (d *Driver) findScrollableElement(timeoutMs int) (*core.ElementInfo, int) {
	timeout := time.Duration(timeoutMs) * time.Millisecond
	deadline := time.Now().Add(timeout)
	pollInterval := 500 * time.Millisecond

	for time.Now().Before(deadline) {
		source, err := d.client.Source()
		if err != nil {
			time.Sleep(pollInterval)
			continue
		}

		elements, err := ParsePageSource(source)
		if err != nil {
			time.Sleep(pollInterval)
			continue
		}

		scrollables := FilterScrollable(elements)

		if len(scrollables) == 1 {
			elem := scrollables[0]
			return &core.ElementInfo{
				Bounds: elem.Bounds,
			}, 1
		}

		if len(scrollables) > 1 {
			largest := FindLargestScrollable(elements)
			if largest != nil {
				return &core.ElementInfo{
					Bounds: largest.Bounds,
				}, len(scrollables)
			}
		}

		time.Sleep(pollInterval)
	}

	return nil, 0
}

// Swipe coordinates match Maestro Android behavior:
// UP:    50%,50% → 50%,10%
// DOWN:  50%,20% → 50%,90%
// LEFT:  90%,50% → 10%,50%
// RIGHT: 10%,50% → 90%,50%
func (d *Driver) swipeWithMaestroCoordinates(direction string, width, height, durationMs int) *core.CommandResult {
	var startX, startY, endX, endY int

	switch direction {
	case "up":
		startX = width * 50 / 100
		startY = height * 50 / 100
		endX = width * 50 / 100
		endY = height * 10 / 100
	case "down":
		startX = width * 50 / 100
		startY = height * 20 / 100
		endX = width * 50 / 100
		endY = height * 90 / 100
	case "left":
		startX = width * 90 / 100
		startY = height * 50 / 100
		endX = width * 10 / 100
		endY = height * 50 / 100
	case "right":
		startX = width * 10 / 100
		startY = height * 50 / 100
		endX = width * 90 / 100
		endY = height * 50 / 100
	default:
		startX = width * 50 / 100
		startY = height * 50 / 100
		endX = width * 50 / 100
		endY = height * 10 / 100
	}

	fmt.Printf("[swipe] Using screen coords: (%d,%d) → (%d,%d)\n", startX, startY, endX, endY)
	return d.swipeWithAbsoluteCoords(startX, startY, endX, endY, durationMs)
}

func (d *Driver) swipeWithCoordinates(start, end string, durationMs int) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "swipe with coordinates requires device access")
	}

	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to get screen size: %v", err))
	}

	startXPct, startYPct, err := core.ParsePercentageCoords(start)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid start coordinates: %v", err))
	}

	endXPct, endYPct, err := core.ParsePercentageCoords(end)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid end coordinates: %v", err))
	}

	startX := int(float64(width) * startXPct)
	startY := int(float64(height) * startYPct)
	endX := int(float64(width) * endXPct)
	endY := int(float64(height) * endYPct)

	return d.swipeWithAbsoluteCoords(startX, startY, endX, endY, durationMs)
}

// swipeWithAbsoluteCoords runs a swipe between two screen points.
//
// Prefers the agent's in-process injection over `adb shell input swipe`.
// The shell command always lifts the pointer at speed, so the view flings and
// the distance scrolled depends on momentum computed from timings that shift
// with machine load — the same flow then scrolls differently locally and on CI
// (#141). The agent primes the touch slop and holds the pointer still before
// lifting, neither of which `input swipe` can express. ADB stays as the
// fallback for when the agent isn't reachable.
func (d *Driver) swipeWithAbsoluteCoords(startX, startY, endX, endY, durationMs int) *core.CommandResult {
	if durationMs <= 0 {
		durationMs = 300
	}

	if d.client != nil {
		if err := d.client.SwipeCoords(startX, startY, endX, endY, durationMs); err == nil {
			return successResult(fmt.Sprintf("Swiped from (%d,%d) to (%d,%d)", startX, startY, endX, endY), nil)
		} else if d.device == nil {
			return errorResult(err, fmt.Sprintf("Failed to swipe: %v", err))
		} else {
			logger.Warn("[devicelab] agent swipe failed, falling back to adb: %v", err)
		}
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "swipe with coordinates requires device access")
	}

	cmd := fmt.Sprintf("input swipe %d %d %d %d %d", startX, startY, endX, endY, durationMs)
	if _, err := d.device.Shell(cmd); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to swipe: %v", err))
	}

	return successResult(fmt.Sprintf("Swiped from (%d,%d) to (%d,%d)", startX, startY, endX, endY), nil)
}

// ============================================================================
// Navigation Commands
// ============================================================================

// Taps, key presses and copyTextFrom after a tap wait for the UI to settle,
// as Maestro settles after every tap. Nothing else waits for them: a back
// pressed while the tapped sheet was still closing was swallowed by it
// (duckduckgo's "Save Password" → back never reached the page).
// waitForTreeChange polls until the screen's content differs from before,
// or wait runs out. Returns whether it changed.
func (d *Driver) waitForTreeChange(before uint64, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if h, err := d.client.TreeHash(); err == nil && h != before {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	logger.Debug("[devicelab] screen unchanged %v after openLink", wait)
	return false
}

// Settle limits. The agent reads the tree back to back and calls it settled
// once it has stayed the same for the quiet window. waitForIdleTimeout: 0
// skips settling; its value does not cap it (the default is 200ms, far below
// what a screen change takes).
//
// After a tap the window is 200ms: taps start animations, which change the
// screen continuously, and the shorter window made the tap-heavy suites
// 8-12% faster (RNTester, React Navigation). After openLink and Enter it is
// 500ms: those start page loads, and a blank page stays still while it
// downloads. With 200ms there, duckduckgo's deeplink flow read the address
// bar ("duckduckgo.com") before the results page replaced it with the
// query, and a 200ms window once pressed Back before duckduckgo's delayed
// "Close Autofill Dialog" (after Enter) appeared.
const (
	openLinkChangeWait      = 3 * time.Second
	openLinkSettleTimeoutMs = 5000
	settleAfterTapTimeoutMs = 2000
	settleQuietMs           = 200
	pageSettleQuietMs       = 500
)

// settle waits for the screen to stop changing after a tap or swipe, for at
// most maxMs; it is off when waitForIdleTimeout is 0.
//
// A screen that never stops changing (a spinner, a looping Lottie view) would
// cost every step the full maxMs. Once a settle has run out on a screen, the
// next settle on that same screen waits at most stuckSettleCap instead. The
// screen is the agent's content hash (text and content-desc, not bounds), so an
// animation alone keeps it, and new text or a new screen resets the full cap.
// The hash is read only while a screen is on record, so a run whose settles
// all finish pays nothing for this.
func (d *Driver) settle(maxMs int, what string) {
	if !d.settlingOn() {
		return
	}
	limit := maxMs
	if d.stuckScreenKnown {
		if h, err := d.client.TreeHash(); err == nil && h != 0 && h == d.stuckScreen {
			if capMs := int(stuckSettleCap.Milliseconds()); capMs < limit {
				limit = capMs
			}
		} else {
			d.stuckScreenKnown = false
		}
	}
	if !d.settleFor(limit, settleQuietMs, what) {
		d.stuckScreenKnown = false
		return
	}
	// Ran out: remember the screen it ran out on, read now, after the wait,
	// so a change that landed during it counts.
	if h, err := d.client.TreeHash(); err == nil && h != 0 {
		if !d.stuckScreenKnown {
			logger.Debug("[devicelab] settle after %s: screen still changing after %dms; next settle here waits at most %v", what, limit, stuckSettleCap)
		}
		d.stuckScreen, d.stuckScreenKnown = h, true
	} else {
		d.stuckScreenKnown = false
	}
}

// stuckSettleCap bounds a settle on a screen where the last settle ran out.
// MAESTRO_DEVICELAB_STUCK_SETTLE_MS overrides it; a value at or above the
// full cap (2000) turns the shortening off.
var stuckSettleCap = durationFromEnvMs("MAESTRO_DEVICELAB_STUCK_SETTLE_MS", 500*time.Millisecond)

// settlePage is settle for a page load (openLink, Enter): the screen must
// stay still for the longer pageSettleQuietMs.
func (d *Driver) settlePage(maxMs int, what string) {
	d.settleFor(maxMs, pageSettleQuietMs, what)
}

// settlingOn reports whether steps wait for the screen to settle; a
// waitForIdleTimeout of 0 turns it off.
func (d *Driver) settlingOn() bool {
	return !(d.idleTimeoutSet && d.idleTimeoutMs == 0)
}

// tapChangeWait bounds how long a tap waits for the screen to start
// changing. MAESTRO_DEVICELAB_TAP_CHANGE_WAIT_MS overrides it.
var tapChangeWait = durationFromEnvMs("MAESTRO_DEVICELAB_TAP_CHANGE_WAIT_MS", 300*time.Millisecond)

// tapChangePoll spaces the tree reads while a tap waits for its change.
const tapChangePoll = 25 * time.Millisecond

// waitForTapChange returns as soon as the screen differs from before, the
// tree read before the tap, or after tapChangeWait when the tap changed
// nothing. The settle before the next step then waits for the change to
// finish.
func (d *Driver) waitForTapChange(before uint64) {
	if d.apksimFast() {
		// The app says when it has finished reacting; no need to watch for a change.
		d.settleFor(int(tapChangeWait.Milliseconds()), 0, "tap change")
		return
	}
	start := time.Now()
	deadline := start.Add(tapChangeWait)
	for time.Now().Before(deadline) {
		if h, err := d.client.TreeHash(); err != nil || h != before {
			return
		}
		if d.tappedFieldHasFocus() {
			logger.Debug("[devicelab] tap: the tapped field has focus after %v", time.Since(start).Round(time.Millisecond))
			return
		}
		time.Sleep(tapChangePoll)
	}
	logger.Debug("[devicelab] tap: screen unchanged after %v", time.Since(start).Round(time.Millisecond))
}

// tappedFieldHasFocus reports whether the element just tapped is the focused
// field: the tap has then done all a tap on a field does, and a tree in which
// only the focus moved reads the same as before, so the full tapChangeWait
// went on every field tapped while the keyboard was already up. Only a field
// with the very bounds that were tapped counts: a button inside a focused
// field (a clear icon) still waits for its change.
func (d *Driver) tappedFieldHasFocus() bool {
	tapped := d.lastTapped
	if tapped == nil || core.ZeroArea(tapped.Bounds) || (d.webView != nil && d.webView.isConnected()) {
		return false
	}
	focused, err := d.findFocused()
	return err == nil && focused != nil && focused.Info().Bounds == tapped.Bounds
}

func durationFromEnvMs(name string, def time.Duration) time.Duration {
	if v := os.Getenv(name); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return def
}

// settleFor reports whether the wait ran out with the screen still changing;
// false when it settled, when the agent could not say, or when settling is off.
func (d *Driver) settleFor(maxMs, quietMs int, what string) (ranOut bool) {
	if !d.settlingOn() {
		return false
	}
	settled, err := d.client.WaitForSettle(maxMs, quietMs)
	if err != nil {
		logger.Debug("[devicelab] settle after %s: %v", what, err)
		return false
	}
	if !settled {
		logger.Debug("[devicelab] settle after %s: still changing after %dms", what, maxMs)
	}
	return !settled
}

func (d *Driver) back(_ *flow.BackStep) *core.CommandResult {
	if err := d.client.Back(); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to press back: %v", err))
	}

	return successResult("Pressed back", nil)
}

func (d *Driver) pressKey(step *flow.PressKeyStep) *core.CommandResult {
	key := step.Key
	keyCode := mapKeyCode(key)
	if keyCode == 0 {
		return errorResult(fmt.Errorf("unknown key: %s", key), fmt.Sprintf("Unknown key: %s", key))
	}

	if err := d.client.PressKeyCode(keyCode); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to press key: %v", err))
	}

	// Enter submits or navigates, and Maestro waits for the app to settle
	// after a key press. Without it the next step read the screen Enter was
	// about to replace: a `when: visible:` check 60ms later still saw
	// duckduckgo's native input widget, and the tap it guarded then found
	// nothing once the page had loaded.
	if keyCode == uiautomator2.KeyCodeEnter && !d.isBrowserMode() {
		d.settlePage(openLinkSettleTimeoutMs, "enter")
	}

	return successResult(fmt.Sprintf("Pressed key: %s", key), nil)
}

func (d *Driver) openNotifications(_ *flow.OpenNotificationsStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("no shell executor"), "openNotifications requires shell access")
	}
	if _, err := d.device.Shell("cmd statusbar expand-notifications"); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to open notification shade: %v", err))
	}
	return successResult("Opened notification shade", nil)
}

// ============================================================================
// App Lifecycle Commands
// ============================================================================

func (d *Driver) launchApp(step *flow.LaunchAppStep) *core.CommandResult {
	appID := step.AppID
	if appID == "" {
		return errorResult(fmt.Errorf("no appId specified"), "launchApp: no appId specified in flow")
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "launchApp: no device connected — check ADB connection")
	}
	d.currentAppID = appID // remember for mid-flow crash detection

	// Forget deaths recorded before this launch: exit-info persists across
	// runs, so an earlier crash — or the force-stop below — would otherwise be
	// reported as this flow's.
	d.clearExitHistory(appID)

	// Where a launch's time goes, in the DEBUG log.
	phase := newPhaseTimer()
	defer func() { logger.Debug("[devicelab] launchApp %s: %s", appID, phase.String()) }()

	if step.ClearState || step.StopApp == nil || *step.StopApp {
		if handled, err := d.apksimRestart(appID, step.ClearState); handled {
			if err != nil {
				return errorResult(err, fmt.Sprintf("launchApp (apksim): restarting '%s' failed: %v", appID, err))
			}
			phase.mark("apksim restart")
			var args map[string]interface{}
			if len(step.Arguments) > 0 {
				args = step.Arguments
			}
			err := d.client.LaunchApp(appID, args)
			for try := 0; err != nil && try < 3 && strings.Contains(err.Error(), "connection_lost"); try++ {
				// The agent was still coming back: wait for it, then launch again.
				for i := 0; i < 40; i++ {
					if _, herr := d.client.TreeHash(); herr == nil || !strings.Contains(herr.Error(), "connection") {
						break
					}
					time.Sleep(250 * time.Millisecond)
				}
				err = d.client.LaunchApp(appID, args)
			}
			if err != nil {
				return errorResult(err, fmt.Sprintf("launchApp (apksim): launching '%s' failed: %v", appID, err))
			}
			phase.mark("launch")
			return successResult(fmt.Sprintf("Launched app: %s", appID), nil)
		}
	}

	// 1. Clear state or force-stop via RPC (no USB round-trips)
	if step.ClearState {
		d.stopBeforeClear(appID)
		phase.mark("stop before clear")
		if err := d.client.ClearAppData(appID); err != nil {
			// RPC failed — fall back to shell
			logger.Warn("launchApp: RPC clearAppData failed for %s: %v — falling back to shell", appID, err)
			if _, shellErr := d.device.Shell("pm clear " + appID); shellErr != nil {
				return errorResult(shellErr, fmt.Sprintf("launchApp: failed to clear app state for '%s' — is the app installed?", appID))
			}
		}
		phase.mark("clear data")
		d.waitForTaskRemoved(appID)
		phase.mark("wait for task removed")
	} else if step.StopApp == nil || *step.StopApp {
		if err := d.client.ForceStop(appID); err != nil {
			logger.Warn("launchApp: RPC forceStop failed for %s: %v — falling back to shell", appID, err)
			if _, shellErr := d.device.Shell("am force-stop " + appID); shellErr != nil {
				logger.Warn("failed to force-stop app %s: %v", appID, shellErr)
			}
		}
	}

	if !step.ClearState {
		phase.mark("stop")
	}

	// 2. Permissions via RPC
	permissions := step.Permissions
	if len(permissions) == 0 {
		permissions = map[string]string{"all": "allow"}
	}
	var toGrant []string
	for name, value := range permissions {
		if strings.ToLower(value) != "allow" {
			continue
		}
		if strings.ToLower(name) == "all" {
			toGrant = append(toGrant, d.declaredOf(appID, getAllPermissions())...)
		} else {
			toGrant = append(toGrant, resolvePermissionShortcut(name)...)
		}
	}
	if len(toGrant) > 0 {
		if err := d.client.GrantPermissions(appID, toGrant); err != nil {
			logger.Warn("launchApp: RPC grantPermissions failed for %s: %v — falling back to shell", appID, err)
			d.applyPermissions(appID, permissions)
		}
	}

	phase.mark("permissions")

	// 3. Launch via RPC
	var arguments map[string]interface{}
	if len(step.Arguments) > 0 {
		arguments = step.Arguments
	}
	if err := d.client.LaunchApp(appID, arguments); err != nil {
		// RPC launch failed — fall back to shell
		logger.Warn("launchApp: RPC launch failed for %s: %v — falling back to shell", appID, err)
		res := d.launchAppViaShell(appID, arguments)
		phase.mark("launch (shell)")
		return res
	}
	phase.mark("launch")

	return successResult(fmt.Sprintf("Launched app: %s", appID), nil)
}

// phaseTimer records how long each part of a step took.
type phaseTimer struct {
	last  time.Time
	parts []string
}

func newPhaseTimer() *phaseTimer { return &phaseTimer{last: time.Now()} }

// mark closes the part that ran since the last mark.
func (p *phaseTimer) mark(name string) {
	now := time.Now()
	p.parts = append(p.parts, fmt.Sprintf("%s %v", name, now.Sub(p.last).Round(time.Millisecond)))
	p.last = now
}

func (p *phaseTimer) String() string { return strings.Join(p.parts, ", ") }

// declaredOf keeps the permissions in perms that appID declares, as Maestro
// grants "all" from the app's manifest. Undeclared ones cannot be granted
// anyway, and asking for all 23 took ~0.7s on every launch. The app's list
// is read once per run; when it cannot be read, perms is returned whole.
func (d *Driver) declaredOf(appID string, perms []string) []string {
	declared, ok := d.declaredPerms[appID]
	if !ok {
		declared = d.readDeclaredPermissions(appID)
		if d.declaredPerms == nil {
			d.declaredPerms = map[string]map[string]bool{}
		}
		d.declaredPerms[appID] = declared
	}
	if len(declared) == 0 {
		return perms
	}
	var out []string
	for _, p := range perms {
		if declared[p] {
			out = append(out, p)
		}
	}
	return out
}

// readDeclaredPermissions returns the permissions appID requests, from the
// "requested permissions:" section of dumpsys package, or nil.
func (d *Driver) readDeclaredPermissions(appID string) map[string]bool {
	if d.device == nil {
		return nil
	}
	out, err := d.device.Shell("dumpsys package " + appID)
	if err != nil {
		return nil
	}
	return parseRequestedPermissions(out)
}

// parseRequestedPermissions reads the names listed under "requested
// permissions:" in dumpsys package output, up to the next section.
func parseRequestedPermissions(dump string) map[string]bool {
	perms := map[string]bool{}
	in := false
	indent := 0
	for _, line := range strings.Split(dump, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		lead := len(line) - len(strings.TrimLeft(line, " "))
		if trimmed == "requested permissions:" {
			in, indent = true, lead
			continue
		}
		if !in {
			continue
		}
		if trimmed == "" || lead <= indent {
			break
		}
		name := strings.TrimSpace(strings.SplitN(trimmed, ":", 2)[0])
		if name != "" {
			perms[name] = true
		}
	}
	if len(perms) == 0 {
		return nil
	}
	return perms
}

// launchWaitTimeoutSec bounds how long `am start-activity -W` may wait.
const launchWaitTimeoutSec = 30

// launchShellTimeout bounds each shell call of the launch fallback on the
// host, beyond the device-side timeout: a run once sat ten minutes in it.
const launchShellTimeout = 45 * time.Second

// shellBounded runs a shell command with a deadline, through the device's
// ShellTimeout when it has one (it kills the stuck adb), else by abandoning
// the call.
func (d *Driver) shellBounded(cmd string, timeout time.Duration) (string, error) {
	if s, ok := d.device.(interface {
		ShellTimeout(cmd string, timeout time.Duration) (string, error)
	}); ok {
		return s.ShellTimeout(cmd, timeout)
	}
	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := d.device.Shell(cmd)
		ch <- result{out, err}
	}()
	select {
	case r := <-ch:
		return r.out, r.err
	case <-time.After(timeout):
		return "", fmt.Errorf("shell timed out after %v: %s", timeout, cmd)
	}
}

// launchAppViaShell launches an app using ADB shell commands.
func (d *Driver) launchAppViaShell(appID string, arguments map[string]interface{}) *core.CommandResult {
	apiLevel := d.getAPILevel()

	if apiLevel < 24 && len(arguments) == 0 {
		return d.launchWithMonkey(appID)
	}

	activity, err := d.resolveLauncherActivityCached(appID, apiLevel)
	if err != nil {
		if len(arguments) == 0 {
			logger.Warn("launchApp: activity resolution failed for %s: %v — trying monkey", appID, err)
			return d.launchWithMonkey(appID)
		}
		return errorResult(err, fmt.Sprintf(
			"launchApp: cannot find launcher activity for '%s' — %v. "+
				"Is the app installed? Check with: adb shell pm list packages | grep %s", appID, err, appID))
	}

	amCmd := "am start"
	if apiLevel >= 26 {
		// -W waits for the launch to report complete, and when that report
		// never comes it waits forever: a run hung 90 minutes here after
		// duckduckgo's launch intent briefly failed to resolve. Bound the
		// wait on the device (toybox timeout, API 26+); the launch is already
		// dispatched, and the next step's find decides whether it came up.
		amCmd = fmt.Sprintf("timeout %d am start-activity", launchWaitTimeoutSec)
	}

	cmd := fmt.Sprintf("%s -W -n %s -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -f 0x10200000",
		amCmd, activity)

	// String values are quoted because they are free text from the flow — the
	// numeric and boolean cases render from typed Go values and cannot carry
	// shell syntax.
	for key, value := range arguments {
		k := core.ShellQuote(key)
		switch v := value.(type) {
		case string:
			cmd += fmt.Sprintf(" --es %s %s", k, core.ShellQuote(v))
		case int:
			cmd += fmt.Sprintf(" --ei %s %d", k, v)
		case int64:
			cmd += fmt.Sprintf(" --ei %s %d", k, v)
		case float64:
			if v == float64(int(v)) {
				cmd += fmt.Sprintf(" --ei %s %d", k, int(v))
			} else {
				cmd += fmt.Sprintf(" --ef %s %f", k, v)
			}
		case bool:
			cmd += fmt.Sprintf(" --ez %s %t", k, v)
		default:
			cmd += fmt.Sprintf(" --es %s %s", k, core.ShellQuote(fmt.Sprintf("%v", v)))
		}
	}

	output, err := d.shellBounded(cmd, launchShellTimeout)
	if err != nil && strings.Contains(output, "Starting: Intent") && !strings.Contains(output, "Error") {
		// The intent went out and only the -W wait timed out.
		logger.Warn("launchApp: %s did not report the launch complete within %ds — continuing", appID, launchWaitTimeoutSec)
		return successResult(fmt.Sprintf("Launched app: %s", appID), nil)
	}
	if err != nil || strings.Contains(output, "Error") {
		if strings.Contains(output, "does not exist") || strings.Contains(output, "ClassNotFoundException") {
			dotActivity := d.addDotPrefix(activity)
			if dotActivity != activity {
				logger.Info("launchApp: retrying with dot-prefixed activity: %s", dotActivity)
				retryCmd := strings.Replace(cmd, activity, dotActivity, 1)
				if output2, err2 := d.shellBounded(retryCmd, launchShellTimeout); err2 == nil && !strings.Contains(output2, "Error") {
					return successResult(fmt.Sprintf("Launched app: %s", appID), nil)
				}
			}
		}

		if len(arguments) == 0 {
			logger.Warn("launchApp: am start failed for %s: %v — trying monkey", appID, err)
			return d.launchWithMonkey(appID)
		}
		errMsg := fmt.Sprintf("launchApp: '%s' failed for '%s' activity '%s'", amCmd, appID, activity)
		if err != nil {
			return errorResult(err, errMsg)
		}
		return errorResult(fmt.Errorf("am start returned error: %s", strings.TrimSpace(output)), errMsg)
	}

	return successResult(fmt.Sprintf("Launched app: %s", appID), nil)
}

// getAPILevel returns the device's Android API level, or 24 as a safe default.
func (d *Driver) getAPILevel() int {
	if d.cachedAPILevel > 0 {
		return d.cachedAPILevel
	}
	output, err := d.shellBounded("getprop ro.build.version.sdk", launchShellTimeout)
	if err != nil {
		return 24
	}
	level, err := strconv.Atoi(strings.TrimSpace(output))
	if err != nil {
		return 24
	}
	d.cachedAPILevel = level
	return level
}

// resolveLauncherActivityCached resolves the launcher activity with caching.
func (d *Driver) resolveLauncherActivityCached(appID string, apiLevel int) (string, error) {
	if d.cachedActivities != nil {
		if activity, ok := d.cachedActivities[appID]; ok {
			return activity, nil
		}
	}
	activity, err := d.resolveLauncherActivity(appID, apiLevel)
	if err != nil {
		return "", err
	}
	if d.cachedActivities == nil {
		d.cachedActivities = make(map[string]string)
	}
	d.cachedActivities[appID] = activity
	return activity, nil
}

// resolveLauncherActivity resolves the launcher activity for a package.
func (d *Driver) resolveLauncherActivity(appID string, apiLevel int) (string, error) {
	if apiLevel >= 24 {
		resolveCmd := fmt.Sprintf("cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER %s | tail -n 1", appID)
		output, err := d.shellBounded(resolveCmd, launchShellTimeout)
		if err == nil {
			activity := strings.TrimSpace(output)
			if activity != "" &&
				!strings.Contains(activity, "No activity found") &&
				!strings.Contains(activity, "ResolverActivity") &&
				strings.Contains(activity, "/") {
				return activity, nil
			}
		}
	}

	return d.resolveLauncherFromDumpsys(appID)
}

// launchWithMonkey launches an app using the monkey command.
func (d *Driver) launchWithMonkey(appID string) *core.CommandResult {
	// --pct-syskeys 0: on an emulator without a hardware keyboard (hw.keyboard=no)
	// monkey otherwise refuses to start ("system keys" need a physical key map).
	monkeyCmd := fmt.Sprintf("monkey -p %s --pct-syskeys 0 -c android.intent.category.LAUNCHER 1", appID)
	output, err := d.shellBounded(monkeyCmd, launchShellTimeout)
	if err != nil || strings.Contains(output, "monkey aborted") {
		errMsg := fmt.Sprintf("launchApp: all launch methods failed for '%s'. "+
			"The app may not be installed or has no launcher activity. "+
			"Check with: adb shell pm list packages | grep %s", appID, appID)
		if err != nil {
			return errorResult(err, errMsg)
		}
		return errorResult(fmt.Errorf("monkey aborted — no launchable activity for %s", appID), errMsg)
	}
	return successResult(fmt.Sprintf("Launched app: %s", appID), nil)
}

// addDotPrefix converts "com.app/MainActivity" to "com.app/.MainActivity".
func (d *Driver) addDotPrefix(activity string) string {
	parts := strings.SplitN(activity, "/", 2)
	if len(parts) != 2 {
		return activity
	}
	activityName := parts[1]
	if strings.HasPrefix(activityName, ".") || strings.Contains(activityName, ".") {
		return activity
	}
	return parts[0] + "/." + activityName
}

// resolveLauncherFromDumpsys parses `dumpsys package` output to find the MAIN/LAUNCHER activity.
func (d *Driver) resolveLauncherFromDumpsys(appID string) (string, error) {
	output, err := d.shellBounded(fmt.Sprintf("dumpsys package %s", appID), launchShellTimeout)
	if err != nil {
		return "", fmt.Errorf("dumpsys failed for %s: %w", appID, err)
	}

	lines := strings.Split(output, "\n")
	inFilter := false
	hasMain := false
	hasLauncher := false
	var currentActivity string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, appID) && strings.Contains(trimmed, "/") && strings.Contains(trimmed, "filter") {
			if inFilter && hasMain && hasLauncher && currentActivity != "" {
				return currentActivity, nil
			}
			inFilter = true
			hasMain = false
			hasLauncher = false
			parts := strings.Fields(trimmed)
			if len(parts) > 0 {
				currentActivity = parts[0]
			}
			continue
		}

		if inFilter {
			if strings.Contains(trimmed, "android.intent.action.MAIN") {
				hasMain = true
			}
			if strings.Contains(trimmed, "android.intent.category.LAUNCHER") {
				hasLauncher = true
			}
			if trimmed == "" || (!strings.HasPrefix(trimmed, "Action:") &&
				!strings.HasPrefix(trimmed, "Category:") &&
				!strings.HasPrefix(trimmed, "\"")) {
				if hasMain && hasLauncher && currentActivity != "" {
					return currentActivity, nil
				}
				inFilter = false
			}
		}
	}

	if hasMain && hasLauncher && currentActivity != "" {
		return currentActivity, nil
	}

	return "", fmt.Errorf("no MAIN/LAUNCHER activity found in dumpsys for %s", appID)
}

func (d *Driver) stopApp(step *flow.StopAppStep) *core.CommandResult {
	appID := step.AppID
	if appID == "" {
		return errorResult(fmt.Errorf("no appId specified"), "No app ID to stop")
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "stopApp requires device access")
	}
	if handled, err := d.apksimRestart(appID, false); handled {
		if err != nil {
			return errorResult(err, fmt.Sprintf("stopApp (apksim) failed: %v", err))
		}
		return successResult(fmt.Sprintf("Stopped app: %s", appID), nil)
	}

	if _, err := d.device.Shell("am force-stop " + appID); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to stop app: %v", err))
	}

	return successResult(fmt.Sprintf("Stopped app: %s", appID), nil)
}

// stopBeforeClear force-stops the app and waits until its screens are gone, and
// waitForTaskRemoved waits after the clear until its task is gone, so that the
// clear doesn't make Android kill the next launch (see core/androidclear.go).
// Best-effort: the clear and the launch go ahead either way.
func (d *Driver) stopBeforeClear(appID string) {
	logClearWait(core.AndroidStopBeforeClear(d.device, appID, core.StopBeforeClearTimeout, core.ClearPollInterval))
}

func (d *Driver) waitForTaskRemoved(appID string) {
	logClearWait(core.AndroidWaitForTaskRemoved(d.device, appID, core.TaskRemovedTimeout, core.ClearPollInterval))
}

// logClearWait warns when a clear wait timed out, since the next launch may
// then be killed, and notes a device it couldn't read at debug level.
func logClearWait(err error) {
	switch {
	case err == nil:
	case errors.Is(err, core.ErrClearWaitTimedOut):
		logger.Warn("clearing app data: %v; going ahead, but the next launch may be killed", err)
	default:
		logger.Debug("clearing app data: could not check the app's screens and task: %v", err)
	}
}

func (d *Driver) clearState(step *flow.ClearStateStep) *core.CommandResult {
	appID := step.AppID
	if appID == "" {
		return errorResult(fmt.Errorf("no appId specified"), "No app ID to clear")
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "clearState requires device access")
	}
	if handled, err := d.apksimRestart(appID, true); handled {
		if err != nil {
			return errorResult(err, fmt.Sprintf("clearState (apksim) failed: %v", err))
		}
		return successResult(fmt.Sprintf("Cleared state for: %s", appID), nil)
	}

	d.stopBeforeClear(appID)
	if _, err := d.device.Shell("pm clear " + appID); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to clear state: %v", err))
	}
	d.waitForTaskRemoved(appID)

	return successResult(fmt.Sprintf("Cleared state for: %s", appID), nil)
}

func (d *Driver) killApp(step *flow.KillAppStep) *core.CommandResult {
	appID := step.AppID
	if appID == "" {
		return errorResult(fmt.Errorf("no appId specified"), "No app ID to kill")
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "killApp requires device access")
	}
	if handled, err := d.apksimRestart(appID, false); handled {
		if err != nil {
			return errorResult(err, fmt.Sprintf("killApp (apksim) failed: %v", err))
		}
		return successResult(fmt.Sprintf("Killed app: %s", appID), nil)
	}

	// killApp is a system-initiated process death, as in Maestro (`am kill`):
	// the app keeps its saved state and restores it on the next launch.
	// force-stop is stopApp; using it here lost duckduckgo's open tab after
	// a restart. Like Maestro, it only kills an app that is in the background.
	if _, err := d.device.Shell("am kill " + appID); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to kill app: %v", err))
	}

	return successResult(fmt.Sprintf("Killed app: %s", appID), nil)
}

// applyPermissions applies permission settings to an app.
func (d *Driver) applyPermissions(appID string, permissions map[string]string) *core.CommandResult {
	var toGrant, toRevoke []string

	for name, value := range permissions {
		var perms []string
		if strings.ToLower(name) == "all" {
			perms = getAllPermissions()
		} else {
			perms = resolvePermissionShortcut(name)
		}

		switch strings.ToLower(value) {
		case "allow":
			toGrant = append(toGrant, perms...)
		case "deny", "unset":
			toRevoke = append(toRevoke, perms...)
		}
	}

	// Batched into one shell round trip, but no longer with stderr thrown away:
	// discarding it meant a permission the app never declared looked identical
	// to one that applied, and setPermissions reported success either way.
	run := func(verb string, perms []string) {
		if len(perms) == 0 {
			return
		}
		var parts []string
		for _, perm := range perms {
			parts = append(parts, fmt.Sprintf("pm %s %s %s", verb, appID, perm))
		}
		out, err := d.device.Shell(strings.Join(parts, "; "))
		if err == nil && !strings.Contains(out, "Exception") {
			return
		}
		if core.IsUndeclaredPermissionError(out) {
			logger.Warn("setPermissions: %s does not declare one or more of %v — skipping those", appID, perms)
			return
		}
		logger.Warn("setPermissions: pm %s reported: %s", verb, strings.TrimSpace(out))
	}
	run("grant", toGrant)
	run("revoke", toRevoke)

	return successResult(fmt.Sprintf("Permissions updated: %d granted, %d revoked", len(toGrant), len(toRevoke)), nil)
}

// resolvePermissionShortcut maps Maestro permission shortcuts to Android permission names.
// resolvePermissionShortcut maps a flow's permission name to Android permission
// strings. The table is shared with the other drivers in pkg/core — it used to
// be duplicated per driver, and the copies drifted (#148).
func resolvePermissionShortcut(shortcut string) []string {
	return core.AndroidPermissionShortcut(shortcut)
}

func getAllPermissions() []string {
	return []string{
		"android.permission.ACCESS_FINE_LOCATION",
		"android.permission.ACCESS_COARSE_LOCATION",
		"android.permission.ACCESS_BACKGROUND_LOCATION",
		"android.permission.CAMERA",
		"android.permission.READ_CONTACTS",
		"android.permission.WRITE_CONTACTS",
		"android.permission.GET_ACCOUNTS",
		"android.permission.READ_PHONE_STATE",
		"android.permission.CALL_PHONE",
		"android.permission.READ_CALL_LOG",
		"android.permission.WRITE_CALL_LOG",
		"android.permission.RECORD_AUDIO",
		"android.permission.READ_EXTERNAL_STORAGE",
		"android.permission.WRITE_EXTERNAL_STORAGE",
		"android.permission.READ_MEDIA_IMAGES",
		"android.permission.READ_MEDIA_VIDEO",
		"android.permission.READ_MEDIA_AUDIO",
		"android.permission.READ_CALENDAR",
		"android.permission.WRITE_CALENDAR",
		"android.permission.SEND_SMS",
		"android.permission.RECEIVE_SMS",
		"android.permission.READ_SMS",
		"android.permission.POST_NOTIFICATIONS",
		"android.permission.BLUETOOTH_CONNECT",
		"android.permission.BLUETOOTH_SCAN",
		"android.permission.BODY_SENSORS",
		"android.permission.ACTIVITY_RECOGNITION",
	}
}

// ============================================================================
// Clipboard Commands
// ============================================================================

func (d *Driver) copyTextFrom(step *flow.CopyTextFromStep) *core.CommandResult {
	elem, info, err := d.findElement(step.Selector, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Element not found: %v", err))
	}

	var text string
	if elem != nil {
		text, err = elem.Text()
		if err != nil {
			return errorResult(err, fmt.Sprintf("Failed to get text: %v", err))
		}
		if text == "" {
			if desc, descErr := elem.Attribute("content-desc"); descErr == nil && desc != "" {
				text = desc
			}
		}
		// Cached elements can't serve content-desc over the wire; the
		// hierarchy snapshot already carries it.
		if text == "" && info != nil {
			text = info.AccessibilityLabel
		}
	} else if info != nil {
		text = info.Text
		if text == "" && info.AccessibilityLabel != "" {
			text = info.AccessibilityLabel
		}
	}

	// An element the device's own lookup found comes back with its text only.
	// When that is empty, the screen snapshot has the content-desc the
	// selector matched.
	if text == "" && elem != nil {
		if _, snap, snapErr := d.findElementByPageSourceOnce(step.Selector); snapErr == nil && snap != nil {
			text = snap.Text
			if text == "" {
				text = snap.AccessibilityLabel
			}
		}
	}

	// The text is kept by the executor (maestro.copiedText, pasteText), as
	// Maestro does; the device clipboard is left alone, as the Appium and iOS
	// drivers leave it. Writing it could put the system's clipboard UI over
	// the app, and the next tapOn landed on that instead.
	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Copied text: %s", text),
		Element: info,
		Data:    text,
	}
}

func (d *Driver) pasteText(_ *flow.PasteTextStep) *core.CommandResult {
	text, err := d.client.GetClipboard()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to get clipboard: %v", err))
	}

	focused, err := d.findFocused()
	if err != nil {
		return errorResult(err, "No focused element to paste into")
	}

	if err := focused.Input(text); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to paste text: %v", err))
	}

	return successResult(fmt.Sprintf("Pasted text: %s", text), nil)
}

func (d *Driver) setClipboard(step *flow.SetClipboardStep) *core.CommandResult {
	if step.Text == "" {
		return errorResult(fmt.Errorf("no text specified"), "setClipboard requires text")
	}

	if err := d.client.SetClipboard(step.Text); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set clipboard: %v", err))
	}

	return successResult(fmt.Sprintf("Set clipboard to: %s", step.Text), nil)
}

// ============================================================================
// Device Control Commands
// ============================================================================

func (d *Driver) setOrientation(step *flow.SetOrientationStep) *core.CommandResult {
	orientation := strings.ToUpper(strings.ReplaceAll(step.Orientation, "_", ""))

	// Every orientation is set over adb, as Maestro does: the agent's
	// Device.setOrientation never turned the display, so PORTRAIT and
	// LANDSCAPE did nothing (#256). LANDSCAPE is LANDSCAPE_LEFT.
	var rotation string
	switch orientation {
	case "PORTRAIT":
		rotation = "0"
	case "LANDSCAPE", "LANDSCAPELEFT":
		rotation = "1"
	case "UPSIDEDOWN":
		rotation = "2"
	case "LANDSCAPERIGHT":
		rotation = "3"
	default:
		return errorResult(fmt.Errorf("invalid orientation: %s", step.Orientation),
			fmt.Sprintf("Orientation must be PORTRAIT, LANDSCAPE, LANDSCAPE_LEFT, LANDSCAPE_RIGHT, or UPSIDE_DOWN, got: %s", step.Orientation))
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "setOrientation requires device access")
	}

	if d.inApksimApp() {
		// apksim: the rotation setting over adb never reaches the app; the
		// agent turns the display from inside, and the app's window follows.
		want, _ := strconv.Atoi(rotation)
		r, ok := d.client.(interface{ ApksimRotate(degrees int) error })
		if !ok {
			return errorResult(fmt.Errorf("rotation not available"), "setOrientation is not available on this agent")
		}
		if err := r.ApksimRotate(want * 90); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to set orientation: %v", err))
		}
		d.noteRotation(want)
		d.settleFor(1000, 0, "rotate")
		return successResult(fmt.Sprintf("Set orientation to %s", step.Orientation), nil)
	}

	if _, err := d.device.Shell("settings put system accelerometer_rotation 0"); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to disable accelerometer rotation: %v", err))
	}

	cmd := fmt.Sprintf("settings put system user_rotation %s", rotation)
	if _, err := d.device.Shell(cmd); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set orientation: %v", err))
	}

	// The setting is written before the display has turned; the next step's
	// hierarchy read would otherwise land mid-rotation. Wait for the display
	// to report the rotation. Not reporting it is not a failure — a
	// portrait-locked app ignores user_rotation and always has — but it is
	// worth saying.
	want, _ := strconv.Atoi(rotation)
	d.wantRotation = want
	if err := core.WaitForDisplayRotation(d.device.Shell, want, rotationSettleTimeout, rotationPollInterval); err != nil {
		d.noteRotation(core.DisplayRotation(d.device.Shell))
		return successResult(fmt.Sprintf("Set orientation to %s (%v)", step.Orientation, err), nil)
	}
	d.noteRotation(want)

	return successResult(fmt.Sprintf("Set orientation to %s", step.Orientation), nil)
}

// How long setOrientation waits for the display to report the new rotation
// before moving on, and how often it looks.
var (
	rotationSettleTimeout = 5 * time.Second
	rotationPollInterval  = 250 * time.Millisecond
)

func (d *Driver) openLink(step *flow.OpenLinkStep) *core.CommandResult {
	link := step.Link
	if link == "" {
		return errorResult(fmt.Errorf("no link specified"), "No link to open")
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "openLink requires device access")
	}

	quoted := core.ShellQuote(link)
	var cmd string
	if step.Browser != nil && *step.Browser {
		cmd = fmt.Sprintf("am start -a android.intent.action.VIEW -c android.intent.category.BROWSABLE -d %s", quoted)
	} else {
		cmd = fmt.Sprintf("am start -a android.intent.action.VIEW -d %s", quoted)
	}

	// Before the runner's first look at the browser's tabs, look now, so the
	// tab this link opens counts as the runner's (closed when the driver
	// closes) and not as one that was open before.
	if d.webView != nil && !d.webView.hasLookedAtTabs() {
		if socket := d.browserDevToolsSocket(); socket != "" {
			d.webView.lookFirst(socket)
		}
	}

	beforeHash, beforeErr := d.client.TreeHash()
	opened := false
	if d.inApksimApp() {
		// apksim refuses `am start` over adb while the agent's instrumentation
		// runs; the agent opens the link from inside the app.
		if ol, ok := d.client.(interface{ OpenLink(url string) error }); ok {
			if err := ol.OpenLink(link); err != nil {
				return errorResult(err, fmt.Sprintf("Failed to open link: %v", err))
			}
			opened = true
		}
	}
	if !opened {
		if _, err := d.device.Shell(cmd); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to open link: %v", err))
		}
	}

	// In browser mode, openLink opens a new Chrome tab. The old CDP page connection
	// is now stale (points to the previous tab). Disconnect so ensureWebViewConnection()
	// reconnects to the new page via HTTP /json on the next operation.
	if d.isBrowserMode() && d.webView != nil {
		logger.Info("[browser] openLink: disconnecting CDP to reconnect to new tab")
		d.webView.disconnect()
		// Keep knownCDPType — we're still in browser mode, just need a fresh page
		// Give Chrome a moment to register the new tab
		time.Sleep(500 * time.Millisecond)
	}

	if step.AutoVerify != nil && *step.AutoVerify {
		time.Sleep(2 * time.Second)
	}

	// Maestro waits for the app to settle after opening a link. Without it the
	// next step reads the screen the link has not replaced yet: a copyTextFrom
	// on duckduckgo's address bar copied the "Search" placeholder, then the
	// loading URL, instead of the query the results page shows.
	if !d.isBrowserMode() {
		// The app may take a moment to act on the link, and until it does
		// the screen is still and reads as settled: duckduckgo's address bar
		// still said "Search". Wait for the screen to change first.
		if beforeErr == nil {
			d.waitForTreeChange(beforeHash, openLinkChangeWait)
		}
		d.settlePage(openLinkSettleTimeoutMs, "openLink")
	}

	return successResult(fmt.Sprintf("Opened link: %s", link), nil)
}

// ============================================================================
// Media Commands
// ============================================================================

// fullScreenshotter is the device's own lossless capture (adb exec-out
// screencap -p), at the screen's full resolution.
type fullScreenshotter interface {
	Screenshot() ([]byte, error)
}

// artifactScreenshot captures the screen for takeScreenshot and
// assertScreenshot: full resolution and lossless, through adb. The agent's
// screenshot is scaled to half size and JPEG-encoded for speed, which is fine
// for settling and failure snapshots but made every assertScreenshot against a
// baseline taken elsewhere fail on size (a 996x131 baseline read back as
// 498x66). The agent's image is the fallback when adb cannot capture.
func (d *Driver) artifactScreenshot() ([]byte, error) {
	if d.inApksimApp() {
		// apksim has no screencap over adb; the agent returns the compositor's
		// full-size PNG.
		if f, ok := d.client.(interface{ ScreenshotFull() ([]byte, error) }); ok {
			if data, err := f.ScreenshotFull(); err == nil && bytes.HasPrefix(data, []byte("\x89PNG")) {
				return data, nil
			}
		}
		return d.client.Screenshot()
	}
	if dev, ok := d.device.(fullScreenshotter); ok {
		if data, err := dev.Screenshot(); err == nil && len(data) > 0 {
			return data, nil
		} else if err != nil {
			logger.Debug("[devicelab] adb screencap failed, using the agent's screenshot: %v", err)
		}
	}
	return d.client.Screenshot()
}

func (d *Driver) takeScreenshot(step *flow.TakeScreenshotStep) *core.CommandResult {
	data, err := d.artifactScreenshot()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to take screenshot: %v", err))
	}

	if step.CropOn != nil {
		_, info, findErr := d.findElement(*step.CropOn, false, 0)
		if findErr != nil || info == nil {
			return errorResult(findErr, fmt.Sprintf("cropOn: element not found: %v", findErr))
		}
		sw, sh, dimErr := d.screenSize()
		if dimErr != nil {
			return errorResult(dimErr, "cropOn requires screen dimensions")
		}
		cropped, cropErr := core.CropScreenshot(data, info.Bounds, sw, sh)
		if cropErr != nil {
			return errorResult(cropErr, fmt.Sprintf("cropOn: %v", cropErr))
		}
		data = cropped
	}

	return &core.CommandResult{
		Success: true,
		Message: "Screenshot captured",
		Data:    data,
	}
}

func (d *Driver) openBrowser(step *flow.OpenBrowserStep) *core.CommandResult {
	url := step.URL
	if url == "" {
		return errorResult(fmt.Errorf("no URL specified"), "No URL to open")
	}

	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "openBrowser requires device access")
	}

	cmd := fmt.Sprintf("am start -a android.intent.action.VIEW -d %s", core.ShellQuote(url))
	if _, err := d.device.Shell(cmd); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to open browser: %v", err))
	}

	return successResult(fmt.Sprintf("Opened browser: %s", url), nil)
}

func (d *Driver) addMedia(step *flow.AddMediaStep) *core.CommandResult {
	if err := core.ValidateMediaFiles(step.Files); err != nil {
		return errorResult(err, err.Error())
	}

	// Stream each file's bytes to the on-device agent, which inserts it into
	// MediaStore (ContentResolver, IS_PENDING flow) so the app's picker/gallery
	// can select it. This is the correct path on API 29+ scoped storage — the
	// old MEDIA_SCANNER_SCAN_FILE broadcast is deprecated and doesn't register
	// media for the modern photo picker.
	for _, file := range step.Files {
		// Documents are not MediaStore photos or videos — the agent's insert
		// targets those collections — so they go over adb to Downloads, where
		// the system file picker lists them from disk (#167).
		if core.IsDocumentMedia(file) {
			pusher, ok := d.device.(core.AndroidFilePusher)
			if !ok {
				return errorResult(fmt.Errorf("device does not support file push"), "addMedia with documents requires adb push support")
			}
			if _, err := os.Stat(file); err != nil {
				return errorResult(err, fmt.Sprintf("Media file not found: %s", file))
			}
			if _, err := core.PushAndroidDocument(pusher, file); err != nil {
				return errorResult(err, fmt.Sprintf("Failed to add document %s: %v", filepath.Base(file), err))
			}
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Failed to read media file %s: %v", file, err))
		}
		mime, _ := core.MediaMIMEType(file)
		if err := d.client.AddMedia(filepath.Base(file), mime, data); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to add media %s: %v", filepath.Base(file), err))
		}
	}

	return successResult(fmt.Sprintf("Added %d media file(s)", len(step.Files)), nil)
}

func (d *Driver) removeMedia(_ *flow.RemoveMediaStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "removeMedia requires device access")
	}

	var lastErr error
	cleared := false
	for _, pkg := range []string{
		"com.google.android.providers.media.module",
		"com.android.providers.media",
	} {
		if _, err := d.device.Shell("pm clear " + pkg); err == nil {
			cleared = true
		} else {
			lastErr = err
		}
	}
	if !cleared {
		return errorResult(lastErr, fmt.Sprintf("Failed to clear media providers: %v", lastErr))
	}

	return successResult("Cleared MediaStore index", nil)
}

func (d *Driver) startRecording(step *flow.StartRecordingStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "startRecording requires device access")
	}

	path := step.Path
	if path == "" {
		path = "/sdcard/recording.mp4"
	}

	cmd := fmt.Sprintf("screenrecord %s </dev/null >/dev/null 2>&1 &", path)
	if _, err := d.device.Shell(cmd); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to start recording: %v", err))
	}

	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Started recording to %s", path),
		Data:    path,
	}
}

func (d *Driver) stopRecording(_ *flow.StopRecordingStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "stopRecording requires device access")
	}

	if _, err := d.device.Shell("pkill -INT screenrecord"); err != nil {
		logger.Warn("failed to stop screenrecord process: %v", err)
	}

	// screenrecord writes the MP4 index as it exits. A fixed sleep was long
	// enough on short clips and not on long ones, and a file read before the
	// index lands is unplayable — the same race --record already guards
	// against by waiting for the process, so do that here too.
	core.WaitForProcessExit(d.device.Shell, "screenrecord", 5*time.Second, 200*time.Millisecond)

	return successResult("Stopped recording", nil)
}

// ============================================================================
// Wait Commands
// ============================================================================

func (d *Driver) waitUntil(step *flow.WaitUntilStep) *core.CommandResult {
	timeoutMs := 30000
	if step.TimeoutMs > 0 {
		timeoutMs = step.TimeoutMs
	}

	var selector *flow.Selector
	waitingForVisible := step.Visible != nil
	if waitingForVisible {
		selector = step.Visible
	} else {
		selector = step.NotVisible
	}

	// Browser mode: use JS RAF-based polling (60fps in-browser, single CDP call).
	if d.isBrowserMode() && d.webView != nil && d.webView.isConnected() {
		deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
		var res *core.CommandResult
		if waitingForVisible {
			res = d.assertVisibleBrowser(*selector, timeoutMs)
		} else {
			res = d.assertNotVisibleBrowser(*selector, timeoutMs)
		}
		if res != nil {
			return res
		}
		// The browser is gone (back in the app): wait there, in the time left.
		timeoutMs = msUntil(deadline)
	}

	timeout := time.Duration(timeoutMs) * time.Millisecond
	ctx, cancel := context.WithTimeout(d.parentContext(), timeout)
	defer cancel()

	// extendedWaitUntil intentionally does NOT use lazy retry: the user
	// explicitly asked for a long wait, so re-tapping the previous step's
	// target would corrupt state for persistent buttons (e.g. Preload
	// Details which stays on screen but triggers an async update — we
	// saw this break Native Stack - Preload Flow with triple-taps).
	for {
		select {
		case <-ctx.Done():
			if waitingForVisible {
				return errorResult(
					context.DeadlineExceeded,
					fmt.Sprintf("Element '%s' not visible within %v", selector.Describe(), timeout),
				)
			}
			return errorResult(
				context.DeadlineExceeded,
				fmt.Sprintf("Element '%s' still visible after %v", selector.Describe(), timeout),
			)
		default:
			if waitingForVisible {
				info, err := d.findOnceForWait(*step.Visible)
				if err == nil && info != nil {
					return successResult("Element is now visible", info)
				}
				// Hosted WebView content (card-field values, order confirmation)
				// isn't in the a11y tree — read it directly over CDP.
				if os.Getenv("MAESTRO_CDP_IFRAME_FILL") != "" && d.webView != nil && d.webView.isConnected() {
					if p := webTextPattern(*step.Visible); p != "" && d.webView.webViewMatchesText(p) {
						return successResult("Element is now visible (webview text)", nil)
					}
				}
			} else {
				info, err := d.findOnceForWait(*step.NotVisible)
				if err != nil || info == nil {
					return successResult("Element is no longer visible", nil)
				}
			}
			if checksBySnapshot(*selector) {
				time.Sleep(snapshotPollGap)
			}
		}
	}
}

// findOnceForWait is one extendedWaitUntil look: a whole-screen read when the
// selector allows it, else the per-form finds.
func (d *Driver) findOnceForWait(sel flow.Selector) (*core.ElementInfo, error) {
	if checksBySnapshot(sel) {
		return d.findVisibleOnce(sel)
	}
	_, info, err := d.findElementOnce(sel)
	return info, err
}

// screenshotRetryGap is the pause before waitForAnimationToEnd asks again
// after a screenshot that failed.
const screenshotRetryGap = 250 * time.Millisecond

func (d *Driver) waitForAnimationToEnd(step *flow.WaitForAnimationToEndStep) *core.CommandResult {
	timeoutMs := step.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 15000
	}
	const threshold = 0.005

	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	start := time.Now()
	// Where the step's time goes, in the DEBUG log.
	var shots, compare time.Duration
	rounds := 0
	defer func() {
		logger.Debug("[devicelab] waitForAnimationToEnd: %d round(s) in %v: screenshots %v, compare %v",
			rounds, time.Since(start).Round(time.Millisecond), shots.Round(time.Millisecond), compare.Round(time.Millisecond))
	}()
	// compared: one pair of screenshots was taken. shotErr: the last capture
	// that failed.
	compared := false
	var shotErr error
	for time.Now().Before(deadline) {
		rounds++
		t := time.Now()
		prev, err := d.client.Screenshot()
		var curr []byte
		if err == nil {
			curr, err = d.client.Screenshot()
		}
		if err != nil {
			// A screenshot can fail while a window is being redrawn. The
			// step waits for the screen to settle, so it takes the next
			// round instead of failing the flow on one bad capture (#305).
			shotErr = err
			logger.Debug("[devicelab] waitForAnimationToEnd: screenshot failed, trying again: %v", err)
			time.Sleep(screenshotRetryGap)
			continue
		}
		compared = true
		shots += time.Since(t)
		t = time.Now()
		diff := core.ImageDifference(prev, curr)
		compare += time.Since(t)
		if diff <= threshold {
			elapsed := time.Since(start)
			return successResult(fmt.Sprintf("Animation ended (%.1f%% diff, %dms)", diff*100, elapsed.Milliseconds()), nil)
		}
	}

	if !compared && shotErr != nil {
		// Not one screenshot in the whole wait: nothing was compared, and the
		// agent may have stopped answering. Passing here would hide that.
		return errorResult(shotErr, fmt.Sprintf("Failed to take screenshot: %v", shotErr))
	}
	return successResult(fmt.Sprintf("Animation did not settle within %dms — continuing", timeoutMs), nil)
}

// ============================================================================
// Location Commands
// ============================================================================

func (d *Driver) setLocation(step *flow.SetLocationStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "setLocation requires device access")
	}

	lat := step.Latitude
	lon := step.Longitude
	if lat == "" || lon == "" {
		return errorResult(fmt.Errorf("latitude and longitude required"), "Missing coordinates")
	}

	if err := d.mockLocation(lat, lon); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set location: %v", err))
	}

	return successResult(fmt.Sprintf("Set location to %s, %s", lat, lon), nil)
}

// agentPackage is the DeviceLab agent app, which holds the mock location app op.
const agentPackage = "dev.devicelab.driver.android"

// locationSetter is the agent client that can set the device's location.
type locationSetter interface {
	SetLocation(latitude, longitude float64) error
}

// mockLocation moves the device to lat,lon through the agent's test location
// providers, after allowing the agent the mock location app op (once per
// session). The `am broadcast ... MOCK_LOCATION` sent before had no receiver
// on the device: setLocation and travel passed and the location never moved.
func (d *Driver) mockLocation(lat, lon string) error {
	la, err := strconv.ParseFloat(strings.TrimSpace(lat), 64)
	if err != nil || la < -90 || la > 90 {
		return fmt.Errorf("latitude %q must be a number between -90 and 90", lat)
	}
	lo, err := strconv.ParseFloat(strings.TrimSpace(lon), 64)
	if err != nil || lo < -180 || lo > 180 {
		return fmt.Errorf("longitude %q must be a number between -180 and 180", lon)
	}
	setter, ok := d.client.(locationSetter)
	if !ok {
		return fmt.Errorf("this DeviceLab agent cannot set the location")
	}
	if !d.mockLocationAllowed {
		if out, err := d.device.Shell("appops set " + agentPackage + " android:mock_location allow"); err != nil {
			return fmt.Errorf("allowing mock locations for the agent: %v %s", err, strings.TrimSpace(out))
		}
		d.mockLocationAllowed = true
	}
	return setter.SetLocation(la, lo)
}

// applyAirplaneMode sets airplane mode on/off using the best available method.
// Android 11+ (API 30+): "cmd connectivity airplane-mode" works without root.
// Older Android: "settings put global" + broadcast fallback.
func (d *Driver) applyAirplaneMode(enable bool) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "setAirplaneMode requires device access")
	}

	mode := "disable"
	status := "disabled"
	if enable {
		mode = "enable"
		status = "enabled"
	}

	// Try "cmd connectivity airplane-mode" first (Android 11+ / API 30+)
	cmdStr := fmt.Sprintf("cmd connectivity airplane-mode %s", mode)
	out, err := d.device.Shell(cmdStr)
	if err == nil && !strings.Contains(out, "Unknown command") {
		return successResult(fmt.Sprintf("Airplane mode %s", status), nil)
	}

	// Fallback: settings put + broadcast (older Android)
	value := "0"
	if enable {
		value = "1"
	}
	settingsCmd := fmt.Sprintf("settings put global airplane_mode_on %s", value)
	if _, err := d.device.Shell(settingsCmd); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set airplane mode: %v", err))
	}

	// Broadcast may fail on Android 7+ without root — warn but don't fail
	broadcastCmd := "am broadcast -a android.intent.action.AIRPLANE_MODE"
	if _, err := d.device.Shell(broadcastCmd); err != nil {
		logger.Warn("airplane mode broadcast failed (expected on Android 7+ without root): %v", err)
	}

	return successResult(fmt.Sprintf("Airplane mode %s", status), nil)
}

func (d *Driver) setAirplaneMode(step *flow.SetAirplaneModeStep) *core.CommandResult {
	return d.applyAirplaneMode(step.Enabled)
}

func (d *Driver) toggleAirplaneMode(_ *flow.ToggleAirplaneModeStep) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "toggleAirplaneMode requires device access")
	}

	output, err := d.device.Shell("settings get global airplane_mode_on")
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to get airplane mode: %v", err))
	}

	enable := strings.TrimSpace(output) != "1"
	return d.applyAirplaneMode(enable)
}

// ============================================================================
// Helpers
// ============================================================================

func mapDirection(dir string) string {
	switch dir {
	case "up":
		return uiautomator2.DirectionUp
	case "down":
		return uiautomator2.DirectionDown
	case "left":
		return uiautomator2.DirectionLeft
	case "right":
		return uiautomator2.DirectionRight
	default:
		return uiautomator2.DirectionDown
	}
}

func mapKeyCode(key string) int {
	switch strings.ToLower(key) {
	case "enter":
		return uiautomator2.KeyCodeEnter
	case "back":
		return uiautomator2.KeyCodeBack
	case "home":
		return uiautomator2.KeyCodeHome
	case "menu":
		return uiautomator2.KeyCodeMenu
	case "delete", "backspace":
		return uiautomator2.KeyCodeDelete
	case "tab":
		return uiautomator2.KeyCodeTab
	case "space":
		return uiautomator2.KeyCodeSpace
	case "volume_up":
		return uiautomator2.KeyCodeVolumeUp
	case "volume_down":
		return uiautomator2.KeyCodeVolumeDown
	case "power":
		return uiautomator2.KeyCodePower
	case "camera":
		return uiautomator2.KeyCodeCamera
	case "search":
		return uiautomator2.KeyCodeSearch
	case "dpad_up":
		return uiautomator2.KeyCodeDpadUp
	case "dpad_down":
		return uiautomator2.KeyCodeDpadDown
	case "dpad_left":
		return uiautomator2.KeyCodeDpadLeft
	case "dpad_right":
		return uiautomator2.KeyCodeDpadRight
	case "dpad_center":
		return uiautomator2.KeyCodeDpadCenter
	default:
		return 0
	}
}

// evalWebViewScript executes JavaScript in the mobile WebView via CDP.
func (d *Driver) evalWebViewScript(step *flow.EvalWebViewScriptStep) *core.CommandResult {
	if step.Script == "" {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("evalWebViewScript: script is empty"), Message: "Script is empty"}
	}

	page := d.webView.rodPage()
	if page == nil {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("evalWebViewScript: no WebView CDP connection"), Message: "No WebView CDP connection — is the WebView visible?"}
	}

	js := fmt.Sprintf("async () => { %s }", step.Script)
	obj, err := page.Timeout(10 * time.Second).Eval(js)
	if err != nil {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("evalWebViewScript: %w", err), Message: fmt.Sprintf("JS execution failed: %v", err)}
	}

	val := ""
	if obj != nil && obj.Value.Val() != nil {
		val = obj.Value.Str()
	}

	result := &core.CommandResult{Success: true, Message: "evalWebViewScript completed"}
	result.Data = val
	return result
}

// runWebViewScript loads a JS file and executes it in the mobile WebView via CDP.
func (d *Driver) runWebViewScript(step *flow.RunWebViewScriptStep) *core.CommandResult {
	if step.File == "" {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("runWebViewScript: file is required"), Message: "File is required"}
	}

	data, err := os.ReadFile(step.File) //#nosec G304 -- user-provided script file
	if err != nil {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("runWebViewScript: %w", err), Message: fmt.Sprintf("Failed to read file: %v", err)}
	}

	page := d.webView.rodPage()
	if page == nil {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("runWebViewScript: no WebView CDP connection"), Message: "No WebView CDP connection — is the WebView visible?"}
	}

	var envSetup string
	if len(step.Env) > 0 {
		envJSON, _ := json.Marshal(step.Env)
		envSetup = fmt.Sprintf("window.__env = %s;\n", envJSON)
	}

	js := fmt.Sprintf("async () => { %s%s }", envSetup, string(data))
	obj, err := page.Timeout(10 * time.Second).Eval(js)
	if err != nil {
		return &core.CommandResult{Success: false, Error: fmt.Errorf("runWebViewScript: %w", err), Message: fmt.Sprintf("JS execution failed: %v", err)}
	}

	val := ""
	if obj != nil && obj.Value.Val() != nil {
		val = obj.Value.Str()
	}

	result := &core.CommandResult{Success: true, Message: "runWebViewScript completed"}
	result.Data = val
	return result
}

// ============================================================================
// Dark mode (Maestro #2507)
// ============================================================================

func (d *Driver) setDarkMode(step *flow.SetDarkModeStep) *core.CommandResult {
	return d.applyDarkMode(step.Enabled)
}

func (d *Driver) toggleDarkMode(_ *flow.ToggleDarkModeStep) *core.CommandResult {
	current, err := d.currentDarkMode()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to read dark mode: %v", err))
	}
	return d.applyDarkMode(!current)
}

func (d *Driver) assertDarkMode(_ *flow.AssertDarkModeStep) *core.CommandResult {
	return d.assertDarkModeIs(true)
}

func (d *Driver) assertLightMode(_ *flow.AssertLightModeStep) *core.CommandResult {
	return d.assertDarkModeIs(false)
}

func (d *Driver) assertDarkModeIs(want bool) *core.CommandResult {
	got, err := d.currentDarkMode()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to read dark mode: %v", err))
	}
	if got != want {
		assertErr := core.DarkModeAssertionError(want, got)
		return errorResult(assertErr, assertErr.Error())
	}
	return successResult(fmt.Sprintf("Device is in %s mode", core.DarkModeStateName(want)), nil)
}

// currentDarkMode reports whether the system UI is currently dark.
func (d *Driver) currentDarkMode() (bool, error) {
	if d.device == nil {
		return false, fmt.Errorf("device not configured")
	}
	output, err := d.device.Shell(core.AndroidDarkModeQuery)
	if err != nil {
		return false, err
	}
	return core.ParseAndroidNightMode(output)
}

func (d *Driver) applyDarkMode(enabled bool) *core.CommandResult {
	if d.device == nil {
		return errorResult(fmt.Errorf("device not configured"), "setDarkMode requires device access")
	}
	if _, err := d.device.Shell(core.AndroidDarkModeCommand(enabled)); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set dark mode: %v", err))
	}
	return successResult(fmt.Sprintf("Set %s mode", core.DarkModeStateName(enabled)), nil)
}

// documentsUIPackages are the system file picker's package names: AOSP's and
// the Google-signed build that ships on Pixels.
var documentsUIPackages = []string{"com.android.documentsui", "com.google.android.documentsui"}

// fileNameLike matches a selector that ends in a short extension, the shape
// of a row in the file picker ("contract.pdf", "config.yaml").
var fileNameLike = regexp.MustCompile(`\.[A-Za-z0-9]{0,4}[A-Za-z][A-Za-z0-9]{0,4}$`)

func looksLikeFileName(text string) bool {
	return text != "" && !strings.ContainsAny(text, " /") && fileNameLike.MatchString(text)
}

// isDocumentsUIForeground reports whether the system file picker owns the
// resumed activity. One dumpsys call, ~120ms; callers gate it.
func (d *Driver) isDocumentsUIForeground() bool {
	if d.device == nil {
		return false
	}
	out, err := d.device.Shell("dumpsys activity activities | grep topResumedActivity")
	if err != nil || out == "" {
		return false
	}
	for _, pkg := range documentsUIPackages {
		if strings.Contains(out, pkg) {
			return true
		}
	}
	return false
}

// tapViaInputTap finds the element through the agent without clicking it and
// taps its centre with `input tap`, the path the file picker accepts.
func (d *Driver) tapViaInputTap(ctx context.Context, step *flow.TapOnStep, strategies []LocatorStrategy) *core.CommandResult {
	var lastErr error
	for {
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return errorResult(fmt.Errorf("%s: %w", ctx.Err(), lastErr), fmt.Sprintf("Element not found: %v", lastErr))
			}
			return errorResult(ctx.Err(), fmt.Sprintf("Element not found: %v", ctx.Err()))
		default:
		}
		for _, s := range strategies {
			elem, err := d.client.FindElement(s.Strategy, s.Value)
			if err != nil || elem == nil {
				lastErr = err
				continue
			}
			rect, err := elem.Rect()
			if err != nil || rect.Width <= 0 || rect.Height <= 0 {
				lastErr = fmt.Errorf("element rect unavailable")
				continue
			}
			cx, cy := rect.X+rect.Width/2, rect.Y+rect.Height/2
			d.recordTap(step.Selector)
			if _, err := d.device.Shell(fmt.Sprintf("input tap %d %d", cx, cy)); err != nil {
				return errorResult(err, fmt.Sprintf("input tap failed: %v", err))
			}
			info := &core.ElementInfo{Visible: true, Enabled: true,
				Bounds: core.Bounds{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}}
			if t, err := elem.Text(); err == nil {
				info.Text = t
			}
			return successResult(fmt.Sprintf("Tapped %s via input tap (system file picker)", step.Selector.Describe()), info)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
