package cli

import (
	"reflect"
	"testing"

	"github.com/urfave/cli/v2"
)

func TestParseLaunchEnv(t *testing.T) {
	got, err := parseLaunchEnv([]string{"LIB_PATH=/a,/b", "QUERY=a=1&b=2", "EMPTY="})
	want := map[string]string{"LIB_PATH": "/a,/b", "QUERY": "a=1&b=2", "EMPTY": ""}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
	for _, bad := range []string{"NAME", "=value"} {
		if _, err := parseLaunchEnv([]string{bad}); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// The flag may be given before or after the command, and more than once.
func TestLaunchEnvFlagReachesTheCommand(t *testing.T) {
	for _, args := range [][]string{
		{"mr", "--launch-env", "A=1", "--launch-env", "B=x,y", "run"},
		{"mr", "run", "--launch-env", "A=1", "--launch-env", "B=x,y"},
	} {
		var got []string
		flag := func() cli.Flag { return &cli.GenericFlag{Name: "launch-env", Value: &envValues{}} }
		app := &cli.App{
			Flags: []cli.Flag{flag()},
			Commands: []*cli.Command{{Name: "run", Flags: []cli.Flag{flag()}, Action: func(c *cli.Context) error {
				got = takeValues(c, "launch-env")
				return nil
			}}},
		}
		if err := app.Run(args); err != nil {
			t.Fatal(err)
		}
		if want := []string{"A=1", "B=x,y"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%v: got %q, want %q", args, got, want)
		}
	}
}
