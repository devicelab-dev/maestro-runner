package wda

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/iosinstall"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/simulator"
)

// Tap commands

func (d *Driver) tapOn(step *flow.TapOnStep) *core.CommandResult {
	// Check if using Point WITHOUT selector (screen-relative tap)
	if step.Point != "" && step.Selector.IsEmpty() {
		return d.tapOnPointWithCoords(step.Point)
	}

	// A keyboard key name (Return, Delete, Space, …) is also the label of
	// ordinary buttons: an alert's Delete, a form's Return. Tap such an
	// element when one is on screen, and send the key only when none is and
	// a keyboard is up. Sending the key first made tapOn: Delete a backspace
	// that dismissed nothing and still reported success (#179).
	var info *core.ElementInfo
	var err error
	if keyChar := iosKeyboardKey(step.Selector.Text); keyChar != "" && step.Selector.ID == "" {
		if found, findErr := d.findElementForTap(step.Selector, true, keyboardKeyProbeMs); findErr == nil && found != nil {
			info = found
		} else if shown, _ := d.keyboardVisible(); shown {
			if err := d.client.SendKeys(keyChar, 0); err != nil {
				return errorResult(err, fmt.Sprintf("Failed to send key: %s", step.Selector.Text))
			}
			return successResult(fmt.Sprintf("Pressed keyboard key: %s", step.Selector.Text), nil)
		}
	}

	if info == nil {
		info, err = d.findElementForTap(step.Selector, step.Optional, step.TimeoutMs)
	}
	if err != nil {
		if step.Optional {
			return successResult("Optional element not found, skipping tap", nil)
		}
		return errorResult(err, fmt.Sprintf("Element not found: %s", selectorDesc(step.Selector)))
	}

	if info != nil && info.Class == systemAlertButtonClass {
		label := info.Text
		if err := d.answerAlert(func() error { return d.client.TapAlertButton(label) }); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to tap system alert button: %s", label))
		}
		return successResult(fmt.Sprintf("Tapped system alert button: %s", info.Text), info)
	}

	// If Point is specified WITH selector, tap at relative position within element bounds
	if step.Point != "" && info != nil && info.Bounds.Width > 0 {
		px, py, parseErr := core.ParsePointCoords(step.Point, info.Bounds.Width, info.Bounds.Height)
		if parseErr != nil {
			return errorResult(parseErr, "Invalid point coordinates")
		}
		x := float64(info.Bounds.X + px)
		y := float64(info.Bounds.Y + py)
		if err := d.client.Tap(x, y); err != nil {
			return errorResult(err, "Tap at relative point failed")
		}
		return successResult(fmt.Sprintf("Tapped at relative point (%.0f, %.0f) on element", x, y), info)
	}

	// If duration is set (or longPress: true), hold the press for that long.
	if step.DurationMs > 0 || step.LongPress {
		durationSec := float64(step.DurationMs) / 1000.0
		if durationSec <= 0 {
			durationSec = longPressSec
		}
		x := float64(info.Bounds.X + info.Bounds.Width/2)
		y := float64(info.Bounds.Y + info.Bounds.Height/2)
		x, y, info, err = d.aimClearOfKeyboard(step.Selector, info, x, y)
		if err != nil {
			return keyboardBlocked(step.Selector, err)
		}
		if err := d.client.LongPress(x, y, durationSec); err != nil {
			return errorResult(err, fmt.Sprintf("Press for %.2fs failed", durationSec))
		}
		return successResult("Pressed element", info)
	}

	// Determine if element is a text field (needs focus verification)
	isTextField := strings.Contains(info.Class, "TextField")

	// Strategy: a coordinate tap at the element's on-screen centre, as Maestro
	// taps on iOS; WDA's element click is the fallback. The element click
	// reported success for taps that did nothing — a menu item, a sheet
	// button, a settings row — where a touch at the same spot works.
	x, y, onScreen := d.tapPoint(info.Bounds)
	if !onScreen {
		// Off screen usually means the element went stale: during a push the
		// lookup can resolve to the outgoing screen's copy, whose bounds
		// point at that screen, off the edge (x = -25). Look it up again.
		if fresh, findErr := d.findElementForTap(step.Selector, true, staleRefindMs); findErr == nil && fresh != nil {
			info = fresh
			x, y, onScreen = d.tapPoint(info.Bounds)
		}
	}
	if onScreen {
		x, y, info, err = d.aimClearOfKeyboard(step.Selector, info, x, y)
		if err != nil {
			return keyboardBlocked(step.Selector, err)
		}
		isTextField = strings.Contains(info.Class, "TextField")
	}

	tapped := false
	if onScreen {
		if err := d.client.Tap(x, y); err == nil {
			tapped = true
			// A text field must end up focused; if the touch missed it,
			// let the element click try.
			if isTextField {
				time.Sleep(100 * time.Millisecond)
				if _, err := d.client.GetActiveElement(); err != nil {
					tapped = false
				}
			}
		}
	}
	if !tapped && info.ID != "" {
		if err := d.client.ElementClick(info.ID); err == nil {
			tapped = true
		}
	}
	if !tapped {
		if !onScreen {
			return errorResult(fmt.Errorf("element is not on screen: bounds (%d,%d %dx%d)",
				info.Bounds.X, info.Bounds.Y, info.Bounds.Width, info.Bounds.Height),
				fmt.Sprintf("Element not on screen: %s", selectorDesc(step.Selector)))
		}
		return errorResult(fmt.Errorf("tap at (%.0f, %.0f) failed", x, y), "Tap failed")
	}

	return successResult("Tapped element", info)
}

const (
	// keyboardKeyProbeMs gives a key-named tapOn one look for an element
	// with that label (an alert's Delete is already up when the step runs)
	// before treating the name as a keyboard key.
	keyboardKeyProbeMs = 1
	// staleRefindMs bounds the second lookup after a failed element click.
	staleRefindMs = 2000
	// longPressSec is how long a long press holds without a duration: 3 s,
	// as Maestro's iOS driver holds one (IOSDriver.kt:158-162).
	longPressSec = 3.0
)

// tapPoint is the centre of the part of b that is on screen, so a tap never
// goes to a point off the display: a coordinate tap WDA accepts anywhere,
// and an element partly outside the viewport, or taller than it, has its
// centre outside what can be touched. onScreen is false when no part of b is
// visible. Without a screen size the plain centre is used.
func (d *Driver) tapPoint(b core.Bounds) (x, y float64, onScreen bool) {
	sw, sh, err := d.screenSize()
	if err != nil {
		return float64(b.X + b.Width/2), float64(b.Y + b.Height/2), true
	}
	left, top := max(b.X, 0), max(b.Y, 0)
	right, bottom := min(b.X+b.Width, sw), min(b.Y+b.Height, sh)
	if right <= left || bottom <= top {
		return 0, 0, false
	}
	return float64(left+right) / 2, float64(top+bottom) / 2, true
}

// keyboardRefindMs bounds the lookup of a tap's target after the keyboard
// that covered it was hidden.
const keyboardRefindMs = 2000

// aimClearOfKeyboard returns where to tap info's element, planned at (x, y),
// so the touch does not press a key: when the software keyboard covers that
// point it hides the keyboard and looks sel up again, then aims at the part
// of the element above the keyboard if it is still covered, else fails
// (core.KeyboardGuard). It asks for the keyboard only after a step that may
// have left it up. The element returned is the one last found.
func (d *Driver) aimClearOfKeyboard(sel flow.Selector, info *core.ElementInfo, x, y float64) (float64, float64, *core.ElementInfo, error) {
	if !d.keyboardMayBeUp || core.IsIOSKeyboardType(info.Class) {
		return x, y, info, nil
	}
	target := info.Bounds
	guard := core.KeyboardGuard{
		Keyboard: func() (*core.Bounds, error) {
			kb, err := d.keyboardFrame()
			if err == nil && kb == nil {
				d.keyboardMayBeUp = false
			}
			return kb, err
		},
		OnKeyboard: func() bool { return d.onKeyboard(target) },
		Hide:       func() { d.hideKeyboard(&flow.HideKeyboardStep{}) },
		Refind: func() (core.Bounds, float64, float64, bool) {
			fresh, err := d.findElementForTap(sel, true, keyboardRefindMs)
			if err != nil || fresh == nil {
				return core.Bounds{}, 0, 0, false
			}
			fx, fy, ok := d.tapPoint(fresh.Bounds)
			if ok {
				info = fresh
			}
			return fresh.Bounds, fx, fy, ok
		},
	}
	tx, ty, _, err := guard.Aim(target, x, y)
	return tx, ty, info, err
}

// onKeyboard reports whether the element with bounds b belongs to the
// keyboard (a key, its return button), read from the page source; false when
// the source cannot be read.
func (d *Driver) onKeyboard(b core.Bounds) bool {
	src, err := d.client.LookupSource()
	if err != nil {
		return false
	}
	elems, err := ParsePageSource(src)
	if err != nil {
		return false
	}
	for _, e := range elems {
		if e.Bounds != b {
			continue
		}
		for p := e; p != nil; p = p.Parent {
			if p.Type == "XCUIElementTypeKeyboard" {
				return true
			}
		}
	}
	return false
}

// keyboardBlocked is the result of a tap whose target the keyboard covers.
func keyboardBlocked(sel flow.Selector, err error) *core.CommandResult {
	return errorResult(err, fmt.Sprintf("%s is under the keyboard and could not be tapped: %v", selectorDesc(sel), err))
}

// dragAndDrop long-presses the from-target, then drags it onto the to-target.
// The hold is what makes reorder UIs lift the item; XCUITest paces the move
// itself, so the step's Duration (move time) has no effect on this driver.
func (d *Driver) dragAndDrop(step *flow.DragAndDropStep) *core.CommandResult {
	fromX, fromY, fromInfo, err := d.resolveDragPoint(step.From, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("dragAndDrop: from target not resolved: %v", err))
	}
	toX, toY, _, err := d.resolveDragPoint(step.To, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("dragAndDrop: to target not resolved: %v", err))
	}

	holdSec := float64(step.HoldDuration) / 1000.0
	if holdSec <= 0 {
		holdSec = 1.0
	}
	if err := d.client.DragFromTo(fromX, fromY, toX, toY, holdSec); err != nil {
		return errorResult(err, "Drag failed")
	}
	return successResult(fmt.Sprintf("Dragged (%.0f, %.0f) → (%.0f, %.0f)", fromX, fromY, toX, toY), fromInfo)
}

// resolveDragPoint turns a drag endpoint into screen coordinates: a bare
// point resolves against the screen, a selector resolves to its center, and
// a selector with a point resolves the point within the element's bounds —
// the same rules tapOn applies.
func (d *Driver) resolveDragPoint(sel flow.Selector, optional bool, timeoutMs int) (float64, float64, *core.ElementInfo, error) {
	if sel.IsEmpty() {
		if sel.Point == "" {
			return 0, 0, nil, fmt.Errorf("a selector or point is required")
		}
		w, h, err := d.screenSize()
		if err != nil {
			return 0, 0, nil, fmt.Errorf("screen size unavailable for point %q: %w", sel.Point, err)
		}
		x, y, err := core.ParsePointCoords(sel.Point, w, h)
		if err != nil {
			return 0, 0, nil, err
		}
		return float64(x), float64(y), nil, nil
	}

	info, err := d.findElementForTap(sel, optional, timeoutMs)
	if err != nil {
		return 0, 0, nil, err
	}
	if sel.Point != "" && info.Bounds.Width > 0 {
		px, py, perr := core.ParsePointCoords(sel.Point, info.Bounds.Width, info.Bounds.Height)
		if perr != nil {
			return 0, 0, nil, perr
		}
		return float64(info.Bounds.X + px), float64(info.Bounds.Y + py), info, nil
	}
	return float64(info.Bounds.X + info.Bounds.Width/2), float64(info.Bounds.Y + info.Bounds.Height/2), info, nil
}

