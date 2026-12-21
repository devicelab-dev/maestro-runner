package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/urfave/cli/v2"
)

func TestParseWDASettings(t *testing.T) {
	got, err := parseWDASettings([]string{
		"defaultActiveApplication=com.example.other",
		"respectSystemAlerts=true",
		"animationCoolOffTimeout=0.5",
		"maxTypingFrequency=30",
		"acceptAlertButtonSelector=**/XCUIElementTypeButton[`label == 'OK, go'`]",
	})
	want := map[string]interface{}{
		"defaultActiveApplication":  "com.example.other",
		"respectSystemAlerts":       true,
		"animationCoolOffTimeout":   0.5,
		"maxTypingFrequency":        30,
		"acceptAlertButtonSelector": "**/XCUIElementTypeButton[`label == 'OK, go'`]",
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, %v, want %#v", got, err, want)
	}
	for bad, says := range map[string]string{
		"respectSystemAlerts": "name=value",
		"=true":               "name=value",
		"snapshotMaxDepth=70": "MAESTRO_WDA_SNAPSHOT_MAX_DEPTH",
	} {
		if _, err := parseWDASettings([]string{bad}); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: error = %v, want %q in it", bad, err, says)
		}
	}
}

// The flag may be given before or after the command, and more than once.
func TestWDASettingFlagReachesTheCommand(t *testing.T) {
	for _, args := range [][]string{
		{"mr", "--wda-setting", "a=1", "--wda-setting", "b=x,y", "run"},
		{"mr", "run", "--wda-setting", "a=1", "--wda-setting", "b=x,y"},
	} {
		var got []string
		flag := func() cli.Flag { return &cli.GenericFlag{Name: "wda-setting", Value: &envValues{}} }
		app := &cli.App{
			Flags: []cli.Flag{flag()},
			Commands: []*cli.Command{{Name: "run", Flags: []cli.Flag{flag()}, Action: func(c *cli.Context) error {
				got = takeValues(c, "wda-setting")
				return nil
			}}},
		}
		if err := app.Run(args); err != nil {
			t.Fatal(err)
		}
		if want := []string{"a=1", "b=x,y"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%v: got %q, want %q", args, got, want)
		}
	}
}
