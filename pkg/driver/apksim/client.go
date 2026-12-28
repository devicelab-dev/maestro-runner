// Package apksim drives an app on apksim (pkg/apksim) through its control
// socket. It implements the uiautomator2 driver's client interface over the
// socket's view dump and input commands, so the uiautomator2 Driver (its
// selectors, waits and flow commands) runs unchanged on apksim, with no
// on-device server.
package apksim

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

const (
	// cacheTTL is how long one dump answers different queries. The
	// driver tries several selectors per poll; they share one dump.
	cacheTTL = 100 * time.Millisecond
	// defaultMinInterval spaces fresh dumps out: the driver's find loops
	// poll without sleeping, which the uiautomator2 server's HTTP round trip
	// used to throttle.
	defaultMinInterval = 50 * time.Millisecond
	// launchTimeout bounds launchApp's wait for the app's window.
	launchTimeout = 20 * time.Second
)

// Client implements uia2driver.UIA2Client over an apksim control socket.
type Client struct {
	sock  *apksim.Client
	shell apksim.Shell // the device's raw adb shell (not the Shell shim)

	minInterval time.Duration

	fetchMu   sync.Mutex // one dump in flight; never held with mu while waiting
	mu        sync.Mutex
	snap      *snapshot
	gen       int // bumped by invalidate; a dump read across a bump is not cached
	lastFetch time.Time
	dispW     int // display size of the last dump, for clipping
	dispH     int
	selectors map[string]*uiSelector
	warned    map[string]bool // selectors reported as unsupported
	elements  map[string]uiautomator2.ElementRect
	nextID    int
	clipboard string
	launchers map[string]string
	launchErr error // why the last LaunchApp failed
}

// snapshot is one view dump, converted and parsed.
type snapshot struct {
	at      time.Time
	dump    *apksim.ViewDump
	xml     string
	all     []*uia2driver.ParsedElement
	visible []*uia2driver.ParsedElement // on screen with an area
	asked   map[string]bool
}

var _ uia2driver.UIA2Client = (*Client)(nil)

// NewClient returns a client for the instance behind sock. shell runs adb
// shell commands on the device (am start, pm path).
func NewClient(sock *apksim.Client, shell apksim.Shell) *Client {
	return &Client{
		sock:        sock,
		shell:       shell,
		minInterval: defaultMinInterval,
		selectors:   map[string]*uiSelector{},
		warned:      map[string]bool{},
		elements:    map[string]uiautomator2.ElementRect{},
		launchers:   map[string]string{},
	}
}

func ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), apksim.DefaultCmdTimeout)
}

// cmd runs one socket command and drops the cached dump, since commands
// change what is on screen.
func (c *Client) cmd(line string) error {
	cx, cancel := ctx()
	defer cancel()
	_, err := c.sock.Cmd(cx, line)
	c.invalidate()
	return err
}

// invalidate drops the cached dump so the next query reads the screen again.
func (c *Client) invalidate() {
	c.mu.Lock()
	c.snap = nil
	c.gen++
	c.mu.Unlock()
}

// snapshotFor returns a dump to answer query key with. A dump answers each
// different query once while it is fresh; asking the same query again means
// the caller is polling, so a new dump is read, no sooner than minInterval
// after the last.
func (c *Client) snapshotFor(key string) (*snapshot, error) {
	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()

	c.mu.Lock()
	if s := c.snap; s != nil && time.Since(s.at) < cacheTTL && !s.asked[key] {
		s.asked[key] = true
		c.mu.Unlock()
		return s, nil
	}
	wait := c.minInterval - time.Since(c.lastFetch)
	c.mu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}

	c.mu.Lock()
	c.lastFetch = time.Now()
	gen := c.gen
	c.mu.Unlock()
	s, err := c.fetch()

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.snap = nil
		return nil, err
	}
	s.asked[key] = true
	c.dispW, c.dispH = s.dump.Display.Width, s.dump.Display.Height
	if gen == c.gen {
		c.snap = s
	}
	return s, nil
}