// tapOnPointWithCoords handles point-based tap with either percentage ("85%, 50%") or absolute ("123, 456") coordinates.
func (d *Driver) tapOnPointWithCoords(point string) *core.CommandResult {
	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, "Failed to get screen size")
	}

	x, y, err := core.ParsePointCoords(point, width, height)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid point coordinates: %s", point))
	}

	if err := d.client.Tap(float64(x), float64(y)); err != nil {
		return errorResult(err, "Tap at point failed")
	}

	return successResult(fmt.Sprintf("Tapped at (%d, %d)", x, y), nil)
}

func (d *Driver) doubleTapOn(step *flow.DoubleTapOnStep) *core.CommandResult {
	info, err := d.findElementForTap(step.Selector, false, step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Element not found: %s", selectorDesc(step.Selector)))
	}

	px, py, perr := core.PointInBounds(step.Selector.Point, info.Bounds)
	if perr != nil {
		return errorResult(perr, fmt.Sprintf("Invalid point coordinates: %v", perr))
	}
	x, y := float64(px), float64(py)
	if step.Selector.Point == "" {
		if x, y, info, err = d.aimClearOfKeyboard(step.Selector, info, x, y); err != nil {
			return keyboardBlocked(step.Selector, err)
		}
	}

	if err := d.client.DoubleTap(x, y); err != nil {
		return errorResult(err, "Double tap failed")
	}

	return successResult("Double tapped element", info)
}

func (d *Driver) longPressOn(step *flow.LongPressOnStep) *core.CommandResult {
	info, err := d.findElementForTap(step.Selector, false, step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Element not found: %s", selectorDesc(step.Selector)))
	}

	px, py, perr := core.PointInBounds(step.Selector.Point, info.Bounds)
	if perr != nil {
		return errorResult(perr, fmt.Sprintf("Invalid point coordinates: %v", perr))
	}
	x, y := float64(px), float64(py)
	if step.Selector.Point == "" {
		if x, y, info, err = d.aimClearOfKeyboard(step.Selector, info, x, y); err != nil {
			return keyboardBlocked(step.Selector, err)
		}
	}

	duration := float64(step.DurationMs) / 1000.0
	if duration <= 0 {
		duration = longPressSec
	}

	if err := d.client.LongPress(x, y, duration); err != nil {
		return errorResult(err, "Long press failed")
	}

	return successResult("Long pressed element", info)
}

func (d *Driver) tapOnPoint(step *flow.TapOnPointStep) *core.CommandResult {
	var x, y float64

	// Handle Point field (percentage or absolute coordinates)
	if step.Point != "" {
		width, height, err := d.screenSize()
		if err != nil {
			return errorResult(err, "Failed to get screen size")
		}
		px, py, err := core.ParsePointCoords(step.Point, width, height)
		if err != nil {
			return errorResult(err, "Invalid point format")
		}
		x = float64(px)
		y = float64(py)
	} else {
		x = float64(step.X)
		y = float64(step.Y)
	}

	if step.DurationMs > 0 || step.LongPress {
		durationSec := float64(step.DurationMs) / 1000.0
		if durationSec <= 0 {
			durationSec = longPressSec
		}
		if err := d.client.LongPress(x, y, durationSec); err != nil {
			return errorResult(err, fmt.Sprintf("Press at point for %.2fs failed", durationSec))
		}
		return successResult(fmt.Sprintf("Pressed at (%.0f, %.0f)", x, y), nil)
	}

	if err := d.client.Tap(x, y); err != nil {
		return errorResult(err, "Tap on point failed")
	}

	return successResult(fmt.Sprintf("Tapped at (%.0f, %.0f)", x, y), nil)
}

// Assert commands

func (d *Driver) assertVisible(step *flow.AssertVisibleStep) *core.CommandResult {
	if want, has, err := step.ExpectedCount(); err != nil {
		return errorResult(err, err.Error())
	} else if has {
		return d.assertVisibleCount(step, want)
	}

	info, err := d.findElement(step.Selector, step.IsOptional(), step.TimeoutMs)
	if err != nil {
		if axServerDown(err) {
			return errorResult(err, fmt.Sprintf("Element not visible: %s: %v", selectorDesc(step.Selector), err))
		}
		return errorResult(err, fmt.Sprintf("Element not visible: %s", selectorDesc(step.Selector)))
	}

	msg := "Element is visible"
	if info != nil && info.MatchNote != "" {
		msg = "Element is visible (" + info.MatchNote + ")"
	}
	return successResult(msg, info)
}

