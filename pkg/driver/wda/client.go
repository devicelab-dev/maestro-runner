// Package wda provides WebDriverAgent client for iOS automation.
package wda

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"

	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// Client is an HTTP client for WebDriverAgent.
type Client struct {
	baseURL    string
	sessionID  string
	httpClient *http.Client

	// What the last page-source reads gave: when one last succeeded, and the
	// error of the last that failed. A wait that never found its element can
	// then say the screen could not be read at all.
	sourceMu     sync.Mutex
	sourceOKAt   time.Time
	sourceErr    error
	sourceErrsAt time.Time

	// typedClear: clear a field with typed backspaces instead of WebDriverAgent's
	// hardware-keyboard Clear key (useClearTextShortcut false). On for a
	// simulator only; NewDriver sets it from the device.
	typedClear bool

	// launchEnv is added to the environment of every app launch (--launch-env).
	launchEnv map[string]string

	// extraSettings are the run's own WebDriverAgent settings (--wda-setting).
	extraSettings map[string]interface{}
}

// SetLaunchEnv adds environment variables to every launch of an app from now
// on: the launch that comes with a new session, and each LaunchAppWithArgs,
// whose own environment wins for the same name.
func (c *Client) SetLaunchEnv(env map[string]string) {
	c.launchEnv = env
}

// SetExtraSettings gives WebDriverAgent settings to every session created from
// now on. They take precedence: a value the driver sends for the same setting,
// now or later in the session, is replaced by the one given here.
func (c *Client) SetExtraSettings(settings map[string]interface{}) {
	c.extraSettings = settings
}

// SourceUnreadableSince returns the last page-source error when no read
// succeeded since t and at least one failed; nil otherwise.
func (c *Client) SourceUnreadableSince(t time.Time) error {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	if c.sourceErr == nil || c.sourceErrsAt.Before(t) || !c.sourceOKAt.Before(t) {
		return nil
	}
	return c.sourceErr
}

func (c *Client) noteSource(err error) {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	if err == nil {
		c.sourceOKAt = time.Now()
		return
	}
	c.sourceErr, c.sourceErrsAt = err, time.Now()
}

// NewClient creates a new WDA client.
//
// The address is 127.0.0.1, not localhost: WDA (and the go-ios forward to a
// device) listen on IPv4, while localhost resolves to ::1 first, so any other
// server bound to [::1] on the same port answered every WDA call.
func NewClient(port uint16) *Client {
	return &Client{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		httpClient: &http.Client{
			Timeout:   60 * time.Second,
			Transport: newWDATransport(),
		},
	}
}

// NewClientURL creates a client for a WebDriverAgent at rawURL, such as
// http://127.0.0.1:8100, for one that something else started.
func NewClientURL(rawURL string) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid WDA URL %q (want http://host:port): %w", rawURL, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid WDA URL %q: want http://host:port", rawURL)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid WDA URL %q: port %s is out of range", rawURL, p)
		}
	}
	if u.User != nil {
		return nil, fmt.Errorf("invalid WDA URL: WDA takes no user or password")
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, fmt.Errorf("invalid WDA URL %q: want http://host:port, with no path, query or fragment", rawURL)
	}
	return &Client{
		baseURL: strings.TrimRight(u.String(), "/"),
		httpClient: &http.Client{
			Timeout:   60 * time.Second,
			Transport: newWDATransport(),
		},
	}, nil
}

// wdaIdleConnsPerHost is how many idle connections the client keeps open to WebDriverAgent.
// The driver sends up to four requests at once (an element's name, rect, text and displayed;
// a tap's four lookups), and Go keeps two idle connections per host by default, so every such
// burst closed two connections and opened two new ones. On a real iPhone reached through a
// forward (SSH, then iproxy), a new connection took about 300 ms, and the two opened together
// failed at once with EOF in 297 of 996 bursts of one 44-flow run, always both of them and
// never a kept connection. Kept for every request of a burst, no new ones are needed.
const wdaIdleConnsPerHost = 8

// newWDATransport is Go's default transport with room to keep a whole burst's connections.
func newWDATransport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	t := base.Clone()
	t.MaxIdleConnsPerHost = wdaIdleConnsPerHost
	return t
}

// Session management