func (c *Client) fetch() (*snapshot, error) {
	cx, cancel := ctx()
	defer cancel()
	d, err := c.sock.DumpViews(cx)
	if err != nil {
		return nil, err
	}
	x := apksim.ToUIAutomatorXML(d)
	all, err := uia2driver.ParsePageSource(string(x))
	if err != nil {
		return nil, fmt.Errorf("apksim: parse page source: %w", err)
	}
	s := &snapshot{at: time.Now(), dump: d, xml: string(x), all: all, asked: map[string]bool{}}
	w, h := d.Display.Width, d.Display.Height
	for _, e := range all {
		b := e.Bounds
		if b.Width <= 0 || b.Height <= 0 {
			continue
		}
		if w > 0 && h > 0 && (b.X >= w || b.Y >= h || b.X+b.Width <= 0 || b.Y+b.Height <= 0) {
			continue
		}
		s.visible = append(s.visible, e)
	}
	return s, nil
}

// ---------------------------------------------------------------------------
// Element finding

// FindElement finds the first visible element a query matches, as the
// uiautomator2 server does. Supported: -android uiautomator (UiSelector
// chains), id, accessibility id and text.
func (c *Client) FindElement(strategy, selector string) (*uiautomator2.Element, error) {
	sel, err := c.selectorFor(strategy, selector)
	if err != nil {
		c.warnUnsupported(strategy, selector, err)
		return nil, err
	}
	s, err := c.snapshotFor(strategy + "\x00" + selector)
	if err != nil {
		return nil, err
	}
	e := sel.find(s.visible)
	if e == nil {
		return nil, fmt.Errorf("element not found: %s=%s", strategy, selector)
	}
	return c.newElement(e), nil
}

// warnUnsupported logs, once per selector, that it cannot be evaluated: the
// driver takes any find error for "not visible", so assertNotVisible passes.
func (c *Client) warnUnsupported(strategy, selector string, err error) {
	key := strategy + "\x00" + selector
	c.mu.Lock()
	seen := c.warned[key]
	c.warned[key] = true
	c.mu.Unlock()
	if !seen {
		logger.Warn("apksim cannot evaluate a selector and treats it as not visible, so assertNotVisible is not reliable here: %v", err)
	}
}

func (c *Client) selectorFor(strategy, selector string) (*uiSelector, error) {
	key := strategy + "\x00" + selector
	c.mu.Lock()
	sel, ok := c.selectors[key]
	c.mu.Unlock()
	if ok {
		return sel, nil
	}
	q := `new UiSelector()`
	quoted := `"` + core.EscapeUiSelectorString(selector) + `"`
	switch strategy {
	case uiautomator2.StrategyUIAutomator:
		q = selector
	case uiautomator2.StrategyID:
		q += `.resourceId(` + quoted + `)`
	case uiautomator2.StrategyAccessibilityID:
		q += `.description(` + quoted + `)`
	case uiautomator2.StrategyText:
		q += `.text(` + quoted + `)`
	default:
		return nil, errUnsupported(fmt.Sprintf("find by %q", strategy))
	}
	sel, err := parseUiSelector(q)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if len(c.selectors) > 512 {
		c.selectors = map[string]*uiSelector{}
	}
	c.selectors[key] = sel
	c.mu.Unlock()
	return sel, nil
}

