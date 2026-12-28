package device

import (
	"net"
	"strconv"
	"strings"
	"testing"
)

// The agent bundled for apksim must come from a clean, committed checkout,
// like the normal one.
func TestBundledApksimAgentBuildIsClean(t *testing.T) {
	build, err := AgentBuildOf("../../drivers/android/" + ApksimAgentAPK)
	if err != nil {
		t.Fatalf("bundled apksim agent: %v", err)
	}
	if build == "unknown" || strings.HasSuffix(build, "-dirty") {
		t.Errorf("bundled apksim agent build is %q; bundle one built from a clean, committed checkout", build)
	}
}

func TestUseApksimAgentMarksTheDevice(t *testing.T) {
	d := &AndroidDevice{serial: "127.0.0.1:5584", adbPath: "adb"}
	if d.ApksimInProcess() {
		t.Error("an ordinary device reports the in-app agent")
	}
	d.UseApksimAgent("inst")
	if !d.ApksimInProcess() {
		t.Error("device set up for the in-app agent does not report it")
	}
	if a := d.apksimAgent; a.serial != d.serial || a.instance != "inst" {
		t.Errorf("agent bound to %q / %q", a.serial, a.instance)
	}
	if a := d.apksimAgent; a.healthy() {
		t.Error("an agent that was never started reports healthy")
	}
}

func TestInstallApksimAgentNeedsTheAppID(t *testing.T) {
	d := &AndroidDevice{serial: "127.0.0.1:5584", adbPath: "adb"}
	if err := d.InstallApksimAgent(t.TempDir(), "com.app"); err == nil {
		t.Error("device not set up: expected an error")
	}
	d.UseApksimAgent("inst")
	err := d.InstallApksimAgent(t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "--driver uiautomator2") {
		t.Errorf("no app id: %v", err)
	}
	if err := d.ApksimRestartApp("com.app", false); err != nil {
		t.Errorf("restart with nothing running: %v", err)
	}
	if err := (&AndroidDevice{}).ApksimRestartApp("com.app", false); err == nil {
		t.Error("restart on an ordinary device: expected an error")
	}
}

func TestLastLines(t *testing.T) {
	if got := lastLines("a\nb\nc\nd\n", 2); got != "c | d" {
		t.Errorf("got %q", got)
	}
	if got := lastLines("  \n", 3); got != "(no output)" {
		t.Errorf("got %q", got)
	}
}

func TestFreeLocalPortCanBeBound(t *testing.T) {
	port, err := freeLocalPort()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("port %d: %v", port, err)
	}
	l.Close()
}
