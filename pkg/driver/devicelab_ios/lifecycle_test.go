package devicelab_ios

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// fakeLaunch replaces simctlEnv for one test and records the launch.
func fakeLaunch(t *testing.T, fail error) *[]string {
	t.Helper()
	var got []string
	orig := simctlEnv
	simctlEnv = func(env []string, args ...string) (string, error) {
		got = append([]string{}, args...)
		for _, e := range env {
			if strings.HasPrefix(e, "SIMCTL_CHILD_") {
				got = append(got, e)
			}
		}
		return "", fail
	}
	t.Cleanup(func() { simctlEnv = orig })
	return &got
}

func TestLaunchAppOrder(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	launched := fakeLaunch(t, nil)
	res := d.Execute(&flow.LaunchAppStep{
		AppID:         "com.example",
		ClearKeychain: true,
		Permissions:   map[string]string{"camera": "deny", "location": "unset"},
		Arguments:     map[string]any{"b": 2, "a": "x"},
		Environment:   map[string]string{"MODE": "test"},
	})
	if !res.Success {
		t.Fatal(res.Message)
	}
	want := []string{
		"privacy SIM-1 reset all com.example",
		"privacy SIM-1 revoke camera com.example",
		"keychain SIM-1 reset",
		"terminate SIM-1 com.example",
	}
	if strings.Join(sl.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("simctl calls:\n%s\nwant:\n%s", strings.Join(sl.calls, "\n"), strings.Join(want, "\n"))
	}
	if strings.Join(*launched, " ") != "launch --terminate-running-process SIM-1 com.example -a x -b 2 SIMCTL_CHILD_MODE=test" {
		t.Fatalf("launch = %v", *launched)
	}
	if d.appID != "com.example" {
		t.Fatal("launchApp should set the app id")
	}
}

func TestLaunchAppDefaultsAndErrors(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	fakeLaunch(t, errBoom)
	if res := d.Execute(&flow.LaunchAppStep{}); res.Success {
		t.Fatal("no app id should fail")
	}
	res := d.Execute(&flow.LaunchAppStep{AppID: "com.x"})
	if res.Success {
		t.Fatal("launch error should fail")
	}
	if !sl.has("privacy SIM-1 grant all com.x") {
		t.Fatalf("default all:allow missing: %v", sl.calls)
	}
	// A reset would lose grants that simctl cannot give back (contacts, notifications).
	if sl.has("privacy SIM-1 reset") {
		t.Fatalf("default all:allow must not reset permissions: %v", sl.calls)
	}
}

// stopApp: false launches without --terminate-running-process: Maestro's
// plain `simctl launch` brings a running app to the front, not a fresh start.
func TestLaunchAppStopAppFalseKeepsRunningApp(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	launched := fakeLaunch(t, nil)
	res := d.Execute(&flow.LaunchAppStep{AppID: "com.x", StopApp: boolp(false)})
	if !res.Success {
		t.Fatal(res.Message)
	}
	if got := strings.Join(*launched, " "); got != "launch SIM-1 com.x" {
		t.Fatalf("launch = %q", got)
	}
	if sl.has("terminate") {
		t.Fatal("stopApp: false must not terminate")
	}
}

func TestStopApp(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	if res := d.Execute(&flow.StopAppStep{}); res.Success {
		t.Fatal("no app should fail")
	}
	d.SetAppID("com.x")
	sl.fail["terminate"] = errors.New("found nothing to terminate")
	if res := d.Execute(&flow.KillAppStep{}); !res.Success {
		t.Fatal("not running counts as stopped")
	}
	sl.fail["terminate"] = errBoom
	if res := d.Execute(&flow.StopAppStep{AppID: "com.y"}); res.Success {
		t.Fatal("real error should fail")
	}
}

func makeApp(t *testing.T) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "My.app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Info.plist"), []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "My"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestClearStateReinstallsFromCachedCopy(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	defer d.Close()
	app := makeApp(t)
	sl.answers["get_app_container SIM-1 com.x app"] = app + "\n"
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); !res.Success {
		t.Fatal(res.Message)
	}
	first := d.stagedApps["com.x"].path
	if !pathExists(filepath.Join(first, "Info.plist")) || !sl.has("install SIM-1 "+first) || !sl.has("uninstall SIM-1 com.x") {
		t.Fatalf("calls = %v", sl.calls)
	}
	// Same build: the copy is reused.
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); !res.Success || d.stagedApps["com.x"].path != first {
		t.Fatal("copy should be reused")
	}
	// A new build: a fresh copy.
	if err := os.WriteFile(filepath.Join(app, "My"), []byte("binary v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); !res.Success || d.stagedApps["com.x"].path == first {
		t.Fatal("new build should be staged again")
	}
	if pathExists(first) {
		t.Fatal("old copy should be removed")
	}
}

