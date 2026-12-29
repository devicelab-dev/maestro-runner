package uiautomator2

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// Patterns for extracting keyboard bounds from "dumpsys window InputMethod".
var (
	// Android <=12: "mFrame=[left,top][right,bottom]" (not present on Android 13+)
	mFrameRegex = regexp.MustCompile(`mFrame=\[(\d+),(\d+)\]\[(\d+),(\d+)\]`)

	// Android 13+: the window frame is printed on the "Frames:" line as
	// "Frames: parent=[..] display=[..] frame=[left,top][right,bottom] ...".
	framesLineRegex = regexp.MustCompile(`Frames:[^\n]*?\bframe=\[(\d+),(\d+)\]\[(\d+),(\d+)\]`)

	// "touchable region=SkRegion((left,top,right,bottom))" — present on all versions
	// when the keyboard sets mTouchableInsets (stock keyboards do; some vendor keyboards don't).
	touchableRegionRegex = regexp.MustCompile(`touchable region=SkRegion\(\((\d+),(\d+),(\d+),(\d+)\)\)`)

	// "mGivenContentInsets=[left,top][right,bottom]" — tells us where keyboard content
	// starts within the InputMethod window. The top inset is the transparent gap above
	// the keyboard. Present on all versions.
	contentInsetsRegex = regexp.MustCompile(`mGivenContentInsets=\[(\d+),(\d+)\]\[(\d+),(\d+)\]`)
)

// parseKeyboardFrame extracts keyboard bounds from "dumpsys window InputMethod" output.
// Returns nil if keyboard is not visible.
//
// Strategy order (matching pkg/driver/devicelab/keyboard.go):
//  1. touchable region — most accurate, gives actual keyboard area.
//  2. mFrame + mGivenContentInsets — for vendor keyboards (Samsung, Xiaomi, etc.)
//     that don't set touchable insets. Content insets reveal where keyboard starts.
//  3. mFrame alone — only if the frame looks like a keyboard (not a full-screen window).
func parseKeyboardFrame(dumpsysOutput string) *core.Bounds {
	if strings.Contains(dumpsysOutput, "isOnScreen=false") ||
		strings.Contains(dumpsysOutput, "mViewVisibility=0x8") {
		return nil
	}

	// Strategy 1: touchable region — the actual keyboard touchable area.
	if matches := touchableRegionRegex.FindStringSubmatch(dumpsysOutput); matches != nil {
		return boundsFromMatches(matches)
	}

	// Strategy 2+3: window-frame fallback: mFrame on Android <=12, the Frames: line on 13+.
	frameMatches := mFrameRegex.FindStringSubmatch(dumpsysOutput)
	if frameMatches == nil {
		frameMatches = framesLineRegex.FindStringSubmatch(dumpsysOutput)
	}
	if frameMatches == nil {
		return nil
	}
	bounds := boundsFromMatches(frameMatches)
	if bounds == nil {
		return nil
	}

	// Strategy 2: adjust mFrame by content insets. mGivenContentInsets.top tells us how many
	// pixels from the window top are transparent (not keyboard).
	if insetsMatches := contentInsetsRegex.FindStringSubmatch(dumpsysOutput); insetsMatches != nil {
		topInset, _ := strconv.Atoi(insetsMatches[2])
		if topInset > 0 && topInset >= bounds.Height {
			// A full-screen (extract mode) keyboard: in landscape the IME
			// takes over the whole window and reports its content inset as
			// the window's full height, so no part of the app shows above
			// it. The whole frame is keyboard. Seen on a Galaxy S26 Ultra
			// (Android 16, Samsung Keyboard): Frames: frame=[104,84][2205,1080],
			// mGivenContentInsets=[0,996][0,0], no touchable region.
			return bounds
		}
		if topInset > 0 {
			bounds.Y += topInset
			bounds.Height -= topInset
			if bounds.Height <= 0 {
				return nil
			}
			return bounds
		}
	}

	// Strategy 3: bare mFrame. Sanity check — a real keyboard is at most ~60% of screen height.
	screenBottom := bounds.Y + bounds.Height
	if screenBottom > 0 && bounds.Height > screenBottom*6/10 {
		return nil
	}
	return bounds
}

// boundsFromMatches converts regex matches [_, left, top, right, bottom] to Bounds.
// Atoi errors are safe to ignore — the regex guarantees \d+ captures.
// Returns nil if the resulting area has zero or negative dimensions.
func boundsFromMatches(matches []string) *core.Bounds {
	left, _ := strconv.Atoi(matches[1])
	top, _ := strconv.Atoi(matches[2])
	right, _ := strconv.Atoi(matches[3])
	bottom, _ := strconv.Atoi(matches[4])

	width := right - left
	height := bottom - top

	if width <= 0 || height <= 0 {
		return nil
	}

	return &core.Bounds{
		X:      left,
		Y:      top,
		Width:  width,
		Height: height,
	}
}

// getKeyboardBounds returns the keyboard frame if visible, nil otherwise.
// Requires device (ShellExecutor) to be available.
func (d *Driver) getKeyboardBounds() *core.Bounds {
	if d.device == nil {
		return nil
	}

	output, err := d.device.Shell("dumpsys window InputMethod")
	if err != nil {
		return nil
	}

	if strings.Contains(output, "mInputShown=false") {
		return nil
	}

	return parseKeyboardFrame(output)
}

