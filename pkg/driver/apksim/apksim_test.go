package apksim

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// fakeSim is a control socket serving the home-screen fixture.
type fakeSim struct {
	path  string
	mu    sync.Mutex
	lines []string
	dumps int
	dump  []byte
	gone  bool // force-stop removes the socket
}

func newFakeSim(t *testing.T) *fakeSim {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("..", "..", "apksim", "testdata", "dump_home.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "apkd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeSim{path: filepath.Join(dir, "control.sock"), dump: dump}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c, ln)
		}
	}()
	return f
}

func (f *fakeSim) serve(c net.Conn, ln net.Listener) {
	defer c.Close()
	line, _ := bufio.NewReader(c).ReadString('\n')
	line = strings.TrimRight(line, "\n")
	f.mu.Lock()
	f.lines = append(f.lines, line)
	var payload string
	switch {
	case line == "dump-views":
		f.dumps++
		payload = string(f.dump)
	case line == "display":
		payload = `{"width":1080,"height":2400,"rotation":90,"densityDpi":420}`
	case line == "windows":
		payload = `{"windows":[{"title":"dev.maestrorunner.sample/dev.maestrorunner.sample.MainActivity","activity":"dev.maestrorunner.sample/.MainActivity"}]}`
	case line == "ping":
		payload = "pong"
	case line == "night":
		payload = "Night mode: no (configuration night=no)\n"
	case line == "screenshot":
		payload = "\x89PNG\r\n\x1a\n"
	case strings.HasPrefix(line, "am force-stop"):
		f.gone = true
	}
	gone := f.gone
	f.mu.Unlock()
	_, _ = io.WriteString(c, fmt.Sprintf("OK %d\n%s", len(payload), payload))
	if gone {
		_ = os.Remove(f.path)
	}
}

func (f *fakeSim) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}

type rawShell struct {
	mu   sync.Mutex
	cmds []string
	out  map[string]string
}

func (r *rawShell) Shell(cmd string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cmds = append(r.cmds, cmd)
	return r.out[cmd], nil
}

func newTestClient(t *testing.T) (*Client, *fakeSim, *rawShell) {
	f := newFakeSim(t)
	raw := &rawShell{out: map[string]string{}}
	sock := apksim.NewClient("test")
	sock.SocketPath = f.path
	c := NewClient(sock, raw)
	c.minInterval = 0
	return c, f, raw
}

func isUnsupported(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unsupported on apksim")
}

