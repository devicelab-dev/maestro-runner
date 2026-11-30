package cdp

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"
)

// tapOn taps on an element. Rod's Click() handles scroll+stable+interactable+enabled.
func (d *Driver) tapOn(step *flow.TapOnStep) *core.CommandResult {
	elem, info, err := d.findElement(step.Selector, isOptional(step.Selector.Optional), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to find element %s", step.Selector.DescribeQuoted()))
	}

	// Actionability gate: brief poll until visible + enabled + pointer-events.
	// findElement already required Visible per the iframe-clipping-aware
	// check; this catches the additional "disabled / aria-disabled /
	// pointer-events:none" cases that visibility doesn't cover, and gives a
	// short window for state to settle if the page just enabled the control.
	if err := d.waitForActionable(elem, defaultActionableTimeoutMs); err != nil {
		return errorResult(err, fmt.Sprintf("Element not actionable: %s — %v", step.Selector.DescribeQuoted(), err))
	}

	// Handle <option> elements: select the option via its parent <select> instead of clicking
	tag, _ := elem.Eval(`() => this.tagName.toLowerCase()`)
	if tag != nil && tag.Value.Str() == "option" {
		_, err := elem.Eval(`() => {
			this.selected = true;
			var select = this.closest('select');
			if (select) {
				select.value = this.value;
				select.dispatchEvent(new Event('change', {bubbles: true}));
			}
		}`)
		if err != nil {
			return errorResult(err, "Failed to select option")
		}
		return successResult(fmt.Sprintf("Selected option %s", step.Selector.DescribeQuoted()), info)
	}

	// Iframe / shadow-root branch: when the element lives inside an iframe,
	// Rod's Click() uses iframe-LOCAL coordinates while CDP Input.dispatchMouseEvent
	// operates in TOP-FRAME viewport coordinates — clicks land at the wrong place
	// and report success silently. Route these through the coord-translated
	// dispatch path which also runs Playwright-style hit-target verification.
	// Top-frame elements (including those inside top-frame shadow roots) keep
	// the existing path — getBoundingClientRect() is already in top-frame
	// coords for them, so Rod's Click() is correct. (Issues #71/#72 acting layer.)
	inIframe, _ := elem.Eval(`() => window.__maestro._isInIframe(this)`)
	if inIframe != nil && inIframe.Value.Bool() {
		return d.tapOnCrossRoot(elem, info, step)
	}

	if err := elem.Click(proto.InputMouseButtonLeft, 1); err != nil {
		// Fallback: use JS click (handles elements that can't receive CDP input events)
		if _, jsErr := elem.Eval(`() => this.click()`); jsErr != nil {
			return errorResult(err, "Failed to tap on element")
		}
	}

	return successResult(fmt.Sprintf("Tapped on %s", step.Selector.DescribeQuoted()), info)
}

// tapOnCrossRoot dispatches a tap against an element nested inside an iframe
// (or iframe + open shadow root). See dispatchCrossRoot for the full pattern.
// (Issues #71/#72 acting layer.)
func (d *Driver) tapOnCrossRoot(elem *rod.Element, info *core.ElementInfo, step *flow.TapOnStep) *core.CommandResult {
	desc := step.Selector.DescribeQuoted()
	return d.dispatchCrossRoot(elem, info, desc, "Tapped", func(x, y float64) error {
		m := d.page.Mouse
		if err := m.MoveTo(proto.NewPoint(x, y)); err != nil {
			return err
		}
		return m.Click(proto.InputMouseButtonLeft, 1)
	})
}

// dispatchCrossRoot is the shared coord-translated + hit-target-verified
// dispatch path used by every gesture command whose target lives inside an
// iframe (or iframe + open shadow root).
//
// Pattern:
//  1. Compute top-frame viewport coords for the element via
//     window.__maestro.topFrameClickPoint(elem). Walks up the frame chain
//     adding each iframe's box.left/top + content-area inset. Throws on
//     transformed-iframe ancestors (Playwright bails on transforms rather
//     than computing through DOMMatrix; we follow that decision).
//  2. Pre-flight expectHitTarget + install trusted-event interceptor via
//     window.__maestro.setupHitTargetInterceptor(elem, {x, y}). Pre-flight
//     runs elementsFromPoint per shadow root and walks slot/host chain to
//     verify the click point would land on the target — if occluded, we
//     get back {error: hitTargetDescription} and bail before dispatch.
//  3. Run the caller-supplied `dispatch(x, y)` closure. This is the only
//     thing that differs across gestures (single click vs. double click vs.
//     down/up vs. swipe motion).
//  4. Poll the captured verify outcome via
//     window.__maestro.pollHitTargetResult(token).
//
// Ports microsoft/playwright `_checkFrameIsHitTarget` (server/dom.ts) and
// `setupHitTargetInterceptor` (injected/injectedScript.ts) into a shared
// dispatcher. (Issues #71/#72 acting layer; PR #73 introduced the original
// tapOn-only version, generalised here for doubleTapOn / longPressOn /
// tapOnPoint / swipe / scrollUntilVisible coverage.)
//
// `verbed` is the past-tense action word for the success message ("Tapped",
// "Double tapped", "Long pressed", etc.).
func (d *Driver) dispatchCrossRoot(elem *rod.Element, info *core.ElementInfo, desc, verbed string, dispatch func(x, y float64) error) *core.CommandResult {
	// Step 1: top-frame click point.
	ptRes, err := elem.Eval(`() => {
		var p = window.__maestro.topFrameClickPoint(this);
		return [p.x, p.y];
	}`)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Cross-root setup failed for %s: %v", desc, err))
	}
	arr := ptRes.Value.Arr()
	if len(arr) != 2 {
		return errorResult(
			fmt.Errorf("topFrameClickPoint returned %d values", len(arr)),
			fmt.Sprintf("Failed to compute cross-root click point for %s", desc))
	}
	x := arr[0].Num()
	y := arr[1].Num()

	// Step 2: pre-flight + install interceptor.
	setupRes, err := elem.Eval(
		`(x, y) => window.__maestro.setupHitTargetInterceptor(this, {x: x, y: y})`,
		x, y)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set up hit-target interceptor for %s", desc))
	}
	if setupRes.Value.Has("error") {
		errMsg := setupRes.Value.Get("error").Str()
		return errorResult(
			fmt.Errorf("hit-target pre-flight: %s blocks %s", errMsg, desc),
			fmt.Sprintf("Click on %s blocked by overlay (%s)", desc, errMsg))
	}
	if !setupRes.Value.Has("token") {
		return errorResult(
			fmt.Errorf("interceptor returned no token"),
			fmt.Sprintf("Failed to set up hit-target interceptor for %s", desc))
	}
	token := setupRes.Value.Get("token").Int()
	defer func() {
		_, _ = d.page.Eval(`(t) => window.__maestro.disposeHitTargetInterceptor(t)`, token)
	}()

	// Step 3: caller-supplied dispatch (the only per-gesture-type variation).
	if err := dispatch(x, y); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to dispatch input for %s", desc))
	}

	// Step 4: poll for verify result. Chromium delivers trusted events
	// synchronously during Mouse.Click, so the first poll is usually
	// decisive. Brief retry window absorbs scheduler jitter on slower
	// machines / CI.
	//
	// pollHitTargetResult always returns an object with a `status` field:
	//   { status: 'done' }
	//   { status: 'pending', inFlutter: bool }
	//   { status: 'failed', hitTargetDescription: string }
	inFlutter := false
	for i := 0; i < 5; i++ {
		pollRes, pollErr := d.page.Eval(`(t) => window.__maestro.pollHitTargetResult(t)`, token)
		if pollErr != nil {
			return errorResult(pollErr, fmt.Sprintf("Failed to poll hit-target result for %s", desc))
		}
		v := pollRes.Value
		switch v.Get("status").Str() {
		case "pending":
			if v.Get("inFlutter").Bool() {
				inFlutter = true
			}
			time.Sleep(20 * time.Millisecond)
			continue
		case "done":
			return successResult(fmt.Sprintf("%s on %s", verbed, desc), info)
		case "failed":
			hd := v.Get("hitTargetDescription").Str()
			return errorResult(
				fmt.Errorf("input did not reach %s — landed on %s", desc, hd),
				fmt.Sprintf("Input on %s did not reach the target (landed on %s)", desc, hd))
		}
	}
	// Flutter Web concession (post-click): the trusted event verifier never
	// captured a pointerdown/mousedown on the target frame's window. For
	// Flutter targets this is the expected steady state — Flutter's pointer
	// router sits at the document/flutter-view capture layer and routes the
	// trusted event to its own internal hit testing for semantics dispatch;
	// it generally does not bubble back out as a window-level
	// pointerdown/mousedown that a third-party listener can observe. Pre-
	// flight expectHitTarget already validated the static hit point and
	// applied the same Flutter concession (jshelper.js:expectHitTarget). So
	// when we got past pre-flight and the target lives in Flutter, accept
	// the dispatch — Chromium delivered a trusted click at the target's
	// coordinates and Flutter handled it. Living in dispatchCrossRoot means
	// doubleTapOn / longPressOn / scrollUntilVisible inherit the concession
	// for free, since they share this dispatch path.
	if inFlutter {
		return successResult(fmt.Sprintf("%s on %s", verbed, desc), info)
	}
	return errorResult(
		fmt.Errorf("hit-target verify did not capture trusted event within timeout"),
		fmt.Sprintf("Input on %s dispatched but verification timed out", desc))
}

// doubleTapOn double-clicks an element.
func (d *Driver) doubleTapOn(step *flow.DoubleTapOnStep) *core.CommandResult {
	elem, info, err := d.findElement(step.Selector, isOptional(step.Selector.Optional), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to find element %s", step.Selector.DescribeQuoted()))
	}

	if err := d.waitForActionable(elem, defaultActionableTimeoutMs); err != nil {
		return errorResult(err, fmt.Sprintf("Element not actionable: %s", step.Selector.DescribeQuoted()))
	}

	// Iframe / shadow-root branch — same coord-translation issue as tapOn.
	// Top-frame elements keep the existing Rod path (correct for them).
	inIframe, _ := elem.Eval(`() => window.__maestro._isInIframe(this)`)
	if inIframe != nil && inIframe.Value.Bool() {
		return d.dispatchCrossRoot(elem, info, step.Selector.DescribeQuoted(), "Double tapped",
			func(x, y float64) error {
				m := d.page.Mouse
				if err := m.MoveTo(proto.NewPoint(x, y)); err != nil {
					return err
				}
				return m.Click(proto.InputMouseButtonLeft, 2)
			})
	}

	// An explicit `point:` has to go through coordinates — the element-scoped
	// click always lands on the centre.
	if step.Selector.Point != "" {
		x, y, perr := core.PointInBounds(step.Selector.Point, info.Bounds)
		if perr != nil {
			return errorResult(perr, fmt.Sprintf("Invalid point coordinates: %v", perr))
		}
		m := d.page.Mouse
		if err := m.MoveTo(proto.NewPoint(float64(x), float64(y))); err != nil {
			return errorResult(err, "Failed to move to point for double tap")
		}
		if err := m.Click(proto.InputMouseButtonLeft, 2); err != nil {
			return errorResult(err, "Failed to double tap at point")
		}
		return successResult(fmt.Sprintf("Double tapped %s", step.Selector.DescribeQuoted()), info)
	}

	if err := elem.Click(proto.InputMouseButtonLeft, 2); err != nil {
		return errorResult(err, "Failed to double tap on element")
	}

	return successResult(fmt.Sprintf("Double tapped on %s", step.Selector.DescribeQuoted()), info)
}