// isKeyboardVisible checks if the soft keyboard is currently shown using dumpsys.
func (d *Driver) isKeyboardVisible() bool {
	return d.getKeyboardBounds() != nil
}

// keyboardHiddenConfirmGap separates the two reads keyboardConfirmedHidden needs:
// while the IME is still coming up, dumpsys can report it not shown for a moment.
const keyboardHiddenConfirmGap = 300 * time.Millisecond

// keyboardConfirmedHidden reports hidden only when two reads keyboardHiddenConfirmGap
// apart both say the keyboard is not shown.
func (d *Driver) keyboardConfirmedHidden() bool {
	if d.isKeyboardVisible() {
		return false
	}
	time.Sleep(keyboardHiddenConfirmGap)
	return !d.isKeyboardVisible()
}

// waitKeyboardHidden polls (about 600ms, plus the confirm gap) until the soft
// keyboard is confirmed hidden, allowing for the dismissal animation. When there's
// no shell to inspect (d.device == nil) it reports hidden immediately — the caller
// can't verify, so it best-efforts the result.
func (d *Driver) waitKeyboardHidden() bool {
	if d.device == nil {
		return true
	}
	for i := 0; i < 6; i++ {
		if d.keyboardConfirmedHidden() {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return d.keyboardConfirmedHidden()
}

// tapWouldHitKeyboard returns true if a tap on the element's center would land
// on the keyboard area instead of the element.
func tapWouldHitKeyboard(element, keyboard core.Bounds) bool {
	_, cy := element.Center()
	return cy >= keyboard.Y
}

// consumeInputFlag checks and resets the lastStepWasInput flag.
// Returns true if the previous step was an input step.
func (d *Driver) consumeInputFlag() bool {
	was := d.lastStepWasInput
	d.lastStepWasInput = false
	return was
}

var errKeyboardOpen = fmt.Errorf("keyboard is open — add a `- hideKeyboard` step before this step")

// keyboardSettleWindow bounds how long checkKeyboardBlocking re-samples geometry before
// declaring the element covered. Windows with SOFT_INPUT_ADJUST_RESIZE (e.g. a plain
// AlertDialog whose body scrolls) relayout a few frames after the IME appears or after
// typing: on the first frame the target still reports covered bounds, then the window
// shrinks and the target rises above the keyboard. A single-shot check reads that stale
// first frame and rejects a perfectly tappable element (#127, same class on this driver).
// Var (not const) so tests can shrink it.
var keyboardSettleWindow = 2 * time.Second

// keyboardSettlePoll is the re-sample cadence while waiting for the geometry to settle.
const keyboardSettlePoll = 50 * time.Millisecond

// keyboardStillCovering is the per-sample verdict: true only when the keyboard is visible
// AND a tap on the element's center would land on it.
func keyboardStillCovering(element core.Bounds, keyboard *core.Bounds) bool {
	return keyboard != nil && tapWouldHitKeyboard(element, *keyboard)
}

// checkKeyboardBlocking checks if the keyboard overlaps the target element.
// UIA2 finds elements via the accessibility tree even when the keyboard covers them,
// but coordinate taps land on the keyboard overlay instead. This detects that case and
// fails with a helpful hint instead of silently tapping the keyboard. It re-samples until
// the layout settles (shared core loop), so an IME-resize relayout that lifts the element
// above the keyboard an instant later isn't rejected on the stale first frame.
// Returns nil if this check doesn't apply or element is not blocked — caller should proceed normally.
//
// The keyboard is not only up because the previous step typed: a field with
// autoFocus raises the IME on screen entry, and the IME survives navigation.
// Gating solely on wasInput let those cases through, so the coordinate tap
// landed on the keyboard, the step still reported success, and the following
// `inputText` — which injects global key events — typed into whatever element
// actually held focus. That silent misdirection is #139. So when the previous
// step wasn't an input, fall back to asking whether the keyboard is up at all.
//
// Ordering matters for cost: `wasInput` short-circuits, so the tap-after-typing
// path pays exactly what it did before. Only taps that previously skipped the
// check outright spend a dumpsys, and only to discover the keyboard is down.
func (d *Driver) checkKeyboardBlocking(wasInput bool, sel flow.Selector) *core.CommandResult {
	if !wasInput && d.getKeyboardBounds() == nil {
		return nil
	}

	blocked, kbTop, centerY := core.SettleKeyboardBlocking(
		func() (core.Bounds, bool) {
			// Find element (UIA2 will find it even behind keyboard)
			_, info, err := d.findElementOnce(sel)
			if err != nil || info == nil {
				// Element genuinely not found — let caller do the full-timeout find
				return core.Bounds{}, false
			}
			return info.Bounds, true
		},
		d.getKeyboardBounds,
		keyboardStillCovering,
		keyboardSettleWindow, keyboardSettlePoll,
	)
	if !blocked {
		return nil
	}
	return errorResult(errKeyboardOpen,
		fmt.Sprintf("Element found but keyboard is covering it (keyboard top: %d, element center Y: %d) — add a `- hideKeyboard` step before this step",
			kbTop, centerY))
}
