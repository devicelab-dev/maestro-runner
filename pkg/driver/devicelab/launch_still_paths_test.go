package devicelab

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// The first tap after a launch waits on every way a tap finds its place,
// not only the agent's find-and-click: a tapOn with an index or a relative
// selector, doubleTapOn and longPressOn go through findElementForTap, and a
// bare point has no target at all.

// launchScreen is the slide-in from the Note20: a static "Go" at the top, and
// the "Header" and a second "Go" below it that come up from 403px lower
// before they rest with that "Go" at y.
func launchScreen(y int) string {
	return fmt.Sprintf(`<hierarchy rotation="0">
<node index="0" text="" resource-id="" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" displayed="true" enabled="true">
<node index="0" text="Go" resource-id="" class="android.widget.Button" clickable="true" bounds="[0,100][1080,200]" displayed="true" enabled="true"/>
<node index="1" text="Header" resource-id="" class="android.widget.TextView" bounds="[0,%d][1080,%d]" displayed="true" enabled="true"/>
<node index="2" text="Go" resource-id="" class="android.widget.Button" clickable="true" bounds="[0,%d][1080,%d]" displayed="true" enabled="true"/>
</node>
</hierarchy>`, y-60, y-10, y, y+100)
}

const (
	launchRestY  = 700
	launchMovedY = launchRestY + 403
)

// launchRestCentre is where a tap on the second "Go" belongs.
var launchRestCentre = [2]int{540, launchRestY + 50}

// movingScreenClient serves one screen per read (the last repeats) and
// records where each kind of tap lands and what settles were asked for.
type movingScreenClient struct {
	*trackingClient
	screens []string
	reads   int
	clicks  [][2]int
	doubles [][2]int
	longs   [][2]int
	settles [][2]int
}

func (c *movingScreenClient) Snapshot(int) (string, error) {
	i := c.reads
	if i >= len(c.screens) {
		i = len(c.screens) - 1
	}
	c.reads++
	return c.screens[i], nil
}

func (c *movingScreenClient) Source() (string, error) { return c.Snapshot(0) }

func (c *movingScreenClient) Click(x, y int) error {
	c.clicks = append(c.clicks, [2]int{x, y})
	return nil
}

func (c *movingScreenClient) DoubleClick(x, y int) error {
	c.doubles = append(c.doubles, [2]int{x, y})
	return nil
}

func (c *movingScreenClient) LongClick(x, y, _ int) error {
	c.longs = append(c.longs, [2]int{x, y})
	return nil
}

func (c *movingScreenClient) WaitForSettle(timeoutMs, quietMs int) (bool, error) {
	c.settles = append(c.settles, [2]int{timeoutMs, quietMs})
	return true, nil
}

// frontShell answers the resumed-activity query with answers in order (the
// last repeats) and counts how often it was asked.
type frontShell struct {
	answers []string
	asked   int
}

func (s *frontShell) Shell(cmd string) (string, error) {
	if !strings.Contains(cmd, "ResumedActivity") {
		return "", nil
	}
	i := s.asked
	if i >= len(s.answers) {
		i = len(s.answers) - 1
	}
	s.asked++
	return s.answers[i], nil
}

const (
	launcherInFront = "  topResumedActivity=ActivityRecord{1a2b u0 com.sec.android.app.launcher/.activities.LauncherActivity t1}"
	appInFront      = "  topResumedActivity=ActivityRecord{3c4d u0 com.test.app/.MainActivity t42}"
)

func newMovingDriver(t *testing.T, shell ShellExecutor, screens ...string) (*Driver, *movingScreenClient) {
	t.Helper()
	oldWindow, oldCap := launchStillWindow, launchStillCap
	launchStillWindow, launchStillCap = 150*time.Millisecond, 2*time.Second
	t.Cleanup(func() { launchStillWindow, launchStillCap = oldWindow, oldCap })

	c := &movingScreenClient{trackingClient: newTrackingClient(), screens: screens}
	if shell == nil {
		shell = &mockShell{}
	}
	return New(c, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, shell), c
}

// slideIn is three reads of the slide-in place, then the resting one.
func slideIn() []string {
	moved := launchScreen(launchMovedY)
	return []string{moved, moved, moved, launchScreen(launchRestY)}
}

var (
	goByIndex    = flow.Selector{Text: "Go", Index: "1"}
	goBelowTitle = flow.Selector{Text: "Go", Below: &flow.Selector{Text: "Header"}}
)

