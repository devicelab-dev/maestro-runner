package devicelab

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/go-rod/rod/lib/proto"
)

// chromeScreen is Chrome with a page open: its own UI (the Home button, the
// address bar, the tab switcher, the menu) beside the page, a WebView that holds a "Search"
// text and a link that reads like the address, all in the android:id/content
// frame that holds both.
const chromeScreen = `<hierarchy>
<node class="android.widget.FrameLayout" resource-id="android:id/content" displayed="true" bounds="[0,0][1080,2400]">
<node class="android.widget.FrameLayout" resource-id="com.android.chrome:id/control_container" displayed="true" bounds="[0,92][1080,250]">
  <node class="android.widget.ImageButton" resource-id="com.android.chrome:id/home_button" content-desc="Home" displayed="true" clickable="true" bounds="[0,110][150,230]"/>
  <node class="android.widget.EditText" resource-id="com.android.chrome:id/url_bar" text="example.com" displayed="true" clickable="true" bounds="[150,110][800,230]"/>
  <node class="android.widget.ImageButton" resource-id="com.android.chrome:id/tab_switcher_button" content-desc="Switch tabs" displayed="true" clickable="true" bounds="[880,110][1000,230]"/>
  <node class="android.widget.ImageButton" resource-id="com.android.chrome:id/menu_button" content-desc="More options" displayed="true" clickable="true" bounds="[1000,110][1080,230]"/>
</node>
<node class="android.webkit.WebView" text="Example Domain" displayed="true" bounds="[0,250][1080,2265]">
  <node class="android.view.View" displayed="true" bounds="[0,250][1080,2265]">
    <node class="android.widget.TextView" text="Search" displayed="true" bounds="[100,400][500,480]"/>
    <node class="android.widget.TextView" text="example.com" displayed="true" bounds="[100,600][500,680]"/>
  </node>
</node>
</node>
</hierarchy>`

// notOnPage is a page that answered and does not hold the element.
func notOnPage(sel flow.Selector) (core.Element, error) {
	return nil, fmt.Errorf("element '%s' %w", sel.Describe(), errNotOnPage)
}

// pageNotAnswering is a page that could not be asked (loading, a CDP error).
func pageNotAnswering(flow.Selector) (core.Element, error) {
	return nil, errors.New("context deadline exceeded")
}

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
		{flow.Selector{ID: "menu_button"}, true, 110},
		// The frame around the page is not the browser's UI: its centre is the page.
		{flow.Selector{ID: "content"}, false, 0},
		{flow.Selector{ID: "android:id/content"}, false, 0},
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

// Without a page that answered, a browser-mode find does not read the screen:
// the page may still be loading. Once the page says it does not hold the
// element, the browser's own UI is found, and the frame around the page is not.
func TestFindElement_BrowserMode_BrowserUIAfterPageAnswers(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	d.SetCDPStateFunc(func() *core.CDPInfo { return &core.CDPInfo{Available: true, Socket: "chrome_devtools_remote"} })

	if _, info, err := d.findElement(flow.Selector{ID: "com.android.chrome:id/url_bar"}, false, 300); err == nil {
		t.Errorf("found %+v natively with no page to ask", info)
	}
	if _, _, err := d.findElementOnce(flow.Selector{Text: "Switch tabs"}); err == nil {
		t.Error("findElementOnce read the screen with no page to ask")
	}

	answered := fmt.Errorf("x %w", errNotOnPage)
	// A page that only just said "not here" may still draw the element.
	var fresh pageMissStreak
	if info, err := d.browserUIOnPageMiss(flow.Selector{ID: "com.android.chrome:id/url_bar"}, answered, &fresh); err == nil {
		t.Errorf("found %+v on the screen on the page's first \"not here\"", info)
	}
	for _, tc := range []struct {
		sel     flow.Selector
		pageErr error
		found   bool
	}{
		{flow.Selector{ID: "com.android.chrome:id/url_bar"}, answered, true},
		{flow.Selector{Text: "Switch tabs"}, answered, true},
		{flow.Selector{ID: "content"}, answered, false},
		{flow.Selector{Text: "Search"}, answered, false},
		{flow.Selector{ID: "com.android.chrome:id/url_bar"}, errors.New("context deadline exceeded"), false},
		{flow.Selector{ID: "menu_button"}, errConnectionDead, false},
		{flow.Selector{ID: "menu_button"}, nil, false},
	} {
		streak := pageMissStreak{since: time.Now().Add(-browserUIAfterMiss)}
		info, err := d.browserUIOnPageMiss(tc.sel, tc.pageErr, &streak)
		if found := err == nil && info != nil; found != tc.found {
			t.Errorf("%s after %v: found = %v, want %v (%v)", tc.sel.Describe(), tc.pageErr, found, tc.found, err)
		}
	}
}