// longPressDuration returns the press duration for a long press, defaulting to
// 3 s (Maestro's web clickAndHold) when the flow does not say. The step has
// always carried `duration:`; the mouse paths used to hardcode the default and
// drop it.
func longPressDuration(step *flow.LongPressOnStep) time.Duration {
	return time.Duration(core.LongPressMs(step.DurationMs)) * time.Millisecond
}

// longPressOn performs a long press (mouse down, hold, mouse up).
func (d *Driver) longPressOn(step *flow.LongPressOnStep) *core.CommandResult {
	elem, info, err := d.findElement(step.Selector, isOptional(step.Selector.Optional), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to find element %s", step.Selector.DescribeQuoted()))
	}

	if err := d.waitForActionable(elem, defaultActionableTimeoutMs); err != nil {
		return errorResult(err, fmt.Sprintf("Element not actionable: %s", step.Selector.DescribeQuoted()))
	}

	// Iframe / shadow-root branch — coord translation + hit-target verify.
	// WaitInteractable below uses iframe-local coords for cross-root targets,
	// so we route those through dispatchCrossRoot (same root-cause as tapOn).
	inIframe, _ := elem.Eval(`() => window.__maestro._isInIframe(this)`)
	if inIframe != nil && inIframe.Value.Bool() {
		return d.dispatchCrossRoot(elem, info, step.Selector.DescribeQuoted(), "Long pressed",
			func(x, y float64) error {
				m := d.page.Mouse
				if err := m.MoveTo(proto.NewPoint(x, y)); err != nil {
					return err
				}
				if err := m.Down(proto.InputMouseButtonLeft, 1); err != nil {
					return err
				}
				time.Sleep(longPressDuration(step))
				return m.Up(proto.InputMouseButtonLeft, 1)
			})
	}

	// An explicit `point:` has to go through coordinates — WaitInteractable
	// below returns the element's own interaction point, always the centre.
	if step.Selector.Point != "" {
		x, y, perr := core.PointInBounds(step.Selector.Point, info.Bounds)
		if perr != nil {
			return errorResult(perr, fmt.Sprintf("Invalid point coordinates: %v", perr))
		}
		m := d.page.Mouse
		if err := m.MoveTo(proto.NewPoint(float64(x), float64(y))); err != nil {
			return errorResult(err, "Failed to move to point for long press")
		}
		if err := m.Down(proto.InputMouseButtonLeft, 1); err != nil {
			return errorResult(err, "Failed to press at point")
		}
		time.Sleep(longPressDuration(step))
		if err := m.Up(proto.InputMouseButtonLeft, 1); err != nil {
			return errorResult(err, "Failed to release at point")
		}
		return successResult(fmt.Sprintf("Long pressed %s", step.Selector.DescribeQuoted()), info)
	}

	// Scroll into view and wait for interactable
	pt, err := elem.WaitInteractable()
	if err != nil {
		return errorResult(err, "Element not interactable for long press")
	}

	mouse := d.page.Mouse
	if err := mouse.MoveTo(*pt); err != nil {
		return errorResult(err, "Failed to move mouse")
	}
	if err := mouse.Down(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to mouse down")
	}
	time.Sleep(longPressDuration(step))
	if err := mouse.Up(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to mouse up")
	}

	return successResult(fmt.Sprintf("Long pressed on %s", step.Selector.DescribeQuoted()), info)
}

// tapOnPoint taps at specific coordinates.
func (d *Driver) tapOnPoint(step *flow.TapOnPointStep) *core.CommandResult {
	x, y := step.X, step.Y

	// Handle percentage-based point
	if step.Point != "" {
		px, py, err := parsePercentageCoords(step.Point)
		if err != nil {
			return errorResult(err, "Failed to parse point coordinates")
		}
		x = int(px * float64(d.viewportW))
		y = int(py * float64(d.viewportH))
	}

	mouse := d.page.Mouse
	pt := proto.NewPoint(float64(x), float64(y))
	if err := mouse.MoveTo(pt); err != nil {
		return errorResult(err, "Failed to move mouse")
	}
	if err := mouse.Click(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to click at point")
	}

	return successResult(fmt.Sprintf("Tapped at (%d, %d)", x, y), nil)
}

// assertVisible asserts that an element is visible.
// Uses the JS helper's visibility check for plain selectors (RAF-based polling
// in the browser, faster than CDP round-trips). Falls back to the Go-side
// finder for selectors the JS fast path can't handle correctly:
//   - state filters (Enabled / Checked / Focused / Selected) — the Go finder
//     applies these via matchesStateFilters; the JS waitForVisible path does not.
//   - Nth > 0 — the Go finder respects index/out-of-range; the JS path just
//     checks "any visible".
//   - Role selectors — implicit ARIA roles (e.g. <a> as "link") need the CDP
//     accessibility tree, which only the Go path uses.
func (d *Driver) assertVisible(step *flow.AssertVisibleStep) *core.CommandResult {
	timeoutMs := step.TimeoutMs
	if timeoutMs == 0 {
		timeoutMs = 5000
	}
	desc := step.Selector.DescribeQuoted()

	// Track unsupported-field warnings even when we take the JS fast path
	// (findElement records them but the fast path bypasses findElement).
	d.recordUnsupportedFields(&step.Selector)

	if n, has, cntErr := step.ExpectedCount(); cntErr != nil {
		return errorResult(cntErr, cntErr.Error())
	} else if has {
		return d.assertVisibleCount(step.Selector, n, timeoutMs)
	}

	selectorType, selectorValue := jsSelectorTypeValue(step.Selector)
	if selectorType != "" && !needsGoFinder(step.Selector) {
		// Use RAF-based JS polling: consistent with waitUntil visibility checks
		result, err := d.page.Timeout(time.Duration(timeoutMs+1000) * time.Millisecond).Evaluate(
			rod.Eval(`(type, value, timeout) => window.__maestro.waitForVisible(type, value, timeout)`,
				selectorType, selectorValue, timeoutMs).ByPromise(),
		)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Element %s is not visible", desc))
		}
		if result.Value.Bool() {
			return successResult(fmt.Sprintf("Element %s is visible", desc), nil)
		}
		return errorResult(
			fmt.Errorf("element is not visible"),
			fmt.Sprintf("Element %s is not visible", desc),
		)
	}

	// Fallback: Rod-based element find with visibility check
	_, info, err := d.findElement(step.Selector, isOptional(step.Selector.Optional), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Element %s is not visible", desc))
	}
	if !info.Visible {
		return errorResult(
			fmt.Errorf("element exists but is not visible"),
			fmt.Sprintf("Element %s exists but is not visible", desc),
		)
	}
	return successResult(fmt.Sprintf("Element %s is visible", desc), info)
}

// assertVisibleCount asserts that exactly expected elements matching the
// selector are visible. Counting rides the JS helper's cross-root enumeration
// (the same matching waitForVisible uses), polling via requestAnimationFrame
// until the count is met or the timeout expires.
//
// Selector features only the Go-side finder implements — state filters, and
// ARIA roles resolved through the accessibility tree — have no all-matches
// enumeration to count with, so they are rejected rather than miscounted.
func (d *Driver) assertVisibleCount(sel flow.Selector, expected, timeoutMs int) *core.CommandResult {
	desc := sel.DescribeQuoted()

	if sel.Enabled != nil || sel.Checked != nil || sel.Focused != nil || sel.Selected != nil {
		err := fmt.Errorf("assertVisible count with state filters (enabled/checked/focused/selected) is not supported on web")
		return errorResult(err, err.Error())
	}
	if sel.Role != "" {
		err := fmt.Errorf("assertVisible count with role selectors is not supported on web — roles resolve through the accessibility tree, which cannot enumerate all matches")
		return errorResult(err, err.Error())
	}

	selectorType, selectorValue := jsSelectorTypeValue(sel)
	if selectorValue == "" {
		err := fmt.Errorf("no selector specified")
		return errorResult(err, err.Error())
	}

	result, err := d.page.Timeout(time.Duration(timeoutMs+1000) * time.Millisecond).Evaluate(
		rod.Eval(`(type, value, expected, timeout) => window.__maestro.waitForVisibleCount(type, value, expected, timeout)`,
			selectorType, selectorValue, expected, timeoutMs).ByPromise(),
	)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Expected %d visible matches of %s", expected, desc))
	}
	observed := int(result.Value.Int())
	if observed != expected {
		return errorResult(
			fmt.Errorf("expected %d visible matches, found %d", expected, observed),
			fmt.Sprintf("Expected %d visible matches of %s, found %d", expected, desc, observed),
		)
	}
	return successResult(fmt.Sprintf("Element %s is visible exactly %d time(s)", desc, expected), nil)
}

// needsGoFinder reports whether a selector has features the JS fast-path
// (waitForVisible) does not implement, so the caller must route through the
// Go-side findElement instead. Keep this in sync with the Go finder's
// capabilities.
func needsGoFinder(sel flow.Selector) bool {
	if sel.Enabled != nil || sel.Checked != nil || sel.Focused != nil || sel.Selected != nil {
		return true
	}
	if sel.EffectiveNth() > 0 {
		return true
	}
	if sel.Role != "" {
		return true
	}
	return false
}

// recordUnsupportedFields registers any web-unsupported selector fields in
// d.warnedFields so consumers (and tests) can detect them, and logs each new
// field once. Callers that bypass findElement still need to call this.
func (d *Driver) recordUnsupportedFields(sel *flow.Selector) {
	unsupported := flow.CheckUnsupportedFields(sel, "web")
	for _, field := range unsupported {
		if !d.warnedFields[field] {
			d.warnedFields[field] = true
			log.Printf("[browser] warning: %q is not supported on web — will be ignored", field)
		}
	}
}