func TestClearStateErrors(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	if res := d.Execute(&flow.ClearStateStep{}); res.Success {
		t.Fatal("no app id")
	}
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.none"}); res.Success {
		t.Fatal("not installed")
	}
	sl.answers["get_app_container SIM-1 com.x app"] = makeApp(t)
	sl.fail["uninstall"] = errBoom
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); res.Success {
		t.Fatal("uninstall error")
	}
	delete(sl.fail, "uninstall")
	sl.fail["install"] = errBoom
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); res.Success {
		t.Fatal("install error")
	}
	d.Close()
}

func TestFastClearState(t *testing.T) {
	t.Setenv(fastClearStateEnv, "1")
	d, _, sl := newTestDriver(t, nil)
	data := t.TempDir()
	for _, f := range []string{containerMetadata, "Documents/db.sqlite", "Library/Preferences/p.plist"} {
		p := filepath.Join(data, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	sl.answers["get_app_container SIM-1 com.x data"] = data
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); !res.Success {
		t.Fatal(res.Message)
	}
	if !pathExists(filepath.Join(data, containerMetadata)) || pathExists(filepath.Join(data, "Documents/db.sqlite")) ||
		!pathExists(filepath.Join(data, "tmp")) {
		t.Fatal("wipe kept the wrong things")
	}
	if !sl.has("privacy SIM-1 reset all com.x") || sl.has("uninstall") {
		t.Fatalf("calls = %v", sl.calls)
	}
	// The preferences daemon restarts after the app stops and before the
	// wipe, or the app's UserDefaults survive in its cache.
	kill := "spawn SIM-1 launchctl kill SIGKILL user/foreground/com.apple.cfprefsd.xpc.daemon"
	if order := callOrder(sl, "terminate SIM-1 com.x", kill, "privacy SIM-1"); order != "" {
		t.Fatalf("%s; calls = %v", order, sl.calls)
	}
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.none"}); res.Success {
		t.Fatal("missing container should fail")
	}
	if err := wipeDataContainer(filepath.Join(data, "missing")); err == nil {
		t.Fatal("missing dir should fail")
	}
}

// callOrder is "" when each prefix's first call comes after the previous
// one's, else what went wrong.
func callOrder(sl *simctlLog, prefixes ...string) string {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	last := -1
	for _, p := range prefixes {
		at := -1
		for i, c := range sl.calls {
			if strings.HasPrefix(c, p) {
				at = i
				break
			}
		}
		if at < 0 {
			return "no call " + p
		}
		if at < last {
			return p + " came too early"
		}
		last = at
	}
	return ""
}

func TestRestartPrefsDaemon(t *testing.T) {
	user := "spawn SIM-1 launchctl kill SIGKILL user/foreground/com.apple.cfprefsd.xpc.daemon"
	system := "spawn SIM-1 launchctl kill SIGKILL system/com.apple.cfprefsd.xpc.daemon"

	d, _, sl := newTestDriver(t, nil)
	if err := d.restartPrefsDaemon(); err != nil || !sl.has(user) || sl.has(system) {
		t.Fatalf("err = %v, calls = %v", err, sl.calls)
	}

	// A runtime without user/foreground falls back to the system domain.
	d, _, sl = newTestDriver(t, nil)
	sl.fail[user] = errBoom
	if err := d.restartPrefsDaemon(); err != nil || !sl.has(system) {
		t.Fatalf("err = %v, calls = %v", err, sl.calls)
	}

	// Neither works: the fast clear fails rather than keep the old values.
	sl.fail[system] = errBoom
	if err := d.restartPrefsDaemon(); err == nil || !strings.Contains(err.Error(), "UserDefaults") {
		t.Fatalf("err = %v", err)
	}
	t.Setenv(fastClearStateEnv, "1")
	sl.answers["get_app_container SIM-1 com.x data"] = t.TempDir()
	if res := d.Execute(&flow.ClearStateStep{AppID: "com.x"}); res.Success {
		t.Fatal("fast clearState passed without restarting cfprefsd")
	}

	// A daemon that is not running holds no cache.
	d, _, _ = newTestDriver(t, nil)
	d.runSimctlWithin = func(time.Duration, ...string) (string, error) {
		return "Could not kill service: 3: No such process", errBoom
	}
	if err := d.restartPrefsDaemon(); err != nil {
		t.Fatalf("not running should count as restarted: %v", err)
	}
}

