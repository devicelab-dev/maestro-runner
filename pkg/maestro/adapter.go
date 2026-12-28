package maestro

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// Adapter implements the UIA2Client interface from pkg/driver/uiautomator2
// by translating each method to a WebSocket RPC call to the DeviceLab Android Driver.
type Adapter struct {
	client *Client
}

// NewAdapter creates an adapter backed by the given WebSocket client.
func NewAdapter(client *Client) *Adapter {
	return &Adapter{client: client}
}

// --- Element finding ---

// FindElement finds a single element on the device.
// Returns a cached element with text and bounds pre-populated.
func (a *Adapter) FindElement(strategy, selector string) (*uiautomator2.Element, error) {
	resp, err := a.client.Call("UI.findElement", map[string]interface{}{
		"strategy": strategy,
		"selector": selector,
	})
	if err != nil {
		return nil, err
	}

	var result ElementResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("parse findElement result: %w", err)
	}

	elem := a.newElement(result)
	return elem, nil
}

// ActiveElement returns the currently focused element.
func (a *Adapter) ActiveElement() (*uiautomator2.Element, error) {
	resp, err := a.client.Call("UI.activeElement", nil)
	if err != nil {
		return nil, err
	}

	var result ElementResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("parse activeElement result: %w", err)
	}

	elem := a.newElement(result)
	return elem, nil
}

// SendKeysToActive finds the active element and sends text in a single RPC.
func (a *Adapter) SendKeysToActive(text string) error {
	_, err := a.client.Call("Input.sendKeysToActive", map[string]interface{}{
		"text": text,
	})
	return err
}

// newElement builds a cached element from a find result, with its actions
// routed through the WebSocket driver. Text and bounds come from the find
// itself, so reading them right after costs no round trip.
func (a *Adapter) newElement(result ElementResult) *uiautomator2.Element {
	elem := uiautomator2.NewCachedElement(
		result.ElementID,
		result.Text,
		uiautomator2.ElementRect{
			X:      result.Bounds.X,
			Y:      result.Bounds.Y,
			Width:  result.Bounds.Width,
			Height: result.Bounds.Height,
		},
	)
	if result.ShowingHintText != nil {
		elem.SetShowingHint(*result.ShowingHintText)
	}
	a.wireElementActions(elem, result.ElementID)
	elem.SetTextFunc(func() (string, error) {
		return a.focusedFieldText(result.ElementID, result.Bounds)
	})
	return elem
}

// wireElementActions sets Click/Clear/SendKeys callbacks on a cached element
// to route through the WebSocket driver.
func (a *Adapter) wireElementActions(elem *uiautomator2.Element, elementID string) {
	elem.SetClickFunc(func() error {
		_, err := a.client.Call("Gesture.click", map[string]interface{}{
			"elementId": elementID,
		})
		return err
	})
	elem.SetClearFunc(func() error {
		_, err := a.client.Call("Input.clearElement", map[string]interface{}{
			"elementId": elementID,
		})
		return err
	})
	elem.SetSendKeysFunc(func(text string) error {
		_, err := a.client.Call("Input.sendKeys", map[string]interface{}{
			"elementId": elementID,
			"text":      text,
		})
		return err
	})
}

// focusedFieldText reads the current text of the field a find returned, after
// something has written to it.
//
// The agent has no read-by-elementId call, and re-running the original find is
// unsafe: selectors often match on the very text or hint that typing just
// replaced, so a re-find misses or lands on another element. The field being
// typed into is, in practice, the one holding input focus — a flow taps it
// first, and key events only reach the focused view — so UI.activeElement
// returns a fresh reading of it in one cheap call.
//
// Focus alone does not prove identity, so the focused node must sit where the
// found element sat. Height is left out of the comparison because a multi-line
// field grows as text wraps. When focus is elsewhere the read fails: the caller
// then treats the field as unreadable instead of trusting a stale value.
//
// The reading has the platform's quirks, which callers already allow for: an
// empty EditText reports its hint, and a password field reports bullets.
func (a *Adapter) focusedFieldText(elementID string, at BoundsResult) (string, error) {
	resp, err := a.client.Call("UI.activeElement", nil)
	if err != nil {
		return "", fmt.Errorf("re-read text of %s: %w", elementID, err)
	}
	var focused ElementResult
	if err := json.Unmarshal(resp.Result, &focused); err != nil {
		return "", fmt.Errorf("parse activeElement result: %w", err)
	}
	b := focused.Bounds
	if b.X != at.X || b.Y != at.Y || b.Width != at.Width {
		return "", fmt.Errorf("re-read text of %s: focused element is a different view", elementID)
	}
	return focused.Text, nil
}