// assertNotVisible asserts that an element is NOT visible.
// Uses RAF-based polling in the browser for fast resolution (~16ms) instead of
// CDP round-trips with 200ms polling.
func (d *Driver) assertNotVisible(step *flow.AssertNotVisibleStep) *core.CommandResult {
	timeoutMs := step.TimeoutMs
	if timeoutMs == 0 {
		timeoutMs = 5000
	}

	selectorType, selectorValue := jsSelectorTypeValue(step.Selector)
	desc := step.Selector.DescribeQuoted()

	// Use the JS RAF-based polling: runs inside the browser, no CDP round-trips.
	// Resolves within ~16ms of element disappearing.
	// ByPromise() tells Rod to await the JS Promise before returning.
	result, err := d.page.Timeout(time.Duration(timeoutMs+1000) * time.Millisecond).Evaluate(
		rod.Eval(`(type, value, timeout) => window.__maestro.waitForNotVisible(type, value, timeout)`,
			selectorType, selectorValue, timeoutMs).ByPromise(),
	)
	if err != nil {
		// JS evaluation failed (e.g. page navigated) — element is gone
		return successResult(fmt.Sprintf("Element %s is not visible", desc), nil)
	}

	if result.Value.Bool() {
		return successResult(fmt.Sprintf("Element %s is not visible", desc), nil)
	}

	return errorResult(
		fmt.Errorf("element is still visible after %dms", timeoutMs),
		fmt.Sprintf("Element %s is still visible", desc),
	)
}

// jsSelectorTypeValue extracts the selector type and value for use with the
// browser-side __maestro JS helper functions.
func jsSelectorTypeValue(sel flow.Selector) (string, string) {
	switch {
	case sel.CSS != "":
		return "css", sel.CSS
	case sel.TestID != "":
		return "testId", sel.TestID
	case sel.Name != "":
		return "name", sel.Name
	case sel.Placeholder != "":
		return "placeholder", sel.Placeholder
	case sel.Href != "":
		return "href", sel.Href
	case sel.Alt != "":
		return "alt", sel.Alt
	case sel.Title != "":
		return "title", sel.Title
	case sel.Role != "":
		return "role", sel.Role
	case sel.ID != "":
		return "id", sel.ID
	case sel.TextRegex != "":
		return "textRegex", sel.TextRegex
	case sel.TextContains != "":
		return "textContains", sel.TextContains
	case sel.Text != "":
		if looksLikeRegex(sel.Text) {
			return "textRegex", sel.Text
		}
		return "text", sel.Text
	default:
		return "text", ""
	}
}

// inputText types text into an element. Rod's Input() handles focus+waitEnabled+waitWritable+events.
func (d *Driver) inputText(step *flow.InputTextStep) *core.CommandResult {
	if !step.Selector.IsEmpty() {
		elem, _, err := d.findElement(step.Selector, isOptional(step.Selector.Optional), step.TimeoutMs)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Failed to find element %s", step.Selector.DescribeQuoted()))
		}
		if err := d.waitForActionable(elem, defaultActionableTimeoutMs); err != nil {
			return errorResult(err, fmt.Sprintf("Element not actionable: %s", step.Selector.DescribeQuoted()))
		}
		if err := elem.Input(step.Text); err != nil {
			return errorResult(err, "Failed to input text")
		}
	} else {
		// Type into the currently focused element via keyboard
		if err := d.page.Keyboard.Type([]input.Key(convertToKeys(step.Text))...); err != nil {
			// Fallback: use InsertText for non-typeable characters
			if err := d.page.InsertText(step.Text); err != nil {
				return errorResult(err, "Failed to input text")
			}
		}
	}

	return successResult(fmt.Sprintf("Entered text: %s", step.Text), nil)
}

// eraseText erases characters. Sends Ctrl+A then Backspace, or N backspaces.
func (d *Driver) eraseText(step *flow.EraseTextStep) *core.CommandResult {
	chars := step.Characters
	if chars == 0 {
		chars = 50
	}

	kb := d.page.Keyboard
	for i := 0; i < chars; i++ {
		if err := kb.Type(input.Backspace); err != nil {
			return errorResult(err, "Failed to erase text")
		}
	}

	return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
}

// hideKeyboard is a no-op on web (no virtual keyboard).
func (d *Driver) hideKeyboard(step *flow.HideKeyboardStep) *core.CommandResult {
	return successResult("hideKeyboard is a no-op on web platform", nil)
}

// inputRandom generates and inputs random text.
func (d *Driver) inputRandom(step *flow.InputRandomStep) *core.CommandResult {
	length := step.Length
	if length == 0 {
		length = 10
	}

	var text string
	switch strings.ToUpper(step.DataType) {
	case "EMAIL":
		text = randomEmail()
	case "NUMBER":
		text = randomNumber(length)
	case "PERSON_NAME":
		text = randomPersonName()
	default: // TEXT
		text = randomString(length)
	}

	if err := d.page.InsertText(text); err != nil {
		return errorResult(err, "Failed to input random text")
	}

	result := successResult(fmt.Sprintf("Entered random text: %s", text), nil)
	result.Data = text
	return result
}

// viewportCenter returns the center point of the viewport.
func (d *Driver) viewportCenter() proto.Point {
	return proto.NewPoint(float64(d.viewportW)/2, float64(d.viewportH)/2)
}

// scroll scrolls the page in the given direction.
func (d *Driver) scroll(step *flow.ScrollStep) *core.CommandResult {
	dir := strings.ToLower(step.Direction)
	if dir == "" {
		dir = "down"
	}

	var dx, dy float64
	switch dir {
	case "down":
		dy = 300
	case "up":
		dy = -300
	case "left":
		dx = -300
	case "right":
		dx = 300
	}

	mouse := d.page.Mouse
	if err := mouse.MoveTo(d.viewportCenter()); err != nil {
		return errorResult(err, "Failed to move mouse for scroll")
	}
	if err := mouse.Scroll(dx, dy, 0); err != nil {
		return errorResult(err, "Failed to scroll")
	}

	return successResult(fmt.Sprintf("Scrolled %s", dir), nil)
}

// scrollUntilVisible scrolls until an element is visible.
//
// Top-frame elements use the existing direction-based wheel scroll (so flows
// that depend on `direction: down` still steer the viewport). Elements
// nested inside a same-origin iframe (or iframe + open shadow root) call
// the native Element.scrollIntoView() inside the element's own document
// context — top-frame mouse-wheel scrolls don't reach iframe content, and
// translating wheel coords into the iframe is fragile. scrollIntoView is
// the right primitive: it scrolls every ancestor scroll container in every
// frame up the chain. Issues #71/#72 acting layer.
func (d *Driver) scrollUntilVisible(step *flow.ScrollUntilVisibleStep) *core.CommandResult {
	// `from:` confines the scroll to a container. Only the UIAutomator2 driver
	// implements it so far; refusing here is better than silently scrolling the
	// whole page and leaving the flow author to wonder why.
	if !step.From.IsEmpty() {
		return errorResult(fmt.Errorf("unsupported option"), "scrollUntilVisible `from:` is not supported on this driver yet — it currently works on the uiautomator2 driver")
	}

	dir := strings.ToLower(step.Direction)
	if dir == "" {
		dir = "down"
	}
	maxScrolls := 10

	var dy float64
	switch dir {
	case "down":
		dy = 300
	case "up":
		dy = -300
	}

	center := d.viewportCenter()
	partiallyVisible := false
	for i := 0; i < maxScrolls; i++ {
		elem, info, err := d.findElementOnce(step.Element)
		if err == nil && info != nil && info.Visible {
			// Visible in the DOM is not enough on the top frame: an element
			// below the fold passes every CSS visibility check, so without a
			// viewport test this loop could declare success without scrolling
			// at all. Require the fraction the step asks for (default: fully
			// inside the viewport). Iframe elements keep the old acceptance —
			// their bounds are frame-local and their scroll path is
			// scrollIntoView, which the finder's visibility already reflects.
			inIframe := false
			if elem != nil {
				if v, _ := elem.Eval(`() => window.__maestro._isInIframe(this)`); v != nil {
					inIframe = v.Value.Bool()
				}
			}
			boundsKnown := info.Bounds.Width > 0 && info.Bounds.Height > 0 && d.viewportW > 0 && d.viewportH > 0
			if inIframe || !boundsKnown ||
				core.MeetsVisibility(info.Bounds, d.viewportW, d.viewportH, step.VisibilityPercentage) {
				return successResult(
					fmt.Sprintf("Element visible after %d scrolls", i),
					info,
				)
			}
			partiallyVisible = true
		}

		// Iframe / shadow-root branch: top-frame Mouse.Scroll dispatches a
		// wheel event at the top-frame viewport — inert against iframe
		// content. Use the element's own scrollIntoView() instead.
		if elem != nil {
			inIframe, _ := elem.Eval(`() => window.__maestro._isInIframe(this)`)
			if inIframe != nil && inIframe.Value.Bool() {
				blockArg := "end"
				if dy < 0 {
					blockArg = "start"
				}
				if _, scrollErr := elem.Eval(
					`(b) => this.scrollIntoView({block: b, behavior: 'instant'})`,
					blockArg,
				); scrollErr != nil {
					log.Printf("[browser] scrollUntilVisible: scrollIntoView failed: %v", scrollErr)
				}
				time.Sleep(300 * time.Millisecond)
				continue
			}
		}

		mouse := d.page.Mouse
		if err := mouse.MoveTo(center); err != nil {
			log.Printf("[browser] scrollUntilVisible: MoveTo failed: %v", err)
		}
		if err := mouse.Scroll(0, dy, 0); err != nil {
			return errorResult(err, "Failed to scroll")
		}
		time.Sleep(300 * time.Millisecond)
	}

	if partiallyVisible {
		return errorResult(
			fmt.Errorf("element found but never sufficiently visible after %d scrolls", maxScrolls),
			fmt.Sprintf("Element %s stayed partially outside the viewport after scrolling", step.Element.DescribeQuoted()),
		)
	}
	return errorResult(
		fmt.Errorf("element not visible after %d scrolls", maxScrolls),
		fmt.Sprintf("Element %s not visible after scrolling", step.Element.DescribeQuoted()),
	)
}

// resolveDragEnd turns one end of a dragAndDrop into viewport coordinates:
// a bare point resolves against the viewport, anything else finds the
// element and uses its center.
func (d *Driver) resolveDragEnd(sel flow.Selector, timeoutMs int) (float64, float64, *core.ElementInfo, error) {
	if sel.Point != "" && sel.IsEmpty() {
		x, y, err := core.ParsePointCoords(sel.Point, d.viewportW, d.viewportH)
		return float64(x), float64(y), nil, err
	}
	_, info, err := d.findElement(sel, false, timeoutMs)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("element not found: %s: %w", sel.Describe(), err)
	}
	cx, cy := info.Bounds.Center()
	return float64(cx), float64(cy), info, nil
}