func TestKeychainAndPermissions(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	d.SetAppID("com.x")
	if res := d.Execute(&flow.ClearKeychainStep{}); !res.Success {
		t.Fatal(res.Message)
	}
	sl.fail["keychain"] = errBoom
	if res := d.Execute(&flow.ClearKeychainStep{}); res.Success {
		t.Fatal("keychain error should fail")
	}
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"photos": "allow", "notifications": "allow"}}); !res.Success {
		t.Fatal(res.Message)
	}
	if !sl.has("privacy SIM-1 grant photos com.x") {
		t.Fatalf("calls = %v", sl.calls)
	}
	if res := d.Execute(&flow.SetPermissionsStep{}); res.Success {
		t.Fatal("empty permissions should fail")
	}
	sl.fail["privacy"] = errBoom
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"camera": "allow"}}); res.Success {
		t.Fatal("privacy error should fail")
	}
	d.SetAppID("")
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"camera": "allow"}}); res.Success {
		t.Fatal("no app id should fail")
	}
}

func TestOpenLinkAndLocation(t *testing.T) {
	d, fa, sl := newTestDriver(t, nil)
	if res := d.Execute(&flow.OpenLinkStep{Link: "app://home"}); !res.Success || !sl.has("openurl SIM-1 app://home") {
		t.Fatalf("res = %+v calls = %v", res, sl.calls)
	}
	if len(fa.sent("settle")) != 1 {
		t.Fatal("openLink should settle")
	}
	if res := d.Execute(&flow.OpenBrowserStep{}); res.Success {
		t.Fatal("empty link should fail")
	}
	if res := d.Execute(&flow.SetLocationStep{Latitude: "52.5", Longitude: "13.4"}); !res.Success || !sl.has("location SIM-1 set 52.500000,13.400000") {
		t.Fatalf("res = %+v calls = %v", res, sl.calls)
	}
	for _, s := range []*flow.SetLocationStep{{Latitude: "x", Longitude: "1"}, {Latitude: "1", Longitude: "y"}} {
		if res := d.Execute(s); res.Success {
			t.Fatalf("%+v should fail", s)
		}
	}
	sl.fail["openurl"] = errBoom
	sl.fail["location"] = errBoom
	if res := d.Execute(&flow.OpenLinkStep{Link: "x://"}); res.Success {
		t.Fatal("openurl error")
	}
	if res := d.Execute(&flow.SetLocationStep{Latitude: "1", Longitude: "1"}); res.Success {
		t.Fatal("location error")
	}
}

func TestOrientationAndDarkMode(t *testing.T) {
	appearance := "light"
	d, fa, _ := newTestDriver(t, func(cmd string, a Args) (*Response, error) {
		if cmd != "device" {
			return ok(nil), nil
		}
		if a.Action == "orientation" {
			return ok(&Payload{Orientation: "landscape"}), nil
		}
		if a.Value != "" && a.Value != "stuck" {
			appearance = a.Value
		}
		return ok(&Payload{Appearance: appearance}), nil
	})
	if res := d.Execute(&flow.SetOrientationStep{Orientation: "LANDSCAPE_LEFT"}); !res.Success {
		t.Fatal(res.Message)
	}
	if v := fa.sent("device")[0].Value; v != "landscape_left" {
		t.Fatalf("orientation value = %q", v)
	}
	if res := d.Execute(&flow.AssertLightModeStep{}); !res.Success {
		t.Fatal(res.Message)
	}
	if res := d.Execute(&flow.ToggleDarkModeStep{}); !res.Success || appearance != "dark" {
		t.Fatalf("toggle: %+v %s", res, appearance)
	}
	if res := d.Execute(&flow.AssertDarkModeStep{}); !res.Success {
		t.Fatal(res.Message)
	}
	if res := d.Execute(&flow.AssertLightModeStep{}); res.Success {
		t.Fatal("light assert in dark mode should fail")
	}
	if res := d.Execute(&flow.SetDarkModeStep{Enabled: false}); !res.Success || appearance != "light" {
		t.Fatal("set light")
	}
}