// FindFirstOf tries multiple (strategy, selector) pairs in a single RPC,
// returning the first match (in input order). Much cheaper than calling
// FindElement N times since the agent only fetches the accessibility tree
// once (~80-120ms saved per skipped call).
//
// Pairs are passed as flat alternating slices to avoid coupling this package
// to a caller-specific struct type.
func (a *Adapter) FindFirstOf(strategiesAndSelectors []string) (*uiautomator2.Element, error) {
	if len(strategiesAndSelectors)%2 != 0 {
		return nil, fmt.Errorf("findFirstOf: pairs must alternate (strategy, selector)")
	}
	pairs := len(strategiesAndSelectors) / 2
	payload := make([]map[string]string, pairs)
	for i := 0; i < pairs; i++ {
		payload[i] = map[string]string{
			"strategy": strategiesAndSelectors[i*2],
			"selector": strategiesAndSelectors[i*2+1],
		}
	}
	resp, err := a.client.Call("UI.findFirstOf", map[string]interface{}{
		"strategies": payload,
	})
	if err != nil {
		return nil, err
	}
	var result ElementResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("parse findFirstOf result: %w", err)
	}
	elem := a.newElement(result)
	return elem, nil
}

// FindAndClick finds an element and clicks it in a single RPC call.
func (a *Adapter) FindAndClick(strategy, selector string) (*uiautomator2.Element, error) {
	elem, _, err := a.FindAndClickGuarded(strategy, selector, 0, 0)
	return elem, err
}

// FindAndClickGuarded is FindAndClick with the screen dimensions the agent
// needs to reject an untappable rect BEFORE injecting the tap (#162).
//
// The second return reports whether the tap actually fired. An agent older
// than the guard does not send the field and has already clicked, so a missing
// value reads as true and behaviour is unchanged. Passing 0 for either
// dimension disables the check agent-side.
func (a *Adapter) FindAndClickGuarded(strategy, selector string, screenW, screenH int) (*uiautomator2.Element, bool, error) {
	elem, clicked, _, err := a.FindAndClickChecked(strategy, selector, screenW, screenH, false)
	return elem, clicked, err
}

// FindAndClickChecked additionally asks the agent to hit-test the tap point
// when hitTest is set, and returns what blocked the tap when one did.
//
// Geometry cannot tell you a tap will reach its target: a keyboard, scrim or
// dialog on top swallows it. An agent that predates the check ignores the flag
// and behaves as before, so the reason is simply empty.
func (a *Adapter) FindAndClickChecked(strategy, selector string, screenW, screenH int, hitTest bool) (*uiautomator2.Element, bool, string, error) {
	params := map[string]interface{}{
		"strategy": strategy,
		"selector": selector,
	}
	if screenW > 0 && screenH > 0 {
		params["screenWidth"] = screenW
		params["screenHeight"] = screenH
	}
	if hitTest {
		params["hitTest"] = true
	}
	resp, err := a.client.Call("Gesture.findAndClick", params)
	if err != nil {
		return nil, false, "", err
	}

	var result ElementResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, false, "", fmt.Errorf("parse findAndClick result: %w", err)
	}

	elem := a.newElement(result)
	clicked := result.Clicked == nil || *result.Clicked
	return elem, clicked, result.BlockedBy, nil
}

// FindFirstAndClickChecked is FindAndClickChecked for the first of several
// forms that matches: strategiesAndSelectors alternates strategy, selector.
// The agent tries them in order on one read of the screen and returns which
// one it tapped.
func (a *Adapter) FindFirstAndClickChecked(strategiesAndSelectors []string, screenW, screenH int, hitTest bool) (*uiautomator2.Element, bool, string, int, error) {
	if len(strategiesAndSelectors) == 0 || len(strategiesAndSelectors)%2 != 0 {
		return nil, false, "", -1, fmt.Errorf("findFirstAndClick: pairs must alternate (strategy, selector)")
	}
	payload := make([]map[string]string, len(strategiesAndSelectors)/2)
	for i := range payload {
		payload[i] = map[string]string{
			"strategy": strategiesAndSelectors[i*2],
			"selector": strategiesAndSelectors[i*2+1],
		}
	}
	params := map[string]interface{}{"strategies": payload}
	if screenW > 0 && screenH > 0 {
		params["screenWidth"] = screenW
		params["screenHeight"] = screenH
	}
	if hitTest {
		params["hitTest"] = true
	}
	resp, err := a.client.Call("Gesture.findFirstAndClick", params)
	if err != nil {
		return nil, false, "", -1, err
	}
	var result ElementResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, false, "", -1, fmt.Errorf("parse findFirstAndClick result: %w", err)
	}
	clicked := result.Clicked == nil || *result.Clicked
	return a.newElement(result), clicked, result.BlockedBy, result.MatchedIndex, nil
}