// dragAndDrop long-presses at the source, drags to the target in interpolated
// moves, settles, and releases — the sequence JS drag widgets (sortable
// lists, sliders, canvas editors) track. Native HTML5 draggable is the known
// exception: dragstart/drop fire only for real OS drags and ignore synthetic
// mouse events, so pages built solely on the HTML5 drag-and-drop API won't
// move; that is a Chromium limitation, not a selector problem.
func (d *Driver) dragAndDrop(step *flow.DragAndDropStep) *core.CommandResult {
	fromX, fromY, fromInfo, err := d.resolveDragEnd(step.From, step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("dragAndDrop from: %v", err))
	}
	toX, toY, _, err := d.resolveDragEnd(step.To, step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("dragAndDrop to: %v", err))
	}

	mouse := d.page.Mouse
	if err := mouse.MoveTo(proto.NewPoint(fromX, fromY)); err != nil {
		return errorResult(err, "Failed to move mouse for drag")
	}
	if err := mouse.Down(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to press for drag")
	}
	time.Sleep(time.Duration(step.HoldDuration) * time.Millisecond)

	const dragSteps = 20
	stepDelay := time.Duration(step.Duration) * time.Millisecond / dragSteps
	for i := 1; i <= dragSteps; i++ {
		t := float64(i) / dragSteps
		pt := proto.NewPoint(fromX+(toX-fromX)*t, fromY+(toY-fromY)*t)
		if err := mouse.MoveTo(pt); err != nil {
			return errorResult(err, "Failed to drag")
		}
		if stepDelay > 0 {
			time.Sleep(stepDelay)
		}
	}
	// Settle before release so drop targets register the hover.
	time.Sleep(250 * time.Millisecond)
	if err := mouse.Up(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to release drag")
	}

	return successResult(fmt.Sprintf("Dragged (%.0f, %.0f) → (%.0f, %.0f)", fromX, fromY, toX, toY), fromInfo)
}

// swipe performs a swipe gesture using mouse drag.
func (d *Driver) swipe(step *flow.SwipeStep) *core.CommandResult {
	dir, err := core.NormalizeSwipeDirection(step.Direction)
	if err != nil {
		return errorResult(err, "Invalid swipe direction")
	}

	center := d.viewportCenter()
	startX, startY, endX, endY := viewportSwipeCoords(dir, center.X, center.Y)

	// If a from:/selector element is specified, anchor the drag on the
	// element's box instead of the viewport so drag targets (sliders,
	// sortable lists) receive the gesture (#114 parity with the mobile
	// drivers). Optional selectors fall back to the viewport swipe.
	if step.Selector != nil && !step.Selector.IsEmpty() {
		_, info, err := d.findElement(*step.Selector, step.IsOptional(), step.TimeoutMs)
		if err != nil {
			if !step.IsOptional() {
				return errorResult(err, fmt.Sprintf("Element not found for swipe: %v", err))
			}
		} else if info != nil && info.Bounds.Width > 0 {
			startX, startY, endX, endY = elementSwipeCoords(dir, info.Bounds)
		}
	}

	mouse := d.page.Mouse
	if err := mouse.MoveTo(proto.NewPoint(startX, startY)); err != nil {
		return errorResult(err, "Failed to move mouse for swipe")
	}
	if err := mouse.Down(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to mouse down for swipe")
	}
	// Drag gradually — JS drag handlers (sliders, sortable lists) need
	// intermediate mousemove events to track the pointer, and `duration:`
	// paces them. A single move-to-end jump loses the drag on most
	// libraries.
	const dragSteps = 10
	var stepDelay time.Duration
	if step.Duration > 0 {
		stepDelay = time.Duration(step.Duration) * time.Millisecond / dragSteps
	}
	for i := 1; i <= dragSteps; i++ {
		t := float64(i) / dragSteps
		pt := proto.NewPoint(startX+(endX-startX)*t, startY+(endY-startY)*t)
		if err := mouse.MoveTo(pt); err != nil {
			return errorResult(err, "Failed to drag for swipe")
		}
		if stepDelay > 0 {
			time.Sleep(stepDelay)
		}
	}
	if err := mouse.Up(proto.InputMouseButtonLeft, 1); err != nil {
		return errorResult(err, "Failed to mouse up for swipe")
	}

	return successResult(fmt.Sprintf("Swiped %s", dir), nil)
}

// viewportSwipeCoords returns the full-viewport drag segment for a swipe
// direction: the central 40% band around the viewport center (cy*1.4 →
// cy*0.6 for "up", mirrored for the other directions).
func viewportSwipeCoords(dir string, cx, cy float64) (startX, startY, endX, endY float64) {
	switch dir {
	case "up":
		return cx, cy * 1.4, cx, cy * 0.6
	case "down":
		return cx, cy * 0.6, cx, cy * 1.4
	case "left":
		return cx * 1.4, cy, cx * 0.6, cy
	default: // "right" — dir is pre-validated by NormalizeSwipeDirection
		return cx * 0.6, cy, cx * 1.4, cy
	}
}

// elementSwipeCoords returns a drag segment across an element's box: 90% →
// 10% along the swipe axis, centered on the other axis. Unlike the mobile
// drivers the end point stays inside the element — web drag handlers without
// pointer capture stop tracking when the pointer leaves their hit area.
func elementSwipeCoords(dir string, b core.Bounds) (startX, startY, endX, endY float64) {
	x, y, w, h := float64(b.X), float64(b.Y), float64(b.Width), float64(b.Height)
	switch dir {
	case "up":
		return x + w*0.5, y + h*0.9, x + w*0.5, y + h*0.1
	case "down":
		return x + w*0.5, y + h*0.1, x + w*0.5, y + h*0.9
	case "left":
		return x + w*0.9, y + h*0.5, x + w*0.1, y + h*0.5
	default: // "right" — dir is pre-validated by NormalizeSwipeDirection
		return x + w*0.1, y + h*0.5, x + w*0.9, y + h*0.5
	}
}

// pageLoadTimeout bounds the wait for a page's load event after navigating.
const pageLoadTimeout = 30 * time.Second

// waitForPageReady waits for the page to finish loading and DOM to stabilize.
// Used after navigations to handle SPAs that render content after the load event.
func (d *Driver) waitForPageReady() {
	// The load event never fires on a page with a resource that never
	// finishes; unbounded, that held the step for good.
	_ = d.page.Timeout(pageLoadTimeout).WaitLoad()
	p := d.page.Timeout(5 * time.Second)
	_ = p.WaitDOMStable(300*time.Millisecond, 0)
	if d.network != nil {
		d.network.waitForIdle(5*time.Second, 500*time.Millisecond)
	}
}

// back navigates back in browser history.
func (d *Driver) back(step *flow.BackStep) *core.CommandResult {
	if err := d.page.NavigateBack(); err != nil {
		return errorResult(err, "Failed to navigate back")
	}
	d.waitForPageReady()
	return successResult("Navigated back", nil)
}

// pressKey presses a keyboard key, optionally combined with modifiers via
// "+" syntax (e.g. "Ctrl+S", "Cmd+Shift+P"). The last token is the main key;
// preceding tokens are modifiers held down while the main key is pressed.
func (d *Driver) pressKey(step *flow.PressKeyStep) *core.CommandResult {
	tokens := strings.Split(step.Key, "+")
	for i := range tokens {
		tokens[i] = strings.TrimSpace(tokens[i])
	}

	if len(tokens) > 1 {
		mainName := tokens[len(tokens)-1]
		mainKey := mapKey(mainName)
		if mainKey == 0 && len(mainName) == 1 {
			mainKey = input.Key(strings.ToLower(mainName)[0])
		}
		if mainKey == 0 {
			return errorResult(fmt.Errorf("unknown key: %s", mainName), fmt.Sprintf("Unknown key in combo: %s", mainName))
		}

		var modifiers []input.Key
		for _, mod := range tokens[:len(tokens)-1] {
			m := mapModifier(mod)
			if m == 0 {
				return errorResult(fmt.Errorf("unknown modifier: %s", mod), fmt.Sprintf("Unknown modifier: %s", mod))
			}
			modifiers = append(modifiers, m)
		}

		ka := d.page.KeyActions()
		ka = ka.Press(modifiers...)
		ka = ka.Type(mainKey)
		ka = ka.Release(modifiers...)
		if err := ka.Do(); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to press combo: %s", step.Key))
		}
		return successResult(fmt.Sprintf("Pressed combo: %s", step.Key), nil)
	}

	key := mapKey(step.Key)
	if key == 0 {
		return errorResult(fmt.Errorf("unknown key: %s", step.Key), "Unknown key")
	}

	if err := d.page.Keyboard.Type(key); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to press key: %s", step.Key))
	}

	return successResult(fmt.Sprintf("Pressed key: %s", step.Key), nil)
}

// mapModifier maps a modifier name to its left-side input.Key.
// Accepts "ctrl", "control", "shift", "alt", "option", "meta", "cmd", "command", "win".
func mapModifier(name string) input.Key {
	switch strings.ToLower(name) {
	case "ctrl", "control":
		return input.ControlLeft
	case "shift":
		return input.ShiftLeft
	case "alt", "option":
		return input.AltLeft
	case "meta", "cmd", "command", "win":
		return input.MetaLeft
	}
	return 0
}

// launchApp navigates to the app URL.
func (d *Driver) launchApp(step *flow.LaunchAppStep) *core.CommandResult {
	url := step.AppID
	if url == "" {
		return errorResult(fmt.Errorf("no URL specified"), "No URL specified for launchApp")
	}

	if step.ClearState {
		d.clearAllState()
	}

	if err := d.page.Navigate(url); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to navigate to %s", url))
	}
	d.waitForPageReady()

	return successResult(fmt.Sprintf("Navigated to %s", url), nil)
}

// stopApp navigates to about:blank.
func (d *Driver) stopApp(step *flow.StopAppStep) *core.CommandResult {
	return d.navigateBlank()
}

// killApp navigates to about:blank.
func (d *Driver) killApp(step *flow.KillAppStep) *core.CommandResult {
	return d.navigateBlank()
}

// navigateBlank navigates to about:blank (shared by stopApp/killApp).
func (d *Driver) navigateBlank() *core.CommandResult {
	if err := d.page.Navigate("about:blank"); err != nil {
		return errorResult(err, "Failed to navigate to about:blank")
	}
	return successResult("Navigated to about:blank", nil)
}

// clearState clears cookies, storage, and cache.
func (d *Driver) clearState(step *flow.ClearStateStep) *core.CommandResult {
	d.clearAllState()
	return successResult("Cleared browser state", nil)
}