func TestDarkModeErrors(t *testing.T) {
	d, _, _ := newTestDriver(t, func(cmd string, a Args) (*Response, error) {
		if a.Action == "orientation" {
			return nil, errBoom
		}
		return ok(&Payload{}), nil // no appearance
	})
	if res := d.Execute(&flow.SetOrientationStep{Orientation: "portrait"}); res.Success {
		t.Fatal("orientation error")
	}
	for _, s := range []flow.Step{&flow.SetDarkModeStep{Enabled: true}, &flow.ToggleDarkModeStep{}, &flow.AssertDarkModeStep{}} {
		if res := d.Execute(s); res.Success {
			t.Errorf("%T with no appearance should fail", s)
		}
	}
	d2, _, _ := newTestDriver(t, func(string, Args) (*Response, error) { return ok(&Payload{Appearance: "light"}), nil })
	if res := d2.Execute(&flow.SetDarkModeStep{Enabled: true}); res.Success || !strings.Contains(res.Message, "light mode") {
		t.Fatalf("set that did not apply should fail: %+v", res)
	}
}

func TestAddMedia(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	if res := d.Execute(&flow.AddMediaStep{Files: []string{"/nope/x.png"}}); res.Success {
		t.Fatal("missing file should fail")
	}
	img := filepath.Join(t.TempDir(), "a.png")
	_ = os.WriteFile(img, []byte("x"), 0o644)
	if res := d.Execute(&flow.AddMediaStep{Files: []string{img}}); !res.Success || !sl.has("addmedia SIM-1 "+img) {
		t.Fatalf("res = %+v calls = %v", res, sl.calls)
	}
	sl.fail["addmedia"] = errBoom
	before := len(sl.calls)
	if res := d.Execute(&flow.AddMediaStep{Files: []string{img}}); res.Success || !strings.Contains(res.Message, "did not finish (2 attempts") {
		t.Fatalf("addmedia error: %+v", res)
	}
	if tries := len(sl.calls) - before; tries != 2 {
		t.Errorf("addmedia tried %d times, want 2", tries)
	}
	if res := d.Execute(&flow.AddMediaStep{}); res.Success {
		t.Fatal("no files should fail")
	}
}

func TestApplySimulatorPrefsDisabled(t *testing.T) {
	t.Setenv(SimPrefsEnv, "0")
	ApplySimulatorPrefs("SIM-1") // must not run simctl
	ApplySimulatorPrefs("")
}

// The prefs a run sets are put back when it ends (#214): a value the user
// had is written back, a key that was not set is deleted, and a pref that
// already had its value is neither written nor restored.
func TestSimulatorPrefsAreRestored(t *testing.T) {
	prefs := map[string]string{
		"com.apple.Accessibility ReduceMotionEnabled": "0", // the user's own value
		"com.apple.WebUI AutoFillPasswords":           "",  // not set
	}
	var writes []string
	var mu sync.Mutex // the prefs are applied side by side
	orig := prefsSimctl
	t.Cleanup(func() { prefsSimctl = orig })
	prefsSimctl = func(args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		// spawn <udid> defaults <verb> <domain> <key> [kind value]
		verb, k := args[3], args[4]+" "+args[5]
		switch verb {
		case "read":
			if v := prefs[k]; v != "" {
				return v + "\n", nil
			}
			return "", fmt.Errorf("does not exist")
		case "write":
			prefs[k] = args[7]
		case "delete":
			prefs[k] = ""
		}
		writes = append(writes, verb+" "+k)
		return "", nil
	}

	ApplySimulatorPrefs("SIM-1")
	if prefs["com.apple.Accessibility ReduceMotionEnabled"] != "1" || prefs["com.apple.WebUI AutoFillPasswords"] != "0" {
		t.Fatalf("prefs not applied: %v", prefs)
	}
	RestoreSimulatorPrefs("SIM-1")
	if got := prefs["com.apple.Accessibility ReduceMotionEnabled"]; got != "0" {
		t.Errorf("Reduce Motion = %q after the run, want the user's 0", got)
	}
	if got := prefs["com.apple.WebUI AutoFillPasswords"]; got != "" {
		t.Errorf("AutoFill = %q after the run, want the key deleted", got)
	}

	// Already at the run's values: nothing to write, nothing to put back.
	prefs["com.apple.Accessibility ReduceMotionEnabled"] = "1"
	prefs["com.apple.WebUI AutoFillPasswords"] = "0"
	writes = nil
	ApplySimulatorPrefs("SIM-1")
	RestoreSimulatorPrefs("SIM-1")
	if len(writes) != 0 {
		t.Errorf("writes = %v, want none for prefs already set", writes)
	}
}

