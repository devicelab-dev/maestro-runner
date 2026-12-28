package device

import (
	"strings"
	"testing"
)

const psSample = `/sbin/launchd
/Users/me/.android/bin/android-cli --no-metrics apksim -- adbd --port 5584 --headless --instance shop
/Users/me/.android/cli/packs/1.1/apksim/bin/apksim adbd --port 5584 --headless --instance shop
/Users/me/.android/bin/android-cli --no-metrics apksim -- adbd --port 5586 --profile tablet --instance shop-2
/usr/bin/some --instance shop
`

// The spare is started with the Android CLI's own command line, not with the
// inner binary, which refuses to be run directly.
func TestApksimAdbdCommandFindsTheCLIProcessOfTheInstance(t *testing.T) {
	got := strings.Join(apksimAdbdCommand(psSample, "shop"), " ")
	want := "/Users/me/.android/bin/android-cli --no-metrics apksim -- adbd --port 5584 --headless --instance shop"
	if got != want {
		t.Errorf("got %q", got)
	}
	got = strings.Join(apksimAdbdCommand(psSample, "shop-2"), " ")
	if !strings.Contains(got, "--profile tablet") {
		t.Errorf("shop-2: got %q", got)
	}
	if apksimAdbdCommand(psSample, "other") != nil {
		t.Error("unknown instance: want nil")
	}
}

func TestWithInstanceKeepsEveryOtherOption(t *testing.T) {
	args := apksimAdbdCommand(psSample, "shop-2")
	got := strings.Join(withInstance(args, 6001, "shop-2-spare"), " ")
	want := "/Users/me/.android/bin/android-cli --no-metrics apksim -- adbd --port 6001 --profile tablet --instance shop-2-spare"
	if got != want {
		t.Errorf("got %q", got)
	}
	if strings.Join(args, " ") == got {
		t.Error("the original arguments were changed")
	}
	got = strings.Join(withInstance([]string{"android", "apksim", "--", "adbd", "--instance", "a"}, 7, "b"), " ")
	if got != "android apksim -- adbd --instance b --port 7" {
		t.Errorf("no port given: got %q", got)
	}
}

// With nothing standing by, a clear falls back to clearing in place.
func TestSpareTakeReturnsNothingWhenNoneStandsBy(t *testing.T) {
	if (&apksimSpare{}).take() != nil {
		t.Error("empty spare: want nil")
	}
	// An agent that never started does not answer, so it is not handed out.
	sp := &apksimSpare{agent: &apksimAgent{instance: "x"}}
	if sp.take() != nil {
		t.Error("agent that does not answer: want nil")
	}
	if sp.agent == nil {
		t.Error("an agent that was not handed out must stay")
	}
}

func TestStartApksimSpareNeedsTheInAppAgent(t *testing.T) {
	d := &AndroidDevice{serial: "s", adbPath: "adb"}
	if err := d.StartApksimSpare(t.TempDir(), "com.app", 0); err == nil {
		t.Error("ordinary device: expected an error")
	}
	d.StopApksimSpare() // nothing to stop: must not panic
}