// --- Timeouts ---

// SetImplicitWait sets the implicit wait timeout for element finding.
func (a *Adapter) SetImplicitWait(timeout time.Duration) error {
	_, err := a.client.Call("Settings.update", map[string]interface{}{
		"implicitWait": timeout.Milliseconds(),
	})
	return err
}

// --- Gestures ---

// Click taps at the given coordinates.
func (a *Adapter) Click(x, y int) error {
	_, err := a.client.Call("Gesture.click", map[string]interface{}{
		"x": x, "y": y,
	})
	return err
}

// ClickChecked taps at (x, y) like Click, aimed at the element with bounds
// target, and returns the description of another window the agent found over
// the point (the keyboard, a dialog, an overlay) that would receive the tap
// instead; "" when the tap reaches the target's window, or from an agent too
// old to check. The tap goes out either way.
func (a *Adapter) ClickChecked(x, y int, target core.Bounds) (string, error) {
	return a.touchChecked("Gesture.click", map[string]interface{}{"x": x, "y": y}, target)
}

// DoubleClickChecked double-taps at (x, y) like DoubleClick, reporting another
// window over the point as ClickChecked does.
func (a *Adapter) DoubleClickChecked(x, y int, target core.Bounds) (string, error) {
	return a.touchChecked("Gesture.doubleClick", map[string]interface{}{"x": x, "y": y}, target)
}

// LongClickChecked long-presses at (x, y) like LongClick, reporting another
// window over the point as ClickChecked does.
func (a *Adapter) LongClickChecked(x, y, durationMs int, target core.Bounds) (string, error) {
	return a.touchChecked("Gesture.longClick", map[string]interface{}{"x": x, "y": y, "durationMs": durationMs}, target)
}

// touchChecked sends a coordinate gesture with the target's bounds and returns
// the agent's coveredBy ("" when absent).
func (a *Adapter) touchChecked(method string, params map[string]interface{}, target core.Bounds) (string, error) {
	params["targetLeft"] = target.X
	params["targetTop"] = target.Y
	params["targetRight"] = target.X + target.Width
	params["targetBottom"] = target.Y + target.Height
	resp, err := a.client.Call(method, params)
	if err != nil {
		return "", err
	}
	var result struct {
		CoveredBy string `json:"coveredBy"`
	}
	if len(resp.Result) > 0 {
		_ = json.Unmarshal(resp.Result, &result)
	}
	return result.CoveredBy, nil
}

// DoubleClick double-taps at the given coordinates.
func (a *Adapter) DoubleClick(x, y int) error {
	_, err := a.client.Call("Gesture.doubleClick", map[string]interface{}{
		"x": x, "y": y,
	})
	return err
}

// DoubleClickElement double-taps on an element.
func (a *Adapter) DoubleClickElement(elementID string) error {
	_, err := a.client.Call("Gesture.doubleClick", map[string]interface{}{
		"elementId": elementID,
	})
	return err
}

// LongClick long-presses at the given coordinates.
func (a *Adapter) LongClick(x, y, durationMs int) error {
	_, err := a.client.Call("Gesture.longClick", map[string]interface{}{
		"x": x, "y": y, "durationMs": durationMs,
	})
	return err
}

// LongClickElement long-presses on an element.
func (a *Adapter) LongClickElement(elementID string, durationMs int) error {
	_, err := a.client.Call("Gesture.longClick", map[string]interface{}{
		"elementId": elementID, "durationMs": durationMs,
	})
	return err
}

// ScrollInArea performs a scroll gesture in a rectangular area.
func (a *Adapter) ScrollInArea(area uiautomator2.RectModel, direction string, percent float64, speed int) error {
	_, err := a.client.Call("Gesture.scroll", map[string]interface{}{
		"area": map[string]interface{}{
			"left": area.Left, "top": area.Top,
			"width": area.Width, "height": area.Height,
		},
		"direction": direction,
		"percent":   percent,
		"speed":     speed,
	})
	return err
}