// assertVisibleCount asserts that the selector matches exactly `want` visible
// elements. Counting needs the full page source (WDA's native find returns a
// single match), so this polls one snapshot per tick — the way assertNotVisible
// polls — until the expected count is observed or the deadline passes.
func (d *Driver) assertVisibleCount(step *flow.AssertVisibleStep, want int) *core.CommandResult {
	if step.Selector.HasRelativeSelector() {
		err := fmt.Errorf("count cannot be combined with relative selectors (below/above/childOf/…)")
		return errorResult(err, err.Error())
	}

	timeout := d.calculateTimeout(step.IsOptional(), step.TimeoutMs)
	ctx, cancel := context.WithTimeout(d.parentContext(), timeout)
	defer cancel()

	// lastSeen distinguishes "counted the wrong number" from "never managed to
	// read the screen" — the two need different failure messages.
	lastSeen := -1
	var lastErr error
	for {
		select {
		case <-ctx.Done():
			if lastSeen < 0 {
				if lastErr == nil {
					lastErr = ctx.Err()
				}
				return errorResult(lastErr, fmt.Sprintf(
					"Expected %d visible matches of %s, but could not read the screen: %v",
					want, selectorDesc(step.Selector), lastErr))
			}
			return errorResult(
				fmt.Errorf("expected %d matches, found %d", want, lastSeen),
				fmt.Sprintf("Expected %d visible matches of %s, found %d",
					want, selectorDesc(step.Selector), lastSeen))
		default:
			n, err := d.countVisibleMatchesOnce(step.Selector)
			if err != nil {
				lastErr = err
			} else {
				lastSeen = n
				if n == want {
					return successResult(fmt.Sprintf("%d elements visible", n), nil)
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}

// countVisibleMatchesOnce takes one page-source snapshot and counts the
// selector's visible matches.
func (d *Driver) countVisibleMatchesOnce(sel flow.Selector) (int, error) {
	pageSource, err := d.client.LookupSource()
	if err != nil {
		return 0, err
	}
	allElements, err := ParsePageSource(pageSource)
	if err != nil {
		return 0, err
	}
	w, h := 0, 0
	if sw, sh, sizeErr := d.screenSize(); sizeErr == nil {
		w, h = sw, sh
	}
	return CountVisibleMatches(allElements, sel, w, h), nil
}

func (d *Driver) assertNotVisible(step *flow.AssertNotVisibleStep) *core.CommandResult {
	// Poll with quick checks, waiting for element to disappear.
	// Each check is a single lookup (no retries). If a lookup reads the
	// screen and finds no match, we pass immediately. A lookup that could not
	// read the screen proves nothing, so polling goes on, as it does while the
	// element is still visible, and the step fails at timeout.
	timeoutMs := step.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}

	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	pollInterval := 500 * time.Millisecond

	for {
		info, err := d.findElementOnce(step.Selector)
		if isNotFound(err) || (err == nil && info == nil) {
			return successResult("Element is not visible", nil)
		}

		if time.Now().After(deadline) || axServerDown(err) {
			if err != nil {
				return errorResult(err, fmt.Sprintf("Could not check that %s is not visible: %v", selectorDesc(step.Selector), err))
			}
			return errorResult(fmt.Errorf("element is visible"), fmt.Sprintf("Element should not be visible: %s", selectorDesc(step.Selector)))
		}

		time.Sleep(pollInterval)
	}
}

// Input commands

func (d *Driver) inputText(step *flow.InputTextStep) *core.CommandResult {
	text := step.Text
	// Empty text (often a blank line from a script-split value) types
	// nothing and passes, as in Maestro.
	if text == "" {
		return successResult("Nothing to input (empty text)", nil)
	}

	// Check for non-ASCII characters (may cause input issues on some devices)
	unicodeWarning := ""
	if core.HasNonASCII(text) {
		unicodeWarning = " (warning: non-ASCII characters may not input correctly)"
	}

	// If selector provided, find the element and type directly into it
	if !step.Selector.IsEmpty() {
		info, err := d.findElement(step.Selector, step.IsOptional(), step.TimeoutMs)
		if err != nil {
			return errorResult(err, fmt.Sprintf("Element not found: %s", selectorDesc(step.Selector)))
		}
		// If we have element ID, send keys directly to the element.
		//
		// A failure here is not fatal: the resolved element may not accept keys
		// directly — an accessibility-collapsed container publishes as Other,
		// and WDA rejects send-keys on a non-text element — while the field
		// inside it types perfectly well once focused. So fall through to the
		// tap-and-type path rather than failing the step outright (#143).
		if info.ID != "" {
			// Read the field first so a dropped character is detectable after
			// typing — WDA's XCUITest typing can silently lose characters when
			// the app janks, notably digits in Expo/React Native fields.
			before, _ := d.client.ElementText(info.ID)
			if err := d.client.ElementSendKeys(info.ID, text, d.typingFrequency); err == nil {
				field := core.TextFieldFuncs(
					func() (string, error) { return d.client.ElementText(info.ID) },
					func(s string) error { return d.client.ElementSendKeys(info.ID, s, d.typingFrequency) },
					func() error { return d.client.ElementClear(info.ID) },
				)
				note := core.ConfirmTypedText(field, text, before, step.Retypes(), logger.Warn)
				return successResult(fmt.Sprintf("Entered text: %s%s%s", text, unicodeWarning, note), info)
			}
		}
		// Fallback: tap to focus first
		x := float64(info.Bounds.X + info.Bounds.Width/2)
		y := float64(info.Bounds.Y + info.Bounds.Height/2)
		if err := d.client.Tap(x, y); err != nil {
			return errorResult(err, "Failed to tap element before input")
		}
		time.Sleep(100 * time.Millisecond) // Wait for focus
	}

	// Wait for the keyboard to be ready, mirroring the wait in original
	// Maestro's InputTextRouteHandler.swift.
	//
	// Nothing to type into means these keys have nowhere to land, and typing
	// anyway is how text ends up somewhere other than the field the flow named
	// while the step still reports success — the failure #139 chased on
	// Android. Fail here instead, where the cause is still legible.
	focusedID, ok, observed := d.waitForTypingTarget()
	if !ok {
		err := fmt.Errorf("no keyboard appeared and no element took keyboard focus within 1s (%s)", observed)
		return errorResult(err, "inputText: "+err.Error()+
			" — the text would have been typed with nothing focused; check that the preceding tap focused a text field")
	}

	// Read the focused field first, as the element-scoped path above does, so
	// what typing did to it can be checked afterwards (see focusedReadBack).
	before := ""
	if focusedID != "" {
		before, _ = d.client.ElementText(focusedID)
	}

	if err := d.client.SendKeys(text, d.typingFrequency); err != nil {
		return errorResult(err, "Input text failed")
	}

	note := d.focusedReadBack(focusedID, text, before, step.Retypes())
	return successResult(fmt.Sprintf("Entered text: %s%s%s", text, unicodeWarning, note), nil)
}

// focusedReadBack reads the field that had focus before typing and retypes
// characters that went missing, through the same check as typing into an
// element (core.ConfirmTypedText). It returns the note for the step result.
//
// It reads nothing back, and so never retypes, when what the field holds is
// not expected to be what was typed:
//
//   - The text has a newline or a tab. A single-line field takes "\n" as
//     submit and "\t" as next, so "query\n" leaves "query" behind, and
//     retyping would submit a second time.
//   - Focus has moved to another element. A field that hands focus on as it
//     fills (one-digit code boxes, split date or card fields) holds only its
//     own part of the text; the rest went to the fields after it.
//   - The field gained a character that was not typed. A mask or a formatter
//     inserted it ("12/20" after "122025" in a MM/YY field, a smart dash),
//     and retyping gives the same result. Only a field that holds what was
//     typed with characters missing, wherever they went missing, is retyped.
//     A max length that cuts the text short looks the same, and gets one
//     retype that leaves the same value and a warning in the step's message.
func (d *Driver) focusedReadBack(focusedID, text, before string, retype bool) string {
	if focusedID == "" || strings.ContainsAny(text, "\n\t") {
		return ""
	}
	if afterID, err := d.client.GetActiveElement(); err != nil || afterID != focusedID {
		return ""
	}
	after, err := d.client.ElementText(focusedID)
	if err != nil || !onlyDropped(text, before, after) {
		return ""
	}
	read := false
	field := core.TextFieldFuncs(
		func() (string, error) {
			// The first read is the one just taken; later ones, after a
			// retype, go to the device.
			if !read {
				read = true
				return after, nil
			}
			return d.client.ElementText(focusedID)
		},
		func(s string) error { return d.client.ElementSendKeys(focusedID, s, d.typingFrequency) },
		func() error { return d.client.ElementClear(focusedID) },
	)
	return core.ConfirmTypedText(field, text, before, retype, logger.Warn)
}

// onlyDropped reports whether typing text into a field that held before left
// it holding text with characters missing and nothing added: every character
// the field gained appears in text, in order. Typing appends, so text the
// field held before stays in front of what was typed.
func onlyDropped(text, before, after string) bool {
	gained := after
	if before != "" && strings.HasPrefix(after, before) {
		gained = strings.TrimPrefix(after, before)
	}
	rest := []rune(text)
	for _, r := range gained {
		i := 0
		for i < len(rest) && rest[i] != r {
			i++
		}
		if i == len(rest) {
			return false
		}
		rest = rest[i+1:]
	}
	return true
}

// waitForTypingTarget polls up to about a second for evidence that typed keys
// have somewhere to land, and reports whether it found any.
//
// Two signals count, and either alone is sufficient:
//
//   - an element reporting keyboard focus, via /element/active
//   - the software keyboard being on screen — iOS does not raise it unless
//     something holds first responder
//
// The keyboard signal is what makes this work on accessibility-collapsed
// hierarchies. When a container is itself marked as an accessibility element —
// a React Native View carrying `accessible` or an accessibilityLabel wrapped
// around a TextInput — iOS publishes only the parent, typed Other with the
// merged label, and no descendant reports hasKeyboardFocus. /element/active
// resolves through that property, so it finds nothing even though the field is
// genuinely focused and SendKeys reaches it. Requiring an active element
// therefore rejected flows that had always worked (#143); requiring only that
// *something* can receive the keys keeps the #139 protection without depending
// on the field being individually addressable.
// It returns the id of the element holding keyboard focus, or "" when only the
// keyboard was seen, and a short description of what it last observed when it
// finds nothing. Both signals failing is ambiguous from the outside — a query that
// errored looks exactly like one that legitimately reported nothing focused —
// and that ambiguity is what made the original report of #143 hard to act on.
// Saying which happened, and why, turns the next such report into a diagnosis.
func (d *Driver) waitForTypingTarget() (string, bool, string) {
	var observed string
	for i := 0; i < 5; i++ {
		if i > 0 {
			time.Sleep(200 * time.Millisecond)
		}

		// GetActiveElement reports "nothing is focused" as an error rather than
		// an empty id, and another caller depends on that, so the reason is
		// carried through as-is instead of being reinterpreted here.
		elemID, err := d.client.GetActiveElement()
		switch {
		case err == nil && elemID != "":
			return elemID, true, ""
		case err != nil:
			observed = fmt.Sprintf("active element unavailable (%v)", err)
		default:
			observed = "active element unavailable (empty reference)"
		}

		visible, kbErr := d.keyboardVisible()
		if visible {
			return "", true, ""
		}
		if kbErr != nil {
			observed += fmt.Sprintf("; keyboard query failed (%v)", kbErr)
		} else {
			observed += "; keyboard not on screen"
		}
	}
	return "", false, observed
}

// keyboardVisible reports whether the software keyboard is on screen.
func (d *Driver) keyboardVisible() (bool, error) {
	ids, err := d.client.FindElements("class chain", "**/XCUIElementTypeKeyboard")
	if err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

func (d *Driver) eraseText(step *flow.EraseTextStep) *core.CommandResult {
	chars := step.Characters
	if chars == 0 {
		chars = 50 // default
	}

	// Try optimized approach first (Clear or text replacement)
	// This is much faster than sending delete keys (3 HTTP calls vs N characters)
	elemID, err := d.client.GetActiveElement()
	if err == nil && elemID != "" {
		// Got active element - try to read its text
		currentText, textErr := d.client.ElementText(elemID)
		if textErr == nil && chars < len([]rune(currentText)) && d.showsPlaceholder(elemID, currentText) {
			// WDA reads an empty field's placeholder as its text: keeping
			// "the rest" of it would type the placeholder into the field.
			currentText = ""
		}
		if textErr == nil {
			textLen := len([]rune(currentText)) // Use runes for proper Unicode handling

			// Case 1: Erase all text (or more than exists) - just Clear() in one shot
			if chars >= textLen || textLen == 0 {
				if clearErr := d.client.ElementClear(elemID); clearErr == nil {
					return successResult(fmt.Sprintf("Cleared %d characters", textLen), nil)
				}
				// Clear failed, fall through to delete key approach
			} else {
				// Case 2: Erase N chars from end - use text replacement
				runes := []rune(currentText)
				remaining := string(runes[:textLen-chars])

				if clearErr := d.client.ElementClear(elemID); clearErr == nil {
					if remaining != "" {
						if sendErr := d.client.SendKeys(remaining, d.typingFrequency); sendErr == nil {
							return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
						}
						// SendKeys failed, fall through to delete key approach
					} else {
						// Remaining text is empty, Clear() already did the job
						return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
					}
				}
				// Clear failed, fall through to delete key approach
			}
		}
		// ElementText failed (e.g., secure text field), fall through to delete key approach
	}
	// GetActiveElement failed, fall through to delete key approach

	// Fallback: Send all delete keys in a single request
	// WDA supports sending multiple backspace characters at once
	deleteStr := strings.Repeat("\b", chars)
	if err := d.client.SendKeys(deleteStr, d.typingFrequency); err != nil {
		return errorResult(err, "Erase text failed")
	}

	return successResult(fmt.Sprintf("Erased %d characters", chars), nil)
}

// showsPlaceholder reports whether text, read from an element, is its
// placeholder: WDA's text of an empty text field is the placeholder.
func (d *Driver) showsPlaceholder(elemID, text string) bool {
	placeholder, err := d.client.ElementAttribute(elemID, "placeholderValue")
	return err == nil && placeholder != "" && placeholder == text
}

// keyboardFrame returns the software keyboard's frame, nil when none is on
// screen.
func (d *Driver) keyboardFrame() (*core.Bounds, error) {
	ids, err := d.client.FindElements("class chain", "**/XCUIElementTypeKeyboard")
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	x, y, w, h, err := d.client.ElementRect(ids[0])
	if err != nil {
		return nil, err
	}
	if w <= 0 || h <= 0 {
		return nil, nil
	}
	return &core.Bounds{X: x, Y: y, Width: w, Height: h}, nil
}

// hideKeyboard dismisses the software keyboard the way Maestro's iOS driver
// does: two short drags (up, then left) that a scroll view turns into a
// dismissal. It no longer presses return, which in a form submits it or
// closes the screen. With no keyboard up it does nothing, as in Maestro. A
// keyboard that will not go is left up, and the step still passes, as in
// Maestro.
func (d *Driver) hideKeyboard(step *flow.HideKeyboardStep) *core.CommandResult {
	kb, err := d.keyboardFrame()
	if err == nil && kb == nil {
		d.keyboardMayBeUp = false
		return successResult("No keyboard to hide", nil)
	}
	if d.dismissKeyboard(kb) {
		d.keyboardMayBeUp = false
		return successResult("Keyboard hidden", nil)
	}
	logger.Info("[wda] hideKeyboard: the keyboard is still visible after the dismiss drags")
	return successResult("Keyboard still visible (not dismissible here)", nil)
}

const (
	// keyboardDragMs is how long each dismissing drag moves: Maestro's 50 ms.
	keyboardDragMs = 50
	// keyboardDragFraction is each drag's length as a share of the screen:
	// Maestro's 3%.
	keyboardDragFraction = 0.03
)

// keyboardDragPause is how long the keyboard gets to go after each drag.
var keyboardDragPause = 300 * time.Millisecond

// dismissKeyboard makes Maestro's two keyboard-dismissing drags and reports
// whether the keyboard went. kb is the keyboard's frame, nil when unknown.
// Maestro starts them at the exact centre of the screen, where a 50 ms drag
// still presses the control under it; they start at the point nearest the
// centre that no control covers (core.KeyboardDragStart). With no such point
// the keyboard stays. When the screen cannot be read, the centre is used, as
// in Maestro.
func (d *Driver) dismissKeyboard(kb *core.Bounds) bool {
	w, h, err := d.screenSize()
	if err != nil {
		return false
	}
	keyboardTop := h
	if kb != nil {
		keyboardTop = kb.Y
	}
	sx, sy, ok := w/2, h/2, true
	if src, err := d.client.LookupSource(); err == nil {
		if elems, err := ParsePageSource(src); err == nil {
			elems = FilterOutOfBounds(elems, w, h)
			nodes := make([]core.ScreenNode, 0, len(elems))
			for _, e := range elems {
				if kb == nil && e.Type == "XCUIElementTypeKeyboard" && e.Bounds.Height > 0 {
					keyboardTop = e.Bounds.Y
				}
				nodes = append(nodes, core.ScreenNode{Type: e.Type, Bounds: e.Bounds, Leaf: len(e.Children) == 0})
			}
			sx, sy, ok = core.KeyboardDragStart(nodes, w, h, keyboardTop)
		}
	}
	if !ok {
		logger.Debug("[wda] hideKeyboard: no point clear of controls to start the dismiss drags")
		return false
	}
	x, y := float64(sx), float64(sy)
	ends := [][2]float64{
		{x, y - float64(h)*keyboardDragFraction},
		{x - float64(w)*keyboardDragFraction, y},
	}
	for _, end := range ends {
		if err := d.client.Flick(x, y, end[0], end[1], keyboardDragMs); err != nil {
			return false
		}
		time.Sleep(keyboardDragPause)
		if visible, err := d.keyboardVisible(); err == nil && !visible {
			return true
		}
	}
	return false
}

func (d *Driver) acceptAlert(step *flow.AcceptAlertStep) *core.CommandResult {
	return d.waitForAlert(step.TimeoutMs, true)
}

func (d *Driver) dismissAlert(step *flow.DismissAlertStep) *core.CommandResult {
	return d.waitForAlert(step.TimeoutMs, false)
}

// waitForAlert polls for a system alert and accepts/dismisses it.
// If no alert appears within the timeout, succeeds silently.
func (d *Driver) waitForAlert(timeoutMs int, accept bool) *core.CommandResult {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond
	ctx, cancel := context.WithTimeout(d.parentContext(), timeout)
	defer cancel()

	action := "accept"
	if !accept {
		action = "dismiss"
	}

	for {
		select {
		case <-ctx.Done():
			return successResult(fmt.Sprintf("No alert to %s", action), nil)
		default:
			answer := d.client.DismissAlert
			if accept {
				answer = d.client.AcceptAlert
			}
			if _, err := d.client.AlertText(); err == nil {
				if err := d.answerAlert(answer); err != nil {
					return errorResult(err, fmt.Sprintf("Failed to %s alert", action))
				}
				return successResult(fmt.Sprintf("Alert %sed", action), nil)
			}
			// /alert/text has failed: either no alert yet, or WDA can't read
			// one it could still answer, as before.
			if err := answer(); err == nil {
				return successResult(fmt.Sprintf("Alert %sed", action), nil)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}

func (d *Driver) inputRandom(step *flow.InputRandomStep) *core.CommandResult {
	length := step.Length
	if length <= 0 {
		length = 10 // default
	}

	// Generate random data based on DataType
	var text string
	dataType := strings.ToUpper(step.DataType)
	switch dataType {
	case "EMAIL":
		text = randomEmail()
	case "NUMBER":
		text = randomNumber(length)
	case "PERSON_NAME":
		text = randomPersonName()
	default: // "TEXT" or empty
		text = randomString(length)
	}

	if err := d.client.SendKeys(text, d.typingFrequency); err != nil {
		return errorResult(err, "Input random text failed")
	}

	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Entered random %s: %s", dataType, text),
		Data:    text,
	}
}

// Scroll/Swipe commands

// What Maestro uses on iOS when the flow says nothing. The duration is how long
// the finger rests at the end of the swipe before it lifts (Client.Swipe), so
// a shorter one leaves more of a fling.
const (
	maestroSwipeRestMs             = 400 // swipe
	maestroScrollRestMs            = 333 // scroll
	maestroScrollUntilVisibleSpeed = 40  // scrollUntilVisible: a 601 ms rest
)

// swipeRestSec is a swipe step's `duration:` in seconds, or Maestro's default.
func swipeRestSec(durationMs int) float64 {
	if durationMs <= 0 {
		durationMs = maestroSwipeRestMs
	}
	return float64(durationMs) / 1000.0
}

func (d *Driver) scroll(step *flow.ScrollStep) *core.CommandResult {
	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, "Failed to get screen size")
	}

	w, h := float64(width), float64(height)
	centerX, centerY := w/2, h/2

	// Scroll direction = content movement direction
	// "scroll down" means reveal content below, which requires swiping UP
	// Maestro: ScrollDirection.DOWN -> SwipeDirection.UP. Like Maestro's iOS
	// driver, the swipe starts at the centre and ends 10% from the edge.
	var fromX, fromY, toX, toY float64
	dir := strings.ToLower(step.Direction)
	switch dir {
	case "up":
		// Scroll up = reveal top content = swipe DOWN
		fromX, fromY, toX, toY = centerX, centerY, centerX, h*0.9
	case "down":
		// Scroll down = reveal bottom content = swipe UP
		fromX, fromY, toX, toY = centerX, centerY, centerX, h*0.1
	case "left":
		// Scroll left = reveal left content = swipe RIGHT
		fromX, fromY, toX, toY = centerX, centerY, w*0.9, centerY
	case "right":
		// Scroll right = reveal right content = swipe LEFT
		fromX, fromY, toX, toY = centerX, centerY, w*0.1, centerY
	default:
		return errorResult(fmt.Errorf("invalid direction: %s", step.Direction), "Invalid scroll direction")
	}

	// The Maestro speed inverts to a duration: how long the finger rests at
	// the end before lifting (Maestro's swipe shape), so a slow scroll does
	// not fling. Was hardcoded 0.3s, so `speed:` was silently dropped (#165).
	durationSec := float64(core.ScrollDurationOrDefault(step.Speed, maestroScrollRestMs)) / 1000.0
	if err := d.client.Swipe(fromX, fromY, toX, toY, durationSec); err != nil {
		return errorResult(err, "Scroll failed")
	}

	return successResult(fmt.Sprintf("Scrolled %s", step.Direction), nil)
}

func (d *Driver) scrollUntilVisible(step *flow.ScrollUntilVisibleStep) *core.CommandResult {
	// `from:` confines the scroll to a container. Only the UIAutomator2 driver
	// implements it so far; refusing here is better than silently scrolling the
	// whole screen and leaving the flow author to wonder why.
	if !step.From.IsEmpty() {
		return errorResult(fmt.Errorf("unsupported option"), "scrollUntilVisible `from:` is not supported on this driver yet — it currently works on the uiautomator2 driver")
	}

	direction := strings.ToLower(step.Direction)
	if direction == "" {
		direction = "down"
	}

	// Like Maestro, the timeout is the budget; a scroll count caps it only
	// when the flow sets one.
	maxScrolls := math.MaxInt
	if step.MaxScrolls > 0 {
		maxScrolls = step.MaxScrolls
	}
	timeout := core.ScrollUntilVisibleDefaultTimeout
	if step.TimeoutMs > 0 {
		timeout = time.Duration(step.TimeoutMs) * time.Millisecond
	}
	deadline := time.Now().Add(timeout)

	// Stop early when the surface stops moving — a target that is not in the
	// list should not cost every scroll the step allows.
	var progress core.ScrollProgress
	// centerElement: a visible element keeps the scroll going until it is
	// near the middle. shown is the last match that was already visible
	// enough, accepted if the list ends or the scrolls run out first.
	var centering core.Centering
	var shown *core.ElementInfo

	for i := 0; i < maxScrolls && time.Now().Before(deadline); i++ {
		// A cancelled run stops here: with a timeout of its own the step
		// would otherwise swipe on a still screen until that timeout.
		if err := d.parentContext().Err(); err != nil {
			return errorResult(fmt.Errorf("scroll cancelled: %w", err), "")
		}
		info, err := d.findElement(step.Element, true, 1000)
		if err == nil && info != nil {
			// Found in the tree is not enough: an element half-hidden behind
			// the fold satisfies a bare find, and the tap that follows lands
			// wrong. Keep scrolling until enough of it is actually on screen.
			// With no screen size to compare against, accept the find as before.
			w, h, sizeErr := d.screenSize()
			centred := false
			if sizeErr == nil {
				if decided, done := centering.Check(step.CenterElement, info.Bounds, direction, w, h); decided {
					if done {
						return successResult("Element centred after scrolling", info)
					}
					if core.MeetsVisibility(info.Bounds, w, h, step.VisibilityPercentage) {
						shown = info
					}
					centred = true // still centring: scroll again below
				}
			}
			if !centred && (sizeErr != nil || core.MeetsVisibility(info.Bounds, w, h, step.VisibilityPercentage)) {
				return successResult("Element found after scrolling", info)
			}
			// The WDA query returns the first match in tree order, which can
			// be a copy that never comes on screen (DDG's home page parks a
			// hidden "Terms of Service" off the right edge, ahead of the
			// footer link). The page source drops out-of-bounds elements
			// first, as Maestro does, so ask it for a match on screen.
			if sizeErr == nil && !centred {
				if onScreen, psErr := d.findElementByPageSourceOnce(step.Element); psErr == nil && onScreen != nil &&
					core.MeetsVisibility(onScreen.Bounds, w, h, step.VisibilityPercentage) {
					return successResult("Element found after scrolling", onScreen)
				}
			}
		}

		// Scroll, then wait for the content to come to rest, as Maestro does
		// after every swipe: the find above must not look at a list that is
		// still coasting. The settled screenshot's hash doubles as the
		// progress check — the same picture after a swipe means the content
		// stopped moving — so no page source is fetched just to compare.
		speed := step.Speed
		if speed == 0 {
			speed = maestroScrollUntilVisibleSpeed
		}
		scrollStep := &flow.ScrollStep{Direction: direction, Speed: speed}
		result := d.scroll(scrollStep)
		if !result.Success {
			return result
		}
		if sig := d.settleScreen(); sig != "" && progress.Observe(sig) {
			if shown != nil {
				return successResult("Element visible after scrolling (end of content before centring)", shown)
			}
			// A step with its own timeout looks until it passes, as in Maestro:
			// a list still filling reads as stuck too.
			if !core.ScrollLooksUntilTimeout(step) {
				return errorResult(fmt.Errorf("element not found after scrolling"), fmt.Sprintf("Element not found: %s — scrolling %s made no progress after %d scrolls (end of content?)", selectorDesc(step.Element), direction, i+1))
			}
		}
	}

	if shown != nil {
		return successResult("Element visible after scrolling (scrolls ran out before centring)", shown)
	}
	// A step with its own timeout that ran out of it fails in Maestro's
	// words; one without keeps its message, however its loop ended.
	if core.ScrollLooksUntilTimeout(step) && !time.Now().Before(deadline) {
		return errorResult(fmt.Errorf("element not found after scrolling"), core.ScrollTimeoutMessage(selectorDesc(step.Element), direction, timeout))
	}
	return errorResult(fmt.Errorf("element not found after scrolling"), fmt.Sprintf("Element not found: %s", selectorDesc(step.Element)))
}

func (d *Driver) swipe(step *flow.SwipeStep) *core.CommandResult {
	width, height, err := d.screenSize()
	if err != nil {
		return errorResult(err, "Failed to get screen size")
	}

	var fromX, fromY, toX, toY float64

	// Handle coordinate-based swipe
	if step.Start != "" && step.End != "" {
		startX, startY, err := parsePercentageCoords(step.Start)
		if err != nil {
			return errorResult(err, "Invalid start coordinates")
		}
		endX, endY, err := parsePercentageCoords(step.End)
		if err != nil {
			return errorResult(err, "Invalid end coordinates")
		}

		fromX = float64(width) * startX
		fromY = float64(height) * startY
		toX = float64(width) * endX
		toY = float64(height) * endY
	} else if step.StartX > 0 || step.StartY > 0 {
		// Direct pixel coordinates
		fromX = float64(step.StartX)
		fromY = float64(step.StartY)
		toX = float64(step.EndX)
		toY = float64(step.EndY)
	} else {
		// Direction-based swipe
		var areaX, areaY, areaW, areaH float64
		areaX, areaY = 0, 0
		areaW, areaH = float64(width), float64(height)

		// If selector specified, swipe within that element's bounds
		if step.Selector != nil && !step.Selector.IsEmpty() {
			info, err := d.findElement(*step.Selector, false, step.TimeoutMs)
			if err != nil {
				return errorResult(err, fmt.Sprintf("Element not found for swipe: %s", step.Selector.Describe()))
			}
			if info != nil && info.Bounds.Width > 0 {
				// The swipe starts at the element's centre and ends at 10% or
				// 90% of the screen, as in Maestro. An element-relative
				// `point:` re-aims where it starts (upstream #3470).
				if step.Selector.Point != "" || step.Distance == 0 {
					sx, sy, ex, ey, perr := core.SwipeCoordsForElement(
						strings.ToLower(step.Direction), info.Bounds, width, height, step.Distance, step.Selector.Point)
					if perr != nil {
						return errorResult(perr, fmt.Sprintf("Invalid swipe: %v", perr))
					}
					if err := d.client.Swipe(float64(sx), float64(sy), float64(ex), float64(ey), swipeRestSec(step.Duration)); err != nil {
						return errorResult(err, "Swipe failed")
					}
					return successResult("Swipe completed", info)
				}
				areaX = float64(info.Bounds.X)
				areaY = float64(info.Bounds.Y)
				areaW = float64(info.Bounds.Width)
				areaH = float64(info.Bounds.Height)
			}
		}

		// Swipe coordinates match Maestro iOS behavior:
		// LEFT:  90%→10% of width,  centered vertically
		// RIGHT: 10%→90% of width,  centered vertically
		// UP:    centered horizontally, 90%→10% of height
		// DOWN:  centered horizontally, 20%→90% of height
		dir := strings.ToLower(step.Direction)
		if step.Distance > 0 {
			// Explicit distance: centered swipe covering that fraction of the
			// area (screen or the anchored element's bounds).
			frac := step.Distance
			if frac > 1 {
				frac = 1
			}
			cx := areaX + areaW*0.5
			cy := areaY + areaH*0.5
			dxp := areaW * frac / 2
			dyp := areaH * frac / 2
			switch dir {
			case "up":
				fromX, fromY, toX, toY = cx, cy+dyp, cx, cy-dyp
			case "down":
				fromX, fromY, toX, toY = cx, cy-dyp, cx, cy+dyp
			case "left":
				fromX, fromY, toX, toY = cx+dxp, cy, cx-dxp, cy
			case "right":
				fromX, fromY, toX, toY = cx-dxp, cy, cx+dxp, cy
			default:
				return errorResult(fmt.Errorf("invalid direction: %s", step.Direction), "Invalid swipe direction")
			}
		} else {
			switch dir {
			case "up":
				fromX = areaX + areaW*0.5
				fromY = areaY + areaH*0.9
				toX = areaX + areaW*0.5
				toY = areaY + areaH*0.1
			case "down":
				fromX = areaX + areaW*0.5
				fromY = areaY + areaH*0.2
				toX = areaX + areaW*0.5
				toY = areaY + areaH*0.9
			case "left":
				fromX = areaX + areaW*0.9
				fromY = areaY + areaH*0.5
				toX = areaX + areaW*0.1
				toY = areaY + areaH*0.5
			case "right":
				fromX = areaX + areaW*0.1
				fromY = areaY + areaH*0.5
				toX = areaX + areaW*0.9
				toY = areaY + areaH*0.5
			default:
				return errorResult(fmt.Errorf("invalid direction: %s", step.Direction), "Invalid swipe direction")
			}
		}
	}

	if err := d.client.Swipe(fromX, fromY, toX, toY, swipeRestSec(step.Duration)); err != nil {
		return errorResult(err, "Swipe failed")
	}

	return successResult("Swipe completed", nil)
}

// Navigation commands

func (d *Driver) back(step *flow.BackStep) *core.CommandResult {
	// iOS doesn't have a hardware back button
	// Could try to find a back button in the UI
	return errorResult(fmt.Errorf("back not supported on iOS"), "iOS doesn't have a back button")
}

func (d *Driver) pressKey(step *flow.PressKeyStep) *core.CommandResult {
	switch strings.ToLower(step.Key) {
	case "home":
		if err := d.client.Home(); err != nil {
			return errorResult(err, "Press home failed")
		}
	case "volumeup", "volume_up":
		if err := d.client.PressButton("volumeUp"); err != nil {
			return errorResult(err, "Press volume up failed")
		}
	case "volumedown", "volume_down":
		if err := d.client.PressButton("volumeDown"); err != nil {
			return errorResult(err, "Press volume down failed")
		}
	default:
		// Try keyboard key
		if keyChar := iosKeyboardKey(step.Key); keyChar != "" {
			if err := d.client.SendKeys(keyChar, 0); err != nil {
				return errorResult(err, fmt.Sprintf("Press %s failed", step.Key))
			}
		} else {
			return errorResult(fmt.Errorf("unknown key: %s", step.Key), "Unknown key")
		}
	}

	return successResult(fmt.Sprintf("Pressed %s", step.Key), nil)
}

// iosKeyboardKey maps keyboard key names to the character to send via WDA SendKeys.
// Returns empty string if the name is not a recognized keyboard key.
func iosKeyboardKey(name string) string {
	switch strings.ToLower(name) {
	case "return", "enter":
		return "\n"
	case "tab":
		return "\t"
	case "delete", "backspace":
		return "\b"
	case "space":
		return " "
	default:
		return ""
	}
}

// App lifecycle

func (d *Driver) launchApp(step *flow.LaunchAppStep) *core.CommandResult {
	bundleID := step.AppID
	if bundleID == "" {
		return errorResult(fmt.Errorf("bundleID required"), "Bundle ID is required for launchApp")
	}

	// Clear state and apply permissions
	// On simulator: overlap uninstall+install with permission resets for speed
	permissions := step.Permissions
	if d.udid != "" && len(permissions) == 0 {
		permissions = map[string]string{"all": "allow"}
	}
	needPerms := d.udid != "" && d.info.IsSimulator && !hasAllValue(permissions, "unset")

	if step.ClearState {
		_ = d.terminateApp(bundleID)

		if needPerms {
			// Run uninstall+install and permission resets concurrently
			allPerms := getIOSPermissions()
			var wg sync.WaitGroup
			var clearResult *core.CommandResult

			wg.Add(1)
			go func() {
				defer wg.Done()
				clearResult = d.clearAppState(bundleID)
			}()

			wg.Add(len(allPerms))
			for _, perm := range allPerms {
				go func(p string) {
					defer wg.Done()
					_ = d.resetIOSPermission(bundleID, p)
				}(perm)
			}
			wg.Wait()

			if clearResult != nil && !clearResult.Success {
				return clearResult
			}

			// Grant permissions after install completes
			var applyList []struct{ perm, action string }
			for name, value := range permissions {
				lower := strings.ToLower(value)
				if lower == "unset" {
					continue // already reset above; leave it "not determined"
				}
				if !iosPermissionValueSupported(name, lower) {
					logger.Warn("launchApp: ignoring unsupported value %q for permission %q", value, name)
					continue
				}
				if strings.ToLower(name) == "all" {
					for _, perm := range allPerms {
						applyList = append(applyList, struct{ perm, action string }{perm, lower})
					}
				} else {
					for _, perm := range resolveIOSPermissionShortcut(name) {
						applyList = append(applyList, struct{ perm, action string }{perm, lower})
					}
				}
			}
			wg.Add(len(applyList))
			for _, item := range applyList {
				go func(p, a string) {
					defer wg.Done()
					_ = d.applyIOSPermission(bundleID, p, a)
				}(item.perm, item.action)
			}
			wg.Wait()
		} else {
			if result := d.clearAppState(bundleID); !result.Success {
				return result
			}
		}
	} else if needPerms {
		allPerms := getIOSPermissions()
		var wg sync.WaitGroup
		wg.Add(len(allPerms))
		for _, perm := range allPerms {
			go func(p string) {
				defer wg.Done()
				_ = d.resetIOSPermission(bundleID, p)
			}(perm)
		}
		wg.Wait()

		var applyList []struct{ perm, action string }
		for name, value := range permissions {
			lower := strings.ToLower(value)
			if lower == "unset" {
				continue // already reset above; leave it "not determined"
			}
			if !iosPermissionValueSupported(name, lower) {
				logger.Warn("launchApp: ignoring unsupported value %q for permission %q", value, name)
				continue
			}
			if strings.ToLower(name) == "all" {
				for _, perm := range allPerms {
					applyList = append(applyList, struct{ perm, action string }{perm, lower})
				}
			} else {
				for _, perm := range resolveIOSPermissionShortcut(name) {
					applyList = append(applyList, struct{ perm, action string }{perm, lower})
				}
			}
		}
		wg.Add(len(applyList))
		for _, item := range applyList {
			go func(p, a string) {
				defer wg.Done()
				_ = d.applyIOSPermission(bundleID, p, a)
			}(item.perm, item.action)
		}
		wg.Wait()
	}

	// Reset simulator keychain if requested — after clearState so a reinstall
	// can't race, before launch so the app starts with a clean keychain.
	// No-op with a warning on real devices (keychain can't be reset there).
	if step.ClearKeychain {
		if r := d.resetKeychain(); !r.Success {
			logger.Warn("launchApp: clearKeychain skipped: %s", r.Message)
		}
	}

	if d.udid != "" {
		d.alertAction = d.flowAlertAction(permissions)
	}

	// Convert arguments map to iOS launch arguments format
	var launchArgs []string
	launchEnv := make(map[string]string)

	// Populate launchEnv from environment field
	for key, value := range step.Environment {
		launchEnv[key] = value
	}

	// Populate launchArgs and launchEnv from arguments field
	if len(step.Arguments) > 0 {
		for key, value := range step.Arguments {
			var strVal string
			switch v := value.(type) {
			case string:
				strVal = v
			case bool:
				if v {
					strVal = "true"
				} else {
					strVal = "false"
				}
			default:
				strVal = fmt.Sprint(v)
			}
			launchArgs = append(launchArgs, fmt.Sprintf("-%s", key), strVal)
			// Also set as environment variable so the app can read via ProcessInfo.environment
			launchEnv[key] = strVal
		}
	}

	hasArgs := len(launchArgs) > 0 || len(launchEnv) > 0

	// If no session exists, create one (which also launches the app)
	newSession := false
	if !d.client.HasSession() {
		if err := d.client.CreateSession(bundleID, d.alertAction); err != nil {
			return errorResult(err, fmt.Sprintf("Failed to create session for app: %s", bundleID))
		}
		newSession = true
	}

	// Always update settings — ensures alert config is correct even when
	// reusing a session from a previous flow with different permissions.
	sessionSettings := map[string]interface{}{
		"shouldWaitForQuiescence": false,
		"waitForIdleTimeout":      0,
		// WDA waits this long for the app to be stable after every W3C
		// action (a swipe); a web page never is, so each swipe cost 8s. The
		// driver settles on screenshots itself.
		"animationCoolOffTimeout": 0,
		"defaultAlertAction":      d.alertAction,
		"autoClickAlertSelector":  autoClickAlertSelector(d.alertAction, d.localPromptLabels(d.alertAction)),
		// acceptAlert and dismissAlert name their button whatever the
		// permissions: without a match WDA taps by position (dismiss the
		// first button, accept the last), which on a stacked alert is the
		// wrong end: "Allow Once" for a dismiss.
		"acceptAlertButtonSelector":  acceptAlertButtonSelector,
		"dismissAlertButtonSelector": dismissAlertButtonSelector,
	}
	_ = d.client.UpdateSettings(sessionSettings)

	// If we just created a session and no args needed, we're done
	// (CreateSession already launched the app)
	if newSession && !hasArgs {
		return successResult(fmt.Sprintf("Launched app: %s", bundleID), nil)
	}

	// Terminate the app first so WDA calls launch (not activate). Arguments and
	// environment only take effect on a real launch, and Maestro stops the app
	// before launching it unless the flow says `stopApp: false`. Without the stop,
	// a relaunch only brought a running app to the front, still where it was, so
	// a flow checking what survives a restart tested nothing.
	resuming := false
	if hasArgs || step.StopApp == nil || *step.StopApp {
		_ = d.client.TerminateApp(bundleID)
	} else {
		resuming = d.inBackground(bundleID)
	}

	// Launch the app (with or without args)
	if err := d.client.LaunchAppWithArgs(bundleID, launchArgs, launchEnv); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to launch app: %s", bundleID))
	}
	if resuming {
		d.waitAfterResume()
	}

	return successResult(fmt.Sprintf("Launched app: %s", bundleID), nil)
}

func (d *Driver) stopApp(step *flow.StopAppStep) *core.CommandResult {
	bundleID := step.AppID
	if bundleID == "" {
		return errorResult(fmt.Errorf("bundleID required"), "Bundle ID is required for stopApp")
	}

	if err := d.terminateApp(bundleID); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to stop app: %s", bundleID))
	}

	return successResult(fmt.Sprintf("Stopped app: %s", bundleID), nil)
}

func (d *Driver) killApp(step *flow.KillAppStep) *core.CommandResult {
	bundleID := step.AppID
	if bundleID == "" {
		return errorResult(fmt.Errorf("bundleID required"), "Bundle ID is required for killApp")
	}

	if err := d.terminateApp(bundleID); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to kill app: %s", bundleID))
	}

	return successResult(fmt.Sprintf("Killed app: %s", bundleID), nil)
}

// terminateApp terminates an app via WDA session if available, otherwise falls back
// to xcrun simctl terminate (simulators) or devicectl (real devices).
// This handles the case where stopApp/killApp is called before any launchApp
// (e.g. "- stopApp" as the first step in a flow).
func (d *Driver) terminateApp(bundleID string) error {
	if d.client.HasSession() {
		return d.client.TerminateApp(bundleID)
	}

	// No WDA session — fall back to device-level terminate
	if d.info != nil && d.info.IsSimulator {
		cmd := exec.Command("xcrun", "simctl", "terminate", d.udid, bundleID)
		if output, err := cmd.CombinedOutput(); err != nil {
			// Ignore errors — app might not be running
			logger.Debug("simctl terminate %s: %v: %s", bundleID, err, string(output))
		}
		return nil
	}

	// Real device without session — nothing we can do, succeed silently.
	// The next launchApp will create a session and handle it.
	logger.Debug("no WDA session for terminateApp on real device, skipping")
	return nil
}

func (d *Driver) clearState(step *flow.ClearStateStep) *core.CommandResult {
	bundleID := step.AppID
	if bundleID == "" {
		return errorResult(fmt.Errorf("bundleID required"), "Bundle ID is required for clearState")
	}

	// Terminate app first
	_ = d.terminateApp(bundleID)

	return d.clearAppState(bundleID)
}

// clearAppState uninstalls and reinstalls an app to clear its state.
//   - Simulator: auto-discovers the installed .app via `simctl get_app_container`
//     when --app-file isn't provided (or when it points inside the live sim
//     container, which would be deleted by the uninstall step). Matches
//     Maestro CLI's auto-stage behavior so flows like `- clearState` work
//     without any extra flags.
//   - Real device: --app-file is still required (Apple seals the .app on
//     device, no public API to extract it back to the host).
func (d *Driver) clearAppState(bundleID string) *core.CommandResult {
	if d.info.IsSimulator {
		return d.clearAppStateSimulator(bundleID)
	}
	if d.appFile == "" {
		return errorResult(fmt.Errorf("clearState on real iOS devices requires --app-file"),
			"clearState on real iOS devices requires --app-file — the installed bundle "+
				"isn't reachable from the host. On simulators no flag is needed.\n"+
				"Usage: maestro-runner --app-file <path-to-ipa-or-app> --platform ios test <flow-files>")
	}
	return d.clearAppStateDevice(bundleID)
}

func (d *Driver) clearAppStateSimulator(bundleID string) *core.CommandResult {
	appFile, cleanup, err := d.resolveSimAppFile(bundleID)
	if err != nil {
		return errorResult(err, fmt.Sprintf("clearState: %v", err))
	}
	if cleanup != nil {
		defer cleanup()
	}

	cmd := exec.Command("xcrun", "simctl", "uninstall", d.udid, bundleID)
	if output, err := cmd.CombinedOutput(); err != nil {
		return errorResult(fmt.Errorf("simctl uninstall failed: %w: %s", err, string(output)),
			"Failed to uninstall app on simulator")
	}

	cmd = exec.Command("xcrun", "simctl", "install", d.udid, appFile)
	if output, err := cmd.CombinedOutput(); err != nil {
		return errorResult(fmt.Errorf("simctl install failed: %w: %s", err, string(output)),
			"Failed to reinstall app on simulator")
	}

	return successResult(fmt.Sprintf("Cleared state for %s (uninstall+reinstall)", bundleID), nil)
}

// resolveSimAppFile returns the .app path to feed into `simctl install` after
// uninstall, plus an optional cleanup closure for any temp staging directory.
//
// The selection logic:
//  1. --app-file points to an external location (not inside this sim's
//     container) → use it as-is, no staging. Same speed as before.
//  2. --app-file is empty OR points inside /CoreSimulator/Devices/<udid>/ →
//     discover the installed .app via `simctl get_app_container <udid> <id>`
//     and stage a copy to a temp dir. The uninstall step would otherwise
//     delete the path before install reads it.
//
// Staging uses APFS clone (`cp -c`) — sim container and `os.MkdirTemp` both
// land on the same APFS volume, so the copy is effectively zero-cost. Falls
// back to `cp -R` if clone isn't supported.
func (d *Driver) resolveSimAppFile(bundleID string) (string, func(), error) {
	containerMarker := fmt.Sprintf("/CoreSimulator/Devices/%s/", d.udid)
	pointsAtLiveContainer := d.appFile != "" && strings.Contains(d.appFile, containerMarker)

	if d.appFile != "" && !pointsAtLiveContainer {
		return d.appFile, nil, nil
	}

	installed, err := d.simulatorInstalledAppPath(bundleID)
	if err != nil {
		if d.appFile == "" {
			return "", nil, fmt.Errorf("could not locate installed app for %s on simulator: %w (provide --app-file or install the app first)", bundleID, err)
		}
		// Fall back to the user-supplied --app-file even though it looked
		// like a container path; let `simctl install` produce the actual
		// error if it really is unreachable.
		return d.appFile, nil, nil
	}

	tmpDir, err := os.MkdirTemp("", "maestro-runner-clearstate-*")
	if err != nil {
		return "", nil, fmt.Errorf("create temp dir for clearState staging: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	staged := filepath.Join(tmpDir, filepath.Base(installed))
	if err := stageAppBundle(installed, staged); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("stage app bundle for clearState: %w", err)
	}
	return staged, cleanup, nil
}

// simulatorInstalledAppPath returns the .app bundle path for the installed
// app, via `xcrun simctl get_app_container <udid> <bundleID>`. Returns an
// error when the app isn't installed or simctl fails.
func (d *Driver) simulatorInstalledAppPath(bundleID string) (string, error) {
	cmd := exec.Command("xcrun", "simctl", "get_app_container", d.udid, bundleID)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("simctl get_app_container: %w", err)
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return "", fmt.Errorf("simctl returned empty container path")
	}
	return path, nil
}

// stageAppBundle copies a .app bundle from src to dst, preferring APFS
// clone-on-write (cp -c) for near-zero-cost staging on modern macOS. Falls
// back to a plain recursive copy if clone isn't supported (e.g. cross-volume).
func stageAppBundle(src, dst string) error {
	if err := exec.Command("cp", "-c", "-R", src, dst).Run(); err == nil {
		return nil
	}
	if out, err := exec.Command("cp", "-R", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("cp -R %s %s: %w: %s", src, dst, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// clearKeychain handles the standalone clearKeychain step. Unsupported on
// real devices (iOS keychain is sandboxed and can't be reset via public API).
func (d *Driver) clearKeychain(_ *flow.ClearKeychainStep) *core.CommandResult {
	return d.resetKeychain()
}

// resetKeychain runs `xcrun simctl keychain <udid> reset` on the simulator.
// Shared by the standalone step and the launchApp clearKeychain: true option.
func (d *Driver) resetKeychain() *core.CommandResult {
	if !d.info.IsSimulator {
		return &core.CommandResult{
			Success: false,
			Error:   fmt.Errorf("clearKeychain is not supported on real iOS devices"),
			Message: "clearKeychain requires an iOS Simulator — the iOS keychain is sandboxed on real devices and cannot be reset programmatically. Use clearState to reinstall the app, which drops its keychain entries.",
		}
	}
	if d.udid == "" {
		return errorResult(fmt.Errorf("simulator UDID required"), "clearKeychain requires a booted simulator")
	}
	cmd := exec.Command("xcrun", "simctl", "keychain", d.udid, "reset")
	if output, err := cmd.CombinedOutput(); err != nil {
		return errorResult(fmt.Errorf("simctl keychain reset failed: %w: %s", err, string(output)),
			"Failed to reset simulator keychain")
	}
	return successResult("Simulator keychain reset", nil)
}

// A real device's app is removed and put back through iosinstall: devicectl
// on a Mac, go-ios over usbmuxd when devicectl is missing or fails. Variables
// so tests can replace them.
var (
	deviceUninstall = iosinstall.Uninstall
	deviceInstall   = iosinstall.Install
)

func (d *Driver) clearAppStateDevice(bundleID string) *core.CommandResult {
	uninstalledWith, err := deviceUninstall(d.udid, bundleID)
	if err != nil {
		return errorResult(err, "Failed to uninstall app on device")
	}
	installedWith, err := deviceInstall(d.udid, d.appFile)
	if err != nil {
		return errorResult(err, "Failed to reinstall app on device")
	}
	logger.Info("clearState: uninstalled %s with %s and reinstalled it with %s", bundleID, uninstalledWith, installedWith)
	return successResult(fmt.Sprintf("Cleared state for %s (uninstall with %s, reinstall with %s)", bundleID, uninstalledWith, installedWith), nil)
}

// Clipboard

func (d *Driver) copyTextFrom(step *flow.CopyTextFromStep) *core.CommandResult {
	info, err := d.findElement(step.Selector, false, step.TimeoutMs)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Element not found: %s", selectorDesc(step.Selector)))
	}

	// An element found through WDA had its text read alongside its bounds,
	// and a read that failed there left the text empty. Read it again, then
	// take it from the page source, before copying an empty string.
	if info.ID != "" && info.Text == "" {
		text, err := d.client.ElementText(info.ID)
		if err != nil {
			text, err = d.pageSourceText(step.Selector, info.Bounds)
		}
		if err != nil {
			return errorResult(err, fmt.Sprintf("Could not read the text of %s: %v", selectorDesc(step.Selector), err))
		}
		info.Text = text
	}

	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Copied text: %s", info.Text),
		Data:    info.Text,
		Element: info,
	}
}

// pageSourceText finds the element a WDA lookup found in the page source and
// returns its text in Maestro's order: value, placeholder, label (see
// elementText). The page source can rank a selector's matches differently
// from WDA's own lookup, so only a match with the bounds WDA reported counts;
// with none, it fails rather than copy another element's text. Only a WDA
// lookup returns an element id, and those are plain text and id selectors, so
// there is no relative selector to resolve here.
func (d *Driver) pageSourceText(sel flow.Selector, want core.Bounds) (string, error) {
	pageSource, err := d.client.LookupSource()
	if err != nil {
		return "", err
	}
	allElements, err := ParsePageSource(pageSource)
	if err != nil {
		return "", err
	}
	for _, e := range FilterBySelector(allElements, sel) {
		if e.Bounds == want {
			return elementText(e), nil
		}
	}
	return "", fmt.Errorf("the page source has no element matching %s at the bounds WDA reported (%d,%d %dx%d)",
		selectorDesc(sel), want.X, want.Y, want.Width, want.Height)
}

func (d *Driver) pasteText(step *flow.PasteTextStep) *core.CommandResult {
	// iOS: Need to use clipboard API via simctl or device APIs
	// WDA doesn't directly support clipboard operations
	return errorResult(fmt.Errorf("pasteText not supported via WDA"), "Paste requires clipboard access")
}

func (d *Driver) setClipboard(step *flow.SetClipboardStep) *core.CommandResult {
	// iOS: WDA doesn't directly support clipboard operations
	// For simulators, could use: xcrun simctl pbcopy <booted|udid>
	// For real devices, would need a helper app
	return errorResult(fmt.Errorf("setClipboard not supported via WDA"),
		"iOS clipboard operations require simctl (simulator) or a helper app (device)")
}

// Device control

func (d *Driver) setOrientation(step *flow.SetOrientationStep) *core.CommandResult {
	orientation := step.Orientation
	switch orientation {
	case "portrait":
		orientation = "PORTRAIT"
	case "landscape":
		orientation = "LANDSCAPE"
	}

	if err := d.client.SetOrientation(orientation); err != nil {
		return errorResult(err, "Set orientation failed")
	}

	return successResult(fmt.Sprintf("Set orientation to %s", step.Orientation), nil)
}

// setLocation sets the device's simulated GPS location.
//   - Simulator: runs `xcrun simctl location <udid> set <lat>,<lon>` —
//     same mechanism Maestro uses (LocalSimulatorUtils.kt).
//   - Real device: returns an unsupported error. Apple's public tooling
//     (devicectl / instruments / WDA) doesn't expose a way to override GPS
//     on a real device, so there's nothing to call into; Maestro's own
//     real-device path is a `TODO("Not yet implemented")` stub for the
//     same reason.
func (d *Driver) setLocation(step *flow.SetLocationStep) *core.CommandResult {
	if step.Latitude == "" || step.Longitude == "" {
		return errorResult(
			fmt.Errorf("latitude and longitude required"),
			"setLocation requires both latitude and longitude",
		)
	}

	lat, err := strconv.ParseFloat(step.Latitude, 64)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid latitude: %s", step.Latitude))
	}
	lon, err := strconv.ParseFloat(step.Longitude, 64)
	if err != nil {
		return errorResult(err, fmt.Sprintf("Invalid longitude: %s", step.Longitude))
	}

	if d.info == nil || !d.info.IsSimulator {
		return errorResult(
			fmt.Errorf("setLocation not supported on iOS real devices"),
			"setLocation isn't supported on iOS real devices: Apple's public tooling "+
				"(devicectl / instruments / WDA) doesn't expose a way to override GPS on "+
				"a real device. Run the flow on an iOS simulator, or mock location at the app level.",
		)
	}

	if d.udid == "" {
		return errorResult(
			fmt.Errorf("device UDID not configured"),
			"setLocation requires a simulator UDID",
		)
	}

	cmd := execCommand("xcrun", "simctl", "location", d.udid, "set", fmt.Sprintf("%f,%f", lat, lon))
	if output, err := cmd.CombinedOutput(); err != nil {
		return errorResult(
			fmt.Errorf("simctl location: %w: %s", err, strings.TrimSpace(string(output))),
			"Failed to set simulator location",
		)
	}

	return successResult(fmt.Sprintf("Set location to (%.6f, %.6f)", lat, lon), nil)
}

func (d *Driver) openLink(step *flow.OpenLinkStep) *core.CommandResult {
	link := step.Link
	if link == "" {
		return errorResult(fmt.Errorf("no link specified"), "No link to open")
	}

	if err := d.openURL(link); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to open link: %s", link))
	}

	// If autoVerify is enabled, wait briefly for page load
	if step.AutoVerify != nil && *step.AutoVerify {
		time.Sleep(2 * time.Second)
	}

	msg := fmt.Sprintf("Opened link: %s", link)
	if step.Browser != nil && *step.Browser {
		msg += " (browser flag set, but the system default handler is used)"
	}
	return successResult(msg, nil)
}

