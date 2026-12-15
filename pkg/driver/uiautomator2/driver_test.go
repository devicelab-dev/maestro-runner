package uiautomator2

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// writeJSON encodes data as JSON to the response writer.
func writeJSON(w http.ResponseWriter, data interface{}) {
	if err := json.NewEncoder(w).Encode(data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// ============================================================================
// Mock UIA2Client
// ============================================================================

type MockUIA2Client struct {
	// Config
	findElementFunc    func(strategy, selector string) (*uiautomator2.Element, error)
	activeElementFunc  func() (*uiautomator2.Element, error)
	sourceFunc         func() (string, error)
	sendKeyActionsFunc func(text string) error
	lastKeyDelayMs     int
	screenshotFunc     func() ([]byte, error)

	// Tracking
	clickCalls          []struct{ X, Y int }
	doubleClickCalls    []struct{ X, Y int }
	longClickCalls      []struct{ X, Y, Duration int }
	dragAndDropCalls    []struct{ FromX, FromY, ToX, ToY, HoldMs, MoveMs int }
	scrollCalls         []uiautomator2.RectModel
	scrollDirections    []string
	swipeCalls          []uiautomator2.RectModel
	pressKeyCalls       []int
	backCalls           int
	hideKeyboardCalls   int
	setClipboardCalls   []string
	setOrientationCalls []string

	// Return values
	screenshotData    []byte
	screenshotErr     error
	sourceData        string
	sourceErr         error
	orientationData   string
	orientationErr    error
	setOrientationErr error
	clipboardData     string
	clipboardErr      error
	clickErr          error
	doubleClickErr    error
	longClickErr      error
	scrollErr         error
	swipeErr          error
	pressKeyErr       error
	backErr           error
	hideKeyboardErr   error
	setClipboardErr   error
}

func (m *MockUIA2Client) FindElement(strategy, selector string) (*uiautomator2.Element, error) {
	if m.findElementFunc != nil {
		return m.findElementFunc(strategy, selector)
	}
	return nil, errors.New("element not found")
}

func (m *MockUIA2Client) ActiveElement() (*uiautomator2.Element, error) {
	if m.activeElementFunc != nil {
		return m.activeElementFunc()
	}
	return nil, errors.New("no active element")
}

func (m *MockUIA2Client) Click(x, y int) error {
	m.clickCalls = append(m.clickCalls, struct{ X, Y int }{x, y})
	return m.clickErr
}

func (m *MockUIA2Client) DoubleClick(x, y int) error {
	m.doubleClickCalls = append(m.doubleClickCalls, struct{ X, Y int }{x, y})
	return m.doubleClickErr
}

func (m *MockUIA2Client) DoubleClickElement(elementID string) error {
	return m.doubleClickErr
}

func (m *MockUIA2Client) LongClick(x, y, durationMs int) error {
	m.longClickCalls = append(m.longClickCalls, struct{ X, Y, Duration int }{x, y, durationMs})
	return m.longClickErr
}

func (m *MockUIA2Client) LongClickElement(elementID string, durationMs int) error {
	return m.longClickErr
}

func (m *MockUIA2Client) DragAndDrop(fromX, fromY, toX, toY, holdMs, moveMs int) error {
	m.dragAndDropCalls = append(m.dragAndDropCalls,
		struct{ FromX, FromY, ToX, ToY, HoldMs, MoveMs int }{fromX, fromY, toX, toY, holdMs, moveMs})
	return nil
}

func (m *MockUIA2Client) ScrollInArea(area uiautomator2.RectModel, direction string, percent float64, speed int) error {
	m.scrollCalls = append(m.scrollCalls, area)
	m.scrollDirections = append(m.scrollDirections, direction)
	return m.scrollErr
}

func (m *MockUIA2Client) SwipeInArea(area uiautomator2.RectModel, direction string, percent float64, speed int) error {
	m.swipeCalls = append(m.swipeCalls, area)
	return m.swipeErr
}

func (m *MockUIA2Client) Back() error {
	m.backCalls++
	return m.backErr
}

func (m *MockUIA2Client) HideKeyboard() error {
	m.hideKeyboardCalls++
	return m.hideKeyboardErr
}

func (m *MockUIA2Client) PressKeyCode(keyCode int) error {
	m.pressKeyCalls = append(m.pressKeyCalls, keyCode)
	return m.pressKeyErr
}

func (m *MockUIA2Client) SendKeyActions(text string) error {
	if m.sendKeyActionsFunc != nil {
		return m.sendKeyActionsFunc(text)
	}
	return nil
}

func (m *MockUIA2Client) SendKeyActionsWithDelay(text string, perKeyDelayMs int) error {
	m.lastKeyDelayMs = perKeyDelayMs
	return m.SendKeyActions(text)
}

func (m *MockUIA2Client) Screenshot() ([]byte, error) {
	if m.screenshotFunc != nil {
		return m.screenshotFunc()
	}
	return m.screenshotData, m.screenshotErr
}

func (m *MockUIA2Client) Source() (string, error) {
	if m.sourceFunc != nil {
		return m.sourceFunc()
	}
	return m.sourceData, m.sourceErr
}

func (m *MockUIA2Client) GetOrientation() (string, error) {
	return m.orientationData, m.orientationErr
}

func (m *MockUIA2Client) SetOrientation(orientation string) error {
	m.setOrientationCalls = append(m.setOrientationCalls, orientation)
	return m.setOrientationErr
}

func (m *MockUIA2Client) GetClipboard() (string, error) {
	return m.clipboardData, m.clipboardErr
}

func (m *MockUIA2Client) SetClipboard(text string) error {
	m.setClipboardCalls = append(m.setClipboardCalls, text)
	return m.setClipboardErr
}

func (m *MockUIA2Client) SetImplicitWait(timeout time.Duration) error {
	return nil
}

func (m *MockUIA2Client) GetDeviceInfo() (*uiautomator2.DeviceInfo, error) {
	return &uiautomator2.DeviceInfo{
		RealDisplaySize: "1080x2400",
	}, nil
}

func (m *MockUIA2Client) LaunchApp(appID string, arguments map[string]interface{}) error {
	return errors.New("not implemented in mock")
}

func (m *MockUIA2Client) SetAppiumSettings(settings map[string]interface{}) error {
	return nil
}

// ============================================================================
// MockShellExecutor
// ============================================================================

type MockShellExecutor struct {
	commands       []string
	pushes         [][2]string // {local, remote} pairs recorded by Push
	response       string
	err            error
	screenshotData []byte
	screenshotErr  error
}

func (m *MockShellExecutor) Shell(cmd string) (string, error) {
	m.commands = append(m.commands, cmd)
	return m.response, m.err
}

// Push records a file push so addMedia (which requires a Push-capable device)
// can be exercised without real adb.
func (m *MockShellExecutor) Push(local, remote string) error {
	m.pushes = append(m.pushes, [2]string{local, remote})
	return m.err
}

func (m *MockShellExecutor) Screenshot() ([]byte, error) {
	return m.screenshotData, m.screenshotErr
}

// ============================================================================
// Build Selectors Tests
// ============================================================================

func TestBuildSelectorsText(t *testing.T) {
	// Plain text matches a whole value, as Maestro does (#188): the text or
	// description equal to it, then either matching it whole ignoring case.
	// It used to be textContains, which found "Talk · Open" for "Open".
	sel := flow.Selector{Text: "Login"}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	want := []string{
		`new UiSelector().text("Login")`,
		`new UiSelector().description("Login")`,
		`new UiSelector().textMatches("(?ims)(?:Login)")`,
		`new UiSelector().descriptionMatches("(?ims)(?:Login)")`,
	}
	if len(strategies) != len(want) {
		t.Fatalf("expected %d strategies, got %d", len(want), len(strategies))
	}
	for i, w := range want {
		if strategies[i].Value != w {
			t.Errorf("strategy %d = %s, want %s", i, strategies[i].Value, w)
		}
	}
	for _, s := range strategies {
		if strings.Contains(s.Value, "Contains(") {
			t.Errorf("plain text must not match a substring: %s", s.Value)
		}
	}
}

func TestBuildSelectorsTextWithPeriod(t *testing.T) {
	// A period is a regex dot to Maestro, matching any character, but the
	// text equal to the selector comes first and the whole value must match.
	sel := flow.Selector{Text: "Join mastodon.social"}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	// equal (text, description), own case (text, description), ignoring case.
	if len(strategies) != 6 {
		t.Errorf("expected 6 strategies, got %d", len(strategies))
	}
	if want := `new UiSelector().text("Join mastodon.social")`; strategies[0].Value != want {
		t.Errorf("first strategy = %s, want %s", strategies[0].Value, want)
	}
	if want := `new UiSelector().textMatches("(?ims)(?:Join mastodon.social)")`; strategies[4].Value != want {
		t.Errorf("ignore-case strategy = %s, want %s", strategies[4].Value, want)
	}
}

// The #188 report: `tapOn: Open` tapped a clickable "Talk · Open" row through
// textContains. No tap strategy may match part of a value.
func TestTapStrategiesMatchWhole(t *testing.T) {
	for _, text := range []string{"Open", "English", "Jawy"} {
		clickable, err := buildClickableOnlyStrategies(flow.Selector{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		tap, _ := buildSelectorsForTap(flow.Selector{Text: text}, 0)
		for _, s := range append(clickable, tap...) {
			if strings.Contains(s.Value, "Contains(") || strings.Contains(s.Value, ".*") || strings.Contains(s.Value, `\Q`) {
				t.Errorf("%q got a partial strategy: %s", text, s.Value)
			}
		}
	}
	regex, _ := buildClickableOnlyStrategies(flow.Selector{Text: ".*Open.*"})
	if want := `new UiSelector().textMatches("(?ims)(?:.*Open.*)").clickable(true)`; regex[len(regex)-2].Value != want {
		t.Errorf("regex strategy = %s, want %s", regex[len(regex)-2].Value, want)
	}
}

func TestLooksLikeRegex(t *testing.T) {
	tests := []struct {
		text     string
		expected bool
	}{
		{".+@.+", true},                 // Email pattern
		{".*hello.*", true},             // Contains pattern
		{"[a-z]+", true},                // Character class
		{"^start", true},                // Anchor
		{"end$", true},                  // Anchor
		{"a|b", true},                   // Alternation
		{"a?b", true},                   // Optional
		{"a{2,3}", true},                // Quantifier
		{"(group)", true},               // Group
		{"Hello", false},                // Plain text
		{"Hello World", false},          // Plain text with space
		{"Hello_World", false},          // Plain text with underscore
		{"Login123", false},             // Alphanumeric
		{`\.escaped`, true},             // Escaped dot is regex syntax (#136)
		{`\$0.00`, true},                // Escaped dollar — user wants regex match (#136)
		{`example\.com`, true},          // Escaped dot in a domain is regex (#136)
		{"mastodon.social", false},      // Domain name - period is literal
		{"Join mastodon.social", false}, // Button text with domain
		{"user@example.com", false},     // Email address (literal)
		{"v1.2.3", false},               // Version number
		{"file.txt", false},             // Filename
		{"www.google.com", false},       // URL host
	}

	for _, tc := range tests {
		t.Run(tc.text, func(t *testing.T) {
			result := looksLikeRegex(tc.text)
			if result != tc.expected {
				t.Errorf("looksLikeRegex(%q) = %v, expected %v", tc.text, result, tc.expected)
			}
		})
	}
}

func TestBuildSelectorsRegexPattern(t *testing.T) {
	// Email regex pattern - uses textMatches
	sel := flow.Selector{Text: ".+@.+"}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	// Six strategies: text and description equal to the selector (Maestro's
	// literal fallback), then matching it with the case as written, then
	// both again ignoring case, as Maestro matches (IGNORE_CASE). The
	// own-case pair keeps `^SIGN OUT$` on the "SIGN OUT" button when a
	// "Sign out" row is also on screen (#151); the last finds
	// `(let's get started!|...)` against "Let's get started!", which Maestro
	// passes.
	if len(strategies) != 6 {
		t.Fatalf("expected 6 strategies, got %d", len(strategies))
	}
	for i, want := range []string{`text(".+@.+")`, `description(".+@.+")`,
		`textMatches("(?ms)(?:.+@.+)")`, `descriptionMatches("(?ms)(?:.+@.+)")`,
		`textMatches("(?ims)(?:.+@.+)")`, `descriptionMatches("(?ims)(?:.+@.+)")`} {
		if !strings.Contains(strategies[i].Value, want) {
			t.Errorf("strategy %d = %s, want it to contain %s", i, strategies[i].Value, want)
		}
	}
}

func TestBuildSelectorsID(t *testing.T) {
	// buildSelectors (non-tap path, preferClickable=false) for an id-only
	// selector emits two strategies: exact resourceId first, then the whole-id
	// match with or without the package prefix. The second used to be a
	// substring match (`.*login_btn.*`), which found "login_btn_2" (#188).
	sel := flow.Selector{ID: "login_btn"}
	strategies, err := buildSelectors(sel, 17000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	if len(strategies) != 2 {
		t.Fatalf("expected 2 strategies (exact + whole match), got %d", len(strategies))
	}

	// First strategy must be EXACT match — preventing the silent-wrong-element
	// bug where lazy-rendered ListView contents tripped the regex scan.
	if !strings.Contains(strategies[0].Value, `resourceId("login_btn")`) {
		t.Errorf("expected exact resourceId first, got: %s", strategies[0].Value)
	}
	if strings.Contains(strategies[0].Value, "resourceIdMatches") {
		t.Errorf("first strategy must not be a regex match, got: %s", strategies[0].Value)
	}

	if !strings.Contains(strategies[1].Value, `resourceIdMatches("(?ims)(?:.*/)?(?:login_btn)")`) {
		t.Errorf("expected whole-id match second, got: %s", strategies[1].Value)
	}
}

func TestBuildSelectorsForTapID(t *testing.T) {
	// Tap path (preferClickable=true) for an id-only selector emits four
	// strategies: exact+clickable, exact, match+clickable, match.
	// Order matters — clickable variants of each match level go first so a
	// tap on a labeled wrapper still prefers the actual button when present.
	sel := flow.Selector{ID: "login_btn"}
	strategies, err := buildSelectorsForTap(sel, 17000)
	if err != nil {
		t.Fatalf("buildSelectorsForTap failed: %v", err)
	}

	if len(strategies) != 4 {
		t.Fatalf("expected 4 strategies (exact+click, exact, match+click, match), got %d", len(strategies))
	}

	cases := []struct {
		idx     int
		want    string
		notWant string
	}{
		{0, `resourceId("login_btn").clickable(true)`, "resourceIdMatches"},
		{1, `resourceId("login_btn")`, "resourceIdMatches"},
		{2, `resourceIdMatches("(?ims)(?:.*/)?(?:login_btn)").clickable(true)`, ""},
		{3, `resourceIdMatches("(?ims)(?:.*/)?(?:login_btn)")`, ""},
	}
	for _, c := range cases {
		if !strings.Contains(strategies[c.idx].Value, c.want) {
			t.Errorf("strategy[%d] missing %q: %s", c.idx, c.want, strategies[c.idx].Value)
		}
		if c.notWant != "" && strings.Contains(strategies[c.idx].Value, c.notWant) {
			t.Errorf("strategy[%d] unexpectedly contains %q: %s", c.idx, c.notWant, strategies[c.idx].Value)
		}
	}
}

func TestBuildSelectorsIDRegex(t *testing.T) {
	// Regex ID pattern — only quotes are escaped; regex chars are preserved
	// in the resourceIdMatches strategy.
	sel := flow.Selector{ID: `item_\d+`}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	if len(strategies) != 2 {
		t.Fatalf("expected 2 strategies, got %d", len(strategies))
	}

	if !strings.Contains(strategies[1].Value, "resourceIdMatches") {
		t.Error("expected resourceIdMatches in the second strategy")
	}
	if !strings.Contains(strategies[1].Value, `\d+`) {
		t.Errorf("expected regex pattern preserved, got: %s", strategies[1].Value)
	}
}

func TestBuildSelectorsIDLiteral(t *testing.T) {
	// A literal id is no longer wrapped in `.*` (#188): it matches the whole
	// id, or the part after the package prefix, as Maestro's idMatches does.
	sel := flow.Selector{ID: "login_btn"}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	if strings.Contains(strategies[1].Value, ".*(?:login_btn).*") {
		t.Errorf("literal id must not match a substring, got: %s", strategies[1].Value)
	}
}
func TestBuildSelectorsWithStateFilters(t *testing.T) {
	enabled := true
	checked := false
	sel := flow.Selector{
		Text:    "Checkbox",
		Enabled: &enabled,
		Checked: &checked,
	}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	s := strategies[0]
	if !strings.Contains(s.Value, ".enabled(true)") {
		t.Error("expected .enabled(true) in selector")
	}
	if !strings.Contains(s.Value, ".checked(false)") {
		t.Error("expected .checked(false) in selector")
	}
}

func TestBuildSelectorsEmpty(t *testing.T) {
	sel := flow.Selector{}
	_, err := buildSelectors(sel, 5000)
	if err == nil {
		t.Error("expected error for empty selector")
	}
}

func TestBuildSelectorsCSS(t *testing.T) {
	sel := flow.Selector{CSS: "android.widget.Button"}
	strategies, err := buildSelectors(sel, 5000)
	if err != nil {
		t.Fatalf("buildSelectors failed: %v", err)
	}

	if len(strategies) != 1 {
		t.Errorf("expected 1 strategy, got %d", len(strategies))
	}

	// CSS doesn't get waitForExists
	if strings.Contains(strategies[0].Value, "waitForExists") {
		t.Error("CSS selector should not have waitForExists")
	}
}

func TestBuildStateFilters(t *testing.T) {
	enabled := true
	selected := false
	focused := true
	checked := false

	sel := flow.Selector{
		Enabled:  &enabled,
		Selected: &selected,
		Focused:  &focused,
		Checked:  &checked,
	}

	filters := buildStateFilters(sel)

	if !strings.Contains(filters, ".enabled(true)") {
		t.Error("missing enabled filter")
	}
	if !strings.Contains(filters, ".selected(false)") {
		t.Error("missing selected filter")
	}
	if !strings.Contains(filters, ".focused(true)") {
		t.Error("missing focused filter")
	}
	if !strings.Contains(filters, ".checked(false)") {
		t.Error("missing checked filter")
	}
}

func TestBuildStateFiltersEmpty(t *testing.T) {
	sel := flow.Selector{}
	filters := buildStateFilters(sel)
	if filters != "" {
		t.Errorf("expected empty string, got %q", filters)
	}
}

func TestEscapeUiAutomator(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"simple", "simple"},
		{`with "quotes"`, `with \"quotes\"`},
		{"with\nnewline", `with\nnewline`},
		{"with\ttab", `with\ttab`},
		{`back\slash`, `back\\slash`},
		{"regex.*chars", `regex\.\*chars`},
		{"parens()", `parens\(\)`},
		{"brackets[]", `brackets\[\]`},
		{"$special^", `\$special\^`},
		{"pipe|or", `pipe\|or`},
		{"plus+", `plus\+`},
		{"question?", `question\?`},
		{"braces{}", `braces\{\}`},
	}

	for _, tt := range tests {
		got := escapeUIAutomator(tt.input)
		if got != tt.expected {
			t.Errorf("escapeUIAutomator(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

// ============================================================================
// Helper Tests
// ============================================================================

func TestSuccessResult(t *testing.T) {
	result := successResult("Test passed", nil)
	if !result.Success {
		t.Error("expected success=true")
	}
	if result.Message != "Test passed" {
		t.Errorf("expected message 'Test passed', got %q", result.Message)
	}
	if result.Error != nil {
		t.Error("expected no error")
	}
}

func TestErrorResult(t *testing.T) {
	result := errorResult(nil, "Test failed")
	if result.Success {
		t.Error("expected success=false")
	}
	if result.Message != "Test failed" {
		t.Errorf("expected message 'Test failed', got %q", result.Message)
	}
}

func TestDefaultTimeouts(t *testing.T) {
	if DefaultFindTimeout != 17000 {
		t.Errorf("expected DefaultFindTimeout=17000, got %d", DefaultFindTimeout)
	}
	if OptionalFindTimeout != 7000 {
		t.Errorf("expected OptionalFindTimeout=7000, got %d", OptionalFindTimeout)
	}
}

func TestLocatorStrategy(t *testing.T) {
	ls := LocatorStrategy{
		Strategy: "uiautomator",
		Value:    "new UiSelector().text(\"test\")",
	}
	if ls.Strategy != "uiautomator" {
		t.Error("strategy not set correctly")
	}
	if ls.Value == "" {
		t.Error("value should not be empty")
	}
}

// ============================================================================
// Driver Tests
// ============================================================================

func TestDriverNew(t *testing.T) {
	mock := &MockShellExecutor{}
	client := &MockUIA2Client{}
	driver := New(client, nil, mock)

	if driver == nil {
		t.Fatal("expected driver, got nil")
	}
	if driver.device != mock {
		t.Error("device not set correctly")
	}
}

func TestDriverGetPlatformInfo(t *testing.T) {
	info := &core.PlatformInfo{
		Platform: "android",
		DeviceID: "emulator-5554",
	}
	driver := New(&MockUIA2Client{}, info, nil)

	got := driver.GetPlatformInfo()
	if got != info {
		t.Error("GetPlatformInfo returned wrong info")
	}
}

func TestExecuteUnknownStep(t *testing.T) {
	driver := New(&MockUIA2Client{}, nil, nil)
	step := &flow.UnsupportedStep{}

	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure for unknown step")
	}
	if result.Error == nil {
		t.Error("expected error for unknown step")
	}
}

func TestExecuteTapOnPoint(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.TapOnPointStep{X: 100, Y: 200}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if len(client.clickCalls) != 1 {
		t.Errorf("expected 1 click call, got %d", len(client.clickCalls))
	}
	if client.clickCalls[0].X != 100 || client.clickCalls[0].Y != 200 {
		t.Error("click coordinates don't match")
	}
}

func TestExecuteTapOnPointError(t *testing.T) {
	client := &MockUIA2Client{clickErr: errors.New("click failed")}
	driver := New(client, nil, nil)

	step := &flow.TapOnPointStep{X: 100, Y: 200}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure")
	}
}

func TestExecuteTapOnPointWithDuration(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.TapOnPointStep{X: 100, Y: 200, DurationMs: 500}
	result := driver.Execute(step)

	if !result.Success {
		t.Fatalf("expected success, got error: %v", result.Error)
	}
	if len(client.clickCalls) != 0 {
		t.Errorf("did not expect Click; duration should route to LongClick. Click calls: %d", len(client.clickCalls))
	}
	if len(client.longClickCalls) != 1 {
		t.Fatalf("expected 1 LongClick call, got %d", len(client.longClickCalls))
	}
	got := client.longClickCalls[0]
	if got.X != 100 || got.Y != 200 || got.Duration != 500 {
		t.Errorf("LongClick = (%d,%d,%d), want (100,200,500)", got.X, got.Y, got.Duration)
	}
}

func TestWaitForAnimationToEnd_StaticReturnsImmediately(t *testing.T) {
	// Encode a tiny solid-colour PNG; both screenshots return identical bytes.
	buf := encodeTinyPNG(t, 10, 10, 0x80)
	client := &MockUIA2Client{screenshotData: buf}
	driver := New(client, nil, nil)

	step := &flow.WaitForAnimationToEndStep{}
	step.TimeoutMs = 1000
	step.StepType = flow.StepWaitForAnimationToEnd

	start := time.Now()
	result := driver.Execute(step)
	elapsed := time.Since(start)

	if !result.Success {
		t.Fatalf("expected success, got %v", result.Error)
	}
	// Static screen should return in under one timeout's worth.
	if elapsed > 800*time.Millisecond {
		t.Errorf("static screen returned after %v, want < 800ms", elapsed)
	}
	if !strings.Contains(result.Message, "Animation ended") {
		t.Errorf("message = %q, want it to contain 'Animation ended'", result.Message)
	}
}

func TestWaitForAnimationToEnd_HonoursTimeout(t *testing.T) {
	// Screen never settles: alternate between two distinct images on every call.
	imgA := encodeTinyPNG(t, 10, 10, 0x00)
	imgB := encodeTinyPNG(t, 10, 10, 0xFF)
	var calls int
	client := &MockUIA2Client{
		screenshotFunc: func() ([]byte, error) {
			calls++
			if calls%2 == 0 {
				return imgB, nil
			}
			return imgA, nil
		},
	}
	driver := New(client, nil, nil)

	step := &flow.WaitForAnimationToEndStep{}
	step.TimeoutMs = 500
	step.StepType = flow.StepWaitForAnimationToEnd

	start := time.Now()
	result := driver.Execute(step)
	elapsed := time.Since(start)

	if !result.Success {
		t.Fatalf("step should soft-pass even on timeout, got error %v", result.Error)
	}
	if elapsed < 450*time.Millisecond {
		t.Errorf("returned after %v — should have polled until ~500ms timeout", elapsed)
	}
	if !strings.Contains(result.Message, "did not settle") {
		t.Errorf("message = %q, want it to contain 'did not settle'", result.Message)
	}
}

func TestWaitForAnimationToEnd_RetriesAFailedScreenshot(t *testing.T) {
	// One capture fails while a window is redrawn; the next round settles
	// the wait instead of the step failing the flow (#305).
	img := encodeTinyPNG(t, 10, 10, 0x80)
	var calls int
	client := &MockUIA2Client{
		screenshotFunc: func() ([]byte, error) {
			calls++
			if calls == 2 {
				return nil, errors.New("surface not ready")
			}
			return img, nil
		},
	}
	driver := New(client, nil, nil)

	step := &flow.WaitForAnimationToEndStep{}
	step.TimeoutMs = 3000
	step.StepType = flow.StepWaitForAnimationToEnd

	result := driver.Execute(step)
	if !result.Success || !strings.Contains(result.Message, "Animation ended") {
		t.Errorf("success=%v message %q, want the wait to settle after the failed screenshot", result.Success, result.Message)
	}
}

func TestWaitForAnimationToEnd_NoScreenshotAtAllFails(t *testing.T) {
	// Nothing was compared in the whole wait: the step fails with the
	// capture error, after trying until its timeout.
	client := &MockUIA2Client{
		screenshotFunc: func() ([]byte, error) { return nil, errors.New("screenshot blocked") },
	}
	driver := New(client, nil, nil)

	step := &flow.WaitForAnimationToEndStep{}
	step.TimeoutMs = 600
	step.StepType = flow.StepWaitForAnimationToEnd

	start := time.Now()
	result := driver.Execute(step)
	if result.Success || !strings.Contains(result.Message, "screenshot blocked") {
		t.Errorf("success=%v message %q, want a failure naming the screenshot error", result.Success, result.Message)
	}
	if waited := time.Since(start); waited < 500*time.Millisecond {
		t.Errorf("gave up after %v, want it to keep trying until the 600ms timeout", waited)
	}
}

// encodeTinyPNG produces a small solid-fill PNG. Used to drive the
// screenshot-comparison animation loop deterministically.
func encodeTinyPNG(t *testing.T, w, h int, gray byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: gray, G: gray, B: gray, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestExecuteOpenNotifications(t *testing.T) {
	shell := &MockShellExecutor{}
	driver := New(&MockUIA2Client{}, nil, shell)

	step := &flow.OpenNotificationsStep{}
	step.StepType = flow.StepOpenNotifications
	result := driver.Execute(step)

	if !result.Success {
		t.Fatalf("expected success, got error: %v", result.Error)
	}
	if len(shell.commands) != 1 || shell.commands[0] != "cmd statusbar expand-notifications" {
		t.Errorf("expected `cmd statusbar expand-notifications`, got %v", shell.commands)
	}
}

func TestExecuteOpenNotificationsShellError(t *testing.T) {
	shell := &MockShellExecutor{err: errors.New("permission denied")}
	driver := New(&MockUIA2Client{}, nil, shell)

	step := &flow.OpenNotificationsStep{}
	step.StepType = flow.StepOpenNotifications
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when shell errors")
	}
}

func TestExecuteRemoveMedia(t *testing.T) {
	shell := &MockShellExecutor{}
	driver := New(&MockUIA2Client{}, nil, shell)

	step := &flow.RemoveMediaStep{}
	step.StepType = flow.StepRemoveMedia
	result := driver.Execute(step)

	if !result.Success {
		t.Fatalf("expected success, got error: %v", result.Error)
	}
	// Both providers attempted; mock returns success for both.
	if len(shell.commands) != 2 {
		t.Errorf("expected 2 pm clear attempts, got %d: %v", len(shell.commands), shell.commands)
	}
}

func TestExecuteRemoveMediaNoShell(t *testing.T) {
	driver := New(&MockUIA2Client{}, nil, nil)

	step := &flow.RemoveMediaStep{}
	step.StepType = flow.StepRemoveMedia
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when no shell executor")
	}
}

func TestExecuteOpenNotificationsNoShell(t *testing.T) {
	driver := New(&MockUIA2Client{}, nil, nil)

	step := &flow.OpenNotificationsStep{}
	step.StepType = flow.StepOpenNotifications
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when no shell executor")
	}
}

func TestExecuteTapOnPointWithLongPress(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.TapOnPointStep{X: 50, Y: 75, LongPress: true}
	result := driver.Execute(step)

	if !result.Success {
		t.Fatalf("expected success, got error: %v", result.Error)
	}
	if len(client.longClickCalls) != 1 {
		t.Fatalf("expected 1 LongClick call, got %d", len(client.longClickCalls))
	}
	if client.longClickCalls[0].Duration != 3000 {
		t.Errorf("default longPress duration = %d, want 3000", client.longClickCalls[0].Duration)
	}
}

func TestExecuteBack(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.BackStep{}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if client.backCalls != 1 {
		t.Errorf("expected 1 back call, got %d", client.backCalls)
	}
}

func TestExecuteBackError(t *testing.T) {
	client := &MockUIA2Client{backErr: errors.New("back failed")}
	driver := New(client, nil, nil)

	step := &flow.BackStep{}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure")
	}
}

func TestExecutePressKey(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.PressKeyStep{Key: "enter"}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if len(client.pressKeyCalls) != 1 {
		t.Errorf("expected 1 pressKey call, got %d", len(client.pressKeyCalls))
	}
	if client.pressKeyCalls[0] != 66 { // enter = 66
		t.Errorf("expected keyCode 66, got %d", client.pressKeyCalls[0])
	}
}

func TestExecutePressKeyError(t *testing.T) {
	client := &MockUIA2Client{pressKeyErr: errors.New("key failed")}
	driver := New(client, nil, nil)

	step := &flow.PressKeyStep{Key: "enter"}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure")
	}
}

func TestExecuteScroll(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 1920}, nil)

	step := &flow.ScrollStep{Direction: "down"}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if len(client.scrollCalls) != 1 {
		t.Errorf("expected 1 scroll call, got %d", len(client.scrollCalls))
	}
	if len(client.scrollDirections) != 1 || client.scrollDirections[0] != "down" {
		t.Errorf("expected scroll direction 'down', got %v", client.scrollDirections)
	}
}