func browserTapDriver() (*Driver, *clickLongClickClient) {
	client := &clickLongClickClient{trackingClient: newTrackingClient()}
	client.sourceFunc = func() (string, error) { return chromeScreen, nil }
	d := New(client, &core.PlatformInfo{ScreenWidth: 1080, ScreenHeight: 2400}, &mockShell{})
	d.webView = newWebViewManager(failingForwarder{})
	d.SetCDPStateFunc(func() *core.CDPInfo { return &core.CDPInfo{Available: true, Socket: "chrome_devtools_remote"} })
	d.knownCDPType = "browser"
	return d, client
}

// A tap on the address bar, once the page has kept saying for
// browserUIAfterMiss that it does not hold it, taps the bar's centre on the
// screen.
func TestTapOn_BrowserMode_TapsBrowserUI(t *testing.T) {
	d, client := browserTapDriver()

	start := time.Now()
	res := d.tapOnBrowserWith(&flow.TapOnStep{Selector: flow.Selector{ID: "com.android.chrome:id/url_bar"}, BaseStep: flow.BaseStep{TimeoutMs: 3000}}, notOnPage)
	if !res.Success {
		t.Fatalf("tap on the address bar: %v", res.Error)
	}
	if took := time.Since(start); took < browserUIAfterMiss || took > browserUIAfterMiss+time.Second {
		t.Errorf("tap took %v, want about %v", took, browserUIAfterMiss)
	}
	if len(client.clicks) != 1 || client.clicks[0] != [2]int{475, 170} {
		t.Errorf("clicks = %v, want one at the address bar's centre (475,170)", client.clicks)
	}
	if client.mockDeviceLabClient.findClickCalls != 0 {
		t.Error("used the app's find-and-click in browser mode")
	}
}

// While the page cannot be asked (CDP not answering, the page loading), a tap
// waits for it: neither the frame around the page nor Chrome's menu is tapped
// for a page id. Once the page answers, the frame is still not the browser's
// UI.
func TestTapOn_BrowserMode_WaitsForPage(t *testing.T) {
	d, client := browserTapDriver()

	for _, id := range []string{"content", "menu_button", "com.android.chrome:id/url_bar"} {
		start := time.Now()
		res := d.tapOn(&flow.TapOnStep{Selector: flow.Selector{ID: id}, BaseStep: flow.BaseStep{TimeoutMs: 500}})
		if res.Success {
			t.Errorf("id %s: tapped with no page to ask", id)
		}
		if took := time.Since(start); took > 1500*time.Millisecond {
			t.Errorf("id %s: tap took %v for a 500ms timeout", id, took)
		}
	}
	step := &flow.TapOnStep{Selector: flow.Selector{ID: "menu_button"}, BaseStep: flow.BaseStep{TimeoutMs: 300}}
	if res := d.tapOnBrowserWith(step, pageNotAnswering); res.Success {
		t.Error("tapped Chrome's menu while the page did not answer")
	}
	step = &flow.TapOnStep{Selector: flow.Selector{ID: "content"}, BaseStep: flow.BaseStep{TimeoutMs: 300}}
	if res := d.tapOnBrowserWith(step, notOnPage); res.Success {
		t.Error("tapped the frame around the page for id content")
	}
	if len(client.clicks) != 0 {
		t.Errorf("clicks = %v, want none", client.clicks)
	}
}