func TestLaunchEnvAndArgs(t *testing.T) {
	env := launchEnv(map[string]string{"B": "2", "A": "1"})
	n := len(env)
	if env[n-2] != "SIMCTL_CHILD_A=1" || env[n-1] != "SIMCTL_CHILD_B=2" {
		t.Fatalf("env tail = %v", env[n-2:])
	}
	if len(flattenArguments(nil)) != 0 {
		t.Fatal("nil args")
	}
}

// Launch arguments follow Maestro's iOS rule: a boolean keeps its key
// as written, another value gets a "-" prefix unless it already has one.
func TestFlattenArgumentsLikeMaestro(t *testing.T) {
	got := flattenArguments(map[string]any{
		"autoclear-ui-test": true,
		"cartValue":         3,
		"-cartColor":        "Orange",
		"isOnboarding":      "true", // a string, e.g. from ${ENV}
	})
	want := []string{"-cartColor", "Orange", "autoclear-ui-test", "true", "-cartValue", "3", "-isOnboarding", "true"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// all: allow and all: deny name each service next to `all`: the iOS 27
// simulator keeps `all` as one row it never reads, so the app still prompts.
func TestAllPermissionNamesEachService(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	d.SetAppID("com.x")
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"all": "allow", "camera": "deny"}}); !res.Success {
		t.Fatal(res.Message)
	}
	for _, service := range append([]string{"all"}, core.IOSAllPrivacyServices("grant")...) {
		if !sl.has("privacy SIM-1 grant " + service + " com.x") {
			t.Fatalf("grant %s missing: %v", service, sl.calls)
		}
	}
	if sl.has("privacy SIM-1 grant photos-add") {
		t.Fatalf("a grant leaves photos-add alone: %v", sl.calls)
	}
	// The named permission comes after every call of all, so it wins.
	if last := sl.calls[len(sl.calls)-1]; last != "privacy SIM-1 revoke camera com.x" {
		t.Fatalf("last call = %s", last)
	}

	sl.calls = nil
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"all": "deny"}}); !res.Success {
		t.Fatal(res.Message)
	}
	for _, service := range []string{"all", "photos", "photos-add", "location-always"} {
		if !sl.has("privacy SIM-1 revoke " + service + " com.x") {
			t.Fatalf("revoke %s missing: %v", service, sl.calls)
		}
	}

	// all: unset stays one reset.
	sl.calls = nil
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"all": "unset"}}); !res.Success {
		t.Fatal(res.Message)
	}
	if strings.Join(sl.calls, "|") != "privacy SIM-1 reset all com.x" {
		t.Fatalf("calls = %v", sl.calls)
	}
}

// A service this runtime's simctl refuses does not fail all; all fails only
// when no call went through.
func TestAllPermissionSkipsRefusedServices(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	d.SetAppID("com.x")
	sl.fail["privacy SIM-1 grant camera"] = errBoom
	sl.fail["privacy SIM-1 grant all"] = errBoom
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"all": "allow"}}); !res.Success {
		t.Fatal(res.Message)
	}
	sl.fail["privacy"] = errBoom
	if res := d.Execute(&flow.SetPermissionsStep{Permissions: map[string]string{"all": "allow"}}); res.Success {
		t.Fatal("all should fail when every call fails")
	}
}

// A link simctl would cut short is refused before simctl is asked.
func TestOpenLinkRefusesALinkTheSimulatorWouldCut(t *testing.T) {
	d, _, sl := newTestDriver(t, nil)
	long := "app://home?q=" + strings.Repeat("a", core.SimulatorOpenURLMaxBytes)
	res := d.Execute(&flow.OpenLinkStep{Link: long})
	if res.Success || !strings.Contains(res.Message, "simulator opens at most 2047") {
		t.Fatalf("got success=%v %q; want a refusal", res.Success, res.Message)
	}
	if sl.has("openurl") {
		t.Error("simctl openurl was still called")
	}
}
