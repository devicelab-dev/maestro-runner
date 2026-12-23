package apksim

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	uia2 "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

func loadDump(t *testing.T, name string) *ViewDump {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseViewDump(data)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// pageSource converts a fixture, captured from a running app, and parses
// it with the uiautomator2 page-source parser.
func pageSource(t *testing.T, name string) []*uia2.ParsedElement {
	t.Helper()
	xmlData := ToUIAutomatorXML(loadDump(t, name))
	elems, err := uia2.ParsePageSource(string(xmlData))
	if err != nil {
		t.Fatalf("ParsePageSource: %v\n%s", err, xmlData)
	}
	for _, e := range elems {
		if strings.Contains(e.ClassName, "ViewStub") {
			t.Errorf("%s: invisible node %s was kept", name, e.ClassName)
		}
		if !e.Displayed {
			t.Errorf("%s: node %s not displayed", name, e.ClassName)
		}
	}
	return elems
}

func one(t *testing.T, elems []*uia2.ParsedElement, sel flow.Selector) *uia2.ParsedElement {
	t.Helper()
	got := uia2.FilterBySelector(elems, sel)
	if len(got) != 1 {
		t.Fatalf("%+v matched %d elements", sel, len(got))
	}
	return got[0]
}

func TestFixtureHomeTestTagsAsIDs(t *testing.T) {
	elems := pageSource(t, "dump_home.json")
	one(t, elems, flow.Selector{Text: "Sample Home"})
	nav := one(t, elems, flow.Selector{ID: "nav_form"})
	if !nav.Clickable || nav.Bounds.Y != 306 || nav.Bounds.Height != 126 {
		t.Errorf("nav_form = %+v", nav)
	}
	// The button label is an unmerged child; a tap goes to the clickable parent.
	label := one(t, elems, flow.Selector{Text: "Form"})
	if click := uia2.GetClickableElement(label); click.ResourceID != "nav_form" {
		t.Errorf("clickable parent of Form = %+v", click)
	}
	if got := uia2.FilterBySelector(elems, flow.Selector{ID: "content"}); len(got) != 1 {
		t.Errorf("android:id/content matched %d", len(got))
	}
}

func TestFixtureFormCheckedAndFocus(t *testing.T) {
	elems := pageSource(t, "dump_form.json")
	if cb := one(t, elems, flow.Selector{ID: "agree_checkbox"}); !cb.Checked {
		t.Errorf("agree_checkbox should be checked: %+v", cb)
	}
	if sw := one(t, elems, flow.Selector{ID: "notify_switch"}); sw.Checked {
		t.Errorf("notify_switch should be unchecked: %+v", sw)
	}
	name := one(t, elems, flow.Selector{ID: "name_field"})
	if name.Text != "Ada" || !name.Focused {
		t.Errorf("name_field = %+v", name)
	}
	d := loadDump(t, "dump_form.json")
	if n := d.FocusedNode(); n == nil || str(n.ID) != "name_field" {
		t.Errorf("FocusedNode = %+v", n)
	}
	if !d.WindowsDrawn() {
		t.Error("fixture window is drawn")
	}
}

func TestFixtureListClippedToDisplay(t *testing.T) {
	elems := pageSource(t, "dump_list.json")
	one(t, elems, flow.Selector{ID: "long_list"})
	one(t, elems, flow.Selector{Text: "Item 11"})
	if got := uia2.FilterBySelector(elems, flow.Selector{Text: "Item 1"}); len(got) != 0 {
		t.Errorf("Item 1 is scrolled off, matched %d", len(got))
	}
	for _, e := range elems {
		if e.Bounds.Y+e.Bounds.Height > 2400 {
			t.Errorf("%q extends below the display: %+v", e.Text, e.Bounds)
		}
	}
}

func TestFixtureDialogTopWindowFirst(t *testing.T) {
	elems := pageSource(t, "dump_dialog.json")
	var order []string
	for _, e := range elems {
		if e.Text == "Confirm action" || e.Text == "Dialog Screen" {
			order = append(order, e.Text)
		}
	}
	if strings.Join(order, "|") != "Confirm action|Dialog Screen" {
		t.Errorf("order = %q, want the dialog window first", order)
	}
	ok := one(t, elems, flow.Selector{Text: "OK"})
	if ok.Bounds.X < 172 || ok.Bounds.X > 907 || ok.Bounds.Y < 953 || ok.Bounds.Y > 1447 {
		t.Errorf("OK is not inside the dialog frame: %+v", ok.Bounds)
	}
	if click := uia2.GetClickableElement(ok); !click.Clickable {
		t.Errorf("OK has no clickable parent: %+v", click)
	}
}

func TestFixtureLegacyHidesActivityBelow(t *testing.T) {
	elems := pageSource(t, "dump_legacy.json")
	in := one(t, elems, flow.Selector{ID: "legacy_input"})
	if in.ResourceID != "dev.maestrorunner.sample:id/legacy_input" {
		t.Errorf("legacy_input = %+v", in)
	}
	one(t, elems, flow.Selector{Text: "Legacy Go"})
	if got := uia2.FilterBySelector(elems, flow.Selector{Text: "Sample Home"}); len(got) != 0 {
		t.Errorf("the activity under LegacyActivity leaked into the source: %d", len(got))
	}
}

func TestToUIAutomatorXMLWindowsTopFirstAndIDs(t *testing.T) {
	sp := func(s string) *string { return &s }
	f := false
	d := &ViewDump{
		Display: Display{Width: 100, Height: 200},
		Windows: []Window{
			{Title: "a.b/.Main", Root: &Node{Class: "android.widget.FrameLayout", Bounds: []int{0, 0, 100, 200},
				Children: []*Node{
					{Class: "android.widget.TextView", Text: sp("under"), Bounds: []int{0, 0, 50, 50}, ResourceID: sp("a.b:id/title")},
					{Class: "android.widget.TextView", Text: sp("hidden"), Bounds: []int{0, 0, 50, 50}, Visibility: "INVISIBLE"},
					{Class: "android.widget.TextView", Text: sp("gone"), Bounds: []int{0, 0, 50, 50}, Shown: &f},
				}}},
			{Title: "a.b/.Main", Root: &Node{Class: "android.widget.FrameLayout", Bounds: []int{10, 50, 90, 150},
				Children: []*Node{
					{Class: "android.view.View", Virtual: true, Text: sp("dialog <&> \"ok\""), Bounds: []int{10, 50, 90, 80}, TestTag: sp("confirm")},
				}}},
		},
	}
	x := ToUIAutomatorXML(d)
	elems, err := uia2.ParsePageSource(string(x))
	if err != nil {
		t.Fatal(err)
	}
	var texts, ids []string
	for _, e := range elems {
		if e.Text != "" {
			texts = append(texts, e.Text)
		}
		if e.ResourceID != "" {
			ids = append(ids, e.ResourceID)
		}
	}
	if strings.Join(texts, "|") != `dialog <&> "ok"|under` {
		t.Errorf("texts = %q (want top window first, hidden nodes dropped)", texts)
	}
	if strings.Join(ids, "|") != "confirm|a.b:id/title" {
		t.Errorf("ids = %q", ids)
	}
	if got := uia2.FilterBySelector(elems, flow.Selector{ID: "title"}); len(got) != 1 {
		t.Errorf("id title matched %d", len(got))
	}
}

// fakeServer answers control-socket commands like apksim.
type fakeServer struct {
	path  string
	ln    net.Listener
	mu    sync.Mutex
	lines []string
	reply func(line string) string
}

func newFakeServer(t *testing.T, reply func(string) string) *fakeServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "apkim")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	p := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{path: p, ln: ln, reply: reply}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				line = strings.TrimRight(line, "\n")
				s.mu.Lock()
				s.lines = append(s.lines, line)
				s.mu.Unlock()
				_, _ = io.WriteString(c, s.reply(line))
			}(c)
		}
	}()
	return s
}