// CreateSession creates a new WDA session.
// If alertAction is non-empty ("accept" or "dismiss"), it sets defaultAlertAction
// in the session capabilities, enabling WDA's auto alert handling for permission dialogs.
func (c *Client) CreateSession(bundleID string, alertAction string) error {
	alwaysMatch := map[string]interface{}{
		"bundleId":                bundleID,
		"shouldWaitForQuiescence": false,
		"waitForIdleTimeout":      0,
	}
	if alertAction != "" {
		alwaysMatch["defaultAlertAction"] = alertAction
	}
	if len(c.launchEnv) > 0 { // a new session launches the app
		alwaysMatch["environment"] = c.launchEnv
	}
	caps := map[string]interface{}{
		"capabilities": map[string]interface{}{
			"alwaysMatch": alwaysMatch,
		},
	}

	// A session with a bundleId launches the app, so it waits for iOS to
	// register the app as a launch does.
	resp, err := c.postLaunch("/session", caps, bundleID)
	if err != nil {
		return fmt.Errorf("failed to create session: %w", err)
	}

	// Extract session ID
	if value, ok := resp["value"].(map[string]interface{}); ok {
		if sessionID, ok := value["sessionId"].(string); ok {
			c.sessionID = sessionID
		}
	}
	if c.sessionID == "" {
		if sessionID, ok := resp["sessionId"].(string); ok {
			c.sessionID = sessionID
		}
	}

	// Raise the snapshot depth cap. WebDriverAgent defaults snapshotMaxDepth to
	// 50, which clips deep React Native (Fabric / New Architecture) trees:
	// content nested inside a ScrollView sits below level 50 and drops out of
	// the hierarchy, so assertVisible / extendedWaitUntil on those ids time out
	// even though stock Maestro's XCTest traversal (no such cap) sees them
	// (#171). Applied here so every session — the primary one and the one
	// launchApp recreates — gets it.
	//
	// useClearTextShortcut: WebDriverAgent's first try at clearing a field is
	// a hardware keyboard's Clear key (an IOHIDEvent). On a simulator iOS then
	// takes a hardware keyboard as attached and keeps the software keyboard
	// parked below the screen whenever a field has focus, so what an app shows
	// with the keyboard (a betslip's stake chips) never appears; there the
	// field is cleared with typed backspaces, as Maestro erases. A real
	// iPhone keeps its keyboard up after the Clear key, and typed backspaces
	// erase only what is left of the cursor: a tap in the middle of a
	// one-digit field put the cursor before the digit about half the time,
	// and nothing was erased. Sent either way, since WebDriverAgent keeps it
	// process-wide.
	_ = c.UpdateSettings(map[string]interface{}{
		"snapshotMaxDepth":     wdaSnapshotMaxDepth(),
		"useClearTextShortcut": !c.typedClear,
	})

	// Sent on their own, so a refused one ends the session and says why
	// instead of taking the settings above down with it unnoticed.
	if len(c.extraSettings) > 0 {
		if err := c.UpdateSettings(c.extraSettings); err != nil {
			_ = c.DeleteSession() // or the next launchApp would run on in it
			return fmt.Errorf("WebDriverAgent refused --wda-setting: %w", err)
		}
	}

	return nil
}