// openURL dispatches a URL to the iOS device.
//
//   - Simulators: shell out to `xcrun simctl openurl <udid> <url>`. Bypasses
//     WDA entirely so deep links keep working even when the user-installed
//     WDA build (e.g. via `maestro-runner wda update` on a different version)
//     has dropped or relocated the `/url` route. Matches Maestro CLI's
//     behaviour and avoids the version-coupling between maestro-runner and
//     the WebDriverAgent endpoint shape.
//   - Real devices: continue using the WDA `/url` POST. simctl doesn't reach
//     real devices, and there's no equivalent host-side primitive for
//     deep-link delivery.
func (d *Driver) openURL(url string) error {
	if d.info != nil && d.info.IsSimulator && d.udid != "" {
		if err := core.CheckSimulatorURL(url); err != nil {
			return err
		}
		cmd := exec.Command("xcrun", "simctl", "openurl", d.udid, url)
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("simctl openurl: %w: %s", err, strings.TrimSpace(string(output)))
		}
		return nil
	}
	return d.client.DeepLink(url)
}

func (d *Driver) openBrowser(step *flow.OpenBrowserStep) *core.CommandResult {
	url := step.URL
	if url == "" {
		return errorResult(fmt.Errorf("no URL specified"), "No URL to open")
	}

	if err := d.openURL(url); err != nil {
		return errorResult(err, fmt.Sprintf("Failed to open browser: %s", url))
	}

	return successResult(fmt.Sprintf("Opened browser: %s", url), nil)
}