// ActiveElement returns the focused element: the deepest focused node of the
// topmost window that has one.
func (c *Client) ActiveElement() (*uiautomator2.Element, error) {
	c.invalidate()
	s, err := c.snapshotFor("active")
	if err != nil {
		return nil, err
	}
	var best *uia2driver.ParsedElement
	for _, e := range s.all {
		if !e.Focused {
			continue
		}
		if best == nil {
			best = e
			continue
		}
		if isAncestor(best, e) {
			best = e
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no active element")
	}
	return c.newElement(best), nil
}

func isAncestor(a, e *uia2driver.ParsedElement) bool {
	for p := e.Parent; p != nil; p = p.Parent {
		if p == a {
			return true
		}
	}
	return false
}

func rectOf(b core.Bounds) uiautomator2.ElementRect {
	return uiautomator2.ElementRect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
}

// clip limits r to a w x h display (no-op when the size is unknown).
func clip(r uiautomator2.ElementRect, w, h int) uiautomator2.ElementRect {
	if w <= 0 || h <= 0 {
		return r
	}
	l, t := max(r.X, 0), max(r.Y, 0)
	rr, b := min(r.X+r.Width, w), min(r.Y+r.Height, h)
	if rr <= l || b <= t {
		return r
	}
	return uiautomator2.ElementRect{X: l, Y: t, Width: rr - l, Height: b - t}
}

func center(r uiautomator2.ElementRect) (int, int) {
	return r.X + r.Width/2, r.Y + r.Height/2
}

// newElement wraps a parsed element as a cached element whose actions go
// through the socket.
func (c *Client) newElement(e *uia2driver.ParsedElement) *uiautomator2.Element {
	class := e.ClassName
	c.mu.Lock()
	// The element reports its real bounds, so visibility checks see a
	// partly off-screen element as such; taps and focus go to the centre of
	// its on-screen part.
	full := rectOf(e.Bounds)
	r := clip(full, c.dispW, c.dispH)
	c.nextID++
	id := "apksim-" + strconv.Itoa(c.nextID)
	if len(c.elements) > 4096 {
		c.elements = map[string]uiautomator2.ElementRect{}
	}
	c.elements[id] = r
	c.mu.Unlock()

	el := uiautomator2.NewCachedElement(id, e.Text, full)
	if e.Text == "" && e.HintText != "" {
		el.SetShowingHint(false)
	}
	el.SetClickFunc(func() error {
		x, y := center(r)
		return c.Click(x, y)
	})
	el.SetSendKeysFunc(func(text string) error {
		if err := c.focus(r); err != nil {
			return err
		}
		return c.typeText(text)
	})
	el.SetClearFunc(func() error {
		if err := c.focus(r); err != nil {
			return err
		}
		return c.clearFocused()
	})
	el.SetTextFunc(func() (string, error) { return c.textAt(r, class) })
	return el
}

// focus taps the element unless it already has focus, and waits briefly for
// focus to arrive. It fails when the element focused before keeps the focus:
// text would go there.
func (c *Client) focus(r uiautomator2.ElementRect) error {
	before, ok := c.focusedRect()
	if ok && focusWithin(before, r) {
		return nil
	}
	x, y := center(r)
	if err := c.Click(x, y); err != nil {
		return err
	}
	var now uiautomator2.ElementRect
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if now, ok = c.focusedRect(); ok && focusWithin(now, r) {
			return nil
		}
		time.Sleep(30 * time.Millisecond)
	}
	// Focus elsewhere is fine if it moved (the field scrolled into view) or if
	// the tap was inside it (the element is the field's label).
	inside := x >= now.X && x < now.X+now.Width && y >= now.Y && y < now.Y+now.Height
	if ok && now == before && !inside {
		return fmt.Errorf("apksim: the element at %d,%d did not take focus; it stayed on the one at %+v", x, y, now)
	}
	return nil // nothing focused: type anyway, the IME commits to what it has
}

// focusedRect returns the bounds of the focused node, false when none is.
func (c *Client) focusedRect() (uiautomator2.ElementRect, bool) {
	cx, cancel := ctx()
	defer cancel()
	d, err := c.sock.DumpViews(cx)
	if err != nil {
		return uiautomator2.ElementRect{}, false
	}
	n := d.FocusedNode()
	if n == nil {
		return uiautomator2.ElementRect{}, false
	}
	l, t, rr, b := n.Rect()
	return uiautomator2.ElementRect{X: l, Y: t, Width: rr - l, Height: b - t}, true
}

