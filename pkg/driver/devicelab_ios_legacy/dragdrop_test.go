package devicelab_ios_legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// gestureServer serves a fake runner that records every drag command's wire
// payload and answers all other commands with the nodes from nodesFn, which
// receives the number of drags performed so far — letting a test move an
// element "after" each scroll.
type gestureServer struct {
	mu    sync.Mutex
	drags []map[string]any
}

func (g *gestureServer) dragCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.drags)
}

func (g *gestureServer) lastDrag(t *testing.T) map[string]any {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.drags) == 0 {
		t.Fatal("no drag command reached the runner")
	}
	return g.drags[len(g.drags)-1]
}

func newGestureDriver(t *testing.T, info *core.PlatformInfo, nodesFn func(dragsSoFar int) []SnapshotNode) (*Driver, *gestureServer) {
	t.Helper()
	g := &gestureServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cmd map[string]any
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			t.Errorf("decode command: %v", err)
		}

		g.mu.Lock()
		if cmd["command"] == "drag" {
			g.drags = append(g.drags, cmd)
			g.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   true,
				"data": map[string]any{"message": "dragged"},
			})
			return
		}
		drags := len(g.drags)
		g.mu.Unlock()

		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"nodes": nodesFn(drags)},
		})
	}))
	t.Cleanup(srv.Close)

	client := &Client{baseURL: srv.URL, httpClient: srv.Client()}
	return NewDriver(client, info, "test-udid", nil), g
}

func TestDragAndDrop_SelectorToPoint(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	d, g := newGestureDriver(t, info, func(int) []SnapshotNode {
		return []SnapshotNode{{
			Type:       "Cell",
			Identifier: "item-3",
			Rect:       SnapshotRect{X: 40, Y: 100, Width: 80, Height: 40},
		}}
	})

	res := d.handleDragAndDrop(&flow.DragAndDropStep{
		From:         flow.Selector{ID: "item-3"},
		To:           flow.Selector{Point: "50%, 25%"},
		HoldDuration: 800,
		Duration:     1200,
	})
	if !res.Success {
		t.Fatalf("dragAndDrop failed: %s", res.Message)
	}

	drag := g.lastDrag(t)
	want := map[string]float64{
		"x": 80, "y": 120, // center of the matched element
		"x2": 200, "y2": 200, // 50% × 400, 25% × 800
		"durationMs":     800,
		"moveDurationMs": 1200,
	}
	for k, v := range want {
		if got, _ := drag[k].(float64); got != v {
			t.Errorf("%s = %v, want %v", k, drag[k], v)
		}
	}
}

func TestDragAndDrop_PointOnlyEndpoints(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	d, g := newGestureDriver(t, info, func(int) []SnapshotNode { return nil })

	res := d.handleDragAndDrop(&flow.DragAndDropStep{
		From:         flow.Selector{Point: "10%, 50%"},
		To:           flow.Selector{Point: "300, 100"},
		HoldDuration: 1000,
		Duration:     1000,
	})
	if !res.Success {
		t.Fatalf("dragAndDrop failed: %s", res.Message)
	}

	drag := g.lastDrag(t)
	for k, v := range map[string]float64{"x": 40, "y": 400, "x2": 300, "y2": 100} {
		if got, _ := drag[k].(float64); got != v {
			t.Errorf("%s = %v, want %v", k, drag[k], v)
		}
	}
}

func TestDragAndDrop_MissingSourceFails(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	d, g := newGestureDriver(t, info, func(int) []SnapshotNode { return nil })

	res := d.handleDragAndDrop(&flow.DragAndDropStep{
		BaseStep: flow.BaseStep{TimeoutMs: 200},
		From:     flow.Selector{ID: "nope"},
		To:       flow.Selector{Point: "50%, 50%"},
	})
	if res.Success {
		t.Fatal("expected failure when the source element is missing")
	}
	if g.dragCount() != 0 {
		t.Error("no drag should be attempted when resolution fails")
	}
}