// clearAllState clears cookies, local/session storage, and cache.
func (d *Driver) clearAllState() {
	if err := d.page.SetCookies(nil); err != nil {
		log.Printf("[browser] clearState: failed to clear cookies: %v", err)
	}

	d.page.MustEval(`() => {
		try { localStorage.clear(); } catch(e) {}
		try { sessionStorage.clear(); } catch(e) {}
	}`)

	if err := (proto.NetworkClearBrowserCache{}).Call(d.page); err != nil {
		log.Printf("[browser] clearState: failed to clear cache: %v", err)
	}
}

// copyTextFrom copies text from an element.
func (d *Driver) copyTextFrom(step *flow.CopyTextFromStep) *core.CommandResult {
	elem, info, err := d.findElement(step.Selector, isOptional(step.Selector.Optional), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to find element %s", step.Selector.DescribeQuoted()))
	}

	text, err := elem.Text()
	if err != nil {
		return errorResult(err, "Failed to get text from element")
	}

	d.clipboard = text

	result := successResult(fmt.Sprintf("Copied text: %s", text), info)
	result.Data = text
	return result
}

// pasteText pastes clipboard text into the focused element.
func (d *Driver) pasteText(step *flow.PasteTextStep) *core.CommandResult {
	if d.clipboard == "" {
		return errorResult(fmt.Errorf("clipboard is empty"), "Clipboard is empty")
	}

	if err := d.page.InsertText(d.clipboard); err != nil {
		return errorResult(err, "Failed to paste text")
	}

	return successResult(fmt.Sprintf("Pasted text: %s", d.clipboard), nil)
}

// setClipboard stores text in the driver's clipboard.
func (d *Driver) setClipboard(step *flow.SetClipboardStep) *core.CommandResult {
	d.clipboard = step.Text
	return successResult(fmt.Sprintf("Set clipboard: %s", step.Text), nil)
}

// setOrientation changes viewport dimensions to simulate orientation.
func (d *Driver) setOrientation(step *flow.SetOrientationStep) *core.CommandResult {
	switch strings.ToUpper(step.Orientation) {
	case "LANDSCAPE", "LANDSCAPE_LEFT", "LANDSCAPE_RIGHT":
		if d.viewportW < d.viewportH {
			d.viewportW, d.viewportH = d.viewportH, d.viewportW
		}
	default: // PORTRAIT
		if d.viewportW > d.viewportH {
			d.viewportW, d.viewportH = d.viewportH, d.viewportW
		}
	}

	err := d.page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width:  d.viewportW,
		Height: d.viewportH,
	})
	if err != nil {
		return errorResult(err, "Failed to set orientation")
	}

	return successResult(fmt.Sprintf("Set orientation: %s", step.Orientation), nil)
}

// openLink navigates to a URL.
func (d *Driver) openLink(step *flow.OpenLinkStep) *core.CommandResult {
	return d.navigateToURL(step.Link)
}

// openBrowser navigates to a URL.
func (d *Driver) openBrowser(step *flow.OpenBrowserStep) *core.CommandResult {
	return d.navigateToURL(step.URL)
}

// navigateToURL navigates to a URL and waits for load (shared by openLink/openBrowser).
func (d *Driver) navigateToURL(url string) *core.CommandResult {
	if err := d.page.Navigate(url); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to open %s", url))
	}
	d.waitForPageReady()
	return successResult(fmt.Sprintf("Opened %s", url), nil)
}

// setLocation sets geolocation via Emulation CDP domain.
func (d *Driver) setLocation(step *flow.SetLocationStep) *core.CommandResult {
	lat, err := strconv.ParseFloat(step.Latitude, 64)
	if err != nil {
		return errorResult(err, "Invalid latitude")
	}
	lng, err := strconv.ParseFloat(step.Longitude, 64)
	if err != nil {
		return errorResult(err, "Invalid longitude")
	}

	// Grant geolocation permission
	if err := (proto.BrowserGrantPermissions{
		Permissions: []proto.BrowserPermissionType{proto.BrowserPermissionTypeGeolocation},
	}).Call(d.browser); err != nil {
		log.Printf("[browser] setLocation: failed to grant geolocation permission: %v", err)
	}

	accuracy := 100.0
	err = proto.EmulationSetGeolocationOverride{
		Latitude:  &lat,
		Longitude: &lng,
		Accuracy:  &accuracy,
	}.Call(d.page)
	if err != nil {
		return errorResult(err, "Failed to set geolocation")
	}

	return successResult(fmt.Sprintf("Set location: %s, %s", step.Latitude, step.Longitude), nil)
}

// waitUntil waits for an element to become visible or not visible.
// Uses RAF-based browser-side polling for fast resolution (~16ms per check)
// instead of CDP round-trips with 100ms intervals.
func (d *Driver) waitUntil(step *flow.WaitUntilStep) *core.CommandResult {
	timeoutMs := step.TimeoutMs
	if timeoutMs == 0 {
		timeoutMs = 30000
	}

	if step.Visible != nil {
		return d.waitUntilVisible(*step.Visible, timeoutMs)
	}
	if step.NotVisible != nil {
		return d.waitUntilNotVisible(*step.NotVisible, timeoutMs)
	}

	return errorResult(fmt.Errorf("no visible/notVisible condition"), "Wait condition missing")
}

// waitUntilVisible uses RAF-based JS polling to wait for an element to appear.
func (d *Driver) waitUntilVisible(sel flow.Selector, timeoutMs int) *core.CommandResult {
	selectorType, selectorValue := jsSelectorTypeValue(sel)
	desc := sel.DescribeQuoted()

	if selectorType != "" {
		result, err := d.page.Timeout(time.Duration(timeoutMs+1000) * time.Millisecond).Evaluate(
			rod.Eval(`(type, value, timeout) => window.__maestro.waitForVisible(type, value, timeout)`,
				selectorType, selectorValue, timeoutMs).ByPromise(),
		)
		if err != nil {
			return errorResult(
				fmt.Errorf("wait condition not met within %dms: %w", timeoutMs, err),
				fmt.Sprintf("Wait condition not met within %ds", timeoutMs/1000),
			)
		}
		if result.Value.Bool() {
			return successResult(fmt.Sprintf("Element %s is now visible", desc), nil)
		}
		return errorResult(
			fmt.Errorf("wait condition not met within %dms", timeoutMs),
			fmt.Sprintf("Wait condition not met within %ds", timeoutMs/1000),
		)
	}

	// Fallback for selector types not supported by JS helper: Go-side polling
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for time.Now().Before(deadline) {
		_, info, err := d.findElementOnce(sel)
		if err == nil && info != nil && info.Visible {
			return successResult(fmt.Sprintf("Element %s is now visible", desc), info)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errorResult(
		fmt.Errorf("wait condition not met within %dms", timeoutMs),
		fmt.Sprintf("Wait condition not met within %ds", timeoutMs/1000),
	)
}

// waitUntilNotVisible uses RAF-based JS polling to wait for an element to disappear.
func (d *Driver) waitUntilNotVisible(sel flow.Selector, timeoutMs int) *core.CommandResult {
	selectorType, selectorValue := jsSelectorTypeValue(sel)
	desc := sel.DescribeQuoted()

	if selectorType != "" {
		result, err := d.page.Timeout(time.Duration(timeoutMs+1000) * time.Millisecond).Evaluate(
			rod.Eval(`(type, value, timeout) => window.__maestro.waitForNotVisible(type, value, timeout)`,
				selectorType, selectorValue, timeoutMs).ByPromise(),
		)
		if err != nil {
			// JS eval failed (page navigated, etc.) — element is gone
			return successResult(fmt.Sprintf("Element %s is no longer visible", desc), nil)
		}
		if result.Value.Bool() {
			return successResult(fmt.Sprintf("Element %s is no longer visible", desc), nil)
		}
		return errorResult(
			fmt.Errorf("element still visible after %dms", timeoutMs),
			fmt.Sprintf("Element %s is still visible", desc),
		)
	}

	// Fallback for selector types not supported by JS helper: Go-side polling
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for time.Now().Before(deadline) {
		_, info, err := d.findElementOnce(sel)
		if err != nil || info == nil || !info.Visible {
			return successResult(fmt.Sprintf("Element %s is no longer visible", desc), nil)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errorResult(
		fmt.Errorf("element still visible after %dms", timeoutMs),
		fmt.Sprintf("Element %s is still visible", desc),
	)
}

// waitForAnimationToEnd waits for the DOM to stabilize. Honors step.TimeoutMs;
// falls back to 15s (matches the upstream Maestro default) when unset.
func (d *Driver) waitForAnimationToEnd(step *flow.WaitForAnimationToEndStep) *core.CommandResult {
	timeoutMs := step.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 15000
	}
	p := d.page.Timeout(time.Duration(timeoutMs) * time.Millisecond)
	if err := p.WaitDOMStable(300*time.Millisecond, 0); err != nil {
		return errorResult(err, "DOM did not stabilize")
	}
	return successResult("Animation ended (DOM stable)", nil)
}

// takeScreenshot captures a full-page screenshot.
func (d *Driver) takeScreenshot(step *flow.TakeScreenshotStep) *core.CommandResult {
	data, err := d.page.Screenshot(true, nil)
	if err != nil {
		return errorResult(err, "Failed to take screenshot")
	}

	result := successResult("Screenshot taken", nil)
	result.Data = data
	return result
}

// acceptAlert accepts the currently showing dialog.
func (d *Driver) acceptAlert(step *flow.AcceptAlertStep) *core.CommandResult {
	return d.handleDialog(true)
}

// dismissAlert dismisses the currently showing dialog.
func (d *Driver) dismissAlert(step *flow.DismissAlertStep) *core.CommandResult {
	return d.handleDialog(false)
}

// handleDialog accepts or dismisses the current JS dialog (shared by acceptAlert/dismissAlert).
// Dialogs are auto-accepted by startDialogHandler to unblock CDP. If the dialog was already
// auto-handled, we drain the channel and succeed — the explicit step is still meaningful
// as documentation of intent.
func (d *Driver) handleDialog(accept bool) *core.CommandResult {
	err := proto.PageHandleJavaScriptDialog{Accept: accept}.Call(d.page)
	if err != nil {
		// Dialog may have been auto-handled — check if one was recently captured
		select {
		case <-d.dialogCh:
			// Dialog existed and was auto-accepted
		default:
			action := "accept"
			if !accept {
				action = "dismiss"
			}
			return errorResult(err, fmt.Sprintf("No alert to %s", action))
		}
	}
	if accept {
		return successResult("Accepted alert", nil)
	}
	return successResult("Dismissed alert", nil)
}

// --- Helper functions ---

// isOptional returns true if the Optional pointer is set and true.
func isOptional(opt *bool) bool {
	return opt != nil && *opt
}

// parsePercentageCoords parses "x%, y%" format coordinates.
func parsePercentageCoords(point string) (float64, float64, error) {
	parts := strings.Split(point, ",")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid point format: %s", point)
	}

	xStr := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[0]), "%"))
	yStr := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[1]), "%"))

	x, err := strconv.ParseFloat(xStr, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid x coordinate: %s", parts[0])
	}
	y, err := strconv.ParseFloat(yStr, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid y coordinate: %s", parts[1])
	}

	return x / 100, y / 100, nil
}