// focusWithin reports whether the centre of the focused node f lies in r (a
// Compose text field's focused node can be the field or its inner editor).
func focusWithin(f, r uiautomator2.ElementRect) bool {
	x, y := center(f)
	return x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height
}

// clearFocused deletes the focused field's text through the IME.
func (c *Client) clearFocused() error {
	if err := c.cmd("input key CTRL+A"); err != nil {
		return err
	}
	if err := c.cmd("input key DEL"); err != nil {
		return err
	}
	// Some editors ignore select-all; delete around the cursor as well. This
	// is best effort: an ERR (no editor) leaves the DEL above as the result.
	_ = c.cmd("input delete 100000 100000")
	return nil
}

// textAt re-reads the text of the element at r.
func (c *Client) textAt(r uiautomator2.ElementRect, class string) (string, error) {
	c.invalidate()
	s, err := c.snapshotFor("text")
	if err != nil {
		return "", err
	}
	var fallback, moved *uia2driver.ParsedElement
	best := 0
	for _, e := range s.all {
		er := clip(rectOf(e.Bounds), s.dump.Display.Width, s.dump.Display.Height)
		if er == r {
			if e.ClassName == class {
				return e.Text, nil
			}
			if fallback == nil {
				fallback = e
			}
			continue
		}
		// A field that grew or shrank (wrapping text) keeps most of its area.
		if e.ClassName == class {
			if a := overlap(er, r); a > best {
				best, moved = a, e
			}
		}
	}
	if fallback != nil {
		return fallback.Text, nil
	}
	if moved != nil && best*2 >= min(area(r), area(rectOf(moved.Bounds))) {
		return moved.Text, nil
	}
	return "", fmt.Errorf("apksim: element at %+v is gone", r)
}

func area(r uiautomator2.ElementRect) int { return r.Width * r.Height }

// overlap is the area two rects share.
func overlap(a, b uiautomator2.ElementRect) int {
	w := min(a.X+a.Width, b.X+b.Width) - max(a.X, b.X)
	h := min(a.Y+a.Height, b.Y+b.Height) - max(a.Y, b.Y)
	if w <= 0 || h <= 0 {
		return 0
	}
	return w * h
}

func (c *Client) rectFor(id string) (uiautomator2.ElementRect, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.elements[id]
	if !ok {
		return r, fmt.Errorf("apksim: unknown element %q", id)
	}
	return r, nil
}

// SetImplicitWait is a no-op: finds answer from one dump.
func (c *Client) SetImplicitWait(time.Duration) error { return nil }

// ---------------------------------------------------------------------------
// Gestures

// Click taps at x, y.
func (c *Client) Click(x, y int) error {
	return c.cmd(fmt.Sprintf("input tap %d %d", x, y))
}

// DoubleClick taps twice at x, y.
func (c *Client) DoubleClick(x, y int) error {
	if err := c.Click(x, y); err != nil {
		return err
	}
	time.Sleep(40 * time.Millisecond)
	return c.Click(x, y)
}

// DoubleClickElement double-taps the element's centre.
func (c *Client) DoubleClickElement(id string) error {
	r, err := c.rectFor(id)
	if err != nil {
		return err
	}
	x, y := center(r)
	return c.DoubleClick(x, y)
}

// LongClick presses at x, y for durationMs (1 s when unset).
func (c *Client) LongClick(x, y, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 1000
	}
	if err := c.cmd(fmt.Sprintf("input down %d %d", x, y)); err != nil {
		return err
	}
	time.Sleep(time.Duration(durationMs) * time.Millisecond)
	return c.cmd(fmt.Sprintf("input up %d %d", x, y))
}

// LongClickElement long-presses the element's centre.
func (c *Client) LongClickElement(id string, durationMs int) error {
	r, err := c.rectFor(id)
	if err != nil {
		return err
	}
	x, y := center(r)
	return c.LongClick(x, y, durationMs)
}