func TestExecuteScrollError(t *testing.T) {
	client := &MockUIA2Client{scrollErr: errors.New("scroll failed")}
	driver := New(client, nil, nil)

	step := &flow.ScrollStep{Direction: "down"}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure")
	}
}

func TestExecuteScrollDefaultDirection(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 1920}, nil)

	step := &flow.ScrollStep{Direction: ""} // empty = default down
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if len(client.scrollDirections) != 1 || client.scrollDirections[0] != "down" {
		t.Errorf("expected default scroll direction 'down', got %v", client.scrollDirections)
	}
}

func TestExecuteSwipe(t *testing.T) {
	client := &MockUIA2Client{}
	shell := &MockShellExecutor{}
	driver := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 1920}, shell)

	step := &flow.SwipeStep{Direction: "up"}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	// When no scrollable element found, swipe uses shell command
	if len(shell.commands) != 1 {
		t.Errorf("expected 1 shell command, got %d", len(shell.commands))
	}
}

func TestExecuteSwipeError(t *testing.T) {
	client := &MockUIA2Client{}
	shell := &MockShellExecutor{err: errors.New("swipe failed")}
	driver := New(client, nil, shell)

	step := &flow.SwipeStep{Direction: "up"}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure")
	}
}

func TestExecuteSwipeDefaultDirection(t *testing.T) {
	client := &MockUIA2Client{}
	shell := &MockShellExecutor{}
	driver := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 1920}, shell)

	step := &flow.SwipeStep{Direction: ""} // empty = default up
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