// mapKey maps a key name to a Rod input key.
func mapKey(name string) input.Key {
	switch strings.ToLower(name) {
	case "enter":
		return input.Enter
	case "back", "backspace", "delete":
		return input.Backspace
	case "tab":
		return input.Tab
	case "space":
		return input.Space
	case "escape", "esc":
		return input.Escape
	case "home":
		return input.Home
	case "end":
		return input.End
	case "dpad_up", "arrow_up", "up":
		return input.ArrowUp
	case "dpad_down", "arrow_down", "down":
		return input.ArrowDown
	case "dpad_left", "arrow_left", "left":
		return input.ArrowLeft
	case "dpad_right", "arrow_right", "right":
		return input.ArrowRight
	case "page_up":
		return input.PageUp
	case "page_down":
		return input.PageDown
	default:
		return 0
	}
}

// convertToKeys converts a string to input.Key slice for typing.
func convertToKeys(text string) []input.Key {
	var keys []input.Key
	for _, ch := range text {
		keys = append(keys, input.Key(ch))
	}
	return keys
}

// --- Random text generators ---

const alphanumeric = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// cryptoRandIntn returns a cryptographically secure random int in [0, max).
func cryptoRandIntn(max int) int {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		log.Printf("[browser] crypto/rand failed, using fallback: %v", err)
		return 0
	}
	return int(n.Int64())
}

func randomString(length int) string {
	b := make([]byte, length)
	for i := range b {
		b[i] = alphanumeric[cryptoRandIntn(len(alphanumeric))]
	}
	return string(b)
}

func randomNumber(length int) string {
	b := make([]byte, length)
	for i := range b {
		b[i] = '0' + byte(cryptoRandIntn(10))
	}
	return string(b)
}

func randomEmail() string {
	return randomString(8) + "@" + randomString(6) + ".com"
}

// evalBrowserScript executes JavaScript in the browser page context via CDP.
// Returns the script's return value as a string in result.Data.
func (d *Driver) evalBrowserScript(step *flow.EvalBrowserScriptStep) *core.CommandResult {
	if step.Script == "" {
		return errorResult(fmt.Errorf("evalBrowserScript: script is empty"), "")
	}

	// Pass as async arrow function — Rod wraps it via .apply(this, arguments)
	// and Page.Eval sets AwaitPromise=true, so await works inside the script.
	js := fmt.Sprintf("async () => { %s }", step.Script)

	// A flow's own script may await for as long as it likes: it is the one
	// call the driver puts no time limit on.
	obj, err := d.page.Context(withoutCeiling(d.page.GetContext())).Eval(js)
	if err != nil {
		return errorResult(fmt.Errorf("evalBrowserScript: %w", err), "")
	}

	// Convert result to string for variable storage
	val := ""
	if obj != nil && obj.Value.Val() != nil {
		val = obj.Value.Str()
	}

	result := successResult("evalBrowserScript completed", nil)
	result.Data = val
	return result
}

// runBrowserScript loads a JS file and executes it in the browser page context.
func (d *Driver) runBrowserScript(step *flow.RunBrowserScriptStep) *core.CommandResult {
	if step.File == "" {
		return errorResult(fmt.Errorf("runBrowserScript: file is required"), "")
	}

	data, err := os.ReadFile(step.File) //#nosec G304 -- user-provided script file
	if err != nil {
		return errorResult(fmt.Errorf("runBrowserScript: %w", err), "")
	}

	// Inject env vars as window.__env before running the script
	var envSetup string
	if len(step.Env) > 0 {
		envJSON, _ := json.Marshal(step.Env)
		envSetup = fmt.Sprintf("window.__env = %s;\n", envJSON)
	}

	js := fmt.Sprintf("async () => { %s%s }", envSetup, string(data))

	obj, err := d.page.Eval(js)
	if err != nil {
		return errorResult(fmt.Errorf("runBrowserScript: %w", err), "")
	}

	val := ""
	if obj != nil && obj.Value.Val() != nil {
		val = obj.Value.Str()
	}

	result := successResult(fmt.Sprintf("Executed browser script: %s", filepath.Base(step.File)), nil)
	result.Data = val
	return result
}

// getConsoleLogs returns captured browser console logs as JSON.
func (d *Driver) getConsoleLogs() *core.CommandResult {
	logs := d.ConsoleLogs()

	data, err := json.Marshal(logs)
	if err != nil {
		return errorResult(fmt.Errorf("getConsoleLogs: %w", err), "")
	}

	result := successResult(fmt.Sprintf("Got %d console log(s)", len(logs)), nil)
	result.Data = string(data)
	return result
}

// clearConsoleLogs clears captured browser console logs.
func (d *Driver) clearConsoleLogs() *core.CommandResult {
	d.consoleMu.Lock()
	d.consoleLogs = nil
	d.consoleMu.Unlock()
	return successResult("Cleared console logs", nil)
}

// assertNoJSErrors asserts that no console errors or uncaught exceptions occurred.
func (d *Driver) assertNoJSErrors() *core.CommandResult {
	d.consoleMu.Lock()
	defer d.consoleMu.Unlock()

	var errors []string
	for _, entry := range d.consoleLogs {
		if entry.Level == "error" || entry.Level == "exception" {
			errors = append(errors, fmt.Sprintf("[%s] %s", entry.Level, entry.Message))
		}
	}

	if len(errors) > 0 {
		return errorResult(
			fmt.Errorf("%d JS error(s) detected", len(errors)),
			strings.Join(errors, "\n"),
		)
	}

	return successResult("No JS errors detected", nil)
}

// setCookies sets browser cookies via CDP.
func (d *Driver) setCookies(step *flow.SetCookiesStep) *core.CommandResult {
	if len(step.Cookies) == 0 {
		return errorResult(fmt.Errorf("setCookies: no cookies provided"), "")
	}

	params := make([]*proto.NetworkCookieParam, len(step.Cookies))
	for i, c := range step.Cookies {
		params[i] = &proto.NetworkCookieParam{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			HTTPOnly: c.HTTPOnly,
			Secure:   c.Secure,
		}
		if c.SameSite != "" {
			params[i].SameSite = proto.NetworkCookieSameSite(c.SameSite)
		}
		if c.Expires > 0 {
			params[i].Expires = proto.TimeSinceEpoch(c.Expires)
		}
	}

	err := proto.NetworkSetCookies{Cookies: params}.Call(d.page)
	if err != nil {
		return errorResult(fmt.Errorf("setCookies: %w", err), "")
	}

	return successResult(fmt.Sprintf("Set %d cookie(s)", len(step.Cookies)), nil)
}

// getCookies retrieves all browser cookies and returns them as JSON.
func (d *Driver) getCookies(step *flow.GetCookiesStep) *core.CommandResult {
	res, err := proto.NetworkGetCookies{}.Call(d.page)
	if err != nil {
		return errorResult(fmt.Errorf("getCookies: %w", err), "")
	}

	data, err := json.Marshal(res.Cookies)
	if err != nil {
		return errorResult(fmt.Errorf("getCookies: failed to marshal: %w", err), "")
	}

	result := successResult(fmt.Sprintf("Got %d cookie(s)", len(res.Cookies)), nil)
	result.Data = string(data)
	return result
}

// authState is the JSON structure for saveAuthState/loadAuthState.
type authState struct {
	Cookies        []*proto.NetworkCookie `json:"cookies"`
	LocalStorage   map[string]string      `json:"localStorage"`
	SessionStorage map[string]string      `json:"sessionStorage"`
}

// getStorageItems reads all key-value pairs from localStorage or sessionStorage.
func (d *Driver) getStorageItems(storageName string) map[string]string {
	js := fmt.Sprintf(`() => {
		const items = {};
		for (let i = 0; i < %s.length; i++) {
			const key = %s.key(i);
			items[key] = %s.getItem(key);
		}
		return JSON.stringify(items);
	}`, storageName, storageName, storageName)
	obj, err := d.page.Eval(js)
	items := map[string]string{}
	if err == nil && obj != nil && obj.Value.Str() != "" {
		_ = json.Unmarshal([]byte(obj.Value.Str()), &items)
	}
	return items
}

// setStorageItems writes key-value pairs into localStorage or sessionStorage.
func (d *Driver) setStorageItems(storageName string, items map[string]string) error {
	itemsJSON, _ := json.Marshal(items)
	js := fmt.Sprintf(`(items) => {
		const parsed = JSON.parse(items);
		for (const [key, value] of Object.entries(parsed)) {
			%s.setItem(key, value);
		}
	}`, storageName)
	_, err := d.page.Eval(js, string(itemsJSON))
	return err
}

// saveAuthState saves cookies + localStorage + sessionStorage to a JSON file.
func (d *Driver) saveAuthState(step *flow.SaveAuthStateStep) *core.CommandResult {
	if step.Path == "" {
		return errorResult(fmt.Errorf("saveAuthState: path is required"), "")
	}

	// Get cookies
	cookieRes, err := proto.NetworkGetCookies{}.Call(d.page)
	if err != nil {
		return errorResult(fmt.Errorf("saveAuthState: failed to get cookies: %w", err), "")
	}

	localStorage := d.getStorageItems("localStorage")
	sessionStorage := d.getStorageItems("sessionStorage")

	state := authState{
		Cookies:        cookieRes.Cookies,
		LocalStorage:   localStorage,
		SessionStorage: sessionStorage,
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return errorResult(fmt.Errorf("saveAuthState: failed to marshal: %w", err), "")
	}

	if dir := filepath.Dir(step.Path); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return errorResult(fmt.Errorf("saveAuthState: failed to create directory: %w", err), "")
		}
	}

	if err := os.WriteFile(step.Path, data, 0o600); err != nil {
		return errorResult(fmt.Errorf("saveAuthState: failed to write file: %w", err), "")
	}

	return successResult(fmt.Sprintf("Saved auth state to %s (%d cookies, %d localStorage, %d sessionStorage)",
		step.Path, len(cookieRes.Cookies), len(localStorage), len(sessionStorage)), nil)
}