// SwipeInArea performs a swipe gesture in a rectangular area.
func (a *Adapter) SwipeInArea(area uiautomator2.RectModel, direction string, percent float64, speed int) error {
	_, err := a.client.Call("Gesture.swipe", map[string]interface{}{
		"area": map[string]interface{}{
			"left": area.Left, "top": area.Top,
			"width": area.Width, "height": area.Height,
		},
		"direction": direction,
		"percent":   percent,
		"speed":     speed,
	})
	return err
}

// SwipeCoords runs a swipe between explicit points over durationMs, injected
// in-process by the agent.
//
// The alternative, `adb shell input swipe`, always lifts the pointer at speed,
// so the view flings and the scroll distance depends on momentum the platform
// computes from timings that shift with machine load (#141). The agent's path
// primes the touch slop and holds the pointer still before lifting, which the
// shell command cannot express.
func (a *Adapter) SwipeCoords(startX, startY, endX, endY, durationMs int) error {
	_, err := a.client.Call("Gesture.swipe", map[string]interface{}{
		"startX":     startX,
		"startY":     startY,
		"endX":       endX,
		"endY":       endY,
		"durationMs": durationMs,
	})
	return err
}

// --- Navigation ---

// Back presses the back button.
func (a *Adapter) Back() error {
	_, err := a.client.Call("Input.pressKeyCode", map[string]interface{}{
		"keyCode": uiautomator2.KeyCodeBack,
	})
	return err
}

// HideKeyboard hides the on-screen keyboard.
func (a *Adapter) HideKeyboard() error {
	_, err := a.client.Call("Input.hideKeyboard", nil)
	return err
}

// PressKeyCode presses a key by key code.
func (a *Adapter) PressKeyCode(keyCode int) error {
	_, err := a.client.Call("Input.pressKeyCode", map[string]interface{}{
		"keyCode": keyCode,
	})
	return err
}

// SendKeyActions sends text character-by-character via key events.
func (a *Adapter) SendKeyActions(text string) error {
	_, err := a.client.Call("Input.sendKeyActions", map[string]interface{}{
		"text": text,
	})
	return err
}

// SendKeyActionsWithDelay types text as key events with a pause of delayMs
// after each character. An agent that predates delayMs types without pauses.
func (a *Adapter) SendKeyActionsWithDelay(text string, delayMs int) error {
	_, err := a.client.Call("Input.sendKeyActions", map[string]interface{}{
		"text":    text,
		"delayMs": delayMs,
	})
	return err
}

// AddMedia inserts a single media file into the device MediaStore via the
// on-device agent (base64-encoded bytes over the RPC channel).
func (a *Adapter) AddMedia(name, mime string, data []byte) error {
	_, err := a.client.Call("Media.add", map[string]interface{}{
		"name": name,
		"mime": mime,
		"data": base64.StdEncoding.EncodeToString(data),
	})
	return err
}

// --- Device state ---

// Screenshot captures the screen and returns image bytes.
func (a *Adapter) Screenshot() ([]byte, error) {
	resp, err := a.client.Call("UI.screenshot", nil)
	if err != nil {
		return nil, err
	}

	// Binary frame — raw image bytes, no base64 decoding needed
	if resp.BinaryData != nil {
		return resp.BinaryData, nil
	}

	// Fallback: JSON text frame with base64-encoded data
	var result ScreenshotResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("parse screenshot result: %w", err)
	}

	return base64.StdEncoding.DecodeString(result.Data)
}

// Source returns the UI hierarchy as XML.
func (a *Adapter) Source() (string, error) {
	resp, err := a.client.Call("UI.getSource", nil)
	if err != nil {
		return "", err
	}

	var result SourceResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return "", fmt.Errorf("parse source result: %w", err)
	}

	return result.XML, nil
}

// Snapshot returns the XML of every window's full accessibility tree, with
// hint text, in one read. waitForIdleMs is how long the agent first waits for
// the app to go idle; 0 reads at once.
func (a *Adapter) Snapshot(waitForIdleMs int) (string, error) {
	resp, err := a.client.Call("UI.snapshot", map[string]interface{}{"waitForIdleMs": waitForIdleMs})
	if err != nil {
		return "", err
	}

	var result SourceResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return "", fmt.Errorf("parse snapshot result: %w", err)
	}

	return result.XML, nil
}

