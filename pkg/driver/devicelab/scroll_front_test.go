package devicelab

import (
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

func scrollForMissing(shell *frontShell) (*core.CommandResult, *frontShell) {
	captures := 0
	client := &mockDeviceLabClient{
		sourceFunc: func() (string, error) { return movingList(&captures), nil },
	}
	d := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, shell)
	return d.scrollUntilVisible(&flow.ScrollUntilVisibleStep{
		Element:    flow.Selector{Text: "NonExistent"},
		Direction:  "down",
		MaxScrolls: 6,
		BaseStep:   flow.BaseStep{TimeoutMs: 30000},
	}), shell
}

// The app gone and the home screen in front ends the step: the scrolls
// would go to the launcher.
func TestScrollUntilVisibleStopsWhenTheAppGivesWayToTheHomeScreen(t *testing.T) {
	// The second case is a step that starts while the app is still coming up
	// and no window has focus yet.
	for _, c := range []struct {
		front  []string
		swipes int
	}{
		{[]string{"com.app", "com.app", "com.home"}, 2},
		{[]string{"", "com.app", "com.app", "com.home"}, 3},
	} {
		result, shell := scrollForMissing(&frontShell{front: c.front})
		if result.Success {
			t.Fatalf("%v: want a failure", c.front)
		}
		if shell.swipes != c.swipes {
			t.Errorf("%v: sent %d swipes, want %d: none after the home screen came up", c.front, shell.swipes, c.swipes)
		}
		if !strings.Contains(result.Message, "com.app left the screen after") || !strings.Contains(result.Message, "com.home") {
			t.Errorf("message %q does not name both apps", result.Message)
		}
	}
}

// Everything else keeps scrolling: the same app, a focus that cannot be read,
// the app arriving late after a launch, another app opened by the step
// before, and a flow that went to the home screen on purpose.
func TestScrollUntilVisibleKeepsScrolling(t *testing.T) {
	for name, front := range map[string][]string{
		"same app":                 {"com.app"},
		"focus unreadable":         {"com.app", "com.app", ""},
		"app arrives after launch": {"com.home", "com.app"},
		"another app opens":        {"com.app", "com.app", "com.browser"},
		"home on purpose":          {"com.app", "com.home"},
		"home, late, then stays":   {"com.app", "com.home", "com.home", "com.home"},
	} {
		if _, s := scrollForMissing(&frontShell{front: front}); s.swipes != 6 {
			t.Errorf("%s: sent %d swipes, want all 6", name, s.swipes)
		}
	}
}