// loadAuthState loads cookies + localStorage + sessionStorage from a JSON file.
func (d *Driver) loadAuthState(step *flow.LoadAuthStateStep) *core.CommandResult {
	if step.Path == "" {
		return errorResult(fmt.Errorf("loadAuthState: path is required"), "")
	}

	data, err := os.ReadFile(step.Path)
	if err != nil {
		return errorResult(fmt.Errorf("loadAuthState: failed to read file: %w", err), "")
	}

	var state authState
	if err := json.Unmarshal(data, &state); err != nil {
		return errorResult(fmt.Errorf("loadAuthState: failed to parse: %w", err), "")
	}

	// Set cookies
	if len(state.Cookies) > 0 {
		params := proto.CookiesToParams(state.Cookies)
		if err := (proto.NetworkSetCookies{Cookies: params}).Call(d.page); err != nil {
			return errorResult(fmt.Errorf("loadAuthState: failed to set cookies: %w", err), "")
		}
	}

	// Set localStorage
	if len(state.LocalStorage) > 0 {
		if err := d.setStorageItems("localStorage", state.LocalStorage); err != nil {
			log.Printf("[browser] loadAuthState: failed to set localStorage: %v", err)
		}
	}

	// Set sessionStorage
	if len(state.SessionStorage) > 0 {
		if err := d.setStorageItems("sessionStorage", state.SessionStorage); err != nil {
			log.Printf("[browser] loadAuthState: failed to set sessionStorage: %v", err)
		}
	}

	return successResult(fmt.Sprintf("Loaded auth state from %s (%d cookies, %d localStorage, %d sessionStorage)",
		step.Path, len(state.Cookies), len(state.LocalStorage), len(state.SessionStorage)), nil)
}

// uploadFile sets files on a file input element.
func (d *Driver) uploadFile(step *flow.UploadFileStep) *core.CommandResult {
	paths := step.Paths
	if step.Path != "" {
		paths = append([]string{step.Path}, paths...)
	}
	if len(paths) == 0 {
		return errorResult(fmt.Errorf("uploadFile: no file path(s) provided"), "")
	}

	// Verify files exist
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			return errorResult(fmt.Errorf("uploadFile: file not found: %s", p), "")
		}
	}

	elem, info, err := d.findElement(step.Selector, false, step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to find file input %s", step.Selector.DescribeQuoted()))
	}

	if err := elem.SetFiles(paths); err != nil {
		return errorResult(fmt.Errorf("uploadFile: %w", err), "")
	}

	return successResult(fmt.Sprintf("Uploaded %d file(s) to %s", len(paths), step.Selector.DescribeQuoted()), info)
}

// waitForDownload waits for a browser download to complete.
func (d *Driver) waitForDownload(step *flow.WaitForDownloadStep) *core.CommandResult {
	downloadDir := step.SaveTo
	if downloadDir == "" {
		downloadDir = os.TempDir()
	}
	if err := os.MkdirAll(downloadDir, 0o750); err != nil {
		return errorResult(fmt.Errorf("waitForDownload: failed to create directory: %w", err), "")
	}

	// Enable download behavior
	err := proto.BrowserSetDownloadBehavior{
		Behavior:      "allowAndName",
		DownloadPath:  downloadDir,
		EventsEnabled: true,
	}.Call(d.browser)
	if err != nil {
		return errorResult(fmt.Errorf("waitForDownload: failed to set download behavior: %w", err), "")
	}

	timeoutMs := step.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}

	// Wait for download to complete
	doneCh := make(chan string, 1)
	var filename string

	wait := d.browser.EachEvent(func(e *proto.BrowserDownloadWillBegin) {
		filename = e.SuggestedFilename
	}, func(e *proto.BrowserDownloadProgress) bool {
		if e.State == proto.BrowserDownloadProgressStateCompleted {
			// Rename from GUID to suggested filename
			src := filepath.Join(downloadDir, e.GUID)
			dst := filepath.Join(downloadDir, filename)
			if filename != "" {
				_ = os.Rename(src, dst)
			}
			doneCh <- filename
			return true // stop listening
		}
		if e.State == proto.BrowserDownloadProgressStateCanceled {
			doneCh <- ""
			return true
		}
		return false // keep listening
	})
	go wait()

	select {
	case name := <-doneCh:
		if name == "" {
			return errorResult(fmt.Errorf("waitForDownload: download was canceled"), "")
		}
		if step.AssertFilename != "" && name != step.AssertFilename {
			return errorResult(fmt.Errorf("waitForDownload: expected filename %q, got %q", step.AssertFilename, name), "")
		}
		msg := fmt.Sprintf("Downloaded %s to %s", name, downloadDir)
		result := successResult(msg, nil)
		result.Data = filepath.Join(downloadDir, name)
		return result
	case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
		return errorResult(fmt.Errorf("waitForDownload: timed out after %dms", timeoutMs), "")
	}
}

// grantPermissions grants browser permissions.
func (d *Driver) grantPermissions(step *flow.GrantPermissionsStep) *core.CommandResult {
	if len(step.Permissions) == 0 {
		return errorResult(fmt.Errorf("grantPermissions: no permissions provided"), "")
	}

	perms := make([]proto.BrowserPermissionType, len(step.Permissions))
	for i, p := range step.Permissions {
		perms[i] = proto.BrowserPermissionType(p)
	}

	req := proto.BrowserGrantPermissions{Permissions: perms}
	if step.Origin != "" {
		req.Origin = step.Origin
	}

	if err := req.Call(d.browser); err != nil {
		return errorResult(fmt.Errorf("grantPermissions: %w", err), "")
	}

	return successResult(fmt.Sprintf("Granted %d permission(s)", len(step.Permissions)), nil)
}

// resetPermissions resets all browser permissions.
func (d *Driver) resetPermissions() *core.CommandResult {
	if err := (proto.BrowserResetPermissions{}).Call(d.browser); err != nil {
		return errorResult(fmt.Errorf("resetPermissions: %w", err), "")
	}
	return successResult("Reset all permissions", nil)
}

// initPage sets viewport and injects JS helpers on a new page.
func (d *Driver) initPage(page *rod.Page) error {
	if err := page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width:  d.viewportW,
		Height: d.viewportH,
	}); err != nil {
		return err
	}
	_, err := page.EvalOnNewDocument(jsHelperCode)
	return err
}

// openTab opens a new browser tab.
func (d *Driver) openTab(step *flow.OpenTabStep) *core.CommandResult {
	page, err := d.browser.Page(proto.TargetCreateTarget{URL: step.URL})
	if err != nil {
		return errorResult(fmt.Errorf("openTab: %w", err), "")
	}

	if err := d.initPage(page); err != nil {
		return errorResult(fmt.Errorf("openTab: failed to init page: %w", err), "")
	}

	if step.URL != "" {
		page.MustWaitLoad()
		p := page.Timeout(5 * time.Second)
		_ = p.WaitDOMStable(300*time.Millisecond, 0)
	}

	d.setupNetworkTracking(page)

	if step.TabLabel != "" {
		d.tabLabels[step.TabLabel] = page
	}

	d.page = page
	return successResult(fmt.Sprintf("Opened new tab%s", labelSuffix(step.TabLabel)), nil)
}

// switchTab switches to another browser tab by label, index, or URL pattern.
func (d *Driver) switchTab(step *flow.SwitchTabStep) *core.CommandResult {
	// By label
	if step.TabLabel != "" {
		page, ok := d.tabLabels[step.TabLabel]
		if !ok {
			return errorResult(fmt.Errorf("switchTab: no tab with label %q", step.TabLabel), "")
		}
		d.page = page
		return successResult(fmt.Sprintf("Switched to tab %q", step.TabLabel), nil)
	}

	// Get all pages
	pages, err := d.browser.Pages()
	if err != nil {
		return errorResult(fmt.Errorf("switchTab: %w", err), "")
	}

	// By index
	if step.URL == "" {
		if step.Index < 0 || step.Index >= len(pages) {
			return errorResult(fmt.Errorf("switchTab: index %d out of range (have %d tabs)", step.Index, len(pages)), "")
		}
		d.page = pages[step.Index]
		return successResult(fmt.Sprintf("Switched to tab index %d", step.Index), nil)
	}

	// By URL pattern
	for _, p := range pages {
		info, err := p.Info()
		if err != nil {
			continue
		}
		if matchURLPattern(info.URL, step.URL) {
			d.page = p
			return successResult(fmt.Sprintf("Switched to tab matching %q", step.URL), nil)
		}
	}

	return errorResult(fmt.Errorf("switchTab: no tab matching URL pattern %q", step.URL), "")
}

// closeTab closes the current tab and switches to the previous one.
func (d *Driver) closeTab() *core.CommandResult {
	pages, err := d.browser.Pages()
	if err != nil {
		return errorResult(fmt.Errorf("closeTab: %w", err), "")
	}
	if len(pages) <= 1 {
		return errorResult(fmt.Errorf("closeTab: cannot close the last tab"), "")
	}

	current := d.page

	// Remove from labels
	for label, p := range d.tabLabels {
		if p == current {
			delete(d.tabLabels, label)
			break
		}
	}

	// Find another page to switch to
	for _, p := range pages {
		if p != current {
			d.page = p
			break
		}
	}

	if err := current.Close(); err != nil {
		return errorResult(fmt.Errorf("closeTab: %w", err), "")
	}

	return successResult("Closed tab", nil)
}

// matchURLPattern checks if a URL matches a simple glob pattern (supports *).
func matchURLPattern(url, pattern string) bool {
	if pattern == "" {
		return false
	}
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return strings.Contains(url, pattern)
	}
	idx := 0
	for _, part := range parts {
		if part == "" {
			continue
		}
		pos := strings.Index(url[idx:], part)
		if pos < 0 {
			return false
		}
		idx += pos + len(part)
	}
	return true
}

func labelSuffix(label string) string {
	if label != "" {
		return fmt.Sprintf(" (label: %s)", label)
	}
	return ""
}

// ============================================
// Network Interception
// ============================================

// networkMock describes a single mock rule for intercepted requests.
type networkMock struct {
	URLPattern string
	Method     string // empty = match all methods
	Status     int
	Headers    map[string]string
	Body       string
}

// mockNetwork adds a mock rule and enables Fetch interception.
func (d *Driver) mockNetwork(step *flow.MockNetworkStep) *core.CommandResult {
	if step.URL == "" {
		return errorResult(fmt.Errorf("mockNetwork: url is required"), "")
	}

	mock := networkMock{
		URLPattern: step.URL,
		Method:     strings.ToUpper(step.Method),
		Status:     step.Response.Status,
		Headers:    step.Response.Headers,
		Body:       step.Response.Body,
	}
	if mock.Status == 0 {
		mock.Status = 200
	}

	d.networkMu.Lock()
	d.networkMocks = append(d.networkMocks, mock)
	d.networkMu.Unlock()

	if err := d.enableFetchInterception(); err != nil {
		return errorResult(fmt.Errorf("mockNetwork: %w", err), "")
	}

	return successResult(fmt.Sprintf("Mocked %s %s → %d", step.Method, step.URL, mock.Status), nil)
}