// Wait commands

func (d *Driver) waitUntil(step *flow.WaitUntilStep) *core.CommandResult {
	timeoutMs := step.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = DefaultFindTimeout
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond

	ctx, cancel := context.WithTimeout(d.parentContext(), timeout)
	defer cancel()

	// Determine selector for error messages
	var selector *flow.Selector
	waitingForVisible := step.Visible != nil
	if waitingForVisible {
		selector = step.Visible
	} else {
		selector = step.NotVisible
	}

	// The last notVisible check that could not read the screen, if the last
	// check was one.
	var unreadable error
	waitStart := time.Now()

	for {
		select {
		case <-ctx.Done():
			// Clean, clear error message with timeout value
			if waitingForVisible {
				msg := fmt.Sprintf("Element '%s' not visible within %v", selector.Describe(), timeout)
				if srcErr := d.client.SourceUnreadableSince(waitStart); srcErr != nil {
					// Not "missing": WDA could not read the screen to look.
					msg += fmt.Sprintf("; WDA could not read the screen on any attempt (%v)", srcErr)
				}
				return errorResult(context.DeadlineExceeded, msg)
			}
			if unreadable != nil {
				return errorResult(unreadable,
					fmt.Sprintf("Could not check that '%s' is not visible within %v: %v", selector.Describe(), timeout, unreadable))
			}
			return errorResult(
				context.DeadlineExceeded,
				fmt.Sprintf("Element '%s' still visible after %v", selector.Describe(), timeout),
			)
		default:
			if waitingForVisible {
				// Single attempt - context controls overall timeout
				info, err := d.findElementOnce(*step.Visible)
				if err == nil && info != nil {
					return successResult("Element became visible", info)
				}
				if axServerDown(err) {
					return errorResult(err, fmt.Sprintf("Could not wait for '%s': %v", selector.Describe(), err))
				}
			} else {
				// Single attempt for not visible check. Only a lookup that
				// read the screen and found no match means the element is
				// gone; one that could not read it is tried again.
				info, err := d.findElementOnce(*step.NotVisible)
				if isNotFound(err) || (err == nil && info == nil) {
					return successResult("Element became not visible", nil)
				}
				if axServerDown(err) {
					return errorResult(err, fmt.Sprintf("Could not check that '%s' is not visible: %v", selector.Describe(), err))
				}
				unreadable = err
				if unreadable != nil {
					// A refused connection fails at once; do not spin on it.
					time.Sleep(50 * time.Millisecond)
				}
			}
			// HTTP round-trip (~100ms) is natural rate limit, no sleep needed
		}
	}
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
	// compared: one pair of screenshots was taken. shotErr: the last capture
	// that failed.
	compared := false
	var shotErr error
	for time.Now().Before(deadline) {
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
			logger.Debug("[wda] waitForAnimationToEnd: screenshot failed, trying again: %v", err)
			time.Sleep(screenshotRetryGap)
			continue
		}
		compared = true
		diff := core.ImageDifference(prev, curr)
		if diff <= threshold {
			elapsed := time.Since(start)
			return successResult(fmt.Sprintf("Animation ended (%.1f%% diff, %dms)", diff*100, elapsed.Milliseconds()), nil)
		}
	}

	if !compared && shotErr != nil {
		// Not one screenshot in the whole wait: nothing was compared, and the
		// agent may have stopped answering. Passing here would hide that.
		return errorResult(shotErr, fmt.Sprintf("Screenshot failed: %v", shotErr))
	}
	return successResult(fmt.Sprintf("Animation did not settle within %dms — continuing", timeoutMs), nil)
}