func TestScrollUntilVisible_KeepsScrollingPastPartialVisibility(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	// Before any scroll the target is half below the fold; after one scroll
	// it is fully on screen.
	d, _ := newGestureDriver(t, info, func(drags int) []SnapshotNode {
		y := 780.0 // 50% visible on an 800pt screen
		if drags >= 1 {
			y = 600
		}
		return []SnapshotNode{{
			Type:       "Cell",
			Identifier: "target",
			Rect:       SnapshotRect{X: 0, Y: y, Width: 100, Height: 40},
		}}
	})

	res := d.executeStep(&flow.ScrollUntilVisibleStep{
		BaseStep: flow.BaseStep{StepType: flow.StepScrollUntilVisible},
		Element:  flow.Selector{ID: "target"},
	})
	if !res.Success {
		t.Fatalf("scrollUntilVisible failed: %s", res.Message)
	}
	if res.Element == nil || res.Element.Bounds.Y != 600 {
		t.Errorf("expected the fully-visible position, got %+v", res.Element)
	}
}

func TestScrollUntilVisible_HonorsVisibilityPercentage(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	d, g := newGestureDriver(t, info, func(int) []SnapshotNode {
		return []SnapshotNode{{
			Type:       "Cell",
			Identifier: "target",
			Rect:       SnapshotRect{X: 0, Y: 780, Width: 100, Height: 40}, // 50% visible
		}}
	})

	res := d.executeStep(&flow.ScrollUntilVisibleStep{
		BaseStep:             flow.BaseStep{StepType: flow.StepScrollUntilVisible},
		Element:              flow.Selector{ID: "target"},
		VisibilityPercentage: 50,
	})
	if !res.Success {
		t.Fatalf("50%% visible must satisfy visibilityPercentage: 50, got: %s", res.Message)
	}
	if g.dragCount() != 0 {
		t.Errorf("no scroll should be needed, performed %d", g.dragCount())
	}
}

func TestScrollUntilVisible_UnknownScreenKeepsOldBehavior(t *testing.T) {
	// No PlatformInfo → screen size unknown → the visibility gate must not
	// turn every match into an endless scroll.
	d, g := newGestureDriver(t, nil, func(int) []SnapshotNode {
		return []SnapshotNode{{
			Type:       "Cell",
			Identifier: "target",
			Rect:       SnapshotRect{X: 0, Y: 780, Width: 100, Height: 40},
		}}
	})

	res := d.executeStep(&flow.ScrollUntilVisibleStep{
		BaseStep: flow.BaseStep{StepType: flow.StepScrollUntilVisible},
		Element:  flow.Selector{ID: "target"},
	})
	if !res.Success {
		t.Fatalf("expected old accept-on-find behavior, got: %s", res.Message)
	}
	if g.dragCount() != 0 {
		t.Errorf("no scroll should happen, performed %d", g.dragCount())
	}
}

// A page can hold two copies of the target: a hidden one parked off the
// right edge, first in tree order, and the real one further down. Only the
// real one ever comes on screen; checking just the first match scrolled past
// it (DDG's home-page footer link).
func TestScrollUntilVisible_PicksTheMatchOnScreen(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 393, ScreenHeight: 852}
	d, g := newGestureDriver(t, info, func(drags int) []SnapshotNode {
		footerY := 1200.0 // below the fold until two scrolls
		if drags >= 2 {
			footerY = 78
		}
		return []SnapshotNode{
			{Type: "Link", Label: "Terms of Service", Rect: SnapshotRect{X: 414, Y: 866, Width: 102, Height: 20}},
			{Type: "Link", Label: "Terms of Service", Rect: SnapshotRect{X: 216, Y: footerY, Width: 115, Height: 21}},
		}
	})

	res := d.executeStep(&flow.ScrollUntilVisibleStep{
		BaseStep: flow.BaseStep{StepType: flow.StepScrollUntilVisible},
		Element:  flow.Selector{Text: "Terms of Service"},
	})
	if !res.Success {
		t.Fatalf("scrollUntilVisible failed: %s", res.Message)
	}
	if res.Element == nil || res.Element.Bounds.X != 216 {
		t.Errorf("picked %+v, want the on-screen footer link at x=216", res.Element)
	}
	if g.dragCount() != 2 {
		t.Errorf("scrolls = %d, want 2", g.dragCount())
	}
}

