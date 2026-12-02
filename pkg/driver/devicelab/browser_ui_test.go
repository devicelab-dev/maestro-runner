package devicelab

import (
	"errors"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// chromeScreen is Chrome with a page open: its own UI (the address bar, the
// tab switcher) beside the page, a WebView that holds a "Search" text and a
// link that reads like the address.
const chromeScreen = `<hierarchy>
<node class="android.widget.FrameLayout" resource-id="com.android.chrome:id/control_container" displayed="true" bounds="[0,92][1080,250]">
  <node class="android.widget.EditText" resource-id="com.android.chrome:id/url_bar" text="example.com" displayed="true" clickable="true" bounds="[150,110][800,230]"/>
  <node class="android.widget.ImageButton" resource-id="com.android.chrome:id/tab_switcher_button" content-desc="Switch tabs" displayed="true" clickable="true" bounds="[880,110][1000,230]"/>
</node>
<node class="android.webkit.WebView" text="Example Domain" displayed="true" bounds="[0,250][1080,2265]">
  <node class="android.view.View" displayed="true" bounds="[0,250][1080,2265]">
    <node class="android.widget.TextView" text="Search" displayed="true" bounds="[100,400][500,480]"/>
    <node class="android.widget.TextView" text="example.com" displayed="true" bounds="[100,600][500,680]"/>
  </node>
</node>
</hierarchy>`

func chromeDriver(client *mockDeviceLabClient) *Driver {
	client.sourceFunc = func() (string, error) { return chromeScreen, nil }
	d := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, &mockShell{})
	d.knownCDPType = "browser"
	return d
}

// The browser's own UI is found outside the page; anything inside the page,
// even when it reads the same, is left to CDP.
func TestFindBrowserUIOnce(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	for _, tc := range []struct {
		sel   flow.Selector
		found bool
		y     int
	}{
		{flow.Selector{ID: "com.android.chrome:id/url_bar"}, true, 110},
		{flow.Selector{ID: "url_bar"}, true, 110},
		{flow.Selector{Text: "Switch tabs"}, true, 110},
		// "example.com" is both the address bar's text and a page text: the bar.
		{flow.Selector{Text: "example.com"}, true, 110},
		{flow.Selector{Text: "Search"}, false, 0},
		{flow.Selector{Text: "Example Domain"}, false, 0},
		{flow.Selector{CSS: "#url_bar"}, false, 0},
		{flow.Selector{Text: "Nowhere"}, false, 0},
	} {
		info, err := d.findBrowserUIOnce(tc.sel)
		if found := err == nil && info != nil; found != tc.found {
			t.Errorf("%s: found = %v, want %v (%v)", tc.sel.Describe(), found, tc.found, err)
			continue
		}
		if tc.found && info.Bounds.Y != tc.y {
			t.Errorf("%s: bounds %+v, want y=%d", tc.sel.Describe(), info.Bounds, tc.y)
		}
	}
}

// Without a CDP page, a browser-mode find still finds the address bar, the
// way a when: visible or scrollUntilVisible looks.
func TestFindElement_BrowserMode_FindsBrowserUI(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	d.SetCDPStateFunc(func() *core.CDPInfo { return &core.CDPInfo{Available: true, Socket: "chrome_devtools_remote"} })

	_, info, err := d.findElement(flow.Selector{ID: "com.android.chrome:id/url_bar"}, false, 1000)
	if err != nil || info == nil {
		t.Fatalf("address bar not found in browser mode: %v", err)
	}
	if _, _, err := d.findElementOnce(flow.Selector{Text: "Switch tabs"}); err != nil {
		t.Errorf("findElementOnce: tab switcher not found: %v", err)
	}
	if _, _, err := d.findElementOnce(flow.Selector{Text: "Search"}); err == nil {
		t.Error("findElementOnce matched a page text natively; the page is CDP's")
	}
}

// A tap on the address bar in browser mode taps its centre on the screen.
func TestTapOn_BrowserMode_TapsBrowserUI(t *testing.T) {
	client := &clickLongClickClient{trackingClient: newTrackingClient()}
	client.sourceFunc = func() (string, error) { return chromeScreen, nil }
	d := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, &mockShell{})
	d.webView = newWebViewManager(failingForwarder{})
	d.SetCDPStateFunc(func() *core.CDPInfo { return &core.CDPInfo{Available: true, Socket: "chrome_devtools_remote"} })
	d.knownCDPType = "browser"

	res := d.tapOn(&flow.TapOnStep{Selector: flow.Selector{ID: "com.android.chrome:id/url_bar"}, BaseStep: flow.BaseStep{TimeoutMs: 1000}})
	if !res.Success {
		t.Fatalf("tap on the address bar: %v", res.Error)
	}
	if len(client.clicks) != 1 || client.clicks[0] != [2]int{475, 170} {
		t.Errorf("clicks = %v, want one at the address bar's centre (475,170)", client.clicks)
	}
	if client.mockDeviceLabClient.findClickCalls != 0 {
		t.Error("used the app's find-and-click in browser mode")
	}
}