// Media

func (d *Driver) takeScreenshot(step *flow.TakeScreenshotStep) *core.CommandResult {
	data, err := d.client.Screenshot()
	if err != nil {
		return errorResult(err, "Screenshot failed")
	}

	if step.CropOn != nil {
		info, findErr := d.findElement(*step.CropOn, false, 0)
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

// Helper functions

func selectorDesc(sel flow.Selector) string {
	if sel.Text != "" {
		return fmt.Sprintf("text='%s'", sel.Text)
	}
	if sel.ID != "" {
		return fmt.Sprintf("id='%s'", sel.ID)
	}
	return "selector"
}

func randomString(length int) string {
	return core.RandomString(length)
}

func randomEmail() string {
	return core.RandomEmail()
}

func randomNumber(length int) string {
	return core.RandomNumber(length)
}

func randomPersonName() string {
	return core.RandomPersonName()
}

func parsePercentageCoords(coord string) (float64, float64, error) {
	return core.ParsePercentageCoords(coord)
}

// Airplane mode

// findAirplaneModeSwitch activates Settings and finds the Airplane Mode switch row.
// Returns the element ID and rect. Retries up to 5 times (1s apart) for Settings load time.
// The row element's `name` is "com.apple.settings.airplaneMode", `label` is "Airplane Mode".
// The actual toggle widget is a child at the right edge of the row.
func (d *Driver) findAirplaneModeSwitch() (elemID string, x, y, w, h int, err error) {
	if activateErr := d.client.ActivateApp("com.apple.Preferences"); activateErr != nil {
		return "", 0, 0, 0, 0, fmt.Errorf("failed to open Settings: %w", activateErr)
	}
	time.Sleep(500 * time.Millisecond)

	var findErr error
	for attempt := 0; attempt < 5; attempt++ {
		elemID, findErr = d.client.FindElement("predicate string",
			"type == 'XCUIElementTypeSwitch' AND label == 'Airplane Mode'")
		if findErr == nil && elemID != "" {
			x, y, w, h, err = d.client.ElementRect(elemID)
			if err != nil {
				return "", 0, 0, 0, 0, fmt.Errorf("failed to get switch rect: %w", err)
			}
			return elemID, x, y, w, h, nil
		}
		logger.Debug("findAirplaneModeSwitch: attempt %d - not found: %v", attempt+1, findErr)
		time.Sleep(1 * time.Second)
	}
	return "", 0, 0, 0, 0, findErr
}

// tapAirplaneModeToggle taps the actual toggle widget on the right side of the
// Airplane Mode row. The FindElement matches the full-width row (x=16, w=343),
// but the physical toggle is a child at the far right (~x=282, w=63).
// ElementClick hits the row center (the label text) which doesn't flip the switch.
func (d *Driver) tapAirplaneModeToggle(x, y, w, h int) error {
	// Tap the right portion of the row where the toggle widget lives
	tapX := float64(x+w) - 30.0
	tapY := float64(y) + float64(h)/2.0
	return d.client.Tap(tapX, tapY)
}

func (d *Driver) setAirplaneMode(step *flow.SetAirplaneModeStep) *core.CommandResult {
	if d.info != nil && d.info.IsSimulator {
		return successResult("setAirplaneMode: simulators don't have airplane mode (skipped)", nil)
	}

	elemID, x, y, w, h, findErr := d.findAirplaneModeSwitch()
	if findErr != nil || elemID == "" {
		return errorResult(findErr, "Failed to find Airplane Mode switch in Settings")
	}

	value, err := d.client.ElementAttribute(elemID, "value")
	if err != nil {
		return errorResult(err, "Failed to read Airplane Mode switch state")
	}

	isOn := value == "1"
	if isOn == step.Enabled {
		state := "enabled"
		if !step.Enabled {
			state = "disabled"
		}
		return successResult(fmt.Sprintf("Airplane mode already %s", state), nil)
	}

	if err := d.tapAirplaneModeToggle(x, y, w, h); err != nil {
		return errorResult(err, "Failed to toggle Airplane Mode switch")
	}

	state := "enabled"
	if !step.Enabled {
		state = "disabled"
	}
	return successResult(fmt.Sprintf("Airplane mode %s", state), nil)
}

func (d *Driver) toggleAirplaneMode(_ *flow.ToggleAirplaneModeStep) *core.CommandResult {
	if d.info != nil && d.info.IsSimulator {
		return successResult("toggleAirplaneMode: simulators don't have airplane mode (skipped)", nil)
	}

	_, x, y, w, h, findErr := d.findAirplaneModeSwitch()
	if findErr != nil {
		return errorResult(findErr, "Failed to find Airplane Mode switch in Settings")
	}

	if err := d.tapAirplaneModeToggle(x, y, w, h); err != nil {
		return errorResult(err, "Failed to toggle Airplane Mode switch")
	}

	return successResult("Toggled airplane mode", nil)
}

// setPermissions sets app permissions.
// On simulators, uses xcrun simctl privacy. On real devices, relies on WDA's
// defaultAlertAction set at session creation time.
func (d *Driver) setPermissions(step *flow.SetPermissionsStep) *core.CommandResult {
	appID := step.AppID
	if appID == "" {
		return errorResult(fmt.Errorf("no appId specified"), "No app ID for permissions")
	}

	if d.udid == "" {
		return &core.CommandResult{
			Success: true,
			Message: "setPermissions skipped (no UDID)",
		}
	}

	if len(step.Permissions) == 0 {
		return errorResult(fmt.Errorf("no permissions specified"), "No permissions to set")
	}

	// Real device: permissions are handled by WDA's defaultAlertAction at session creation
	if !d.info.IsSimulator {
		action := resolveAlertAction(step.Permissions)
		if action == "" {
			logger.Warn("Mixed permissions not supported on real iOS devices — permission dialogs must be handled manually")
		}
		return &core.CommandResult{
			Success: true,
			Message: "setPermissions on real device: handled by WDA alert monitor",
		}
	}

	// Simulator: same logic as launchApp —
	//   "unset" → do nothing (hands off)
	//   otherwise → reset all, then grant only "allow" ones
	if hasAllValue(step.Permissions, "unset") {
		return &core.CommandResult{
			Success: true,
			Message: "setPermissions: unset — no permissions changed",
		}
	}

	// Reset all to clean slate
	for _, perm := range getIOSPermissions() {
		_ = d.resetIOSPermission(appID, perm)
	}

	// Apply allow/deny permissions; unspecified stay as "not determined"
	var applied, errors []string
	for name, value := range step.Permissions {
		lower := strings.ToLower(value)
		if lower == "unset" {
			continue // already reset above; leave it "not determined"
		}
		if !iosPermissionValueSupported(name, lower) {
			logger.Warn("setPermissions: ignoring unsupported value %q for permission %q", value, name)
			continue
		}
		if strings.ToLower(name) == "all" {
			for _, perm := range getIOSPermissions() {
				if err := d.applyIOSPermission(appID, perm, lower); err != nil {
					errors = append(errors, fmt.Sprintf("%s: %v", perm, err))
				} else {
					applied = append(applied, perm)
				}
			}
		} else {
			for _, perm := range resolveIOSPermissionShortcut(name) {
				if err := d.applyIOSPermission(appID, perm, lower); err != nil {
					errors = append(errors, fmt.Sprintf("%s: %v", perm, err))
				} else {
					applied = append(applied, perm)
				}
			}
		}
	}

	msg := fmt.Sprintf("Permissions set: %d applied, all others reset", len(applied))
	if len(errors) > 0 {
		msg += fmt.Sprintf(", %d errors", len(errors))
	}

	return &core.CommandResult{
		Success: true,
		Message: msg,
	}
}

// iosPermissionAction resolves a permission value to a simctl action. The
// table is shared with the DeviceLab iOS driver in pkg/core.
func iosPermissionAction(service, value string) (string, string, bool) {
	return core.IOSPrivacyAction(service, value)
}

// iosPermissionValueSupported reports whether value means anything for the
// permission named in the flow. Checked against the first service the shortcut
// resolves to, since a shortcut never mixes location with anything else.
func iosPermissionValueSupported(name, value string) bool {
	if strings.ToLower(name) == "all" {
		_, _, ok := iosPermissionAction("camera", value)
		return ok
	}
	services := resolveIOSPermissionShortcut(name)
	if len(services) == 0 {
		return false
	}
	_, _, ok := iosPermissionAction(services[0], value)
	return ok
}

// applyIOSPermission grants or revokes a single permission using xcrun simctl privacy.
func (d *Driver) applyIOSPermission(appID, permission, value string) error {
	action, service, ok := iosPermissionAction(permission, value)
	if !ok {
		return fmt.Errorf("invalid value %q for permission %q", value, permission)
	}

	// xcrun simctl privacy <device> <action> <service> <bundle-id>
	cmd := exec.Command("xcrun", "simctl", "privacy", d.udid, action, service, appID)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", err, string(output))
	}
	return nil
}

// resolveIOSPermissionShortcut maps a flow permission name to iOS privacy
// service names. Shared with the DeviceLab iOS driver via pkg/core.
func resolveIOSPermissionShortcut(shortcut string) []string {
	return core.IOSPrivacyServices(shortcut)
}

func hasAllValue(permissions map[string]string, value string) bool {
	for _, v := range permissions {
		if strings.ToLower(v) != value {
			return false
		}
	}
	return len(permissions) > 0
}

// resetIOSPermission resets a single permission to "not determined" using xcrun simctl privacy.
func (d *Driver) resetIOSPermission(appID, permission string) error {
	cmd := exec.Command("xcrun", "simctl", "privacy", d.udid, "reset", permission, appID)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", err, string(output))
	}
	return nil
}