func TestFirstTapAfterLaunch_FoundTargetWaitsToStayPut(t *testing.T) {
	cases := map[string]struct {
		tap  func(*Driver) *core.CommandResult
		taps func(*movingScreenClient) [][2]int
	}{
		"tapOn index": {
			tap:  func(d *Driver) *core.CommandResult { return d.tapOn(&flow.TapOnStep{Selector: goByIndex}) },
			taps: func(c *movingScreenClient) [][2]int { return c.clicks },
		},
		"tapOn relative": {
			tap:  func(d *Driver) *core.CommandResult { return d.tapOn(&flow.TapOnStep{Selector: goBelowTitle}) },
			taps: func(c *movingScreenClient) [][2]int { return c.clicks },
		},
		"doubleTapOn index": {
			tap:  func(d *Driver) *core.CommandResult { return d.doubleTapOn(&flow.DoubleTapOnStep{Selector: goByIndex}) },
			taps: func(c *movingScreenClient) [][2]int { return c.doubles },
		},
		"longPressOn relative": {
			tap: func(d *Driver) *core.CommandResult {
				return d.longPressOn(&flow.LongPressOnStep{Selector: goBelowTitle})
			},
			taps: func(c *movingScreenClient) [][2]int { return c.longs },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d, c := newMovingDriver(t, nil, slideIn()...)
			launch(t, d, &flow.LaunchAppStep{})

			start := time.Now()
			if res := tc.tap(d); !res.Success {
				t.Fatalf("tap: %s", res.Message)
			}
			if got := tc.taps(c); len(got) != 1 || got[0] != launchRestCentre {
				t.Errorf("tapped %v, want once where the target came to rest %v", got, launchRestCentre)
			}
			if elapsed := time.Since(start); elapsed < launchStillWindow {
				t.Errorf("tapped after %v, before the target had stayed put for the window", elapsed)
			}
		})
	}
}

// Without a launch before it the same tap goes where the first read put it,
// as before.
func TestFirstTapAfterLaunch_FoundTargetNoWaitWithoutLaunch(t *testing.T) {
	d, c := newMovingDriver(t, nil, slideIn()...)
	if res := d.tapOn(&flow.TapOnStep{Selector: goByIndex}); !res.Success {
		t.Fatalf("tapOn: %s", res.Message)
	}
	want := [2]int{540, launchMovedY + 50}
	if len(c.clicks) != 1 || c.clicks[0] != want {
		t.Errorf("tapped %v, want %v where the first read put it", c.clicks, want)
	}
}

func TestFirstTapAfterLaunch_OnlyFirstFoundTapWaits(t *testing.T) {
	d, c := newMovingDriver(t, nil, launchScreen(launchRestY))
	launch(t, d, &flow.LaunchAppStep{})
	if res := d.tapOn(&flow.TapOnStep{Selector: goByIndex}); !res.Success {
		t.Fatalf("first tapOn: %s", res.Message)
	}
	reads := c.reads
	if res := d.tapOn(&flow.TapOnStep{Selector: goByIndex}); !res.Success {
		t.Fatalf("second tapOn: %s", res.Message)
	}
	if extra := c.reads - reads; extra > 1 {
		t.Errorf("second tap read the screen %d times, want one lookup and no wait", extra)
	}
}

// A bare point has no target: the tap waits for the launched app to come to
// the front, then for the screen to stay still for the window.
func TestFirstTapAfterLaunch_BarePointWaitsForAppAndStillScreen(t *testing.T) {
	cases := map[string]func(*Driver) *core.CommandResult{
		"tapOn point": func(d *Driver) *core.CommandResult {
			return d.tapOn(&flow.TapOnStep{Point: "50%,50%"})
		},
		"tapOnPoint": func(d *Driver) *core.CommandResult {
			return d.tapOnPoint(&flow.TapOnPointStep{Point: "50%,50%"})
		},
	}
	for name, tap := range cases {
		t.Run(name, func(t *testing.T) {
			shell := &frontShell{answers: []string{launcherInFront, launcherInFront, appInFront}}
			d, c := newMovingDriver(t, shell, launchScreen(launchRestY))
			launch(t, d, &flow.LaunchAppStep{})
			shell.asked = 0

			if res := tap(d); !res.Success {
				t.Fatalf("tap: %s", res.Message)
			}
			if shell.asked < 3 {
				t.Errorf("asked which app is in front %d times, want until the app was (3)", shell.asked)
			}
			want := [2]int{int(launchStillCap.Milliseconds()), int(launchStillWindow.Milliseconds())}
			if len(c.settles) == 0 || c.settles[len(c.settles)-1] != want {
				t.Errorf("settles %v, want the last one to wait for %v (cap, window)", c.settles, want)
			}
			if len(c.clicks) != 1 || c.clicks[0] != [2]int{540, 1200} {
				t.Errorf("tapped %v, want once at (540,1200)", c.clicks)
			}

			// The next one does not wait.
			asked, settles := shell.asked, len(c.settles)
			if res := tap(d); !res.Success {
				t.Fatalf("second tap: %s", res.Message)
			}
			if shell.asked != asked || len(c.settles) != settles {
				t.Errorf("second tap asked %d more times and settled %d more times, want no wait",
					shell.asked-asked, len(c.settles)-settles)
			}
		})
	}
}