// A page text is not tapped natively: the tap waits for CDP and fails in its
// own time when CDP never answers.
func TestTapOn_BrowserMode_PageTextStaysOnCDP(t *testing.T) {
	client := &clickLongClickClient{trackingClient: newTrackingClient()}
	client.sourceFunc = func() (string, error) { return chromeScreen, nil }
	d := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, &mockShell{})
	d.webView = newWebViewManager(failingForwarder{})
	d.SetCDPStateFunc(func() *core.CDPInfo { return &core.CDPInfo{Available: true, Socket: "chrome_devtools_remote"} })
	d.knownCDPType = "browser"

	start := time.Now()
	res := d.tapOn(&flow.TapOnStep{Selector: flow.Selector{Text: "Search"}, BaseStep: flow.BaseStep{TimeoutMs: 500}})
	if res.Success {
		t.Fatal("tapped a page text without CDP")
	}
	if len(client.clicks) != 0 {
		t.Errorf("clicked %v on a page text", client.clicks)
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("tap took %v for a 500ms timeout", took)
	}
}

// assertVisible in Chrome passes for the address bar the page does not hold,
// soon, and still fails for what is on neither.
func TestWaitVisibleInBrowser_BrowserUI(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	notOnPage := func(waitMs int) (bool, error) {
		time.Sleep(time.Duration(waitMs) * time.Millisecond)
		return false, nil
	}

	start := time.Now()
	res := d.waitVisibleInBrowser(flow.Selector{ID: "com.android.chrome:id/url_bar"}, 5000, notOnPage)
	if !res.Success {
		t.Fatalf("address bar not visible: %v", res.Error)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v: the screen should be read after one slice", took)
	}

	start = time.Now()
	if res := d.waitVisibleInBrowser(flow.Selector{Text: "Nowhere"}, 700, notOnPage); res.Success {
		t.Error("visible for a text on neither the page nor the browser's UI")
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("a 700ms check took %v", took)
	}

	// A page that cannot be evaluated is not spun on, and the bar still passes.
	calls := 0
	failing := func(int) (bool, error) { calls++; return false, errors.New("navigating") }
	if res := d.waitVisibleInBrowser(flow.Selector{Text: "Switch tabs"}, 1000, failing); !res.Success {
		t.Errorf("tab switcher not visible while the page navigates: %v", res.Error)
	}
	if res := d.waitVisibleInBrowser(flow.Selector{Text: "Nowhere"}, 300, failing); res.Success {
		t.Error("visible with a failing page and no match")
	}
	if calls > 20 {
		t.Errorf("evaluated a failing page %d times in 1.3s", calls)
	}
}

// A CSS selector is the page's alone: one page wait, no screen read.
func TestWaitVisibleInBrowser_CSSStaysOnPage(t *testing.T) {
	client := &mockDeviceLabClient{}
	d := chromeDriver(client)
	reads := 0
	client.sourceFunc = func() (string, error) { reads++; return chromeScreen, nil }
	waits := 0
	onPage := func(waitMs int) (bool, error) { waits++; return waitMs == 2000, nil }

	if res := d.waitVisibleInBrowser(flow.Selector{CSS: "#main"}, 2000, onPage); !res.Success {
		t.Fatalf("css check: %v", res.Error)
	}
	if waits != 1 || reads != 0 {
		t.Errorf("waits=%d reads=%d, want one page wait for the whole timeout and no screen read", waits, reads)
	}
}

// assertNotVisible in Chrome fails while the address bar shows, even though the
// page does not hold it, and passes when neither holds the element.
func TestWaitGoneInBrowser_BrowserUI(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	gone := func(int) bool { return true }

	if res := d.waitGoneInBrowser(flow.Selector{ID: "url_bar"}, 500, gone); res.Success {
		t.Error("not visible while the address bar is on screen")
	}
	if res := d.waitGoneInBrowser(flow.Selector{Text: "Nowhere"}, 500, gone); !res.Success {
		t.Errorf("still visible for a text on neither: %v", res.Error)
	}
	// "Search" is on the page: the page decides.
	onPage := func(waitMs int) bool { time.Sleep(time.Duration(waitMs) * time.Millisecond); return false }
	if res := d.waitGoneInBrowser(flow.Selector{Text: "Search"}, 500, onPage); res.Success {
		t.Error("not visible while the page still shows it")
	}
}

// A screen that cannot be read does not make the address bar gone.
func TestWaitGoneInBrowser_UnreadableScreen(t *testing.T) {
	client := &mockDeviceLabClient{}
	d := chromeDriver(client)
	client.sourceFunc = func() (string, error) { return "", errors.New("agent busy") }

	if res := d.waitGoneInBrowser(flow.Selector{ID: "url_bar"}, 300, func(int) bool { return true }); res.Success {
		t.Error("passed on a screen it could not read")
	}
}