// clientAt returns a client for the socket at path.
func clientAt(path string) *Client {
	c := NewClient("test")
	c.SocketPath = path
	return c
}

func ok(payload string) string { return fmt.Sprintf("OK %d\n%s", len(payload), payload) }

func TestClientCommands(t *testing.T) {
	dump, _ := os.ReadFile(filepath.Join("testdata", "dump_home.json"))
	srv := newFakeServer(t, func(line string) string {
		switch {
		case line == "dump-views":
			return ok(string(dump))
		case line == "display":
			return ok(`{"width":1080,"height":2400,"rotation":0,"densityDpi":420}`)
		case line == "screenshot":
			return ok("\x89PNG\r\n\x1a\nxx")
		case strings.HasPrefix(line, "input key FOO"):
			return "ERR input: unknown key: FOO\n"
		default:
			return ok("done")
		}
	})
	c := clientAt(srv.path)
	ctx := context.Background()
	d, err := c.DumpViews(ctx)
	if err != nil || len(d.Windows) != 1 {
		t.Fatalf("DumpViews: %v %+v", err, d)
	}
	disp, err := c.Display(ctx)
	if err != nil || disp.Width != 1080 {
		t.Fatalf("Display: %v %+v", err, disp)
	}
	if png, err := c.Screenshot(ctx); err != nil || len(png) != 10 {
		t.Fatalf("Screenshot: %v %d", err, len(png))
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Text(ctx, `say "hi"`))
	must(c.Rotate(ctx, 90))
	must(c.SetLocation(ctx, 52.5, 13.25))
	must(c.Night(ctx, true))
	if _, err := c.Cmd(ctx, "input key FOO"); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Errorf("ERR reply → %v", err)
	}
	if err := c.Rotate(ctx, 45); err == nil {
		t.Error("rotate 45 should be refused")
	}
	srv.mu.Lock()
	got := strings.Join(srv.lines, "\n")
	srv.mu.Unlock()
	for _, want := range []string{`input text "say \"hi\""`,
		"rotate 90", "location set 52.5 13.25", "night yes", "input key FOO"} {
		if !strings.Contains(got, want) {
			t.Errorf("command %q not sent; got:\n%s", want, got)
		}
	}
}