// GetOrientation returns the current device orientation.
func (a *Adapter) GetOrientation() (string, error) {
	resp, err := a.client.Call("Device.getOrientation", nil)
	if err != nil {
		return "", err
	}

	var result OrientationResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return "", fmt.Errorf("parse orientation result: %w", err)
	}

	return result.Orientation, nil
}

// SetOrientation sets the device orientation.
func (a *Adapter) SetOrientation(orientation string) error {
	_, err := a.client.Call("Device.setOrientation", map[string]interface{}{
		"orientation": orientation,
	})
	return err
}

// GetClipboard returns the clipboard text.
func (a *Adapter) GetClipboard() (string, error) {
	resp, err := a.client.Call("Device.getClipboard", nil)
	if err != nil {
		return "", err
	}

	var result ClipboardResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return "", fmt.Errorf("parse clipboard result: %w", err)
	}

	return result.Text, nil
}

// SetClipboard sets the clipboard text.
func (a *Adapter) SetClipboard(text string) error {
	_, err := a.client.Call("Device.setClipboard", map[string]interface{}{
		"text": text,
	})
	return err
}

// SetLocation moves the device to latitude,longitude through the agent's test
// location providers; the agent keeps it there until the session ends.
func (a *Adapter) SetLocation(latitude, longitude float64) error {
	_, err := a.client.Call("Device.setLocation", map[string]interface{}{
		"latitude":  latitude,
		"longitude": longitude,
	})
	return err
}

// GetDeviceInfo returns device information.
func (a *Adapter) GetDeviceInfo() (*uiautomator2.DeviceInfo, error) {
	resp, err := a.client.Call("Device.getInfo", nil)
	if err != nil {
		return nil, err
	}

	var result DeviceResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("parse device info result: %w", err)
	}

	return &uiautomator2.DeviceInfo{
		Manufacturer:    result.Manufacturer,
		Model:           result.Model,
		Brand:           result.Brand,
		APIVersion:      strconv.Itoa(result.SDK),
		PlatformVersion: result.PlatformVersion,
		RealDisplaySize: result.DisplaySize,
		DisplayDensity:  result.DisplayDensity,
	}, nil
}

// --- App lifecycle ---

// LaunchApp launches an app by package name.
func (a *Adapter) LaunchApp(appID string, arguments map[string]interface{}) error {
	params := map[string]interface{}{"appId": appID}
	if len(arguments) > 0 {
		params["arguments"] = arguments
	}
	_, err := a.client.Call("Device.launchApp", params)
	return err
}

// ForceStop force-stops an app on-device via the driver (no USB roundtrip).
func (a *Adapter) ForceStop(appID string) error {
	_, err := a.client.Call("Device.forceStop", map[string]interface{}{
		"appId": appID,
	})
	return err
}

// ClearAppData clears app data on-device via the driver (no USB roundtrip).
func (a *Adapter) ClearAppData(appID string) error {
	_, err := a.client.Call("Device.clearAppData", map[string]interface{}{
		"appId": appID,
	})
	return err
}

// GrantPermissions grants a list of Android permissions to an app on-device (no USB roundtrip).
func (a *Adapter) GrantPermissions(appID string, permissions []string) error {
	_, err := a.client.Call("Device.grantPermissions", map[string]interface{}{
		"appId":       appID,
		"permissions": permissions,
	})
	return err
}

// --- Settings ---

// SetAppiumSettings configures driver settings.
func (a *Adapter) SetAppiumSettings(settings map[string]interface{}) error {
	_, err := a.client.Call("Settings.update", settings)
	return err
}

// WaitForSettle waits for the UI to settle using accessibility event tracking.
// Returns true if settled within timeout, false if timed out.
func (a *Adapter) WaitForSettle(timeoutMs, quietMs int) (bool, error) {
	resp, err := a.client.Call("UI.waitForSettle", map[string]interface{}{
		"timeout": timeoutMs,
		"quiet":   quietMs,
	})
	if err != nil {
		return false, err
	}

	var result struct {
		Settled bool `json:"settled"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return false, err
	}
	return result.Settled, nil
}

// WaitForWindowUpdate asks the agent to wait for a window-content-changed
// accessibility event on the target package. Returns true if such an event
// fires within timeoutMs (window is animating / updating), false if no
// event fires (window is stable). Mirrors Maestro's isWindowUpdating.
func (a *Adapter) WaitForWindowUpdate(appID string, timeoutMs int) (bool, error) {
	resp, err := a.client.Call("UI.waitForWindowUpdate", map[string]interface{}{
		"appId":   appID,
		"timeout": timeoutMs,
	})
	if err != nil {
		return false, err
	}
	var result struct {
		Updated bool `json:"updated"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return false, err
	}
	return result.Updated, nil
}