// Selectors for WDA's autoClickAlertSelector setting, which is how the runner
// answers permission prompts. The alert monitor reports the first alert of ANY
// active app, the app under test included, and defaultAlertAction taps a
// button on it even when acceptAlertButtonSelector matches nothing (the last
// button of an alert, so the "OK" of an app's own "Invalid Credentials"
// alert). autoClickAlertSelector takes priority over defaultAlertAction and
// taps only a match, so an alert with no "Allow…" (or "Don't Allow…" / "Ask
// App Not to Track") button is left for the flow. Setting it to "" turns the
// monitor off. A permission prompt answered "OK" (Face ID on a device) or
// "Continue" (contacts, iOS 18+) is not auto-accepted.
const (
	autoAcceptAlertSelector  = "**/XCUIElementTypeButton[`label BEGINSWITH[c] 'Allow'`]"
	autoDismissAlertSelector = "**/XCUIElementTypeButton[`(label BEGINSWITH[c] 'Don' AND label CONTAINS[c] 'Allow') OR label BEGINSWITH[c] 'Ask App Not'`]"
)

// Selectors for the buttons acceptAlert and dismissAlert tap. Only a button
// with no match falls back to WDA's positional pick. The apostrophe in
// "Don't Allow" is matched as "Don…Allow": a quote inside the predicate ends
// its string, and the selector that had one never matched.
const (
	acceptAlertButtonSelector  = "**/XCUIElementTypeButton[`label BEGINSWITH[c] 'Allow' OR label ==[c] 'OK' OR label ==[c] 'Continue' OR label ==[c] 'Open' OR label ==[c] 'Yes'`]"
	dismissAlertButtonSelector = "**/XCUIElementTypeButton[`(label BEGINSWITH[c] 'Don' AND label CONTAINS[c] 'Allow') OR label BEGINSWITH[c] 'Ask App Not' OR label ==[c] 'Cancel' OR label ==[c] 'Not Now' OR label ==[c] 'Close' OR label ==[c] 'No' OR label ==[c] 'Dismiss'`]"
)