// A scroll is Maestro's swipe: no press before the move (a resting finger
// taps the row under it), centre to 10% from the edge, a 0.1s move, then a
// rest — Maestro's 333ms for `scroll`, or the speed's duration, where a fast
// speed rests only a moment and so lets the content fling.
func TestScroll_MaestroSwipeShape(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	for _, tc := range []struct {
		name     string
		speed    int
		wantRest float64
	}{
		{"default", 0, maestroScrollDurationMs},
		{"fast flings", 100, float64(core.ScrollSpeedToDurationMs(100))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, g := newGestureDriver(t, info, func(int) []SnapshotNode { return nil })
			if res := d.handleScroll(&flow.ScrollStep{Direction: "down", Speed: tc.speed}); !res.Success {
				t.Fatalf("scroll failed: %s", res.Message)
			}
			drag := g.lastDrag(t)
			want := map[string]float64{
				"x": 200, "y": 400, "x2": 200, "y2": 80,
				"durationMs": 0, "moveDurationMs": swipeMoveMs, "restMs": tc.wantRest,
			}
			for k, v := range want {
				if got, _ := drag[k].(float64); got != v {
					t.Errorf("%s = %v, want %v", k, drag[k], v)
				}
			}
		})
	}
}

func TestScroll_InvalidDirection(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	d, g := newGestureDriver(t, info, func(int) []SnapshotNode { return nil })
	if res := d.handleScroll(&flow.ScrollStep{Direction: "sideways"}); res.Success {
		t.Fatal("scroll with an invalid direction succeeded")
	}
	if g.dragCount() != 0 {
		t.Errorf("drags = %d, want none", g.dragCount())
	}
	noScreen, _ := newGestureDriver(t, nil, func(int) []SnapshotNode { return nil })
	if res := noScreen.handleScroll(&flow.ScrollStep{Direction: "down"}); res.Success {
		t.Fatal("scroll with no screen size succeeded")
	}
}

// A swipe no longer holds its duration before moving — that made every swipe
// a long press on whatever sat under the finger. The duration is the rest at
// the end, Maestro's 400ms by default.
func TestSwipe_DurationIsTheRestNotAHold(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	for _, tc := range []struct {
		name     string
		duration int
		wantRest float64
	}{
		{"default", 0, maestroSwipeDurationMs},
		{"explicit", 1200, 1200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, g := newGestureDriver(t, info, func(int) []SnapshotNode { return nil })
			if res := d.handleSwipe(&flow.SwipeStep{Direction: "left", Duration: tc.duration}); !res.Success {
				t.Fatalf("swipe failed: %s", res.Message)
			}
			drag := g.lastDrag(t)
			for k, v := range map[string]float64{"durationMs": 0, "moveDurationMs": swipeMoveMs, "restMs": tc.wantRest} {
				if got, _ := drag[k].(float64); got != v {
					t.Errorf("%s = %v, want %v", k, drag[k], v)
				}
			}
		})
	}
}

// A swipe's start and end are percentages with a % sign, and points on the
// screen without one, as in Maestro.
func TestSwipe_StartEnd(t *testing.T) {
	info := &core.PlatformInfo{ScreenWidth: 400, ScreenHeight: 800}
	for _, tc := range []struct{ name, start, end string }{
		{"percentages", "50%, 75%", "50%, 25%"},
		{"points", "200, 600", "200, 200"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, g := newGestureDriver(t, info, func(int) []SnapshotNode { return nil })
			if res := d.handleSwipe(&flow.SwipeStep{Start: tc.start, End: tc.end}); !res.Success {
				t.Fatalf("swipe failed: %s", res.Message)
			}
			drag := g.lastDrag(t)
			for k, v := range map[string]float64{"x": 200, "y": 600, "x2": 200, "y2": 200} {
				if got, _ := drag[k].(float64); got != v {
					t.Errorf("%s = %v, want %v", k, drag[k], v)
				}
			}
		})
	}
}