// TreeHash returns a hash of the current accessibility tree. Used by lazy
// retry: capture before tap, compare after a failing assertion to detect
// "screen unchanged → tap had no effect → retry". Returned as uint64 but
// the wire type is int64 (Java's signed long) — we convert via bit pattern
// so values are comparable across calls.
func (a *Adapter) TreeHash() (uint64, error) {
	resp, err := a.client.Call("UI.treeHash", map[string]interface{}{})
	if err != nil {
		return 0, err
	}
	var result struct {
		Hash int64 `json:"hash"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return 0, err
	}
	return uint64(result.Hash), nil
}

// --- Session management ---

// CreateSession creates a session on the driver.
func (a *Adapter) CreateSession() (*SessionResult, error) {
	resp, err := a.client.Call("Session.create", map[string]interface{}{
		"capabilities": map[string]interface{}{
			"platformName": "Android",
		},
	})
	if err != nil {
		return nil, err
	}

	var result SessionResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("parse session result: %w", err)
	}

	return &result, nil
}

// DeleteSession ends the session.
func (a *Adapter) DeleteSession() error {
	_, err := a.client.Call("Session.delete", nil)
	return err
}

// DetectWebView detects if the current screen contains a WebView or browser.
func (a *Adapter) DetectWebView() (*core.WebViewInfo, error) {
	resp, err := a.client.Call("UI.detectWebView", nil)
	if err != nil {
		return nil, err
	}

	var result struct {
		HasWebView bool                   `json:"hasWebView"`
		Webview    map[string]interface{} `json:"webview"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return nil, err
	}

	if !result.HasWebView {
		return nil, nil
	}

	info := &core.WebViewInfo{}
	if t, ok := result.Webview["type"].(string); ok {
		info.Type = t
	}
	if p, ok := result.Webview["packageName"].(string); ok {
		info.PackageName = p
	}
	if c, ok := result.Webview["className"].(string); ok {
		info.ClassName = c
	}
	return info, nil
}

// Status checks if the driver is ready.
func (a *Adapter) Status() (bool, error) {
	resp, err := a.client.Call("Session.status", nil)
	if err != nil {
		return false, err
	}

	var result struct {
		Ready bool `json:"ready"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return false, err
	}

	return result.Ready, nil
}

// TrustedIdle reports whether the agent runs inside the app and the app's
// main thread tells when the screen is idle (on apksim, where the agent runs inside the app).
func (a *Adapter) TrustedIdle() bool {
	resp, err := a.client.Call("Session.status", nil)
	if err != nil {
		return false
	}
	var result struct {
		TrustedIdle bool `json:"trustedIdle"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return false
	}
	return result.TrustedIdle
}

// ScrollAction scrolls the largest scrollable container one step through
// accessibility, with no gesture (on apksim, where the agent runs inside the app). False when the agent
// did not scroll and the caller should use a gesture.
func (a *Adapter) ScrollAction(direction string) (bool, error) {
	resp, err := a.client.Call("Gesture.scrollAction", map[string]interface{}{"direction": direction})
	if err != nil {
		return false, err
	}
	var result struct {
		Scrolled bool `json:"scrolled"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return false, err
	}
	return result.Scrolled, nil
}

// OpenLink opens a link from inside the app's process (on apksim, where the agent runs inside the app).
func (a *Adapter) OpenLink(url string) error {
	_, err := a.client.Call("Device.openLink", map[string]interface{}{"url": url})
	return err
}

// ApksimRotate turns apksim's display from inside the app (degrees 0/90/180/270).
func (a *Adapter) ApksimRotate(degrees int) error {
	_, err := a.client.Call("Device.apksimRotate", map[string]interface{}{"degrees": degrees})
	return err
}

// ScreenshotFull returns a full-size PNG of the display.
func (a *Adapter) ScreenshotFull() ([]byte, error) {
	resp, err := a.client.Call("UI.screenshot", map[string]interface{}{"full": true})
	if err != nil {
		return nil, err
	}
	if resp.BinaryData == nil {
		return nil, fmt.Errorf("no image returned")
	}
	return resp.BinaryData, nil
}