func TestForceStopWaitsForExit(t *testing.T) {
	for _, tc := range []struct{ pkg, want string }{
		{"a.b", "am force-stop a.b"},
		{"", "quit"},
	} {
		var srv *fakeServer
		srv = newFakeServer(t, func(line string) string {
			switch line {
			case "windows":
				return ok(`{"windows":[{"activity":"a.b/.Main"}]}`)
			case tc.want:
				time.AfterFunc(50*time.Millisecond, func() { _ = srv.ln.Close() }) // removes the socket
			}
			return ok("")
		})
		c := clientAt(srv.path)
		if err := c.ForceStop(context.Background(), tc.pkg); err != nil {
			t.Errorf("ForceStop(%q): %v", tc.pkg, err)
		}
		if c.SocketExists() {
			t.Errorf("ForceStop(%q) returned before the app exited", tc.pkg)
		}
		srv.mu.Lock()
		if !strings.Contains(strings.Join(srv.lines, "\n"), tc.want) {
			t.Errorf("ForceStop(%q) sent %q, want %q", tc.pkg, srv.lines, tc.want)
		}
		srv.mu.Unlock()
	}
}

// The socket answers OK to a force-stop of any package, so an app without a
// window that stays up is another one, not a failed stop.
func TestForceStopWindowlessOtherApp(t *testing.T) {
	srv := newFakeServer(t, func(line string) string {
		if line == "windows" {
			return ok(`{"windows":[]}`)
		}
		return ok("0")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if err := clientAt(srv.path).ForceStop(ctx, "a.b"); err != nil {
		t.Errorf("ForceStop: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("waited %s for another app", d)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if !slices.Contains(srv.lines, "am force-stop a.b") {
		t.Errorf("sent %q, want a force-stop in case it is a.b", srv.lines)
	}
}

func TestIsApksim(t *testing.T) {
	for _, tc := range []struct {
		out  string
		err  error
		want bool
	}{{"1\n", nil, true}, {"\n", nil, false}, {"0\n", nil, false}, {"1", errors.New("offline"), false}} {
		sh := shellFunc(func(cmd string) (string, error) {
			if cmd != "getprop ro.droidsim" {
				t.Errorf("ran %q", cmd)
			}
			return tc.out, tc.err
		})
		if got := IsApksim(sh); got != tc.want {
			t.Errorf("IsApksim(%q, %v) = %v", tc.out, tc.err, got)
		}
	}
}

func TestClientNotRunningAndTimeout(t *testing.T) {
	c := clientAt(filepath.Join(t.TempDir(), "missing.sock"))
	if _, err := c.Cmd(context.Background(), "display"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("missing socket → %v", err)
	}
	if err := c.ForceStop(context.Background(), "a.b"); err != nil {
		t.Errorf("force-stop with nothing running should succeed: %v", err)
	}

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	srv := newFakeServer(t, func(string) string { <-block; return ok("") })
	c = clientAt(srv.path)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Cmd(ctx, "dump-views"); err == nil {
		t.Error("hung server should time out")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("ctx deadline not honoured")
	}
}

func TestInstanceFor(t *testing.T) {
	for _, tc := range []struct{ name, prop, env, want string }{
		{"property", "my-inst\n", "", "my-inst"},
		{"env when the device reports none", "\n", "forced", "forced"},
		{"property wins over env", "my-inst\n", "forced", "my-inst"},
		{"neither", "\n", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envInstance, tc.env)
			got, err := InstanceFor(shellFunc(func(cmd string) (string, error) {
				if cmd != "getprop ro.droidsim.instance" {
					t.Errorf("ran %q", cmd)
				}
				return tc.prop, nil
			}))
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Errorf("InstanceFor = %q, %v; want %q", got, err, tc.want)
			}
			if err != nil && !strings.Contains(err.Error(), "--instance") {
				t.Errorf("error without a hint: %v", err)
			}
		})
	}
}

