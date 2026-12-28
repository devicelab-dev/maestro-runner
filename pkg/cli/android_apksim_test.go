package cli

import (
	"runtime"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	apksimdriver "github.com/devicelab-dev/maestro-runner/pkg/driver/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/driver/mock"
)

func TestResolveApksimDriver(t *testing.T) {
	cases := []struct {
		requested, def string
		apksim         bool
		want           string
		wantErr        bool
	}{
		{"", "devicelab", true, "devicelab", false},
		{"devicelab", "devicelab", true, "devicelab", false},
		{"uiautomator2", "uiautomator2", true, "apksim", false},
		{"apksim", "apksim", true, "apksim", false},
		{"appium", "appium", true, "", true},
		{"", "devicelab", false, "devicelab", false},
		{"uiautomator2", "uiautomator2", false, "uiautomator2", false},
		{"apksim", "apksim", false, "", true},
	}
	for _, c := range cases {
		got, err := resolveApksimDriver(c.requested, c.def, c.apksim)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("resolveApksimDriver(%q, %q, %v) = %q, %v", c.requested, c.def, c.apksim, got, err)
		}
	}
}

func TestClaimApksimInstance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("apksim does not run on Windows; the instance lock is a no-op there")
	}
	t.Setenv("APKSIM_RUN_DIR", t.TempDir())
	release, err := claimApksimInstance("127.0.0.1:5586", "inst")
	if err != nil {
		t.Fatal(err)
	}
	// flock is per open file, so a second claim here acts as another process.
	if _, err := claimApksimInstance("127.0.0.1:5586", "inst"); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("claim of a held instance: %v", err)
	}
	other, err := claimApksimInstance("127.0.0.1:5588", "other")
	if err != nil {
		t.Errorf("claim of another instance: %v", err)
	} else {
		other()
	}
	release()
	again, err := claimApksimInstance("127.0.0.1:5586", "inst")
	if err != nil {
		t.Fatalf("claim after release: %v", err)
	}
	again()
}

func TestReportedDriverName(t *testing.T) {
	cfg := &RunConfig{Platform: "android"}
	ds := apksimdriver.New(apksim.NewClient("inst"), nil, &core.PlatformInfo{Platform: "android"})
	if got := reportedDriverName(cfg, "android", ds); got != "apksim" {
		t.Errorf("apksim driver reported as %q", got)
	}
	other := mock.New(mock.Config{Platform: "android"})
	if got, want := reportedDriverName(cfg, "android", other), resolveDriverName(cfg, "android"); got != want {
		t.Errorf("other driver reported as %q, want %q", got, want)
	}
}
