package devicelab

import (
	"errors"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// apksimShell is a device whose agent runs inside the app on apksim.
type apksimShell struct {
	cmds     []string
	restarts []string
	err      error
}

func (s *apksimShell) Shell(cmd string) (string, error) {
	s.cmds = append(s.cmds, cmd)
	return "", nil
}
func (s *apksimShell) ApksimInProcess() bool { return true }
func (s *apksimShell) ApksimRestartApp(appID string, clear bool) error {
	mode := "stop"
	if clear {
		mode = "clear"
	}
	s.restarts = append(s.restarts, mode+" "+appID)
	return s.err
}

// idleClient is an agent that says the app's idle signal can be trusted.
type idleClient struct {
	mockDeviceLabClient
	trusted bool
	asked   int
}

func (c *idleClient) TrustedIdle() bool {
	c.asked++
	return c.trusted
}

func apksimDriver(shell ShellExecutor, client DeviceLabClient) *Driver {
	return New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, shell)
}

func TestInApksimAppFollowsTheDevice(t *testing.T) {
	if !apksimDriver(&apksimShell{}, &mockDeviceLabClient{}).inApksimApp() {
		t.Error("device with the agent inside the app: want true")
	}
	if apksimDriver(&mockShell{}, &mockDeviceLabClient{}).inApksimApp() {
		t.Error("ordinary device: want false")
	}
	if apksimDriver(nil, &mockDeviceLabClient{}).inApksimApp() {
		t.Error("no device: want false")
	}
}

// Off apksim nothing is handled, so every command keeps its usual path.
func TestApksimRestartLeavesOrdinaryDevicesAlone(t *testing.T) {
	d := apksimDriver(&mockShell{}, &mockDeviceLabClient{})
	if handled, err := d.apksimRestart("com.app", true); handled || err != nil {
		t.Errorf("handled=%v err=%v", handled, err)
	}
	if d.apksimFast() || d.ApksimSettle() {
		t.Error("an ordinary device must keep its timed waits")
	}
}

func TestStopClearAndKillEndTheAppThroughTheInstance(t *testing.T) {
	shell := &apksimShell{}
	d := apksimDriver(shell, &mockDeviceLabClient{})
	if r := d.stopApp(&flow.StopAppStep{AppID: "com.app"}); !r.Success {
		t.Fatalf("stopApp: %v", r.Error)
	}
	if r := d.clearState(&flow.ClearStateStep{AppID: "com.app"}); !r.Success {
		t.Fatalf("clearState: %v", r.Error)
	}
	if r := d.killApp(&flow.KillAppStep{AppID: "com.app"}); !r.Success {
		t.Fatalf("killApp: %v", r.Error)
	}
	if got := strings.Join(shell.restarts, ", "); got != "stop com.app, clear com.app, stop com.app" {
		t.Errorf("restarts: %s", got)
	}
	for _, c := range shell.cmds {
		if strings.Contains(c, "force-stop") || strings.Contains(c, "pm clear") || strings.Contains(c, "am kill") {
			t.Errorf("adb command sent on apksim: %s", c)
		}
	}
}

func TestApksimRestartReportsTheFailure(t *testing.T) {
	shell := &apksimShell{err: errors.New("pm clear failed")}
	d := apksimDriver(shell, &mockDeviceLabClient{})
	r := d.clearState(&flow.ClearStateStep{AppID: "com.app"})
	if r.Success || !strings.Contains(r.Message, "pm clear failed") {
		t.Errorf("result: %+v", r)
	}
}

// apksim ignores `input swipe` over adb, so a scroll goes through the agent.
func TestScrollGoesThroughTheAgentOnApksim(t *testing.T) {
	shell, client := &apksimShell{}, &mockDeviceLabClient{}
	d := apksimDriver(shell, client)
	if err := d.performScroll("down", 1080, 2400, "", 0.3, 300); err != nil {
		t.Fatal(err)
	}
	if err := d.performScrollInRect("down", core.Bounds{X: 0, Y: 400, Width: 1080, Height: 800}, "", 0.3, 300); err != nil {
		t.Fatal(err)
	}
	if client.scrollCalls != 2 {
		t.Errorf("agent scrolls: %d, want 2", client.scrollCalls)
	}
	for _, c := range shell.cmds {
		if strings.HasPrefix(c, "input swipe") {
			t.Errorf("adb swipe sent on apksim: %s", c)
		}
	}
}

// The agent is asked once whether the app's idle signal can be trusted.
func TestApksimFastAsksTheAgentOnce(t *testing.T) {
	for _, trusted := range []bool{true, false} {
		client := &idleClient{trusted: trusted}
		d := apksimDriver(&apksimShell{}, client)
		for i := 0; i < 3; i++ {
			if d.apksimFast() != trusted {
				t.Errorf("trusted=%v: apksimFast disagrees", trusted)
			}
		}
		if client.asked != 1 {
			t.Errorf("trusted=%v: asked %d times", trusted, client.asked)
		}
		if d.ApksimSettle() != trusted {
			t.Errorf("trusted=%v: ApksimSettle disagrees", trusted)
		}
	}
	// An agent that cannot say (an older build) is not trusted.
	if apksimDriver(&apksimShell{}, &mockDeviceLabClient{}).apksimFast() {
		t.Error("agent without the signal: want false")
	}
}

func TestIsConnectionError(t *testing.T) {
	for msg, want := range map[string]bool{
		"websocket: connection_lost": true,
		"unexpected EOF":             true,
		"agent restart failed":       true,
		"no active window":           false,
	} {
		if got := isConnectionError(errors.New(msg)); got != want {
			t.Errorf("%q: %v", msg, got)
		}
	}
}
