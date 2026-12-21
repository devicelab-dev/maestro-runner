package wda

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// swipeSent is one swipe as WDA receives it: from, to, and the rest before the
// finger lifts.
type swipeSent struct{ fromX, fromY, toX, toY, restMs float64 }

// swipesSentBy runs a step on a 400x800 screen with a 200x50 row "Row" at
// (100, 400) and returns the swipes it made.
func swipesSentBy(t *testing.T, run func(d *Driver) *core.CommandResult) []swipeSent {
	t.Helper()
	var sent []swipeSent
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/window/size"):
			jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"width": 400.0, "height": 800.0}})
		case strings.HasSuffix(r.URL.Path, "/source"):
			jsonResponse(w, map[string]interface{}{"value": `<AppiumAUT><XCUIElementTypeApplication type="XCUIElementTypeApplication" name="App" enabled="true" visible="true" x="0" y="0" width="400" height="800"><XCUIElementTypeCell type="XCUIElementTypeCell" name="row" label="Row" enabled="true" visible="true" x="100" y="400" width="200" height="50"/></XCUIElementTypeApplication></AppiumAUT>`})
		case strings.HasSuffix(r.URL.Path, "/element"), strings.HasSuffix(r.URL.Path, "/elements"):
			jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"error": "no such element"}})
		case strings.HasSuffix(r.URL.Path, "/actions"):
			body, _ := io.ReadAll(r.Body)
			var p struct {
				Actions []struct {
					Actions []struct {
						Type           string
						Duration, X, Y float64
					}
				}
			}
			if err := json.Unmarshal(body, &p); err != nil || len(p.Actions) != 1 || len(p.Actions[0].Actions) != 5 {
				t.Errorf("not a swipe: %s", body)
				break
			}
			a := p.Actions[0].Actions // move, down, move, pause, up
			sent = append(sent, swipeSent{a[0].X, a[0].Y, a[2].X, a[2].Y, a[3].Duration})
			jsonResponse(w, map[string]interface{}{"status": 0})
		default:
			jsonResponse(w, map[string]interface{}{"status": 0})
		}
	}))
	defer server.Close()
	d := createTestDriver(server)
	d.info = &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	if res := run(d); res != nil && !res.Success {
		t.Fatalf("step failed: %s", res.Message)
	}
	return sent
}

// Without a duration, a swipe and a scroll rest as long as Maestro's do on iOS.
func TestSwipeDefaultsAreMaestros(t *testing.T) {
	row := func() *flow.Selector { return &flow.Selector{Text: "Row"} }
	for _, tc := range []struct {
		name string
		run  func(d *Driver) *core.CommandResult
		want swipeSent
	}{
		{"swipe", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "up"})
		}, swipeSent{200, 720, 200, 80, 400}},
		{"swipe with a duration", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "up", Duration: 80})
		}, swipeSent{200, 720, 200, 80, 80}},
		{"scroll", func(d *Driver) *core.CommandResult {
			return d.scroll(&flow.ScrollStep{Direction: "down"})
		}, swipeSent{200, 400, 200, 80, 333}},
		{"up from an element", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "up", Selector: row()})
		}, swipeSent{200, 425, 200, 80, 400}},
		{"down from an element", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "down", Selector: row(), Duration: 900})
		}, swipeSent{200, 425, 200, 720, 900}},
		{"left from an element", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "left", Selector: row()})
		}, swipeSent{200, 425, 40, 425, 400}},
		{"right from an element", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "right", Selector: row()})
		}, swipeSent{200, 425, 360, 425, 400}},
		// The runner's own `distance:` stays a fraction of the element here.
		{"from an element, with a distance", func(d *Driver) *core.CommandResult {
			return d.swipe(&flow.SwipeStep{Direction: "left", Selector: row(), Distance: 0.5})
		}, swipeSent{250, 425, 150, 425, 400}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := swipesSentBy(t, tc.run); !reflect.DeepEqual(got, []swipeSent{tc.want}) {
				t.Errorf("sent %v, want %v", got, tc.want)
			}
		})
	}
}

// scrollUntilVisible without a speed scrolls at Maestro's default speed 40,
// and at its own when the step sets one.
func TestScrollUntilVisibleDefaultSpeedIsMaestros(t *testing.T) {
	for speed, wantRest := range map[int]float64{0: 601, 80: 201} {
		got := swipesSentBy(t, func(d *Driver) *core.CommandResult {
			d.scrollUntilVisible(&flow.ScrollUntilVisibleStep{
				Element: flow.Selector{Text: "Not there"}, Direction: "down", Speed: speed, MaxScrolls: 1,
			})
			return nil // not found: only the scroll matters here
		})
		if want := []swipeSent{{200, 400, 200, 80, wantRest}}; !reflect.DeepEqual(got, want) {
			t.Errorf("speed %d: sent %v, want %v", speed, got, want)
		}
	}
}
