package devicelab_ios

import (
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// The first gesture after setOrientation, with no lookup in between, must start inside the turned screen.
func TestScrollAfterSetOrientationUsesTurnedScreen(t *testing.T) {
	d, agent, _ := newTestDriver(t, func(cmd string, _ Args) (*Response, error) {
		if cmd == "snapshot" || cmd == "find" {
			return ok(&Payload{ScreenW: 800, ScreenH: 400}), nil
		}
		return ok(&Payload{}), nil
	})

	if res := d.Execute(&flow.SetOrientationStep{Orientation: "LANDSCAPE"}); !res.Success {
		t.Fatalf("setOrientation: %s", res.Message)
	}
	if res := d.scroll("down", 0); !res.Success {
		t.Fatalf("scroll: %s", res.Message)
	}

	acts := agent.sent("act")
	if len(acts) == 0 {
		t.Fatal("no gesture sent")
	}
	g := acts[len(acts)-1]
	if *g.X != 400 || *g.Y != 200 || *g.Y2 != 40 {
		t.Fatalf("gesture (%v,%v)->(_,%v), want (400,200)->(_,40)", *g.X, *g.Y, *g.Y2)
	}
}

// A lookup's screen size replaces the one read at session start.
func TestSwipeSizeFollowsLookup(t *testing.T) {
	d, _, _ := newTestDriver(t, func(string, Args) (*Response, error) {
		return ok(&Payload{ScreenW: 800, ScreenH: 400}), nil
	})

	if _, err := d.lookup(flow.Selector{ID: "list"}, false); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if w, h := d.screenSize(nil); w != 800 || h != 400 {
		t.Fatalf("screenSize = %dx%d, want 800x400", w, h)
	}
}