// wdaSnapshotMaxDepth is the WebDriverAgent accessibility-snapshot depth cap.
// With a cap above 62, XCTest returns no elements at all for a screen nested
// deeper than 62 levels, so a deep screen came back blank at the old default
// of 100 (#171, measured on iOS 27). 62 is the deepest cap that still returns
// it, and is the same as 100 for any screen 100 worked on. Override with
// MAESTRO_WDA_SNAPSHOT_MAX_DEPTH.
func wdaSnapshotMaxDepth() int {
	const defaultDepth = 62
	if v := os.Getenv("MAESTRO_WDA_SNAPSHOT_MAX_DEPTH"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultDepth
}

// gesture posts a coordinate gesture (a tap, press or drag at x,y) with
// WebDriverAgent's snapshotMaxDepth at 1. WebDriverAgent makes the point an
// XCUICoordinate on the app, and XCTest snapshots the app down to
// snapshotMaxDepth before it touches, though the touch needs only the app's
// frame. On a heavy screen that snapshot takes seconds on a real iPhone,
// before every touch: from a long live list a /wda/tap took
// 3.5-4.1 s at depth 50 on an iPhone 13 (iOS 18) and 0.9 s at depth 1, and on
// iOS 17 each such tap froze the app for seconds. The depth goes back to
// wdaSnapshotMaxDepth() after the gesture, so finds and page sources still
// see the whole tree. If WebDriverAgent refuses the setting, the gesture goes
// as before.
func (c *Client) gesture(path string, body map[string]interface{}) error {
	lowered := c.UpdateSettings(map[string]interface{}{"snapshotMaxDepth": 1}) == nil
	_, err := c.post(c.sessionPath(path), body)
	if lowered {
		depth := map[string]interface{}{"snapshotMaxDepth": wdaSnapshotMaxDepth()}
		if restoreErr := c.UpdateSettings(depth); restoreErr != nil {
			if restoreErr = c.UpdateSettings(depth); restoreErr != nil {
				logger.Warn("WDA: snapshotMaxDepth stayed 1 after a gesture, so finds see only the app: %v", restoreErr)
			}
		}
	}
	return err
}

// UpdateSettings updates WDA session settings.
// Supports keys like shouldWaitForQuiescence, waitForIdleTimeout, etc.
// A setting the run gives itself (SetExtraSettings) keeps the run's value.
func (c *Client) UpdateSettings(settings map[string]interface{}) error {
	if len(c.extraSettings) > 0 {
		merged := make(map[string]interface{}, len(settings))
		for name, value := range settings {
			if own, ok := c.extraSettings[name]; ok {
				value = own
			}
			merged[name] = value
		}
		settings = merged
	}
	_, err := c.post(c.sessionPath("/appium/settings"), map[string]interface{}{
		"settings": settings,
	})
	return err
}

// DisableQuiescence disables WDA's wait-for-quiescence behavior.
// This prevents the XCTest "-[XCUIApplicationProcess waitForQuiescenceIncludingAnimationsIdle:]"
// crash on certain Xcode/iOS version combinations.
func (c *Client) DisableQuiescence() error {
	return c.UpdateSettings(map[string]interface{}{
		"shouldWaitForQuiescence": false,
		"waitForIdleTimeout":      0,
		"animationCoolOffTimeout": 0,
	})
}

// DeleteSession ends the current session.
func (c *Client) DeleteSession() error {
	if c.sessionID == "" {
		return nil
	}
	_, err := c.delete(fmt.Sprintf("/session/%s", c.sessionID))
	c.sessionID = ""
	return err
}

// DeleteSessionWithin ends the current session, giving WDA at most d to
// answer.
func (c *Client) DeleteSessionWithin(d time.Duration) error {
	if c.sessionID == "" {
		return nil
	}
	short := &Client{baseURL: c.baseURL, sessionID: c.sessionID, httpClient: &http.Client{Timeout: d, Transport: c.httpClient.Transport}}
	err := short.DeleteSession()
	c.sessionID = ""
	return err
}

// HasSession returns true if a session is active.
func (c *Client) HasSession() bool {
	return c.sessionID != ""
}

// SessionID returns the current session ID.
func (c *Client) SessionID() string {
	return c.sessionID
}

// Status returns WDA status.
func (c *Client) Status() (map[string]interface{}, error) {
	return c.get("/status")
}

// App management

// LaunchApp launches an app by bundle ID.
func (c *Client) LaunchApp(bundleID string) error {
	return c.LaunchAppWithArgs(bundleID, nil, nil)
}

// LaunchAppWithArgs launches an app with optional arguments and environment variables.
func (c *Client) LaunchAppWithArgs(bundleID string, arguments []string, environment map[string]string) error {
	body := map[string]interface{}{
		"bundleId": bundleID,
	}
	if len(arguments) > 0 {
		body["arguments"] = arguments
	}
	if len(c.launchEnv) > 0 {
		merged := make(map[string]string, len(c.launchEnv)+len(environment))
		for name, value := range c.launchEnv {
			merged[name] = value
		}
		for name, value := range environment {
			merged[name] = value
		}
		environment = merged
	}
	if len(environment) > 0 {
		body["environment"] = environment
	}
	_, err := c.postLaunch(c.sessionPath("/wda/apps/launch"), body, bundleID)
	return err
}

// appNotFound is how WDA's launch fails while iOS does not know the app:
// FrontBoard's NotFound. /wda/apps/launch words it "Application … is unknown
// to FrontBoard" (iOS 17 and 26) or "Unknown application display identifier
// …" (iOS 18); a new session "Application info provider
// (FBSApplicationLibrary) returned nil for …" (iOS 26 and 27). On a real
// device it happens right after an install (clearState's reinstall): the
// launch is sent before iOS has registered the app, and the same launch
// succeeds a few seconds later.
const appNotFound = "FBSOpenApplicationErrorDomain Code=4"

// How long, and how often, a launch is sent again while it fails with
// appNotFound. An app that is not installed at all fails after launchRetryFor.
var (
	launchRetryFor   = 10 * time.Second
	launchRetryEvery = 500 * time.Millisecond
)

// postLaunch posts a request that launches bundleID, sending it again while
// iOS has not registered the app yet. It logs one line when it had to.
func (c *Client) postLaunch(path string, body interface{}, bundleID string) (map[string]interface{}, error) {
	start := time.Now()
	for tries := 1; ; tries++ {
		resp, err := c.post(path, body)
		if err == nil || !strings.Contains(err.Error(), appNotFound) || time.Since(start) >= launchRetryFor {
			if tries > 1 {
				took := time.Since(start).Round(10 * time.Millisecond)
				if err != nil {
					logger.Warn("WDA launch of %s: iOS still did not know the app after %d tries in %s", bundleID, tries, took)
				} else {
					logger.Info("WDA launch of %s: iOS had not registered the app yet; launched after %d tries in %s", bundleID, tries, took)
				}
			}
			return resp, err
		}
		time.Sleep(launchRetryEvery)
	}
}

// TerminateApp terminates an app by bundle ID.
func (c *Client) TerminateApp(bundleID string) error {
	_, err := c.post(c.sessionPath("/wda/apps/terminate"), map[string]interface{}{
		"bundleId": bundleID,
	})
	return err
}

// AppState returns XCUIApplication.State for an app: 1 not running, 2
// running in the background (suspended), 3 running in the background, 4
// running in the foreground.
func (c *Client) AppState(bundleID string) (int, error) {
	resp, err := c.post(c.sessionPath("/wda/apps/state"), map[string]interface{}{
		"bundleId": bundleID,
	})
	if err != nil {
		return 0, err
	}
	state, ok := resp["value"].(float64)
	if !ok {
		return 0, fmt.Errorf("unexpected app state response: %v", resp["value"])
	}
	return int(state), nil
}

// ActivateApp brings an app to foreground.
func (c *Client) ActivateApp(bundleID string) error {
	_, err := c.post(c.sessionPath("/wda/apps/activate"), map[string]interface{}{
		"bundleId": bundleID,
	})
	return err
}

// Touch actions

// Tap performs a tap at coordinates.
func (c *Client) Tap(x, y float64) error {
	return c.gesture("/wda/tap", map[string]interface{}{
		"x": x,
		"y": y,
	})
}

// DoubleTap performs a double tap at coordinates.
func (c *Client) DoubleTap(x, y float64) error {
	return c.gesture("/wda/doubleTap", map[string]interface{}{
		"x": x,
		"y": y,
	})
}

// LongPress performs a long press at coordinates.
func (c *Client) LongPress(x, y float64, durationSec float64) error {
	return c.gesture("/wda/touchAndHold", map[string]interface{}{
		"x":        x,
		"y":        y,
		"duration": durationSec,
	})
}

// swipeMoveMs is how long the finger takes to travel from start to end.
const swipeMoveMs = 100

// Swipe touches (fromX, fromY), moves to (toX, toY) in swipeMoveMs, rests
// there for durationSec, then lifts — Maestro's iOS swipe shape. It goes
// through W3C actions, which WDA turns into an XCPointerEventPath.
//
// It used to be /wda/dragfromtoforduration, where the duration is a hold
// before the move: the finger sat still on whatever row was under it, and in
// a list iOS took that as a tap on the row (DDG Settings opened a link in
// Safari mid-scroll).
func (c *Client) Swipe(fromX, fromY, toX, toY float64, durationSec float64) error {
	return c.pointerDrag(fromX, fromY, toX, toY, swipeMoveMs, int(durationSec*1000))
}

// Flick touches (fromX, fromY), moves to (toX, toY) in moveMs and lifts at
// once: the short drag Maestro's iOS hideKeyboard makes.
func (c *Client) Flick(fromX, fromY, toX, toY float64, moveMs int) error {
	return c.pointerDrag(fromX, fromY, toX, toY, moveMs, 0)
}

// pointerDrag is one finger's W3C touch: down at the start, a move of moveMs
// to the end, a rest of restMs there, up.
func (c *Client) pointerDrag(fromX, fromY, toX, toY float64, moveMs, restMs int) error {
	if restMs < 0 {
		restMs = 0
	}
	return c.gesture("/actions", map[string]interface{}{
		"actions": []interface{}{
			map[string]interface{}{
				"type":       "pointer",
				"id":         "finger1",
				"parameters": map[string]interface{}{"pointerType": "touch"},
				"actions": []interface{}{
					map[string]interface{}{"type": "pointerMove", "duration": 0, "x": fromX, "y": fromY},
					map[string]interface{}{"type": "pointerDown", "button": 0},
					map[string]interface{}{"type": "pointerMove", "duration": moveMs, "x": toX, "y": toY},
					map[string]interface{}{"type": "pause", "duration": restMs},
					map[string]interface{}{"type": "pointerUp", "button": 0},
				},
			},
		},
	})
}

// DragFromTo presses at the start point, holds, then drags to the end point.
// The endpoint maps to XCUITest's press(forDuration:thenDragTo:), so
// pressDurationSec is the hold before the move — the lift gesture reorder UIs
// wait for. XCUITest paces the move itself; the drag speed is not ours to set.
func (c *Client) DragFromTo(fromX, fromY, toX, toY, pressDurationSec float64) error {
	return c.gesture("/wda/dragfromtoforduration", map[string]interface{}{
		"fromX":    fromX,
		"fromY":    fromY,
		"toX":      toX,
		"toY":      toY,
		"duration": pressDurationSec,
	})
}

// Input

// SendKeys types text. If frequency > 0, it overrides the session typing speed (keys/sec).
func (c *Client) SendKeys(text string, frequency int) error {
	body := map[string]interface{}{
		"value": strings.Split(text, ""),
	}
	if frequency > 0 {
		body["frequency"] = frequency
	}
	_, err := c.post(c.sessionPath("/wda/keys"), body)
	return err
}

// ElementSendKeys types text into an element. If frequency > 0, it overrides the session typing speed (keys/sec).
func (c *Client) ElementSendKeys(elementID, text string, frequency int) error {
	body := map[string]interface{}{
		"value": strings.Split(text, ""),
	}
	if frequency > 0 {
		body["frequency"] = frequency
	}
	_, err := c.post(c.sessionPath(fmt.Sprintf("/element/%s/value", elementID)), body)
	return err
}

// isDroppedConnection reports a request that died on its connection before any
// response came back: an EOF, a reset or a broken pipe. Over a forwarded WDA port
// this happens. On a physical iPhone reached through usbmux and an SSH tunnel, WDA
// began dropping about one request in fourteen, 90 minutes into a run, each
// within about 10 ms and nearly all of them element reads sent in parallel; one
// such dropped text read made a copyTextFrom come back empty. net/http sends a
// request again by itself only when it is a GET on a connection that had been
// used before, so a fresh connection that is hung up on, and a POST, are not.
func isDroppedConnection(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// isLookupPath reports a POST that only finds elements, from the root or from an
// element (/element, /elements, /element/{id}/element(s)), so repeating it changes
// nothing on the device.
func isLookupPath(path string) bool {
	return strings.HasSuffix(path, "/element") || strings.HasSuffix(path, "/elements")
}

// ElementClear clears an element's text.
func (c *Client) ElementClear(elementID string) error {
	_, err := c.post(c.sessionPath(fmt.Sprintf("/element/%s/clear", elementID)), nil)
	return err
}

// Screen

// Screenshot captures the screen as PNG.
func (c *Client) Screenshot() ([]byte, error) {
	resp, err := c.get(c.sessionPath("/screenshot"))
	if err != nil {
		return nil, err
	}

	if value, ok := resp["value"].(string); ok {
		return base64Decode(value)
	}
	return nil, fmt.Errorf("invalid screenshot response")
}

// Source returns the UI hierarchy as XML, with every attribute WDA writes.
func (c *Client) Source() (string, error) {
	source, err := c.source("/source")
	c.noteSource(err)
	return source, err
}

// lookupSourceExcluded are the attributes a lookup's page source leaves out.
// WebDriverAgent computes both for every element of the tree, `visible` with an
// accessibility call each, and the page-source matcher reads neither: it
// decides by bounds. On a screen of a few thousand elements the source took
// 23 s with them and 2.5 s without (an iPhone 17, iOS 27). Appium's
// pageSourceExcludedAttributes setting exists for the same reason.
const lookupSourceExcluded = "visible,accessible"

// LookupSource is Source for a lookup: the hierarchy without the attributes
// in lookupSourceExcluded. Every element of it parses as displayed.
func (c *Client) LookupSource() (string, error) {
	source, err := c.source("/source?excluded_attributes=" + lookupSourceExcluded)
	c.noteSource(err)
	return source, err
}

func (c *Client) source(path string) (string, error) {
	resp, err := c.get(c.sessionPath(path))
	if err != nil {
		// A snapshot taken while the accessibility tree is mutating can fail
		// with a transient kAXErrorInvalidUIElement (-25202): an element ref
		// went stale mid-walk. It clears on the next attempt, so retry once
		// before surfacing it (mirrors Maestro's #3430 recovery).
		if isTransientAXError(err) {
			time.Sleep(150 * time.Millisecond)
			resp, err = c.get(c.sessionPath(path))
		}
		if err != nil {
			if strings.Contains(err.Error(), "kAXErrorServerNotFound") {
				return "", fmt.Errorf("%w (WDA: %v)", ErrAXServerNotFound, err)
			}
			return "", err
		}
	}

	if value, ok := resp["value"].(string); ok {
		return value, nil
	}
	return "", fmt.Errorf("invalid source response")
}

// ErrAXServerNotFound is a page source that failed with kAXErrorServerNotFound:
// the app runs but its accessibility server does not, so WDA cannot read it.
// Seen on real iPhones after a clearState reinstall, when cfprefsd refused the
// reinstalled app's preferences. It does not clear within a flow (#268), so a
// lookup stops at once instead of polling page sources of several seconds
// each to its timeout.
var ErrAXServerNotFound = errors.New("the app's accessibility server is not running (kAXErrorServerNotFound): " +
	"WDA can reach the device but not the app; a relaunch does not help, restarting the device does")

// axServerDown reports whether err is ErrAXServerNotFound.
func axServerDown(err error) bool {
	return errors.Is(err, ErrAXServerNotFound)
}

// isTransientAXError reports whether a WDA error is the transient
// kAXErrorInvalidUIElement (-25202) raised when the accessibility tree mutates
// mid-query — a retry-once condition, not a real failure.
func isTransientAXError(err error) bool {
	if err == nil {
		return false
	}
	m := err.Error()
	return strings.Contains(m, "kAXErrorInvalidUIElement") || strings.Contains(m, "-25202")
}

// WindowSize returns the screen dimensions.
func (c *Client) WindowSize() (width, height int, err error) {
	resp, err := c.get(c.sessionPath("/window/size"))
	if err != nil {
		return 0, 0, err
	}

	if value, ok := resp["value"].(map[string]interface{}); ok {
		if w, ok := value["width"].(float64); ok {
			width = int(w)
		}
		if h, ok := value["height"].(float64); ok {
			height = int(h)
		}
		return width, height, nil
	}
	return 0, 0, fmt.Errorf("invalid window size response")
}

// Device control

// PressButton presses a hardware button (home, volumeUp, volumeDown).
func (c *Client) PressButton(button string) error {
	_, err := c.post(c.sessionPath("/wda/pressButton"), map[string]interface{}{
		"name": button,
	})
	return err
}

// Home presses the home button.
func (c *Client) Home() error {
	return c.PressButton("home")
}

// Lock locks the device.
func (c *Client) Lock() error {
	_, err := c.post(c.sessionPath("/wda/lock"), nil)
	return err
}

// Unlock unlocks the device.
func (c *Client) Unlock() error {
	_, err := c.post(c.sessionPath("/wda/unlock"), nil)
	return err
}

// AcceptAlert accepts the current system alert (taps Allow/OK).
func (c *Client) AcceptAlert() error {
	_, err := c.post(c.sessionPath("/alert/accept"), nil)
	return err
}

// DismissAlert dismisses the current system alert (taps Don't Allow/Cancel).
func (c *Client) DismissAlert() error {
	_, err := c.post(c.sessionPath("/alert/dismiss"), nil)
	return err
}

// AlertText returns the open system alert's text. It fails when none is open.
func (c *Client) AlertText() (string, error) {
	resp, err := c.get(c.sessionPath("/alert/text"))
	if err != nil {
		return "", err
	}
	text, _ := resp["value"].(string)
	if text == "" {
		return "", fmt.Errorf("no system alert text")
	}
	return text, nil
}

// AlertButtons returns the labels of the open system alert's buttons.
func (c *Client) AlertButtons() ([]string, error) {
	resp, err := c.get(c.sessionPath("/wda/alert/buttons"))
	if err != nil {
		return nil, err
	}
	values, _ := resp["value"].([]interface{})
	labels := make([]string, 0, len(values))
	for _, v := range values {
		if label, ok := v.(string); ok {
			labels = append(labels, label)
		}
	}
	return labels, nil
}

// TapAlertButton taps the open system alert's button with that label.
func (c *Client) TapAlertButton(label string) error {
	_, err := c.post(c.sessionPath("/alert/accept"), map[string]interface{}{"name": label})
	return err
}

// GetOrientation returns the current orientation.
func (c *Client) GetOrientation() (string, error) {
	resp, err := c.get(c.sessionPath("/orientation"))
	if err != nil {
		return "", err
	}
	if value, ok := resp["value"].(string); ok {
		return value, nil
	}
	return "", fmt.Errorf("invalid orientation response")
}

// SetOrientation sets the device orientation.
func (c *Client) SetOrientation(orientation string) error {
	_, err := c.post(c.sessionPath("/orientation"), map[string]interface{}{
		"orientation": orientation,
	})
	return err
}

// DeepLink opens a URL or deep link on the device.
// Works for both simulator and real device via WDA.
func (c *Client) DeepLink(url string) error {
	_, err := c.post(c.sessionPath("/url"), map[string]interface{}{
		"url": url,
	})
	return err
}

// Element finding

// FindElement finds a single element.
func (c *Client) FindElement(using, value string) (string, error) {
	resp, err := c.post(c.sessionPath("/element"), map[string]interface{}{
		"using": using,
		"value": value,
	})
	if err != nil {
		return "", err
	}

	if val, ok := resp["value"].(map[string]interface{}); ok {
		if elem, ok := val["ELEMENT"].(string); ok {
			return elem, nil
		}
		// W3C format
		for k, v := range val {
			if str, ok := v.(string); ok && k != "error" {
				return str, nil
			}
		}
	}
	return "", fmt.Errorf("element not found")
}

// FindElements finds multiple elements.
func (c *Client) FindElements(using, value string) ([]string, error) {
	resp, err := c.post(c.sessionPath("/elements"), map[string]interface{}{
		"using": using,
		"value": value,
	})
	if err != nil {
		return nil, err
	}

	var elements []string
	if val, ok := resp["value"].([]interface{}); ok {
		for _, elem := range val {
			if m, ok := elem.(map[string]interface{}); ok {
				if id, ok := m["ELEMENT"].(string); ok {
					elements = append(elements, id)
				} else {
					// W3C format
					for _, v := range m {
						if str, ok := v.(string); ok {
							elements = append(elements, str)
							break
						}
					}
				}
			}
		}
	}
	return elements, nil
}

// ElementClick clicks an element.
func (c *Client) ElementClick(elementID string) error {
	_, err := c.post(c.sessionPath(fmt.Sprintf("/element/%s/click", elementID)), nil)
	return err
}

// ElementName returns the element's tag name (e.g., "XCUIElementTypeTextField").
func (c *Client) ElementName(elementID string) (string, error) {
	resp, err := c.get(c.sessionPath(fmt.Sprintf("/element/%s/name", elementID)))
	if err != nil {
		return "", err
	}
	if value, ok := resp["value"].(string); ok {
		return value, nil
	}
	return "", fmt.Errorf("invalid element name response")
}

// ElementText returns an element's text.
func (c *Client) ElementText(elementID string) (string, error) {
	resp, err := c.get(c.sessionPath(fmt.Sprintf("/element/%s/text", elementID)))
	if err != nil {
		return "", err
	}
	if value, ok := resp["value"].(string); ok {
		return value, nil
	}
	return "", nil
}

// ElementDisplayed checks if an element is visible.
func (c *Client) ElementDisplayed(elementID string) (bool, error) {
	resp, err := c.get(c.sessionPath(fmt.Sprintf("/element/%s/displayed", elementID)))
	if err != nil {
		return false, err
	}
	if value, ok := resp["value"].(bool); ok {
		return value, nil
	}
	return false, nil
}

// ElementRect returns an element's bounds.
func (c *Client) ElementRect(elementID string) (x, y, width, height int, err error) {
	resp, err := c.get(c.sessionPath(fmt.Sprintf("/element/%s/rect", elementID)))
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if value, ok := resp["value"].(map[string]interface{}); ok {
		if v, ok := value["x"].(float64); ok {
			x = int(v)
		}
		if v, ok := value["y"].(float64); ok {
			y = int(v)
		}
		if v, ok := value["width"].(float64); ok {
			width = int(v)
		}
		if v, ok := value["height"].(float64); ok {
			height = int(v)
		}
	}
	return x, y, width, height, nil
}

// ElementAttribute returns the value of an element attribute.
// Uses the standard WebDriver endpoint: GET /session/{id}/element/{elementId}/attribute/{name}
func (c *Client) ElementAttribute(elementID, name string) (string, error) {
	resp, err := c.get(c.sessionPath(fmt.Sprintf("/element/%s/attribute/%s", elementID, name)))
	if err != nil {
		return "", err
	}
	if value, ok := resp["value"].(string); ok {
		return value, nil
	}
	return "", fmt.Errorf("invalid element attribute response")
}

// GetActiveElement returns the currently focused element ID.
//
// The reference is read under either the legacy ELEMENT key or the W3C
// element-6066 key, the same way FindElements does. Reading only ELEMENT would
// make a W3C-shaped response indistinguishable from "nothing is focused", which
// callers act on.
func (c *Client) GetActiveElement() (string, error) {
	resp, err := c.get(c.sessionPath("/element/active"))
	if err != nil {
		return "", err
	}
	if value, ok := resp["value"].(map[string]interface{}); ok {
		if elemID, ok := value["ELEMENT"].(string); ok && elemID != "" {
			return elemID, nil
		}
		for key, v := range value {
			if !strings.HasPrefix(key, "element-") {
				continue
			}
			if elemID, ok := v.(string); ok && elemID != "" {
				return elemID, nil
			}
		}
	}
	return "", fmt.Errorf("no active element")
}

// HTTP helpers

func (c *Client) sessionPath(path string) string {
	if c.sessionID != "" {
		return fmt.Sprintf("/session/%s%s", c.sessionID, path)
	}
	return path
}

func (c *Client) get(path string) (map[string]interface{}, error) {
	start := time.Now()
	logger.Debug("WDA GET %s", path)

	resp, err := c.httpClient.Get(c.baseURL + path)
	if err != nil && isDroppedConnection(err) {
		// A read is safe to send twice.
		logger.Warn("WDA GET %s: the connection dropped before a response (%v), sending it again", path, err)
		resp, err = c.httpClient.Get(c.baseURL + path)
	}
	duration := time.Since(start).Milliseconds()

	if err != nil {
		logger.Error("WDA GET %s failed (%dms): %v", path, duration, err)
		return nil, err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			logger.Debug("failed to close response body for GET %s: %v", path, err)
		}
	}()

	logger.Debug("WDA GET %s completed (%dms, status: %d)", path, duration, resp.StatusCode)
	return c.parseResponse(resp)
}

func (c *Client) post(path string, body interface{}) (map[string]interface{}, error) {
	start := time.Now()
	var data []byte
	bodyStr := ""
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyStr = string(data)
		if len(bodyStr) > 100 {
			bodyStr = bodyStr[:100] + "..."
		}
	}
	newBody := func() io.Reader {
		if data == nil {
			return nil
		}
		return bytes.NewReader(data)
	}

	logger.Debug("WDA POST %s body=%s", path, core.RedactTypedText(path, bodyStr))

	resp, err := c.httpClient.Post(c.baseURL+path, "application/json", newBody())
	if err != nil && isDroppedConnection(err) && isLookupPath(path) {
		// A lookup changes nothing, so it is as safe to repeat as a GET. An action is
		// not sent twice: it may have reached WDA before the connection went.
		logger.Warn("WDA POST %s: the connection dropped before a response (%v), sending it again", path, err)
		resp, err = c.httpClient.Post(c.baseURL+path, "application/json", newBody())
	}
	duration := time.Since(start).Milliseconds()

	if err != nil {
		logger.Error("WDA POST %s failed (%dms): %v", path, duration, err)
		return nil, err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			logger.Debug("failed to close response body for POST %s: %v", path, err)
		}
	}()

	logger.Debug("WDA POST %s completed (%dms, status: %d)", path, duration, resp.StatusCode)
	return c.parseResponse(resp)
}