func TestExecuteHideKeyboard(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.HideKeyboardStep{}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if client.hideKeyboardCalls != 1 {
		t.Errorf("expected 1 hideKeyboard call, got %d", client.hideKeyboardCalls)
	}
}

func TestExecuteEraseText(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.EraseTextStep{Characters: 5}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if len(client.pressKeyCalls) != 5 {
		t.Errorf("expected 5 key presses, got %d", len(client.pressKeyCalls))
	}
	// All should be delete key (67)
	for i, code := range client.pressKeyCalls {
		if code != 67 {
			t.Errorf("press %d: expected keyCode 67, got %d", i, code)
		}
	}
}

func TestExecuteEraseTextDefault(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.EraseTextStep{Characters: 0} // 0 = default 50
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if len(client.pressKeyCalls) != 50 {
		t.Errorf("expected 50 key presses (default), got %d", len(client.pressKeyCalls))
	}
}

func TestExecuteEraseTextError(t *testing.T) {
	client := &MockUIA2Client{pressKeyErr: errors.New("key failed")}
	driver := New(client, nil, nil)

	step := &flow.EraseTextStep{Characters: 5}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure")
	}
}

func TestScreenshot(t *testing.T) {
	client := &MockUIA2Client{
		screenshotData: []byte{0x89, 0x50, 0x4E, 0x47}, // PNG header
	}
	driver := New(client, nil, nil)

	data, err := driver.Screenshot()
	if err != nil {
		t.Errorf("Screenshot failed: %v", err)
	}
	if len(data) != 4 {
		t.Errorf("expected 4 bytes, got %d", len(data))
	}
}