// doubleTapOn and longPressOn with only a point wait the same way, before
// they do anything else, so the wait holds however the point is pressed.
func TestFirstTapAfterLaunch_BarePointGesturesWait(t *testing.T) {
	cases := map[string]func(*Driver) *core.CommandResult{
		"doubleTapOn point": func(d *Driver) *core.CommandResult {
			return d.doubleTapOn(&flow.DoubleTapOnStep{Selector: flow.Selector{Point: "50%,50%"}, BaseStep: flow.BaseStep{TimeoutMs: 100}})
		},
		"longPressOn point": func(d *Driver) *core.CommandResult {
			return d.longPressOn(&flow.LongPressOnStep{Selector: flow.Selector{Point: "50%,50%"}, BaseStep: flow.BaseStep{TimeoutMs: 100}})
		},
	}
	for name, press := range cases {
		t.Run(name, func(t *testing.T) {
			shell := &frontShell{answers: []string{launcherInFront, launcherInFront, appInFront}}
			d, c := newMovingDriver(t, shell, launchScreen(launchRestY))
			launch(t, d, &flow.LaunchAppStep{})
			shell.asked = 0

			press(d)
			if shell.asked < 3 {
				t.Errorf("asked which app is in front %d times, want until the app was (3)", shell.asked)
			}
			want := [2]int{int(launchStillCap.Milliseconds()), int(launchStillWindow.Milliseconds())}
			if len(c.settles) == 0 || c.settles[len(c.settles)-1] != want {
				t.Errorf("settles %v, want the last one to wait for %v (cap, window)", c.settles, want)
			}

			asked, settles := shell.asked, len(c.settles)
			press(d)
			if shell.asked != asked || len(c.settles) != settles {
				t.Errorf("second press asked %d more times and settled %d more times, want no wait",
					shell.asked-asked, len(c.settles)-settles)
			}
		})
	}
}

// An app that never comes to the front (a system dialog over it) holds the
// tap only until the cap.
func TestFirstTapAfterLaunch_BarePointCappedWhenAppNotInFront(t *testing.T) {
	shell := &frontShell{answers: []string{launcherInFront}}
	d, c := newMovingDriver(t, shell, launchScreen(launchRestY))
	launchStillCap = 300 * time.Millisecond
	launch(t, d, &flow.LaunchAppStep{})

	start := time.Now()
	if res := d.tapOn(&flow.TapOnStep{Point: "50%,50%"}); !res.Success {
		t.Fatalf("tapOn: %s", res.Message)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("tapped after %v, want about the 300ms cap", elapsed)
	}
	if len(c.clicks) != 1 {
		t.Errorf("taps = %d, want 1", len(c.clicks))
	}
}

func TestFirstTapAfterLaunch_BarePointNoWaitWithoutLaunch(t *testing.T) {
	shell := &frontShell{answers: []string{appInFront}}
	d, c := newMovingDriver(t, shell, launchScreen(launchRestY))
	if res := d.tapOn(&flow.TapOnStep{Point: "50%,50%"}); !res.Success {
		t.Fatalf("tapOn: %s", res.Message)
	}
	if shell.asked != 0 || len(c.settles) != 0 {
		t.Errorf("asked %d times and settled %v without a launch, want no wait", shell.asked, c.settles)
	}
}

// copyTextFrom only reads the screen, so the tap after it is still the first
// after the launch and waits.
func TestFirstTapAfterLaunch_CopyTextFromInBetweenKeepsWait(t *testing.T) {
	d, c := newMovingDriver(t, nil, launchScreen(launchRestY))
	launch(t, d, &flow.LaunchAppStep{})
	d.Execute(&flow.CopyTextFromStep{Selector: flow.Selector{Text: "Header"}, BaseStep: flow.BaseStep{TimeoutMs: 200}})

	reads := c.reads
	start := time.Now()
	if res := d.tapOn(&flow.TapOnStep{Selector: goByIndex}); !res.Success {
		t.Fatalf("tapOn: %s", res.Message)
	}
	if elapsed := time.Since(start); elapsed < launchStillWindow {
		t.Errorf("tapped after %v, want the wait for the target to stay put", elapsed)
	}
	if c.reads-reads < 2 {
		t.Errorf("tap read the screen %d times, want the lookup and the wait's reads", c.reads-reads)
	}
}