// blockNetwork adds URL patterns to block and enables Fetch interception.
func (d *Driver) blockNetwork(step *flow.BlockNetworkStep) *core.CommandResult {
	if len(step.Patterns) == 0 {
		return errorResult(fmt.Errorf("blockNetwork: no patterns provided"), "")
	}

	d.networkMu.Lock()
	d.networkBlocks = append(d.networkBlocks, step.Patterns...)
	d.networkMu.Unlock()

	if err := d.enableFetchInterception(); err != nil {
		return errorResult(fmt.Errorf("blockNetwork: %w", err), "")
	}

	return successResult(fmt.Sprintf("Blocking %d URL pattern(s)", len(step.Patterns)), nil)
}

// enableFetchInterception enables CDP Fetch domain and starts the interception handler.
// Safe to call multiple times — only enables once.
func (d *Driver) enableFetchInterception() error {
	d.networkMu.Lock()
	alreadyEnabled := d.fetchEnabled
	d.fetchEnabled = true
	d.networkMu.Unlock()

	if alreadyEnabled {
		return nil
	}

	// Enable Fetch domain — intercept all requests
	if err := (proto.FetchEnable{}).Call(d.page); err != nil {
		return fmt.Errorf("failed to enable Fetch domain: %w", err)
	}

	// Start background handler for intercepted requests
	go d.page.EachEvent(func(e *proto.FetchRequestPaused) bool {
		d.handleInterceptedRequest(e)
		select {
		case <-d.stopCh:
			return true // stop on driver close
		default:
			return false // keep listening
		}
	})()

	return nil
}

// handleInterceptedRequest processes an intercepted request against mocks and blocks.
func (d *Driver) handleInterceptedRequest(e *proto.FetchRequestPaused) {
	url := e.Request.URL
	method := e.Request.Method

	d.networkMu.Lock()
	mocks := make([]networkMock, len(d.networkMocks))
	copy(mocks, d.networkMocks)
	blocks := make([]string, len(d.networkBlocks))
	copy(blocks, d.networkBlocks)
	d.networkMu.Unlock()

	// Check blocks first
	for _, pattern := range blocks {
		if matchURLPattern(url, pattern) {
			_ = (proto.FetchFailRequest{
				RequestID:   e.RequestID,
				ErrorReason: proto.NetworkErrorReasonBlockedByClient,
			}).Call(d.page)
			return
		}
	}

	// Check mocks
	for _, mock := range mocks {
		if !matchURLPattern(url, mock.URLPattern) {
			continue
		}
		if mock.Method != "" && mock.Method != method {
			continue
		}

		// Build response headers
		var headers []*proto.FetchHeaderEntry
		for k, v := range mock.Headers {
			headers = append(headers, &proto.FetchHeaderEntry{Name: k, Value: v})
		}

		_ = (proto.FetchFulfillRequest{
			RequestID:       e.RequestID,
			ResponseCode:    mock.Status,
			ResponseHeaders: headers,
			Body:            []byte(mock.Body),
		}).Call(d.page)
		return
	}

	// No match — continue request normally
	_ = (proto.FetchContinueRequest{
		RequestID: e.RequestID,
	}).Call(d.page)
}

// setNetworkConditions emulates network throttling or offline mode.
func (d *Driver) setNetworkConditions(step *flow.SetNetworkConditionsStep) *core.CommandResult {
	// Convert KB/s to bytes/sec (-1 means no throttle)
	download := step.DownloadSpeed * 1024
	if step.DownloadSpeed <= 0 {
		download = -1
	}
	upload := step.UploadSpeed * 1024
	if step.UploadSpeed <= 0 {
		upload = -1
	}

	err := (proto.NetworkEmulateNetworkConditions{
		Offline:            step.Offline,
		Latency:            step.Latency,
		DownloadThroughput: download,
		UploadThroughput:   upload,
	}).Call(d.page)
	if err != nil {
		return errorResult(fmt.Errorf("setNetworkConditions: %w", err), "")
	}

	if step.Offline {
		return successResult("Set network to offline", nil)
	}
	return successResult(fmt.Sprintf("Set network conditions: latency=%.0fms, download=%.0fKB/s, upload=%.0fKB/s",
		step.Latency, step.DownloadSpeed, step.UploadSpeed), nil)
}

// waitForRequest waits for a matching network request to be made.
func (d *Driver) waitForRequest(step *flow.WaitForRequestStep) *core.CommandResult {
	if step.URL == "" {
		return errorResult(fmt.Errorf("waitForRequest: url is required"), "")
	}

	timeoutMs := step.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}

	// Enable network events
	if err := (proto.NetworkEnable{}).Call(d.page); err != nil {
		return errorResult(fmt.Errorf("waitForRequest: %w", err), "")
	}

	matchMethod := strings.ToUpper(step.Method)
	doneCh := make(chan string, 1)

	wait := d.page.EachEvent(func(e *proto.NetworkRequestWillBeSent) bool {
		if !matchURLPattern(e.Request.URL, step.URL) {
			return false
		}
		if matchMethod != "" && e.Request.Method != matchMethod {
			return false
		}
		doneCh <- e.Request.PostData
		return true // stop listening
	})
	go wait()

	select {
	case body := <-doneCh:
		result := successResult(fmt.Sprintf("Request matched: %s", step.URL), nil)
		result.Data = body
		return result
	case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
		return errorResult(fmt.Errorf("waitForRequest: no request matching %q within %dms", step.URL, timeoutMs), "")
	}
}

// clearNetworkMocks disables Fetch interception and clears all mocks and blocks.
func (d *Driver) clearNetworkMocks() *core.CommandResult {
	d.networkMu.Lock()
	d.networkMocks = nil
	d.networkBlocks = nil
	wasFetchEnabled := d.fetchEnabled
	d.fetchEnabled = false
	d.networkMu.Unlock()

	if wasFetchEnabled {
		if err := (proto.FetchDisable{}).Call(d.page); err != nil {
			log.Printf("[browser] clearNetworkMocks: failed to disable Fetch: %v", err)
		}
	}

	// Reset network conditions to default
	_ = (proto.NetworkEmulateNetworkConditions{
		Offline:            false,
		Latency:            0,
		DownloadThroughput: -1,
		UploadThroughput:   -1,
	}).Call(d.page)

	return successResult("Cleared all network mocks and conditions", nil)
}

var firstNames = []string{"Alice", "Bob", "Charlie", "Diana", "Eve", "Frank", "Grace", "Henry"}
var lastNames = []string{"Smith", "Johnson", "Brown", "Taylor", "Wilson", "Davis", "Clark", "Lewis"}

func randomPersonName() string {
	return firstNames[cryptoRandIntn(len(firstNames))] + " " + lastNames[cryptoRandIntn(len(lastNames))]
}

// waitForActionable polls __maestro._isActionable until it returns true or
// the timeout elapses. Used as a pre-dispatch gate by action commands
// (tapOn at present; doubleTapOn / longPressOn / inputText to follow).
//
// findElement already required visibility per the iframe-clipping-aware
// _isElementVisible check, so the common case here is "already actionable
// on first probe." The poll catches the post-find state changes our find
// path doesn't: disabled / aria-disabled / pointer-events transitioning
// off, or a freshly-enabled control inside a modal that hasn't quite
// committed its state yet.
//
// Polling cadence: 50ms. With a 2s default budget this gives ~40 probes,
// which is plenty for any realistic enable-transition timing without
// burning meaningful test runtime when the element is already actionable.
func (d *Driver) waitForActionable(elem *rod.Element, timeoutMs int) error {
	if timeoutMs <= 0 {
		timeoutMs = defaultActionableTimeoutMs
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		res, err := elem.Eval(`() => window.__maestro._isActionable(this)`)
		if err == nil && res != nil && res.Value.Bool() {
			return nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Surface the most recent rejection reason for easier debugging.
	reason := "unknown"
	if r, err := elem.Eval(`() => String(window.__maestroLastRejection || 'unknown')`); err == nil && r != nil {
		reason = r.Value.Str()
	}
	return fmt.Errorf("element not actionable within %dms (last rejection: %s)", timeoutMs, reason)
}

// ============================================================================
// Dark Mode
// ============================================================================

// On the web there is no device appearance to switch. What a page actually
// responds to is the prefers-color-scheme media feature, so these commands
// drive that: setDarkMode overrides the feature for this page via
// Emulation.setEmulatedMedia, and the assertions read back what the page
// currently sees through window.matchMedia.
//
// Reading the effective value rather than remembering what was set means
// assertDarkMode is meaningful without a preceding setDarkMode — it reports the
// browser's own preference, which for headless Chrome is light unless the
// launch flags say otherwise.
const colorSchemeFeature = "prefers-color-scheme"

// colorSchemeValue is the media-feature value for a dark-mode boolean.
func colorSchemeValue(enabled bool) string {
	if enabled {
		return "dark"
	}
	return "light"
}

// applyDarkMode overrides prefers-color-scheme for the page.
//
// setEmulatedMedia replaces the whole override rather than merging into it, so
// the call has to carry every feature that should stay in force. Only
// prefers-color-scheme is managed here, and Media is deliberately left empty:
// that disables any media *type* override (print/screen), which this command
// never sets and must not clobber into something else.
func (d *Driver) applyDarkMode(enabled bool) *core.CommandResult {
	err := proto.EmulationSetEmulatedMedia{
		Features: []*proto.EmulationMediaFeature{
			{Name: colorSchemeFeature, Value: colorSchemeValue(enabled)},
		},
	}.Call(d.page)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set dark mode: %v", err))
	}
	return successResult(fmt.Sprintf("Set %s mode", core.DarkModeStateName(enabled)), nil)
}

func (d *Driver) toggleDarkMode() *core.CommandResult {
	current, err := d.currentDarkMode()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to read dark mode: %v", err))
	}
	return d.applyDarkMode(!current)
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
	return successResult(fmt.Sprintf("Page is in %s mode", core.DarkModeStateName(want)), nil)
}

// currentDarkMode reports whether the page currently resolves
// prefers-color-scheme to dark, override or not.
func (d *Driver) currentDarkMode() (bool, error) {
	obj, err := d.page.Eval(`() => window.matchMedia('(prefers-color-scheme: dark)').matches`)
	if err != nil {
		return false, err
	}
	return obj.Value.Bool(), nil
}