func TestScreenshotError(t *testing.T) {
	client := &MockUIA2Client{
		screenshotErr: errors.New("screenshot failed"),
	}
	driver := New(client, nil, nil)

	_, err := driver.Screenshot()
	if err == nil {
		t.Error("expected error")
	}
}

func TestScreenshotPrefersDeviceCapture(t *testing.T) {
	deviceData := []byte("adb screenshot")
	client := &MockUIA2Client{
		screenshotData: []byte("uia2 screenshot"),
	}
	device := &MockShellExecutor{screenshotData: deviceData}
	driver := New(client, nil, device)

	data, err := driver.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot failed: %v", err)
	}
	if string(data) != string(deviceData) {
		t.Errorf("Screenshot data = %q, want ADB capture %q", data, deviceData)
	}
}

func TestScreenshotFallsBackToUIA2(t *testing.T) {
	clientData := []byte("uia2 screenshot")
	client := &MockUIA2Client{screenshotData: clientData}
	device := &MockShellExecutor{screenshotErr: errors.New("adb capture failed")}
	driver := New(client, nil, device)

	data, err := driver.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot failed: %v", err)
	}
	if string(data) != string(clientData) {
		t.Errorf("Screenshot data = %q, want UIA2 fallback %q", data, clientData)
	}
}