// A page text is not tapped natively: the tap waits for CDP and fails in its
// own time when CDP never answers.
func TestTapOn_BrowserMode_PageTextStaysOnCDP(t *testing.T) {
	d, client := browserTapDriver()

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
	// browserUIAfterMiss from the page's first "not here", which ends the
	// first slice.
	if took := time.Since(start); took < browserUIAfterMiss || took > browserUIAfterMiss+time.Second {
		t.Errorf("took %v, want about %v and one slice", took, browserUIAfterMiss)
	}

	start = time.Now()
	if res := d.waitVisibleInBrowser(flow.Selector{Text: "Nowhere"}, 700, notOnPage); res.Success {
		t.Error("visible for a text on neither the page nor the browser's UI")
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("a 700ms check took %v", took)
	}

	// A page that cannot be evaluated (navigating) is waited on, not spun on,
	// and the screen does not answer for it.
	calls := 0
	failing := func(int) (bool, error) { calls++; return false, errors.New("navigating") }
	if res := d.waitVisibleInBrowser(flow.Selector{Text: "Switch tabs"}, 700, failing); res.Success {
		t.Error("tab switcher visible while the page could not be asked")
	}
	if res := d.waitVisibleInBrowser(flow.Selector{Text: "Nowhere"}, 300, failing); res.Success {
		t.Error("visible with a failing page and no match")
	}
	// One evaluation per snapshotPollGap (50ms) is about 20; a spin is thousands.
	if calls > 30 {
		t.Errorf("evaluated a failing page %d times in 1s", calls)
	}
}

