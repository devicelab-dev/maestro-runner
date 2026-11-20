package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeAdb puts a script named adb first on PATH.
func fakeAdb(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script adb")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAdbQueryReturnsOutput(t *testing.T) {
	fakeAdb(t, `echo "$@"`)
	out, err := adbQuery("-s", "abc", "get-state")
	if err != nil {
		t.Fatalf("adbQuery: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "-s abc get-state" {
		t.Errorf("output = %q", got)
	}
}

func TestAdbQueryTimesOutOnAHungAdb(t *testing.T) {
	fakeAdb(t, `sleep 30`)
	prev := adbQueryTimeout
	adbQueryTimeout = 200 * time.Millisecond
	t.Cleanup(func() { adbQueryTimeout = prev })

	start := time.Now()
	_, err := adbQuery("devices")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("returned after %s, want it cut near the timeout", took)
	}
}

func TestCheckDeviceAvailableStopsOnAHungAdb(t *testing.T) {
	fakeAdb(t, `sleep 30`)
	prev := adbQueryTimeout
	adbQueryTimeout = 200 * time.Millisecond
	t.Cleanup(func() { adbQueryTimeout = prev })

	if err := checkDeviceAvailable("no-such-serial-for-test", "android"); err == nil {
		t.Fatal("want an error when adb never answers")
	}
}