func TestHierarchy(t *testing.T) {
	client := &MockUIA2Client{
		sourceData: "<hierarchy></hierarchy>",
	}
	driver := New(client, nil, nil)

	data, err := driver.Hierarchy()
	if err != nil {
		t.Errorf("Hierarchy failed: %v", err)
	}
	if string(data) != "<hierarchy></hierarchy>" {
		t.Errorf("unexpected hierarchy: %s", string(data))
	}
}

func TestHierarchyError(t *testing.T) {
	client := &MockUIA2Client{
		sourceErr: errors.New("source failed"),
	}
	driver := New(client, nil, nil)

	_, err := driver.Hierarchy()
	if err == nil {
		t.Error("expected error")
	}
}

func TestGetState(t *testing.T) {
	client := &MockUIA2Client{
		orientationData: "PORTRAIT",
		clipboardData:   "test clipboard",
	}
	driver := New(client, nil, nil)

	state := driver.GetState()
	if state == nil {
		t.Fatal("expected state, got nil")
	}
	if state.Orientation != "portrait" {
		t.Errorf("expected portrait, got %s", state.Orientation)
	}
	if state.ClipboardText != "test clipboard" {
		t.Errorf("expected 'test clipboard', got %s", state.ClipboardText)
	}
}

func TestGetStateErrors(t *testing.T) {
	client := &MockUIA2Client{
		orientationErr: errors.New("orientation failed"),
		clipboardErr:   errors.New("clipboard failed"),
	}
	driver := New(client, nil, nil)

	state := driver.GetState()
	if state == nil {
		t.Fatal("expected state, got nil")
	}
	// Should have empty values on error but not fail
	if state.Orientation != "" {
		t.Errorf("expected empty orientation on error, got %s", state.Orientation)
	}
}

// ============================================================================
// Input Command Tests
// ============================================================================

func TestInputTextEmpty(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.InputTextStep{Text: ""}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected empty text to pass as a no-op, got %q", result.Message)
	}
}

func TestInputRandomNoActiveElement(t *testing.T) {
	client := &MockUIA2Client{}
	driver := New(client, nil, nil)

	step := &flow.InputRandomStep{Length: 10}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when no active element")
	}
}

// ============================================================================
// Execute Switch Coverage
// ============================================================================

func TestExecuteAllStepTypes(t *testing.T) {
	// This test covers the Execute switch statement for all step types
	// Most will fail because they need findElement, but this covers the switch paths
	client := &MockUIA2Client{}
	shell := &MockShellExecutor{}
	driver := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 1920}, shell)
	driver.SetFindTimeout(100)        // 100ms for fast test failure
	driver.SetOptionalFindTimeout(50) // 50ms for optional elements

	tests := []struct {
		name    string
		step    flow.Step
		wantErr bool
	}{
		{"TapOnStep", &flow.TapOnStep{Selector: flow.Selector{Text: "btn"}}, true},
		{"DoubleTapOnStep", &flow.DoubleTapOnStep{Selector: flow.Selector{Text: "btn"}}, true},
		{"LongPressOnStep", &flow.LongPressOnStep{Selector: flow.Selector{Text: "btn"}}, true},
		{"TapOnPointStep", &flow.TapOnPointStep{X: 10, Y: 20}, false},
		{"AssertVisibleStep", &flow.AssertVisibleStep{Selector: flow.Selector{Text: "btn"}}, true},
		{"AssertNotVisibleStep", &flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "btn"}}, false}, // Not found = success
		{"InputTextStep_empty", &flow.InputTextStep{Text: ""}, false},                                     // types nothing, passes
		{"EraseTextStep", &flow.EraseTextStep{Characters: 1}, false},
		{"HideKeyboardStep", &flow.HideKeyboardStep{}, false},
		{"InputRandomStep", &flow.InputRandomStep{Length: 5}, true},
		{"ScrollStep", &flow.ScrollStep{Direction: "down"}, false},
		{"ScrollUntilVisibleStep", &flow.ScrollUntilVisibleStep{Element: flow.Selector{Text: "btn"}}, true},
		{"SwipeStep", &flow.SwipeStep{Direction: "up"}, false},
		{"BackStep", &flow.BackStep{}, false},
		{"PressKeyStep", &flow.PressKeyStep{Key: "enter"}, false},
		{"CopyTextFromStep", &flow.CopyTextFromStep{Selector: flow.Selector{Text: "btn"}}, true},
		{"PasteTextStep", &flow.PasteTextStep{}, false}, // empty clipboard: nothing to paste (Maestro: no-op)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := driver.Execute(tt.step)
			if tt.wantErr && result.Success {
				t.Errorf("expected failure for %s", tt.name)
			}
			if !tt.wantErr && !result.Success {
				t.Errorf("expected success for %s, got error: %v", tt.name, result.Error)
			}
		})
	}
}

// ============================================================================
// App Lifecycle with Shell Errors
// ============================================================================

func TestLaunchAppShellError(t *testing.T) {
	shell := &MockShellExecutor{err: errors.New("shell error")}
	driver := New(&MockUIA2Client{}, nil, shell)

	step := &flow.LaunchAppStep{AppID: "com.test", ClearState: true}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on shell error")
	}
}

func TestStopAppShellError(t *testing.T) {
	shell := &MockShellExecutor{err: errors.New("shell error")}
	driver := New(&MockUIA2Client{}, nil, shell)

	step := &flow.StopAppStep{AppID: "com.test"}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on shell error")
	}
}

func TestClearStateShellError(t *testing.T) {
	shell := &MockShellExecutor{err: errors.New("shell error")}
	driver := New(&MockUIA2Client{}, nil, shell)

	step := &flow.ClearStateStep{AppID: "com.test"}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on shell error")
	}
}

// ============================================================================
// Escape UiAutomator Edge Cases
// ============================================================================

func TestEscapeUiAutomatorCarriageReturn(t *testing.T) {
	got := escapeUIAutomator("with\rreturn")
	if got != `with\rreturn` {
		t.Errorf("expected 'with\\rreturn', got %q", got)
	}
}

// ============================================================================
// Hide Keyboard Error
// ============================================================================

func TestHideKeyboardError(t *testing.T) {
	// hideKeyboard swallows errors (keyboard may not be visible)
	client := &MockUIA2Client{hideKeyboardErr: errors.New("hide keyboard failed")}
	driver := New(client, nil, nil)

	step := &flow.HideKeyboardStep{}
	result := driver.Execute(step)

	if !result.Success {
		t.Error("expected success even when hideKeyboard fails (error is swallowed)")
	}
}

// ============================================================================
// Paste Text Error
// ============================================================================

func TestPasteTextClipboardError(t *testing.T) {
	client := &MockUIA2Client{clipboardErr: errors.New("clipboard error")}
	driver := New(client, nil, nil)

	step := &flow.PasteTextStep{}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when clipboard read fails")
	}
}

// ============================================================================
// HTTP Mock Server Tests
// ============================================================================

// setupMockServer creates a test server that mimics UIAutomator2 responses.
func setupMockServer(t *testing.T, handlers map[string]func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		// Strip /session/xxx prefix if present
		if strings.HasPrefix(path, "/session/") {
			parts := strings.SplitN(path[9:], "/", 2) // Skip "/session/"
			if len(parts) > 1 {
				path = "/" + parts[1]
			} else {
				path = "/"
			}
		}

		if handler, ok := handlers[r.Method+" "+path]; ok {
			handler(w, r)
			return
		}

		// Handle timeouts endpoint (for implicit wait)
		if path == "/timeouts" && r.Method == "POST" {
			w.Header().Set("Content-Type", "application/json")
			writeJSON(w, map[string]interface{}{"value": nil})
			return
		}

		// Default: element not found
		t.Logf("Unhandled request: %s %s", r.Method, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		writeJSON(w, map[string]interface{}{
			"value": map[string]string{"ELEMENT": ""},
		})
	}))
}

// MockHTTPClient wraps a real uiautomator2.Client pointing to a test server.
type MockHTTPClient struct {
	*uiautomator2.Client
}

