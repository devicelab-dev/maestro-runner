package devicelab

import (
	"errors"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// browserLeftDriver is a driver still in browser mode from an earlier step
// while the agent now reports no CDP socket: Chrome was left (back to the app)
// before the runner noticed it had opened.
func browserLeftDriver(client *scriptedClient) *Driver {
	d := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, &mockShell{})
	d.webView = newWebViewManager(nil)
	d.SetCDPStateFunc(func() *core.CDPInfo { return &core.CDPInfo{Available: false} })
	d.knownCDPType = "browser"
	return d
}

func TestTapOn_BrowserGone_FindsInApp(t *testing.T) {
	client := &scriptedClient{trackingClient: newTrackingClient()}
	client.findAndClickReturn = uiautomator2.NewCachedElement(
		"elem", "한 걸음 더 ·", uiautomator2.ElementRect{X: 10, Y: 20, Width: 100, Height: 50},
	)
	d := browserLeftDriver(client)

	start := time.Now()
	res := d.tapOn(&flow.TapOnStep{Selector: flow.Selector{Text: "한 걸음 더 ·"}, BaseStep: flow.BaseStep{TimeoutMs: 3000}})
	if !res.Success {
		t.Fatalf("tapOn after Chrome went away: %v", res.Error)
	}
	if client.findAndClickCalls < 1 {
		t.Errorf("expected the app tap, got %d FindAndClick calls", client.findAndClickCalls)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("tap took %v: it waited on the dead CDP connection", took)
	}
}

func TestTapOn_BrowserGone_KeepsStepTimeout(t *testing.T) {
	client := &scriptedClient{trackingClient: newTrackingClient()}
	client.findAndClickErr = errors.New("not found")
	d := browserLeftDriver(client)

	start := time.Now()
	res := d.tapOn(&flow.TapOnStep{Selector: flow.Selector{Text: "Missing"}, BaseStep: flow.BaseStep{TimeoutMs: 500}})
	if res.Success {
		t.Fatal("tapOn on a missing element should fail")
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("tap took %v for a 500ms timeout", took)
	}
}

// failingForwarder refuses every forward, so a CDP connect never succeeds.
type failingForwarder struct{}

func (failingForwarder) ForwardToAbstractSocket(string, string) error {
	return errors.New("no forward")
}
func (failingForwarder) ForwardTCPToAbstractSocket(int, string) error {
	return errors.New("no forward")
}
func (failingForwarder) RemoveSocketForward(string) error { return nil }
func (failingForwarder) RemoveTCPForward(int) error       { return nil }
func (failingForwarder) CDPSocketPath() string            { return "/tmp/none.sock" }

func TestTapOn_BrowserStillOpen_StaysOnCDP(t *testing.T) {
	client := &scriptedClient{trackingClient: newTrackingClient()}
	client.findAndClickReturn = uiautomator2.NewCachedElement(
		"elem", "Buy", uiautomator2.ElementRect{X: 10, Y: 20, Width: 100, Height: 50},
	)
	d := browserLeftDriver(client)
	d.webView = newWebViewManager(failingForwarder{})
	d.SetCDPStateFunc(func() *core.CDPInfo {
		return &core.CDPInfo{Available: true, Socket: "chrome_devtools_remote"}
	})

	res := d.tapOn(&flow.TapOnStep{Selector: flow.Selector{Text: "Buy"}, BaseStep: flow.BaseStep{TimeoutMs: 500}})
	if res.Success {
		t.Fatal("tap should fail: the browser is open but CDP never connects")
	}
	if !d.isBrowserMode() {
		t.Error("left browser mode while the browser socket is still there")
	}
	if client.findAndClickCalls != 0 {
		t.Errorf("tapped in the app %d times while the browser is open", client.findAndClickCalls)
	}
}

func TestInputText_Selector_BrowserGone_TypesInApp(t *testing.T) {
	client := &scriptedClient{trackingClient: newTrackingClient()}
	var typed string
	client.findElementReturn = makeCachedElement("", uiautomator2.ElementRect{X: 10, Y: 20, Width: 100, Height: 50},
		func(s string) error { typed = s; return nil })
	d := browserLeftDriver(client)

	res := d.inputText(&flow.InputTextStep{Text: "abc", Selector: flow.Selector{ID: "search"}, BaseStep: flow.BaseStep{TimeoutMs: 3000}})
	if !res.Success {
		t.Fatalf("inputText after Chrome went away: %v", res.Error)
	}
	if typed != "abc" {
		t.Errorf("typed %q into the app field, want %q", typed, "abc")
	}
}

func TestInputText_NoSelector_BrowserGone_TypesInApp(t *testing.T) {
	client := &scriptedClient{trackingClient: newTrackingClient()}
	d := browserLeftDriver(client)

	d.inputText(&flow.InputTextStep{Text: "abc"})
	if d.isBrowserMode() {
		t.Error("still in browser mode after Chrome went away")
	}
	if len(client.sendKeyActionsCalls) == 0 {
		t.Error("no key events sent to the app: the text went nowhere")
	}
}

func TestEraseText_BrowserGone_ErasesInApp(t *testing.T) {
	client := &scriptedClient{trackingClient: newTrackingClient()}
	d := browserLeftDriver(client)

	start := time.Now()
	res := d.eraseText(&flow.EraseTextStep{Characters: 3})
	if !res.Success {
		t.Fatalf("eraseText after Chrome went away: %v", res.Error)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("eraseText took %v: it waited for a CDP connection that is gone", took)
	}
}