// fingerPath returns the start and end of a finger moving `dir` across
// percent of the area, centred in it.
func fingerPath(area uiautomator2.RectModel, dir string, percent float64) (x1, y1, x2, y2 int, err error) {
	if percent <= 0 || percent > 1 {
		percent = 0.5
	}
	cx, cy := area.Left+area.Width/2, area.Top+area.Height/2
	dx, dy := int(float64(area.Width)*percent/2), int(float64(area.Height)*percent/2)
	// Keep every point inside the area: a full-percent swipe would otherwise
	// end one pixel past it, on whatever lies beyond.
	cl := func(x, y int) (int, int) {
		return clampInt(x, area.Left, area.Left+area.Width-1), clampInt(y, area.Top, area.Top+area.Height-1)
	}
	var ax, ay, bx, by int
	switch strings.ToLower(dir) {
	case "up":
		ax, ay, bx, by = cx, cy+dy, cx, cy-dy
	case "down":
		ax, ay, bx, by = cx, cy-dy, cx, cy+dy
	case "left":
		ax, ay, bx, by = cx+dx, cy, cx-dx, cy
	case "right":
		ax, ay, bx, by = cx-dx, cy, cx+dx, cy
	default:
		return 0, 0, 0, 0, fmt.Errorf("apksim: unknown direction %q", dir)
	}
	x1, y1 = cl(ax, ay)
	x2, y2 = cl(bx, by)
	return x1, y1, x2, y2, nil
}

// clampInt limits v to [lo, hi] (lo when the range is empty).
func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	return min(max(v, lo), hi)
}

var opposite = map[string]string{"up": "down", "down": "up", "left": "right", "right": "left"}

// ScrollInArea scrolls the content in `direction` (Appium scroll semantics:
// "down" reveals what is below, so the finger moves up). speed is the
// gesture's duration in ms as the driver passes it.
func (c *Client) ScrollInArea(area uiautomator2.RectModel, direction string, percent float64, speed int) error {
	x1, y1, x2, y2, err := fingerPath(area, opposite[strings.ToLower(direction)], percent)
	if err != nil {
		return err
	}
	ms := speed
	if ms < 50 || ms > 5000 {
		ms = 300
	}
	return c.cmd(fmt.Sprintf("input swipe %d %d %d %d %d", x1, y1, x2, y2, ms))
}