// autoClickAlertSelector returns the autoClickAlertSelector for an alert
// action from resolveAlertAction: "" (monitor off) when there is none. On a
// simulator in another language, labels adds the prompt buttons as iOS words
// them there ("Erlauben" in German), each matched as a whole label.
func autoClickAlertSelector(alertAction string, labels core.IOSPromptLabels) string {
	var sel string
	switch alertAction {
	case "accept":
		sel = autoAcceptAlertSelector
	case "dismiss":
		sel = autoDismissAlertSelector
	default:
		return ""
	}
	var extra []string
	for _, l := range labels.Labels(alertAction) {
		// The label goes inside a quoted predicate string inside a
		// backtick-quoted class chain; one that would end either is left out.
		if strings.ContainsAny(l, "'`\\\"") {
			continue
		}
		extra = append(extra, "label ==[c] '"+l+"'")
	}
	if len(extra) == 0 {
		return sel
	}
	return strings.TrimSuffix(sel, "`]") + " OR " + strings.Join(extra, " OR ") + "`]"
}

// localPromptLabels is, on a simulator, its prompt vocabulary in its preferred
// languages, read the first time an action needs it. A real device, no
// action, or strings that cannot be read keep the English labels.
func (d *Driver) localPromptLabels(alertAction string) core.IOSPromptLabels {
	if alertAction == "" {
		return core.IOSPromptLabels{}
	}
	d.promptLabelsOnce.Do(func() {
		if d.loadPromptLabels != nil {
			d.promptLabels = d.loadPromptLabels()
			return
		}
		if d.info == nil || !d.info.IsSimulator || d.udid == "" {
			return
		}
		pairs, err := simulator.PromptStringPairs(d.udid)
		if err != nil {
			logger.Debug("[wda] permission prompt strings unavailable, English labels only: %v", err)
			return
		}
		d.promptLabels = core.NewIOSPromptLabels(pairs)
		if n := len(d.promptLabels.Labels("accept")) + len(d.promptLabels.Labels("dismiss")); n > 0 {
			logger.Debug("[wda] %d localized permission prompt labels", n)
		}
	})
	return d.promptLabels
}

// resolveAlertAction determines the WDA defaultAlertAction from a permission map.
// Returns "accept" for all-allow, "dismiss" for all-deny, "" for mixed. The
// rule lives in core so the DeviceLab iOS driver answers prompts the same way.
func resolveAlertAction(permissions map[string]string) string {
	return core.IOSAlertAction(permissions)
}

// getIOSPermissions returns all common iOS privacy services.
// getIOSPermissions lists the privacy services simctl will accept for a
// reset-everything pass. Deliberately excludes `notifications` and `faceid`:
// simctl rejects both, and including them meant every reset logged failures
// nobody could act on.
func getIOSPermissions() []string {
	return []string{
		"location-always",
		"camera",
		"microphone",
		"photos",
		"contacts",
		"calendar",
		"reminders",
	}
}

// ============================================================================
// Dark mode (Maestro #2507)
// ============================================================================

// Appearance is only settable on simulators under this driver, because
// `simctl ui` has no real-device equivalent and WebDriverAgent exposes no
// endpoint for it. iOS itself can do this on a device — XCUIDevice has an
// appearance property — which is why the devicelab_ios driver, whose runner is
// a UI test, supports real hardware. Here a physical device gets a clear error
// rather than a silent no-op that would make a flow look like it passed in the
// wrong appearance.
func (d *Driver) setDarkMode(step *flow.SetDarkModeStep) *core.CommandResult {
	if err := d.requireSimulatorForAppearance("setDarkMode"); err != nil {
		return errorResult(err, err.Error())
	}
	out, err := exec.Command("xcrun", "simctl", "ui", d.udid, "appearance",
		core.IOSAppearanceValue(step.Enabled)).CombinedOutput()
	if err != nil {
		return errorResult(err, fmt.Sprintf("Failed to set dark mode: %v: %s", err, strings.TrimSpace(string(out))))
	}
	return successResult(fmt.Sprintf("Set %s mode", core.DarkModeStateName(step.Enabled)), nil)
}

func (d *Driver) toggleDarkMode(_ *flow.ToggleDarkModeStep) *core.CommandResult {
	current, err := d.currentDarkMode()
	if err != nil {
		return errorResult(err, err.Error())
	}
	return d.setDarkMode(&flow.SetDarkModeStep{Enabled: !current})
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
		return errorResult(err, err.Error())
	}
	if got != want {
		assertErr := core.DarkModeAssertionError(want, got)
		return errorResult(assertErr, assertErr.Error())
	}
	return successResult(fmt.Sprintf("Device is in %s mode", core.DarkModeStateName(want)), nil)
}

func (d *Driver) currentDarkMode() (bool, error) {
	if err := d.requireSimulatorForAppearance("dark mode"); err != nil {
		return false, err
	}
	out, err := exec.Command("xcrun", "simctl", "ui", d.udid, "appearance").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("failed to read appearance: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return core.ParseIOSAppearance(string(out))
}

func (d *Driver) requireSimulatorForAppearance(what string) error {
	if d.info == nil || !d.info.IsSimulator {
		return fmt.Errorf("%s is not supported on a physical device with the wda driver — "+
			"WebDriverAgent has no appearance endpoint; use --driver devicelab_ios for dark mode on real hardware", what)
	}
	if d.udid == "" {
		return fmt.Errorf("%s requires a simulator UDID", what)
	}
	return nil
}