func TestParseUiSelector(t *testing.T) {
	for _, src := range []string{
		`new UiSelector().text("a \"b\"")`,
		`new UiSelector().textMatches("(?ims)(?:sign\.in)").clickable(true).enabled(false)`,
		`new UiSelector().resourceIdMatches("(?ims)(?:.*/)?(?:login)").instance(1)`,
		`new UiSelector().description("x").selected(true).checked(false).focused(true)`,
	} {
		if _, err := parseUiSelector(src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
	for _, src := range []string{
		`new UiSelector().childSelector(new UiSelector())`,
		`new UiSelector().text("open`,
		`new UiSelector().clickable(maybe)`,
		`new UiSelector().textMatches("(?=a)b")`,
		`//xpath`,
	} {
		if _, err := parseUiSelector(src); err == nil {
			t.Errorf("%s: expected an error", src)
		}
	}
}

func TestFindElementOverDump(t *testing.T) {
	c, f, _ := newTestClient(t)
	find := func(q string) *uiautomator2.Element {
		t.Helper()
		e, err := c.FindElement(uiautomator2.StrategyUIAutomator, q)
		if err != nil {
			return nil
		}
		return e
	}
	// Tier queries the driver builds for `tapOn: Form`.
	if find(`new UiSelector().text("Form").clickable(true)`) != nil {
		t.Error("the Form label is not clickable; its button is")
	}
	e := find(`new UiSelector().text("Form")`)
	if e == nil {
		t.Fatal("Form not found")
	}
	if txt, _ := e.Text(); txt != "Form" {
		t.Errorf("text = %q", txt)
	}
	if r, _ := e.Rect(); r.Y != 342 {
		t.Errorf("rect = %+v", r)
	}
	for _, re := range core.UiSelectorTextTiers("sample home", false) {
		for _, body := range re {
			if strings.HasPrefix(body, ".textMatches") && find(`new UiSelector()`+body) == nil {
				t.Errorf("case-insensitive %s missed Sample Home", body)
			}
		}
	}
	// Compose testTag (testTagsAsResourceId) is the resource-id.
	if find(`new UiSelector().resourceId("nav_form").clickable(true)`) == nil {
		t.Error("testTag nav_form not found as a resource id")
	}
	if find(`new UiSelector().resourceIdMatches("(?ims)(?:.*/)?(?:nav_list)")`) == nil {
		t.Error("resourceIdMatches nav_list missed")
	}
	if find(`new UiSelector().text("Form").enabled(false)`) != nil {
		t.Error("Form is enabled")
	}
	if _, err := c.FindElement(uiautomator2.StrategyClassName, "div"); !isUnsupported(err) {
		t.Errorf("CSS find: %v", err)
	}
	// Several queries share one dump; asking one again reads a new one.
	before := f.dumps
	find(`new UiSelector().text("Sample Home")`)
	find(`new UiSelector().text("Sample Home")`)
	if got := f.dumps - before; got != 1 {
		t.Errorf("repeat query read %d dumps, want 1", got)
	}

	// Click taps the centre and drops the cache.
	if err := e.Click(); err != nil {
		t.Fatal(err)
	}
	sent := f.sent()
	if last := sent[len(sent)-1]; last != "input tap 540 368" {
		t.Errorf("click sent %q", last)
	}
	if c.snap != nil {
		t.Error("click kept the cached dump")
	}
}

func TestDriverAssertAndTapOnDump(t *testing.T) {
	c, f, raw := newTestClient(t)
	drv := uia2New(c, raw)
	res := drv.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Sample Home"}})
	if !res.Success {
		t.Fatalf("assertVisible: %s %v", res.Message, res.Error)
	}
	res = drv.Execute(&flow.TapOnStep{Selector: flow.Selector{Text: "Form"}})
	if !res.Success {
		t.Fatalf("tapOn: %s %v", res.Message, res.Error)
	}
	sent := f.sent()
	if last := sent[len(sent)-1]; !strings.HasPrefix(last, "input tap ") {
		t.Errorf("tap sent %q", last)
	}
	start := time.Now()
	res = drv.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Nope"}, BaseStep: flow.BaseStep{TimeoutMs: 300}})
	if res.Success {
		t.Error("missing text asserted visible")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("not-found took %s", time.Since(start))
	}
}

func TestShellShim(t *testing.T) {
	c, f, raw := newTestClient(t)
	sh := NewShell(raw, c)
	must := func(cmd string) string {
		t.Helper()
		out, err := sh.Shell(cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		return out
	}
	const app = "dev.maestrorunner.sample"
	if out := must("pidof " + app + " || true"); out == "" {
		t.Error("pidof of the running app should report a pid")
	}
	if out := must("pidof other.app || true"); out != "" {
		t.Errorf("pidof of another app = %q", out)
	}
	if out := must("dumpsys window InputMethod"); !strings.Contains(out, "mInputShown=false") {
		t.Errorf("InputMethod = %q", out)
	}
	if out := must("dumpsys display"); out != "mCurrentOrientation=1\n" {
		t.Errorf("dumpsys display = %q", out)
	}
	if out := must("cmd uimode night"); !strings.HasPrefix(out, "Night mode: no") {
		t.Errorf("night = %q", out)
	}
	must("input swipe 1 2 3 4 300")
	must("input keyevent 66")
	must("input text 'a%sb'")
	must("settings put system user_rotation 3")
	must("am start-foreground-service --user 0 -n io.appium.settings/.LocationService --es latitude 52.1 --es longitude 21.5")
	must("cmd uimode night yes")
	must("wm size")
	deep := `am start -a android.intent.action.VIEW -d 'myapp://x?a=1&b=2'`
	must(deep)
	if raw.cmds[len(raw.cmds)-1] != deep {
		t.Errorf("deep link reached adb as %q", raw.cmds[len(raw.cmds)-1])
	}
	for _, cmd := range []string{
		"cmd statusbar expand-notifications",
		"cmd connectivity airplane-mode enable",
		"am start -a android.intent.action.VIEW -d 'https://example.com'",
		"screenrecord /sdcard/x.mp4 </dev/null >/dev/null 2>&1 &",
		"dumpsys package a.b | grep x",
	} {
		if _, err := sh.Shell(cmd); !isUnsupported(err) {
			t.Errorf("%s: want unsupported, got %v", cmd, err)
		}
	}
	check := `dumpsys activity activities | grep -cE 'Hist .* u[0-9]+ dev\.maestrorunner\.sample/'; dumpsys window windows | grep -cE 'y'; true`
	if out := must(check); strings.Fields(out)[0] != "1" || len(strings.Fields(out)) != 2 {
		t.Errorf("clear check = %q", out)
	}
	if out := must(`dumpsys activity activities | grep -cE 'other\.app/'; true`); out != "0\n" {
		t.Errorf("clear check of another app = %q", out)
	}
	// Stopping or clearing another app leaves the running one alone.
	must("am force-stop other.app")
	must("pm clear other.app")
	if strings.Contains(strings.Join(f.sent(), "\n"), "am force-stop other.app") {
		t.Error("force-stop of a package that is not running reached the socket")
	}
	must("pm clear " + app) // stops via the socket first
	if out := must("pidof " + app + " || true"); out != "" {
		t.Errorf("pidof after stop = %q", out)
	}
	if out := must(check); strings.Fields(out)[0] != "0" {
		t.Errorf("clear check after stop = %q", out)
	}
	must("am force-stop " + app) // nothing running: fine

	got := strings.Join(f.sent(), "\n")
	for _, want := range []string{"input swipe 1 2 3 4 300", "input key 66", `input text "a b"`, "rotate 270",
		"location set 52.1 21.5", "night yes", "am force-stop " + app} {
		if !strings.Contains(got, want) {
			t.Errorf("socket did not get %q:\n%s", want, got)
		}
	}
	rawGot := strings.Join(raw.cmds, "\n")
	for _, want := range []string{"wm size", "pm clear " + app, "pm clear other.app"} {
		if !strings.Contains(rawGot, want) {
			t.Errorf("adb did not get %q:\n%s", want, rawGot)
		}
	}
}

func TestLauncherFromInstalledAPK(t *testing.T) {
	apk, err := filepath.Abs(filepath.Join("..", "..", "..", "drivers", "android", "settings_apk-debug.apk"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(apk); err != nil {
		t.Skip("bundled settings APK not present")
	}
	run, err := os.MkdirTemp("", "apkr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	t.Setenv("APKSIM_RUN_DIR", run)
	dir := filepath.Join(run, "inst", "data", "app", "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(apk, filepath.Join(dir, "base.apk")); err != nil {
		t.Fatal(err)
	}
	raw := &rawShell{out: map[string]string{"pm path io.appium.settings": "package:/data/app/x/base.apk\n"}}
	c := NewClient(apksim.NewClient("inst"), raw)
	comp, err := c.launcher("io.appium.settings")
	if err != nil {
		t.Fatal(err)
	}
	if comp != "io.appium.settings/io.appium.settings.Settings" {
		t.Errorf("launcher = %q", comp)
	}
	if _, err := c.launcher("io.appium.settings"); err != nil || len(raw.cmds) != 1 {
		t.Errorf("launcher not cached: %v %v", err, raw.cmds)
	}
}

func TestIntentExtrasAndFingerPath(t *testing.T) {
	got := intentExtras(map[string]interface{}{"b": true, "a": "x y", "n": 3.0})
	if got != ` --es 'a' 'x y' --ez 'b' true --ei 'n' 3` {
		t.Errorf("extras = %q", got)
	}
	x1, y1, x2, y2, err := fingerPath(uiautomator2.NewRect(0, 0, 100, 200), "up", 0.5)
	if err != nil || x1 != 50 || y1 != 150 || x2 != 50 || y2 != 50 {
		t.Errorf("up path = %d,%d -> %d,%d %v", x1, y1, x2, y2, err)
	}
}

func uia2New(c *Client, raw *rawShell) *uia2driver.Driver {
	info := &core.PlatformInfo{Platform: "android", ScreenWidth: 1080, ScreenHeight: 2400}
	d := uia2driver.New(c, info, NewShell(raw, c))
	d.SetFindTimeout(2000)
	return d
}

func TestInputTextDecoding(t *testing.T) {
	for in, want := range map[string]string{
		`input text 'a  b'`:       "a  b",
		`input text hello%sworld`: "hello world",
		`input text a\ b\\c`:      `a b\c`,
		`input text "x\y"`:        `x\y`,
	} {
		if got := inputText(in); got != want {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
}

func TestClipAndTextAtResizedField(t *testing.T) {
	r := clip(uiautomator2.ElementRect{X: 0, Y: 2300, Width: 100, Height: 300}, 1080, 2400)
	if r.Y != 2300 || r.Height != 100 {
		t.Errorf("clip = %+v", r)
	}
	if x, y := center(r); x != 50 || y != 2350 {
		t.Errorf("centre = %d,%d", x, y)
	}
	c, _, _ := newTestClient(t)
	// The Basics button is 42,159-1038,285; a field that moved a little is
	// still found by most of its area.
	got, err := c.textAt(uiautomator2.ElementRect{X: 485, Y: 195, Width: 111, Height: 60}, "android.widget.TextView")
	if err != nil || got != "Basics" {
		t.Errorf("textAt resized = %q %v", got, err)
	}
	if _, err := c.textAt(uiautomator2.ElementRect{X: 0, Y: 2000, Width: 10, Height: 10}, "android.widget.TextView"); err == nil {
		t.Error("textAt of nothing should fail")
	}
}

func TestPartlyOffScreenElementKeepsRealBounds(t *testing.T) {
	c, f, _ := newTestClient(t)
	c.dispW, c.dispH = 1080, 2400
	// A row whose lower half is below the display.
	e := c.newElement(&uia2driver.ParsedElement{
		Text:      "Item 30",
		ClassName: "android.widget.TextView",
		Bounds:    core.Bounds{X: 0, Y: 2300, Width: 1080, Height: 200},
	})
	r, err := e.Rect()
	if err != nil {
		t.Fatal(err)
	}
	if r.Y != 2300 || r.Height != 200 {
		t.Errorf("reported rect = %+v, want the real 0,2300 1080x200", r)
	}
	if err := e.Click(); err != nil {
		t.Fatal(err)
	}
	sent := f.sent()
	if last := sent[len(sent)-1]; last != "input tap 540 2350" {
		t.Errorf("click sent %q, want the centre of the on-screen part", last)
	}
}

// A stale cached launcher makes `am start` fail: the launcher is resolved
// again from the APK and the start retried once with the new component. A
// launcher that resolves the same is not retried.
func TestLaunchAppRetriesWithFreshLauncher(t *testing.T) {
	apk, err := filepath.Abs(filepath.Join("..", "..", "..", "drivers", "android", "settings_apk-debug.apk"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(apk); err != nil {
		t.Skip("bundled settings APK not present")
	}
	run, err := os.MkdirTemp("", "apkr")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(run) }()
	t.Setenv("APKSIM_RUN_DIR", run)
	dir := filepath.Join(run, "inst", "data", "app", "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(apk, filepath.Join(dir, "base.apk")); err != nil {
		t.Fatal(err)
	}
	const (
		app   = "io.appium.settings"
		stale = app + "/" + app + ".Gone"
		fresh = app + "/" + app + ".Settings"
	)
	raw := &rawShell{out: map[string]string{
		"pm path " + app:          "package:/data/app/x/base.apk\n",
		"am start -W -n " + stale: "Error: Activity class {" + stale + "} does not exist.\n",
		"am start -W -n " + fresh: "Error: still broken\n",
	}}
	c := NewClient(apksim.NewClient("inst"), raw)
	c.launchers[app] = stale
	err = c.LaunchApp(app, nil)
	if err == nil || !strings.Contains(err.Error(), "still broken") {
		t.Errorf("err = %v, want the retry's error", err)
	}
	starts := func() []string {
		raw.mu.Lock()
		defer raw.mu.Unlock()
		var out []string
		for _, cmd := range raw.cmds {
			if strings.HasPrefix(cmd, "am start") {
				out = append(out, cmd)
			}
		}
		return out
	}
	if got := starts(); len(got) != 2 || !strings.HasSuffix(got[1], fresh) {
		t.Errorf("am starts = %v, want the stale one then %s", got, fresh)
	}

	// Same component after re-resolving: no pointless second start.
	raw.mu.Lock()
	raw.cmds = nil
	raw.mu.Unlock()
	if err := c.LaunchApp(app, nil); err == nil {
		t.Error("a failing start should fail")
	}
	if got := starts(); len(got) != 1 {
		t.Errorf("am starts = %v, want one", got)
	}
}

func TestHasAppWindow(t *testing.T) {
	win := func(title, name string) apksim.Window { return apksim.Window{Title: title, Name: name} }
	for _, tc := range []struct {
		name string
		wins []apksim.Window
		want bool
	}{
		{"title", []apksim.Window{win("a.b/a.b.Main", "")}, true},
		{"bare package title", []apksim.Window{win("a.b", "")}, true},
		{"name when untitled", []apksim.Window{win("", "a.b/a.b.Main/android.view.ViewRootImpl@1")}, true},
		{"package prefix only", []apksim.Window{win("a.bc/a.bc.Main", "")}, false},
		{"untitled window of another app", []apksim.Window{win("", "x.y/x.y.Main/ViewRootImpl@2")}, false},
		{"untitled, unnamed", []apksim.Window{win("", "")}, false},
		{"none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasAppWindow(&apksim.ViewDump{Windows: tc.wins}, "a.b"); got != tc.want {
				t.Errorf("hasAppWindow = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFingerPathStaysInArea(t *testing.T) {
	area := uiautomator2.NewRect(10, 20, 100, 200) // x 10..109, y 20..219
	for _, dir := range []string{"up", "down", "left", "right"} {
		x1, y1, x2, y2, err := fingerPath(area, dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range [][2]int{{x1, y1}, {x2, y2}} {
			if p[0] < 10 || p[0] > 109 || p[1] < 20 || p[1] > 219 {
				t.Errorf("%s: point %v outside the area", dir, p)
			}
		}
	}
	if _, _, _, _, err := fingerPath(area, "diagonal", 1); err == nil {
		t.Error("unknown direction accepted")
	}
}

// The executor and cli find these by type assertion, so the embedding has to
// keep them.
func TestDriverNameAndOptionalInterfaces(t *testing.T) {
	c, _, raw := newTestClient(t)
	var d core.Driver = New(c.sock, raw, &core.PlatformInfo{Platform: "android"})
	if n, ok := d.(interface{ DriverName() string }); !ok || n.DriverName() != "apksim" {
		t.Errorf("DriverName not reachable on %T", d)
	}
	if _, ok := d.(core.TypingFrequencyConfigurer); !ok {
		t.Error("core.TypingFrequencyConfigurer lost")
	}
	rec, ok := d.(core.ScreenRecorder)
	if !ok {
		t.Fatal("core.ScreenRecorder lost")
	}
	if err := rec.StartScreenRecording(); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Errorf("StartScreenRecording = %v", err)
	}
	if len(raw.cmds) != 0 {
		t.Errorf("recording reached adb: %q", raw.cmds)
	}
}

func TestPermissionChangesStayInTheShim(t *testing.T) {
	c, _, raw := newTestClient(t)
	sh := NewShell(raw, c)
	for _, cmd := range []string{
		"pm grant a.b android.permission.CAMERA",
		"pm revoke a.b android.permission.CAMERA",
	} {
		if out, err := sh.Shell(cmd); out != "" || err != nil {
			t.Errorf("%s = %q, %v", cmd, out, err)
		}
	}
	if len(raw.cmds) != 0 {
		t.Errorf("reached adb: %q", raw.cmds)
	}
}

// launchApp of a missing app fails with the reason, not with the shared
// driver's last resort (monkey) being unsupported.
func TestLaunchAppReportsWhyItFailed(t *testing.T) {
	c, _, raw := newTestClient(t)
	res := uia2New(c, raw).Execute(&flow.LaunchAppStep{AppID: "a.b"})
	if res.Success {
		t.Fatal("launching a missing app succeeded")
	}
	if msg := fmt.Sprint(res.Message, res.Error); !strings.Contains(msg, "a.b is not installed") {
		t.Errorf("message = %q", msg)
	}
}

// The driver's shell launch must not turn a failed LaunchApp into a success.
func TestShellLaunchReportsLaunchFailure(t *testing.T) {
	c, _, raw := newTestClient(t)
	sh := NewShell(raw, c)
	c.launchErr = errors.New("no drawn window")
	for _, cmd := range []string{
		"cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER a.b | tail -n 1",
		"am start-activity -W -n a.b/.Main -a android.intent.action.MAIN",
		"monkey -p a.b --pct-syskeys 0 -c android.intent.category.LAUNCHER 1",
	} {
		if _, err := sh.Shell(cmd); !errors.Is(err, c.launchErr) {
			t.Errorf("%s = %v, want the launch error", cmd, err)
		}
	}
	if len(raw.cmds) != 0 {
		t.Errorf("reached adb: %q", raw.cmds)
	}
	raw.out["getprop ro.build.version.sdk"] = "37"
	for _, args := range []map[string]any{nil, {"k": "v"}} {
		res := uia2New(c, raw).Execute(&flow.LaunchAppStep{AppID: "a.b", Arguments: args})
		if res.Success {
			t.Errorf("launch with arguments %v reported success", args)
		}
	}
}

func TestStartFailedOutput(t *testing.T) {
	for out, want := range map[string]bool{
		"Starting: Intent { cmp=a.b/.ErrorActivity }\nStatus: ok\nActivity: a.b/.ErrorActivity\n":    false,
		"Starting: Intent { cmp=a.b/a.b.ExceptionList }\nStatus: ok\n":                               false,
		"Starting: Intent { cmp=a.b/.Main }\nError: Activity class {a.b/a.b.Main} does not exist.\n": true,
		"Error type 3\n": true,
		"\nException occurred while executing 'start':\njava.lang.SecurityException: Permission Denial": true,
		"java.lang.IllegalStateException: no process\n":                                                 true,
	} {
		if got := reStartFailed.MatchString(out); got != want {
			t.Errorf("failed(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestUnsupportedSelectorWarnsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	if err := logger.Init(path); err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	c, _, _ := newTestClient(t)
	for range 3 {
		if _, err := c.FindElement(uiautomator2.StrategyUIAutomator, `new UiSelector().textMatches("(?!a)b")`); err == nil {
			t.Fatal("lookahead accepted")
		}
	}
	if _, err := c.FindElement(uiautomator2.StrategyXPath, "//x"); err == nil {
		t.Fatal("xpath accepted")
	}
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(log), "assertNotVisible is not reliable"); got != 2 {
		t.Errorf("%d warnings, want one per selector:\n%s", got, log)
	}
}

func TestSendKeysNeedsFocus(t *testing.T) {
	c, f, _ := newTestClient(t)
	form, err := os.ReadFile(filepath.Join("..", "..", "apksim", "testdata", "dump_form.json"))
	if err != nil {
		t.Fatal(err)
	}
	field := func(y int) *uiautomator2.Element {
		return c.newElement(&uia2driver.ParsedElement{
			ClassName: "android.widget.EditText",
			Bounds:    core.Bounds{X: 42, Y: y, Width: 996, Height: 168},
		})
	}
	typed := func() bool { return strings.Contains(strings.Join(f.sent(), "\n"), "input text") }

	// The home screen has nothing focused: type anyway.
	if err := field(305).SendKeys("x"); err != nil || !typed() {
		t.Errorf("nothing focused: err %v, typed %v", err, typed())
	}
	// The form's name field keeps the focus when the password field is tapped.
	f.mu.Lock()
	f.dump, f.lines = form, nil
	f.mu.Unlock()
	if err := field(305).SendKeys("secret"); err == nil || typed() {
		t.Errorf("focus stayed elsewhere: err %v, typed %v", err, typed())
	}
	if err := field(137).SendKeys("Ada"); err != nil || !typed() {
		t.Errorf("focused field: err %v, typed %v", err, typed())
	}
}