// SwipeInArea moves the finger in `direction` across the area at speed
// pixels per second.
func (c *Client) SwipeInArea(area uiautomator2.RectModel, direction string, percent float64, speed int) error {
	x1, y1, x2, y2, err := fingerPath(area, direction, percent)
	if err != nil {
		return err
	}
	ms := 300
	if speed > 0 {
		dist := abs(x2-x1) + abs(y2-y1)
		ms = clampInt(dist*1000/speed, 100, 3000)
	}
	return c.cmd(fmt.Sprintf("input swipe %d %d %d %d %d", x1, y1, x2, y2, ms))
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// DragAndDrop presses at from, holds, moves to `to` over moveMs and lifts.
func (c *Client) DragAndDrop(fromX, fromY, toX, toY, holdMs, moveMs int) error {
	if err := c.cmd(fmt.Sprintf("input down %d %d", fromX, fromY)); err != nil {
		return err
	}
	if holdMs > 0 {
		time.Sleep(time.Duration(holdMs) * time.Millisecond)
	}
	const steps = 10
	for i := 1; i <= steps; i++ {
		x := fromX + (toX-fromX)*i/steps
		y := fromY + (toY-fromY)*i/steps
		if err := c.cmd(fmt.Sprintf("input move %d %d", x, y)); err != nil {
			_ = c.cmd(fmt.Sprintf("input cancel %d %d", x, y))
			return err
		}
		if moveMs > 0 {
			time.Sleep(time.Duration(moveMs/steps) * time.Millisecond)
		}
	}
	return c.cmd(fmt.Sprintf("input up %d %d", toX, toY))
}

// ---------------------------------------------------------------------------
// Navigation and keys

// Back presses BACK.
func (c *Client) Back() error { return c.cmd("input key BACK") }

// HideKeyboard is a no-op: apksim shows no soft keyboard (text comes from
// the host IME).
func (c *Client) HideKeyboard() error { return nil }

// PressKeyCode presses one Android key code.
func (c *Client) PressKeyCode(keyCode int) error {
	return c.cmd("input key " + strconv.Itoa(keyCode))
}

// typeText commits text to the focused editor through the host IME.
func (c *Client) typeText(text string) error {
	cx, cancel := ctx()
	defer cancel()
	err := c.sock.Text(cx, text)
	c.invalidate()
	return err
}

// SendKeyActions types text into whatever has focus.
func (c *Client) SendKeyActions(text string) error { return c.typeText(text) }

// SendKeyActionsWithDelay types text one character at a time with a pause
// after each but the last.
func (c *Client) SendKeyActionsWithDelay(text string, perKeyDelayMs int) error {
	if perKeyDelayMs <= 0 {
		return c.typeText(text)
	}
	runes := []rune(text)
	for i, r := range runes {
		if err := c.typeText(string(r)); err != nil {
			return err
		}
		if i < len(runes)-1 {
			time.Sleep(time.Duration(perKeyDelayMs) * time.Millisecond)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Device state

// Screenshot returns a PNG of the display.
func (c *Client) Screenshot() ([]byte, error) {
	cx, cancel := ctx()
	defer cancel()
	return c.sock.Screenshot(cx)
}

// Source returns the UIAutomator-style page source of every window.
func (c *Client) Source() (string, error) {
	s, err := c.snapshotFor("source")
	if err != nil {
		return "", err
	}
	return s.xml, nil
}

// GetOrientation returns PORTRAIT or LANDSCAPE.
func (c *Client) GetOrientation() (string, error) {
	cx, cancel := ctx()
	defer cancel()
	d, err := c.sock.Display(cx)
	if err != nil {
		return "", err
	}
	if apksim.RotationIndex(d.Rotation)%2 == 1 {
		return "LANDSCAPE", nil
	}
	return "PORTRAIT", nil
}

// SetOrientation rotates the display to PORTRAIT (0) or LANDSCAPE (90).
func (c *Client) SetOrientation(orientation string) error {
	deg := 0
	switch strings.ToUpper(orientation) {
	case "PORTRAIT":
	case "LANDSCAPE":
		deg = 90
	default:
		return fmt.Errorf("apksim: unknown orientation %q", orientation)
	}
	cx, cancel := ctx()
	defer cancel()
	err := c.sock.Rotate(cx, deg)
	c.invalidate()
	return err
}

// GetClipboard returns the text the flow last copied. apksim has no
// clipboard service the host can read, so it lives in the runner.
func (c *Client) GetClipboard() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clipboard, nil
}

// SetClipboard stores text for pasteText.
func (c *Client) SetClipboard(text string) error {
	c.mu.Lock()
	c.clipboard = text
	c.mu.Unlock()
	return nil
}

// GetDeviceInfo reports the display size and density.
func (c *Client) GetDeviceInfo() (*uiautomator2.DeviceInfo, error) {
	cx, cancel := ctx()
	defer cancel()
	d, err := c.sock.Display(cx)
	if err != nil {
		return nil, err
	}
	info := &uiautomator2.DeviceInfo{
		Manufacturer:    "apksim",
		Model:           "apksim",
		Brand:           "apksim",
		RealDisplaySize: fmt.Sprintf("%dx%d", d.Width, d.Height),
		DisplayDensity:  d.DensityDpi,
	}
	if out, err := c.shell.Shell("getprop ro.build.version.sdk"); err == nil {
		info.APIVersion = strings.TrimSpace(out)
	}
	return info, nil
}

// SetAppiumSettings is a no-op: there is no uiautomator2 server.
func (c *Client) SetAppiumSettings(map[string]interface{}) error { return nil }

// errUnsupported is the error for commands apksim cannot run.
func errUnsupported(what string) error {
	return fmt.Errorf("%s is unsupported on apksim (use an emulator)", what)
}
