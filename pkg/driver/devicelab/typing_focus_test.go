package devicelab

import (
	"strings"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// focusIsOn accepts the tapped field itself, a field inside a tapped wrapper,
// and a field that holds the tapped element's centre; a field elsewhere on the
// screen (the one that kept focus when the tap did nothing) is refused (#189).
func TestFocusIsOn(t *testing.T) {
	field := core.Bounds{X: 40, Y: 900, Width: 1000, Height: 120}
	for _, tc := range []struct {
		name    string
		focused *core.ElementInfo
		tapped  core.Bounds
		want    bool
	}{
		{"the tapped field", &core.ElementInfo{Bounds: field}, field, true},
		{"input inside a tapped wrapper", &core.ElementInfo{Bounds: core.Bounds{X: 60, Y: 920, Width: 900, Height: 80}}, core.Bounds{X: 0, Y: 880, Width: 1080, Height: 160}, true},
		{"tapped label inside the field", &core.ElementInfo{Bounds: field}, core.Bounds{X: 60, Y: 930, Width: 200, Height: 50}, true},
		{"previous field kept focus", &core.ElementInfo{Bounds: core.Bounds{X: 40, Y: 300, Width: 1000, Height: 120}}, field, false},
		{"unknown focused bounds", &core.ElementInfo{}, field, true},
		{"nothing focused", nil, field, false},
	} {
		if got := focusIsOn(tc.focused, tc.tapped); got != tc.want {
			t.Errorf("%s: focusIsOn = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Only a text field is tapped a second time: a tap on a label or a button
// that moves focus elsewhere is not repeated.
func TestIsTextField(t *testing.T) {
	for class, want := range map[string]bool{
		"android.widget.EditText":                          true,
		"com.facebook.react.views.textinput.ReactEditText": true,
		"android.widget.AutoCompleteTextView":              true,
		"android.widget.TextView":                          false,
		"android.widget.Button":                            false,
		"":                                                 false,
	} {
		if got := isTextField(class); got != want {
			t.Errorf("isTextField(%q) = %v, want %v", class, got, want)
		}
	}
}

// focusClient is a screen with one focused field at focusAt, and the tree in
// source.
type focusClient struct {
	*richClient
	focusAt   uiautomator2.ElementRect
	hash      uint64
	hashReads int
}

func (c *focusClient) ActiveElement() (*uiautomator2.Element, error) {
	return uiautomator2.NewCachedElement("focused", "", c.focusAt), nil
}

func (c *focusClient) TreeHash() (uint64, error) {
	c.hashReads++
	return c.hash, nil
}

func newFocusDriver(source string, focusAt uiautomator2.ElementRect) (*Driver, *focusClient) {
	c := &focusClient{
		richClient: &richClient{trackingClient: newTrackingClient(), source: source},
		focusAt:    focusAt,
		hash:       7,
	}
	return New(c, &core.PlatformInfo{}, &mockShell{}), c
}

// A form the keyboard has pushed up by 600: email and password, where they
// are now.
const movedForm = `<hierarchy>
<android.widget.FrameLayout resource-id="" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" displayed="true" enabled="true">
  <android.widget.EditText resource-id="email-input" class="android.widget.EditText" text="" bounds="[40,300][1040,420]" displayed="true" enabled="true" />
  <android.widget.EditText resource-id="password-input" class="android.widget.EditText" text="" bounds="[40,460][1040,580]" displayed="true" enabled="true" />
</android.widget.FrameLayout>
</hierarchy>`

// The keyboard pushed the form up after the tap: the tapped field has focus
// where it is now, and typing starts without the 1.5 s wait.
func TestTypingTargetIsTheTappedFieldAfterItMoved(t *testing.T) {
	d, _ := newFocusDriver(movedForm, uiautomator2.ElementRect{X: 40, Y: 300, Width: 1000, Height: 120})
	d.lastTapped = &core.ElementInfo{Bounds: core.Bounds{X: 40, Y: 900, Width: 1000, Height: 120}}
	d.lastTappedSel = &flow.Selector{ID: "email-input"}

	start := time.Now()
	got := d.waitForTypingTarget()
	if got == nil || got.Info().Bounds.Y != 300 {
		t.Fatalf("typing target = %+v, want the field at y=300", got)
	}
	if took := time.Since(start); took >= focusOnTappedWait {
		t.Errorf("took %v, want less than focusOnTappedWait (%v)", took, focusOnTappedWait)
	}
}

// #189 on a screen that moved: the tap on the password field did nothing and
// the email field kept its focus. The tapped element is found at its new
// place, the focus is not on it, and the wait runs its course.
func TestAFieldThatKeptFocusIsNotTheMovedTappedField(t *testing.T) {
	d, _ := newFocusDriver(movedForm, uiautomator2.ElementRect{X: 40, Y: 300, Width: 1000, Height: 120})
	d.lastTappedSel = &flow.Selector{ID: "password-input"}
	tapped := core.Bounds{X: 40, Y: 1060, Width: 1000, Height: 120}

	start := time.Now()
	if got := d.waitForFocusOn(tapped, 300*time.Millisecond); got != nil {
		t.Fatalf("got %+v: the field that kept focus was taken for the tapped one", got.Info())
	}
	if took := time.Since(start); took < 300*time.Millisecond {
		t.Errorf("gave up after %v, want the whole wait", took)
	}
}

// Where the tapped element is now is read by the tap's selector; without one,
// or when it is where it was tapped, there is nothing new to go by.
func TestTappedBoundsNow(t *testing.T) {
	d, _ := newFocusDriver(movedForm, uiautomator2.ElementRect{})
	old := core.Bounds{X: 40, Y: 900, Width: 1000, Height: 120}
	now := core.Bounds{X: 40, Y: 300, Width: 1000, Height: 120}

	if _, moved := d.tappedBoundsNow(old); moved {
		t.Error("no selector: nothing to look the element up by")
	}
	d.lastTappedSel = &flow.Selector{ID: "email-input"}
	if got, moved := d.tappedBoundsNow(old); !moved || got != now {
		t.Errorf("tappedBoundsNow = %+v, %v; want %+v", got, moved, now)
	}
	if _, moved := d.tappedBoundsNow(now); moved {
		t.Error("the element is where it was tapped")
	}
	d.lastTappedSel = &flow.Selector{ID: "no-such-field"}
	if _, moved := d.tappedBoundsNow(old); moved {
		t.Error("the element is gone")
	}
	d.lastTappedSel = &flow.Selector{ID: "email-input", Below: &flow.Selector{Text: "Email"}}
	if _, moved := d.tappedBoundsNow(old); moved {
		t.Error("a relative selector is not looked up again")
	}
}

// A tap on a field changes nothing in the tree but the focus: the tap stops
// waiting for a change once the tapped field has focus. A focused field that
// only holds the tapped element (a clear icon inside it) still waits.
func TestTapOnAFieldStopsWaitingOnceItHasFocus(t *testing.T) {
	field := uiautomator2.ElementRect{X: 40, Y: 300, Width: 1000, Height: 120}
	d, c := newFocusDriver(movedForm, field)

	d.lastTapped = &core.ElementInfo{Bounds: core.Bounds{X: 40, Y: 300, Width: 1000, Height: 120}}
	start := time.Now()
	d.waitForTapChange(7)
	if took := time.Since(start); took >= tapChangeWait {
		t.Errorf("took %v with the tapped field focused, want less than tapChangeWait (%v)", took, tapChangeWait)
	}
	if c.hashReads != 1 {
		t.Errorf("tree reads = %d, want 1", c.hashReads)
	}

	d.lastTapped = &core.ElementInfo{Bounds: core.Bounds{X: 960, Y: 330, Width: 60, Height: 60}}
	start = time.Now()
	d.waitForTapChange(7)
	if took := time.Since(start); took < tapChangeWait {
		t.Errorf("a tap inside the focused field returned after %v, want tapChangeWait (%v)", took, tapChangeWait)
	}

	d.lastTapped = nil
	if d.tappedFieldHasFocus() {
		t.Error("no tapped element")
	}
}

func TestPhaseTimer(t *testing.T) {
	p := newPhaseTimer()
	p.mark("clear data")
	p.mark("launch")
	if got := p.String(); !strings.Contains(got, "clear data ") || !strings.Contains(got, ", launch ") {
		t.Errorf("String() = %q", got)
	}
}