type shellFunc func(string) (string, error)

func (f shellFunc) Shell(cmd string) (string, error) { return f(cmd) }

func TestLauncherActivity(t *testing.T) {
	apk := filepath.Join("..", "..", "drivers", "android", "settings_apk-debug.apk")
	if _, err := os.Stat(apk); err != nil {
		t.Skip("bundled settings APK not present")
	}
	got, err := LauncherActivity(apk)
	if err != nil {
		t.Fatal(err)
	}
	if got != "io.appium.settings/io.appium.settings.Settings" {
		t.Errorf("launcher = %q", got)
	}
	if _, err := LauncherActivity(filepath.Join("..", "..", "drivers", "android", "appium-uiautomator2-server-v9.11.1.apk")); err == nil {
		t.Error("an APK without a launcher should error")
	}
	if _, err := launcherFromManifest([]byte("not xml")); err == nil {
		t.Error("garbage manifest should error")
	}
}

func TestRunningPackagesAndStaleSocket(t *testing.T) {
	srv := newFakeServer(t, func(line string) string {
		if line == "windows" {
			return ok(`{"windows":[{"title":"a.b/a.b.Main","activity":"a.b/.Main"},{"title":"a.b/a.b.Main","activity":"a.b/.Main"}]}`)
		}
		return ok("")
	})
	c := clientAt(srv.path)
	ctx := context.Background()
	if pkgs, err := c.RunningPackages(ctx); err != nil || strings.Join(pkgs, ",") != "a.b" {
		t.Errorf("RunningPackages = %v %v", pkgs, err)
	}
	if !c.IsRunning(ctx, "a.b") || c.IsRunning(ctx, "c.d") {
		t.Error("IsRunning should match the windows' package only")
	}
	if err := c.ForceStop(ctx, "c.d"); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	for _, l := range srv.lines {
		if strings.HasPrefix(l, "am force-stop") {
			t.Errorf("force-stop of another package was sent: %q", l)
		}
	}
	srv.mu.Unlock()

	// A socket file nobody listens on (the app crashed hard) is not running.
	dir, err := os.MkdirTemp("", "apks")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	stale := clientAt(p)
	if !stale.SocketExists() || stale.IsRunning(ctx, "a.b") {
		t.Error("stale socket should exist on disk but not count as running")
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := stale.waitGone(wctx); err != nil {
		t.Errorf("waitGone on a stale socket: %v", err)
	}
}

// A View-based ScrollView under a toolbar (hand-made fixture): rows are
// clipped to the scroller, so a row half under the toolbar reports only its
// visible part (and is tapped there), and a row scrolled out is left out.
func TestFixtureScrolledChildClippedByScroller(t *testing.T) {
	elems := pageSource(t, "dump_scrolled.json")
	if got := uia2.FilterBySelector(elems, flow.Selector{ID: "row_gone"}); len(got) != 0 {
		t.Errorf("row scrolled out entirely matched %d", len(got))
	}
	partial := one(t, elems, flow.Selector{ID: "row_partial"})
	if partial.Bounds.Y != 200 || partial.Bounds.Height != 200 {
		t.Errorf("row_partial bounds = %+v, want y=200 h=200 (clipped under the toolbar)", partial.Bounds)
	}
	if cy := partial.Bounds.Y + partial.Bounds.Height/2; cy < 200 {
		t.Errorf("tap centre %d lands on the toolbar", cy)
	}
	if mid := one(t, elems, flow.Selector{ID: "row_middle"}); mid.Bounds.Y != 500 || mid.Bounds.Height != 200 {
		t.Errorf("row_middle bounds = %+v, want unchanged", mid.Bounds)
	}
	if bottom := one(t, elems, flow.Selector{ID: "row_bottom"}); bottom.Bounds.Y+bottom.Bounds.Height != 2400 {
		t.Errorf("row_bottom bounds = %+v, want clipped at 2400", bottom.Bounds)
	}
	one(t, elems, flow.Selector{Text: "Scrolled Screen"})
}

func TestClientRefusesOversizedReply(t *testing.T) {
	srv := newFakeServer(t, func(string) string { return "OK 68719476736\nxx" })
	c := clientAt(srv.path)
	if _, err := c.Cmd(context.Background(), "dump-views"); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("64 GiB reply length → %v, want a refusal", err)
	}
}

// testdata/windows_sample.json is a real `windows` reply captured from a
// live apksim: it has a `windows` array with
// title and activity, so IsRunning tells packages apart.
func TestRunningPackagesFromRealWindowsReply(t *testing.T) {
	reply, err := os.ReadFile(filepath.Join("testdata", "windows_sample.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := newFakeServer(t, func(line string) string {
		if line == "windows" {
			return ok(string(reply))
		}
		return ok("")
	})
	c := clientAt(srv.path)
	ctx := context.Background()
	if pkgs, err := c.RunningPackages(ctx); err != nil || strings.Join(pkgs, ",") != "dev.maestrorunner.sample" {
		t.Errorf("RunningPackages = %v %v", pkgs, err)
	}
	if !c.IsRunning(ctx, "dev.maestrorunner.sample") {
		t.Error("the app in front runs")
	}
	if c.IsRunning(ctx, "com.other.app") {
		t.Error("another package must not count as running")
	}
}