func newMockHTTPClient(serverURL string) *MockHTTPClient {
	// Extract port from test server URL (e.g., "http://127.0.0.1:12345")
	// NewClientTCP uses regular HTTP transport, not Unix socket
	port := 0
	if n, err := fmt.Sscanf(serverURL, "http://127.0.0.1:%d", &port); err != nil || n != 1 {
		// Try alternative format
		_, _ = fmt.Sscanf(serverURL, "http://localhost:%d", &port) // best-effort fallback parse
	}
	client := uiautomator2.NewClientTCP(port)
	// Override baseURL to match test server exactly
	client.SetBaseURL(serverURL)
	client.SetSession("test-session")
	return &MockHTTPClient{Client: client}
}

// ============================================================================
// Tests with HTTP Mock - Element Success Paths
// ============================================================================

func TestTapOnWithElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-123"},
			})
		},
		"POST /element/elem-123/click": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
		"GET /element/elem-123/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Button"})
		},
		"GET /element/elem-123/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-123/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-123/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{Selector: flow.Selector{Text: "Login"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if result.Element == nil {
		t.Error("expected element info")
	}
}

func TestTapOnClickError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-123"},
			})
		},
		"POST /element/elem-123/click": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "click failed"})
		},
		"GET /element/elem-123/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Button"})
		},
		"GET /element/elem-123/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-123/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-123/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{Selector: flow.Selector{Text: "Login"}}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on click error")
	}
}

func TestDoubleTapOnWithElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-456"},
			})
		},
		"POST /appium/gestures/double_click": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
		"GET /element/elem-456/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Button"})
		},
		"GET /element/elem-456/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-456/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-456/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.DoubleTapOnStep{Selector: flow.Selector{Text: "Button"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

func TestDoubleTapOnClickError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-456"},
			})
		},
		"POST /appium/gestures/double_click": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "double click failed"})
		},
		"GET /element/elem-456/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Button"})
		},
		"GET /element/elem-456/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-456/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-456/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.DoubleTapOnStep{Selector: flow.Selector{Text: "Button"}}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on double click error")
	}
}

func TestLongPressOnWithElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-789"},
			})
		},
		"POST /appium/gestures/long_click": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
		"GET /element/elem-789/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Button"})
		},
		"GET /element/elem-789/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-789/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-789/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.LongPressOnStep{Selector: flow.Selector{Text: "Button"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

func TestLongPressOnClickError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-789"},
			})
		},
		"POST /appium/gestures/long_click": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "long click failed"})
		},
		"GET /element/elem-789/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Button"})
		},
		"GET /element/elem-789/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-789/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-789/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.LongPressOnStep{Selector: flow.Selector{Text: "Button"}}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on long click error")
	}
}

func TestAssertVisibleWithElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-vis"},
			})
		},
		"GET /element/elem-vis/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Label"})
		},
		"GET /element/elem-vis/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-vis/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-vis/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.AssertVisibleStep{Selector: flow.Selector{Text: "Label"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

// TestAssertVisibleElementFound tests that assertVisible succeeds when element is found.
// Note: UIAutomator2 by default only returns visible elements, so we assume visible=true when found.
// We no longer call IsDisplayed() as it causes slow HTTP calls and UIAutomator handles visibility filtering.
func TestAssertVisibleElementFoundIsVisible(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-vis"},
			})
		},
		"GET /element/elem-vis/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Label"})
		},
		"GET /element/elem-vis/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		// Note: displayed/enabled endpoints no longer called - we assume visible=true when found
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.AssertVisibleStep{Selector: flow.Selector{Text: "Label"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success when element found (UIAutomator filters invisible), got: %v", result.Error)
	}
}

func TestAssertNotVisibleElementFound(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-found"},
			})
		},
		"GET /element/elem-found/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Label"})
		},
		"GET /element/elem-found/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-found/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-found/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "Label"}}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when element is found (should not be visible)")
	}
}

func TestInputTextWithElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-input"},
			})
		},
		"POST /element/elem-input/value": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
		"GET /element/elem-input/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": ""})
		},
		"GET /element/elem-input/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 200, "height": 40},
			})
		},
		"GET /element/elem-input/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-input/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputTextStep{
		Text:     "Hello World",
		Selector: flow.Selector{ID: "input_field"},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

func TestInputTextSendKeysError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-input"},
			})
		},
		"POST /element/elem-input/value": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "send keys failed"})
		},
		"GET /element/elem-input/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": ""})
		},
		"GET /element/elem-input/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 200, "height": 40},
			})
		},
		"GET /element/elem-input/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-input/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputTextStep{
		Text:     "Hello World",
		Selector: flow.Selector{ID: "input_field"},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on sendKeys error")
	}
}

func TestInputTextNoSelector(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "active-elem"},
			})
		},
		"POST /element/active-elem/value": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputTextStep{Text: "Hello"}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

func TestInputTextNoSelectorError(t *testing.T) {
	// No-selector inputText routes through the W3C /actions endpoint
	// (SendKeyActions). A 500 there should surface as a failed result.
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /actions": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "actions failed"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputTextStep{Text: "Hello"}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on key actions error")
	}
}

func TestInputRandomWithActiveElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "active-elem"},
			})
		},
		"POST /element/active-elem/value": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputRandomStep{Length: 8}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if result.Data == nil {
		t.Error("expected random text in Data")
	}
}

func TestInputRandomDefaultLength(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "active-elem"},
			})
		},
		"POST /element/active-elem/value": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputRandomStep{Length: 0} // Default 10
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	// Data should be 10 chars
	if text, ok := result.Data.(string); ok {
		if len(text) != 10 {
			t.Errorf("expected 10 char string, got %d", len(text))
		}
	}
}

func TestInputRandomSendKeysError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "active-elem"},
			})
		},
		"POST /element/active-elem/value": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "error"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.InputRandomStep{Length: 5}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on SendKeys error")
	}
}

func TestCopyTextFromWithElement(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-copy"},
			})
		},
		"GET /element/elem-copy/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Copied text"})
		},
		"GET /element/elem-copy/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-copy/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-copy/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"POST /appium/device/set_clipboard": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.CopyTextFromStep{Selector: flow.Selector{Text: "Label"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if result.Data != "Copied text" {
		t.Errorf("expected 'Copied text', got %v", result.Data)
	}
}

func TestCopyTextFromTextError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-copy"},
			})
		},
		"GET /element/elem-copy/text": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "error"})
		},
		"GET /element/elem-copy/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-copy/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-copy/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.CopyTextFromStep{Selector: flow.Selector{Text: "Label"}}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on Text() error")
	}
}

// copyTextFrom never writes the device clipboard: a set_clipboard call fails
// the test.
func TestCopyTextFromLeavesClipboard(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "elem-copy"},
			})
		},
		"GET /element/elem-copy/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Copied text"})
		},
		"GET /element/elem-copy/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-copy/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-copy/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"POST /appium/device/set_clipboard": func(w http.ResponseWriter, r *http.Request) {
			t.Error("copyTextFrom wrote the device clipboard")
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.CopyTextFromStep{Selector: flow.Selector{Text: "Label"}}
	result := driver.Execute(step)

	if !result.Success || result.Data != "Copied text" {
		t.Errorf("copyTextFrom = %+v, want success with the text", result)
	}
}

func TestPasteTextWithActiveElement(t *testing.T) {
	typed := false
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /appium/device/get_clipboard": func(w http.ResponseWriter, r *http.Request) {
			// Clipboard returns base64 encoded text
			writeJSON(w, map[string]interface{}{"value": "SGVsbG8gV29ybGQ="}) // "Hello World"
		},
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "active-elem"},
			})
		},
		"POST /element/active-elem/value": func(w http.ResponseWriter, r *http.Request) {
			typed = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
		"GET /element/active-elem/text": func(w http.ResponseWriter, r *http.Request) {
			text := ""
			if typed {
				text = "Hello World"
			}
			writeJSON(w, map[string]interface{}{"value": text})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.PasteTextStep{}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

// With no field reported as active, pasteText types the clipboard as key
// events, as inputText does (#202: Maestro's pasteText is an inputText).
func TestPasteTextNoActiveElementTypesKeys(t *testing.T) {
	var actions string
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /appium/device/get_clipboard": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "SGVsbG8="}) // "Hello"
		},
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": ""},
			})
		},
		"POST /actions": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			actions += string(b)
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	result := driver.Execute(&flow.PasteTextStep{})

	if !result.Success {
		t.Fatalf("expected the clipboard typed as key events, got error: %v", result.Error)
	}
	if !strings.Contains(actions, `"H"`) || !strings.Contains(actions, `"o"`) {
		t.Errorf("key actions did not carry the clipboard text: %s", actions)
	}
}