// assertVisible on id content does not pass on the frame around the page,
// whether or not the page answers.
func TestWaitVisibleInBrowser_FrameAroundPage(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	answering := func(waitMs int) (bool, error) {
		time.Sleep(time.Duration(waitMs) * time.Millisecond)
		return false, nil
	}
	failing := func(int) (bool, error) { return false, errors.New("navigating") }

	for name, onPage := range map[string]func(int) (bool, error){"answering": answering, "failing": failing} {
		if res := d.waitVisibleInBrowser(flow.Selector{ID: "content"}, 700, onPage); res.Success {
			t.Errorf("%s page: id content visible on the frame around the page", name)
		}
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
	gone := func(int) (bool, bool) { return true, false }

	if res := d.waitGoneInBrowser(flow.Selector{ID: "url_bar"}, 500, gone); res.Success {
		t.Error("not visible while the address bar is on screen")
	}
	if res := d.waitGoneInBrowser(flow.Selector{Text: "Nowhere"}, 500, gone); !res.Success {
		t.Errorf("still visible for a text on neither: %v", res.Error)
	}
	// The frame around the page is not the browser's UI: gone with the page.
	if res := d.waitGoneInBrowser(flow.Selector{ID: "content"}, 500, gone); !res.Success {
		t.Errorf("id content still visible on the frame around the page: %v", res.Error)
	}
	// "Search" is on the page: the page decides.
	onPage := func(waitMs int) (bool, bool) {
		time.Sleep(time.Duration(waitMs) * time.Millisecond)
		return false, false
	}
	if res := d.waitGoneInBrowser(flow.Selector{Text: "Search"}, 500, onPage); res.Success {
		t.Error("not visible while the page still shows it")
	}
}

// A screen that cannot be read does not make the address bar gone.
func TestWaitGoneInBrowser_UnreadableScreen(t *testing.T) {
	client := &mockDeviceLabClient{}
	d := chromeDriver(client)
	client.sourceFunc = func() (string, error) { return "", errors.New("agent busy") }

	if res := d.waitGoneInBrowser(flow.Selector{ID: "url_bar"}, 300, func(int) (bool, bool) { return true, false }); res.Success {
		t.Error("passed on a screen it could not read")
	}
}

// Only a ready page's null is "not here": undefined (still loading or
// about:blank), an element or an error is not.
func TestPageSaidNotHere(t *testing.T) {
	for _, tc := range []struct {
		name string
		obj  *proto.RuntimeRemoteObject
		err  error
		want bool
	}{
		{"null", &proto.RuntimeRemoteObject{Type: proto.RuntimeRemoteObjectTypeObject, Subtype: proto.RuntimeRemoteObjectSubtypeNull}, nil, true},
		{"undefined", &proto.RuntimeRemoteObject{Type: proto.RuntimeRemoteObjectTypeUndefined}, nil, false},
		{"element", &proto.RuntimeRemoteObject{Type: proto.RuntimeRemoteObjectTypeObject, Subtype: proto.RuntimeRemoteObjectSubtypeNode, ObjectID: "1"}, nil, false},
		{"error", nil, errors.New("Cannot read properties of undefined (reading 'findVisible')"), false},
	} {
		if got := pageSaidNotHere(tc.obj, tc.err); got != tc.want {
			t.Errorf("%s: pageSaidNotHere = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A page wait that ends unseen on a page still loading does not let Chrome's
// menu answer for a page id.
func TestWaitVisibleInBrowser_PageStillLoading(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	loading := func(waitMs int) (bool, error) {
		time.Sleep(time.Duration(waitMs) * time.Millisecond)
		return false, errPageNotReady
	}
	if res := d.waitVisibleInBrowser(flow.Selector{ID: "menu_button"}, 700, loading); res.Success {
		t.Error("id menu_button visible on Chrome's menu while the page was loading")
	}
}

// pageElement is an element the page found, standing in for a WebElement.
type pageElement struct{ core.Element }

func (pageElement) Info() *core.ElementInfo { return &core.ElementInfo{Text: "Home"} }

// latePage says "not here" for its first misses answers, then finds the
// element: a single-page app that draws its content a moment after it loaded.
func latePage(misses int) (func(flow.Selector) (core.Element, error), *int) {
	calls := 0
	return func(sel flow.Selector) (core.Element, error) {
		calls++
		if calls <= misses {
			return notOnPage(sel)
		}
		return pageElement{}, nil
	}, &calls
}

// A page that says "not here" twice and then draws its own Home link keeps
// first claim: neither Chrome's Home button nor its menu is tapped for it.
func TestTapOn_BrowserMode_LatePageKeepsFirstClaim(t *testing.T) {
	for _, sel := range []flow.Selector{{Text: "Home"}, {ID: "menu_button"}} {
		d, client := browserTapDriver()
		findOnPage, calls := latePage(2)

		d.tapOnBrowserWith(&flow.TapOnStep{Selector: sel, BaseStep: flow.BaseStep{TimeoutMs: 3000}}, findOnPage)
		if len(client.clicks) != 0 {
			t.Errorf("%s: tapped %v on Chrome's UI before the page drew it", sel.Describe(), client.clicks)
		}
		if *calls != 3 {
			t.Errorf("%s: page asked %d times, want the third answer taken", sel.Describe(), *calls)
		}
	}
}

// assertVisible on "Home" passes on the page's own link when the page draws it
// after two "not here" slices, not on Chrome's Home button.
func TestWaitVisibleInBrowser_LatePageKeepsFirstClaim(t *testing.T) {
	d := chromeDriver(&mockDeviceLabClient{})
	calls := 0
	onPage := func(waitMs int) (bool, error) {
		calls++
		if calls <= 2 {
			time.Sleep(time.Duration(waitMs) * time.Millisecond)
			return false, nil
		}
		return true, nil
	}

	res := d.waitVisibleInBrowser(flow.Selector{Text: "Home"}, 5000, onPage)
	if !res.Success {
		t.Fatalf("Home not visible: %v", res.Error)
	}
	if res.Element != nil {
		t.Errorf("passed on Chrome's Home button %+v, want the page's link", res.Element)
	}
	if calls != 3 {
		t.Errorf("page asked %d times, want the third answer taken", calls)
	}
}

// A page that could not be asked between two "not here" answers starts the
// wait over: the screen answers only after an unbroken browserUIAfterMiss.
func TestPageMissStreak(t *testing.T) {
	answered := fmt.Errorf("x %w", errNotOnPage)
	s := pageMissStreak{since: time.Now().Add(-browserUIAfterMiss)}
	if !s.held(answered) {
		t.Error("not held after browserUIAfterMiss of \"not here\"")
	}
	if s.held(errors.New("context deadline exceeded")) {
		t.Error("held on a page that could not be asked")
	}
	if s.held(answered) {
		t.Error("held on the first \"not here\" after a break")
	}
	if s.held(nil) || s.held(answered) {
		t.Error("held after no page to ask")
	}
}