func (c *Client) delete(path string) (map[string]interface{}, error) {
	start := time.Now()
	logger.Debug("WDA DELETE %s", path)

	req, err := http.NewRequest(http.MethodDelete, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	duration := time.Since(start).Milliseconds()

	if err != nil {
		logger.Error("WDA DELETE %s failed (%dms): %v", path, duration, err)
		return nil, err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			logger.Debug("failed to close response body for DELETE %s: %v", path, err)
		}
	}()
	return c.parseResponse(resp)
}

func (c *Client) parseResponse(resp *http.Response) (map[string]interface{}, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result map[string]interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w (body: %s)", err, string(body))
	}

	// Check for WDA error
	if value, ok := result["value"].(map[string]interface{}); ok {
		if errMsg, ok := value["error"].(string); ok {
			message := errMsg
			if msg, ok := value["message"].(string); ok {
				message = msg
			}
			// The status alone said nothing: a page source that failed on
			// every read showed only "status: 404" in the log.
			logged := message
			if len(logged) > 300 {
				logged = logged[:300] + "..."
			}
			logger.Debug("WDA error (HTTP %d, %s): %s", resp.StatusCode, errMsg, logged)
			return nil, fmt.Errorf("WDA error: %s", message)
		}
	}

	return result, nil
}

func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}