// When typing into the active field fails, pasteText falls back to key
// events, as inputText does.
func TestPasteTextSendKeysErrorFallsBackToKeys(t *testing.T) {
	var actions string
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /appium/device/get_clipboard": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "SGVsbG8="})
		},
		"GET /element/active": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "active-elem"},
			})
		},
		"GET /element/active-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": ""})
		},
		"POST /element/active-elem/value": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "send keys failed"})
		},
		"POST /actions": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			actions += string(b)
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	result := driver.Execute(&flow.PasteTextStep{})

	if !result.Success {
		t.Fatalf("expected the key-event fallback, got error: %v", result.Error)
	}
	if !strings.Contains(actions, `"H"`) {
		t.Errorf("key actions did not carry the clipboard text: %s", actions)
	}
}

// An empty clipboard pastes nothing and is not an error (Maestro: no-op).
func TestPasteTextEmptyClipboard(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /appium/device/get_clipboard": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": ""})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	if result := driver.Execute(&flow.PasteTextStep{}); !result.Success {
		t.Errorf("empty clipboard: expected success, got error: %v", result.Error)
	}
}

func TestScrollUntilVisibleFound(t *testing.T) {
	callCount := 0
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			callCount++
			// Found on second attempt
			if callCount >= 2 {
				writeJSON(w, map[string]interface{}{
					"value": map[string]string{"ELEMENT": "elem-scroll"},
				})
			} else {
				writeJSON(w, map[string]interface{}{
					"value": map[string]string{"ELEMENT": ""},
				})
			}
		},
		"GET /element/elem-scroll/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Target"})
		},
		"GET /element/elem-scroll/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 200, "width": 50, "height": 30},
			})
		},
		"GET /element/elem-scroll/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-scroll/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"POST /appium/actions": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
		"GET /appium/device/info": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]interface{}{"realDisplaySize": "1080x2400"},
			})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	info := &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}
	driver := New(client.Client, info, nil)

	step := &flow.ScrollUntilVisibleStep{
		Element:   flow.Selector{Text: "Target"},
		Direction: "down",
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
}

func TestScrollUntilVisibleScrollError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": ""},
			})
		},
		"POST /appium/actions": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "scroll error"})
		},
		"GET /appium/device/info": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]interface{}{"realDisplaySize": "1080x2400"},
			})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			// Return valid hierarchy without target element
			writeJSON(w, map[string]interface{}{
				"value": `<hierarchy><node text="Other" bounds="[0,0][100,100]"/></hierarchy>`,
			})
		},
		"POST /appium/gestures/scroll": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "scroll error"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.ScrollUntilVisibleStep{
		Element:   flow.Selector{Text: "Target"},
		Direction: "down",
		BaseStep:  flow.BaseStep{TimeoutMs: 2000}, // Short timeout for test
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on scroll error")
	}
}

// ============================================================================
// Relative Selector Tests (uses HTTP mock for anchor + page source for target)
// ============================================================================

// setupRelativeSelectorServer creates HTTP mock with anchor element + page source.
func setupRelativeSelectorServer(t *testing.T, pageSource string, clickHandler func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	return setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		// Anchor element finding
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		// Page source for target finding
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		// Coordinate-based click
		"POST /appium/gestures/click": clickHandler,
	})
}

func TestTapOnRelativeSelectorBelow(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Button" bounds="[100,150][200,200]" class="android.widget.Button" clickable="true" />
</hierarchy>`

	var clickCalled bool
	server := setupRelativeSelectorServer(t, pageSource, func(w http.ResponseWriter, r *http.Request) {
		clickCalled = true
		writeJSON(w, map[string]interface{}{"value": nil})
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

// TestResolveRelativeSelectorPrefersClosestOverDeepest verifies that directional
// relative selectors pick the closest element by distance rather than the
// deepest in the DOM.
func TestResolveRelativeSelectorPrefersClosestOverDeepest(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Email Address" bounds="[100,100][500,130]" class="android.widget.TextView" />
    <node text="email input" bounds="[100,140][500,180]" class="android.widget.EditText" clickable="true" enabled="true" />
    <node bounds="[100,300][500,500]" class="android.widget.FrameLayout">
        <node bounds="[100,300][500,500]" class="android.widget.FrameLayout">
            <node bounds="[100,300][500,500]" class="android.widget.FrameLayout">
                <node text="deep link" bounds="[100,350][500,380]" class="android.widget.TextView" clickable="true" enabled="true" />
            </node>
        </node>
    </node>
</hierarchy>`

	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	sel := flow.Selector{
		Below: &flow.Selector{Text: "Email Address"},
	}

	info, err := driver.resolveRelativeSelector(sel)
	if err != nil {
		t.Fatalf("Expected success, got: %v", err)
	}
	if info == nil {
		t.Fatal("Expected element info")
	}

	// The closest element below "Email Address" (bottom at y=130) is the
	// EditText at y=140, not the deeply-nested TextView at y=350.
	if info.Bounds.Y != 140 {
		t.Errorf("Expected element at y=140, got y=%d", info.Bounds.Y)
	}
}

func TestTapOnRelativeSelectorClickError(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Button" bounds="[100,150][200,200]" class="android.widget.Button" />
</hierarchy>`

	server := setupRelativeSelectorServer(t, pageSource, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		writeJSON(w, map[string]interface{}{"value": "click failed"})
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on click error")
	}
}

func TestDoubleTapOnRelativeSelector(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Button" bounds="[100,150][200,200]" class="android.widget.Button" />
</hierarchy>`

	var doubleClickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/double_click": func(w http.ResponseWriter, r *http.Request) {
			doubleClickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.DoubleTapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !doubleClickCalled {
		t.Error("expected double click to be called")
	}
}

func TestDoubleTapOnRelativeSelectorError(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Button" bounds="[100,150][200,200]" class="android.widget.Button" />
</hierarchy>`

	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/double_click": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "double click failed"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.DoubleTapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on double click error")
	}
}

func TestLongPressOnRelativeSelectorSuccess(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Button" bounds="[100,150][200,200]" class="android.widget.Button" />
</hierarchy>`

	var longClickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/long_click": func(w http.ResponseWriter, r *http.Request) {
			longClickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.LongPressOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !longClickCalled {
		t.Error("expected long click to be called")
	}
}

func TestLongPressOnRelativeSelectorError(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Button" bounds="[100,150][200,200]" class="android.widget.Button" />
</hierarchy>`

	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/long_click": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "long click failed"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.LongPressOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on long click error")
	}
}

// Additional relative selector tests for coverage
func TestTapOnRelativeSelectorAbove(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Button" bounds="[100,50][200,100]" class="android.widget.Button" clickable="true" />
    <node text="Footer" bounds="[0,150][1080,200]" class="android.widget.TextView" />
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Footer"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 150, "width": 1080, "height": 50},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Above: &flow.Selector{Text: "Footer"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestTapOnRelativeSelectorLeftOf(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Label" bounds="[50,100][150,150]" class="android.widget.TextView" clickable="true" />
    <node text="Input" bounds="[200,100][400,150]" class="android.widget.EditText" />
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Input"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 200, "y": 100, "width": 200, "height": 50},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:   "Label",
			LeftOf: &flow.Selector{Text: "Input"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestTapOnRelativeSelectorRightOf(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Label" bounds="[50,100][150,150]" class="android.widget.TextView" />
    <node text="Value" bounds="[200,100][400,150]" class="android.widget.TextView" clickable="true" />
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Label"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 50, "y": 100, "width": 100, "height": 50},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:    "Value",
			RightOf: &flow.Selector{Text: "Label"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestTapOnRelativeSelectorChildOf(t *testing.T) {
	// Page source must contain an element matching the ChildOf selector (ID "container")
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="" resource-id="container" bounds="[0,0][1080,500]" class="android.widget.LinearLayout">
        <node text="ChildButton" bounds="[100,100][200,150]" class="android.widget.Button" clickable="true" />
    </node>
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:    "ChildButton",
			ChildOf: &flow.Selector{ID: "container"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestTapOnRelativeSelectorContainsChild(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="" bounds="[0,0][1080,500]" class="android.widget.LinearLayout" clickable="true">
        <node text="ChildText" bounds="[100,100][200,150]" class="android.widget.TextView" />
    </node>
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "ChildText"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 100, "y": 100, "width": 100, "height": 50},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			ContainsChild: &flow.Selector{Text: "ChildText"},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestTapOnRelativeSelectorContainsDescendants(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="" bounds="[0,0][1080,500]" class="android.widget.LinearLayout" clickable="true">
        <node text="Title" bounds="[100,50][500,100]" class="android.widget.TextView" />
        <node text="Description" bounds="[100,100][500,150]" class="android.widget.TextView" />
    </node>
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			ContainsDescendants: []*flow.Selector{
				{Text: "Title"},
				{Text: "Description"},
			},
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestRelativeSelectorWithIndex(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Item" bounds="[100,150][200,200]" class="android.widget.Button" clickable="true" />
    <node text="Item" bounds="[100,250][200,300]" class="android.widget.Button" clickable="true" />
    <node text="Item" bounds="[100,350][200,400]" class="android.widget.Button" clickable="true" />
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	// Select the second Item (index 1)
	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Item",
			Below: &flow.Selector{Text: "Header"},
			Index: "1",
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestRelativeSelectorWithNegativeIndex(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
    <node text="Item" bounds="[100,150][200,200]" class="android.widget.Button" clickable="true" />
    <node text="Item" bounds="[100,250][200,300]" class="android.widget.Button" clickable="true" />
    <node text="Item" bounds="[100,350][200,400]" class="android.widget.Button" clickable="true" />
</hierarchy>`

	var clickCalled bool
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
		"POST /appium/gestures/click": func(w http.ResponseWriter, r *http.Request) {
			clickCalled = true
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	// Select the last Item (index -1)
	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Item",
			Below: &flow.Selector{Text: "Header"},
			Index: "-1",
		},
	}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success, got error: %v", result.Error)
	}
	if !clickCalled {
		t.Error("expected click to be called")
	}
}

func TestRelativeSelectorNoMatch(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Header" bounds="[0,0][1080,100]" class="android.widget.TextView" />
</hierarchy>`

	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	// No element with text "Button" below Header
	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure when no elements match")
	}
}

func TestRelativeSelectorPageSourceError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]interface{}{"value": "source error"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on page source error")
	}
}

func TestRelativeSelectorParseError(t *testing.T) {
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]string{"ELEMENT": "anchor-elem"},
			})
		},
		"GET /element/anchor-elem/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Header"})
		},
		"GET /element/anchor-elem/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 0, "y": 0, "width": 1080, "height": 100},
			})
		},
		"GET /element/anchor-elem/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/anchor-elem/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "<invalid xml"})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	step := &flow.TapOnStep{
		Selector: flow.Selector{
			Text:  "Button",
			Below: &flow.Selector{Text: "Header"},
		},
	}
	result := driver.Execute(step)

	if result.Success {
		t.Error("expected failure on parse error")
	}
}

// ============================================================================
// FindElement Edge Cases
// ============================================================================

func TestFindElementMultipleStrategies(t *testing.T) {
	// First strategy fails, second succeeds
	callCount := 0
	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"POST /element": func(w http.ResponseWriter, r *http.Request) {
			callCount++
			// Fail text strategy, succeed on description
			if callCount >= 2 {
				writeJSON(w, map[string]interface{}{
					"value": map[string]string{"ELEMENT": "elem-multi"},
				})
			} else {
				writeJSON(w, map[string]interface{}{
					"value": map[string]string{"ELEMENT": ""},
				})
			}
		},
		"GET /element/elem-multi/text": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "Found"})
		},
		"GET /element/elem-multi/rect": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{
				"value": map[string]int{"x": 10, "y": 20, "width": 100, "height": 50},
			})
		},
		"GET /element/elem-multi/attribute/displayed": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"GET /element/elem-multi/attribute/enabled": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": "true"})
		},
		"POST /element/elem-multi/click": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": nil})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	// Text selector tries textMatches and descriptionMatches
	step := &flow.TapOnStep{Selector: flow.Selector{Text: "Button"}}
	result := driver.Execute(step)

	if !result.Success {
		t.Errorf("expected success on second strategy, got error: %v", result.Error)
	}
}

// TestSimpleSelectorWithIndex tests that index works with simple text selectors (no relative modifier).
func TestSimpleSelectorWithIndex(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="SuperRoach" bounds="[0,100][500,200]" class="android.widget.TextView" clickable="true" />
    <node text="SuperRoach" bounds="[0,250][500,350]" class="android.widget.TextView" clickable="true" />
    <node text="SuperRoach" bounds="[0,400][500,500]" class="android.widget.TextView" clickable="true" />
</hierarchy>`

	tests := []struct {
		name      string
		index     string
		expectedY int // Y coordinate of expected match
	}{
		{"index 0 returns first", "0", 100},
		{"index 1 returns second", "1", 250},
		{"index 2 returns third", "2", 400},
		{"index -1 returns last", "-1", 400},
		{"index -2 returns second to last", "-2", 250},
		{"index out of range names no element (#188)", "99", -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
				"GET /source": func(w http.ResponseWriter, r *http.Request) {
					writeJSON(w, map[string]interface{}{"value": pageSource})
				},
			})
			defer server.Close()

			client := newMockHTTPClient(server.URL)
			driver := New(client.Client, nil, nil)

			sel := flow.Selector{
				Text:  "SuperRoach",
				Index: tt.index,
			}
			_, info, err := driver.findElementByPageSourceOnce(sel)
			if tt.expectedY < 0 {
				if err == nil {
					t.Errorf("index %s past the matches found an element at Y=%d, want none", tt.index, info.Bounds.Y)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected success, got error: %v", err)
			}
			if info.Bounds.Y != tt.expectedY {
				t.Errorf("expected Y=%d for %s, got Y=%d", tt.expectedY, tt.index, info.Bounds.Y)
			}
		})
	}
}

// TestSimpleSelectorWithIDAndIndex tests that index works with ID selectors.
func TestSimpleSelectorWithIDAndIndex(t *testing.T) {
	pageSource := `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy>
    <node text="Item 1" resource-id="com.app/item" bounds="[0,100][500,200]" class="android.widget.TextView" clickable="true" />
    <node text="Item 2" resource-id="com.app/item" bounds="[0,250][500,350]" class="android.widget.TextView" clickable="true" />
</hierarchy>`

	server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"GET /source": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{"value": pageSource})
		},
	})
	defer server.Close()

	client := newMockHTTPClient(server.URL)
	driver := New(client.Client, nil, nil)

	sel := flow.Selector{
		ID:    "item",
		Index: "1",
	}
	_, info, err := driver.findElementByPageSourceOnce(sel)
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if info.Bounds.Y != 250 {
		t.Errorf("expected Y=250 for index 1, got Y=%d", info.Bounds.Y)
	}
}

// Note: App lifecycle tests are in commands_test.go

// TestSetTypingFrequencyMapsToDelay verifies keys/sec maps to a per-key pause
// in ms, and that a non-positive frequency clears the delay.
func TestSetTypingFrequencyMapsToDelay(t *testing.T) {
	cases := []struct {
		freq   int
		wantMs int
	}{
		{0, 0},
		{-5, 0},
		{30, 33},  // 1000/30
		{10, 100}, // 1000/10
	}
	for _, tc := range cases {
		d := New(&MockUIA2Client{}, nil, nil)
		if err := d.SetTypingFrequency(tc.freq); err != nil {
			t.Fatalf("SetTypingFrequency(%d): %v", tc.freq, err)
		}
		if d.typingDelayMs != tc.wantMs {
			t.Errorf("freq %d: typingDelayMs = %d, want %d", tc.freq, d.typingDelayMs, tc.wantMs)
		}
	}
}

// TestKeyPressAppliesTypingDelay verifies keyPress-mode inputText forwards the
// configured per-key delay to the client, and that without SetTypingFrequency
// no delay is applied.
func TestKeyPressAppliesTypingDelay(t *testing.T) {
	client := &MockUIA2Client{}
	d := New(client, nil, nil)
	_ = d.SetTypingFrequency(20) // 50ms/key

	step := &flow.InputTextStep{Text: "hi", KeyPress: true}
	if r := d.inputText(step); !r.Success {
		t.Fatalf("inputText failed: %v", r.Error)
	}
	if client.lastKeyDelayMs != 50 {
		t.Errorf("lastKeyDelayMs = %d, want 50", client.lastKeyDelayMs)
	}

	client2 := &MockUIA2Client{}
	d2 := New(client2, nil, nil) // no SetTypingFrequency
	if r := d2.inputText(&flow.InputTextStep{Text: "hi", KeyPress: true}); !r.Success {
		t.Fatalf("inputText failed: %v", r.Error)
	}
	if client2.lastKeyDelayMs != 0 {
		t.Errorf("default lastKeyDelayMs = %d, want 0", client2.lastKeyDelayMs)
	}
}

// An id written as a regex alternation keeps both alternatives grouped.
// Ungrouped, "omnibarTextInput|inputField" split into alternatives that
// neither match a full resource id like
// "com.duckduckgo.mobile.android:id/inputField". The group now follows the
// optional package prefix rather than sitting inside `.*` wildcards, as ids
// match whole (#188).
func TestIDAlternationStaysGrouped(t *testing.T) {
	strategies, err := buildSelectors(flow.Selector{ID: "omnibarTextInput|inputField"}, 0)
	if err != nil {
		t.Fatalf("buildSelectors: %v", err)
	}
	want := `resourceIdMatches("(?ims)(?:.*/)?(?:omnibarTextInput|inputField)")`
	found := false
	for _, s := range strategies {
		if strings.Contains(s.Value, want) {
			found = true
		}
	}
	if !found {
		t.Errorf("no strategy contains %s", want)
	}
}
