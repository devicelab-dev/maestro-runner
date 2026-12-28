package devicelab

import (
	"strings"
	"testing"
)

// anrShell answers like a device that had an ANR in com.hung: a plain
// `dumpsys window` opens with the state saved then, and the current focus
// comes only in the section that holds it.
type anrShell struct {
	section string // the section that holds the current focus
	asked   []string
}

func (a *anrShell) Shell(cmd string) (string, error) {
	a.asked = append(a.asked, cmd)
	const stale = "  mCurrentFocus=Window{aaa u0 com.hung/com.hung.Main}\n"
	const now = "  mCurrentFocus=Window{bbb u0 com.app/com.app.Main}\n"
	switch {
	case strings.HasPrefix(cmd, "dumpsys window "+a.section+" "):
		return now, nil
	case strings.HasPrefix(cmd, "dumpsys window | "):
		return stale + now, nil
	}
	return "", nil
}

// The focused window is read from the current state, not from the block a
// plain dump prints first after an ANR.
func TestFocusedWindowPackageSkipsTheANRBlock(t *testing.T) {
	for _, section := range []string{"displays", "windows"} {
		shell := &anrShell{section: section}
		d := &Driver{device: shell}
		if got := d.focusedWindowPackage(); got != "com.app" {
			t.Errorf("focus in %q: got %q, want com.app (asked %v)", section, got, shell.asked)
		}
	}
	if got := (&Driver{device: &anrShell{section: "none"}}).focusedWindowPackage(); got != "" {
		t.Errorf("unreadable focus: got %q, want empty", got)
	}
}

// refusedRecordShell is a device whose screenrecord exits at once.
type refusedRecordShell struct {
	printed  string
	commands []string
}

func (r *refusedRecordShell) Shell(cmd string) (string, error) {
	r.commands = append(r.commands, cmd)
	if strings.HasPrefix(cmd, "cat "+recordingLogPath) {
		return r.printed, nil
	}
	return "", nil // pgrep: nothing running
}

// A recording that does not start says what screenrecord printed.
func TestStartScreenRecordingReportsWhatScreenrecordPrinted(t *testing.T) {
	shell := &refusedRecordShell{printed: "/system/bin/sh: screenrecord: inaccessible or not found\n"}
	err := (&Driver{device: shell}).StartScreenRecording()
	if err == nil || !strings.Contains(err.Error(), "screenrecord did not start: /system/bin/sh: screenrecord: inaccessible or not found") {
		t.Fatalf("got %v; want the device's message in the error", err)
	}
	if !strings.Contains(strings.Join(shell.commands, "\n"), ">"+recordingLogPath+" 2>&1 &") {
		t.Errorf("screenrecord output not kept: %v", shell.commands)
	}

	err = (&Driver{device: &refusedRecordShell{}}).StartScreenRecording()
	if err == nil || err.Error() != "screenrecord did not start" {
		t.Errorf("nothing printed: got %v", err)
	}
}

// frontShell names the app in front by the number of swipes sent so far:
// front[n] after n swipes, the last entry from then on. "" is an unreadable
// focus. The home app is com.home.
type frontShell struct {
	front  []string
	swipes int
}

func (f *frontShell) Shell(cmd string) (string, error) {
	switch {
	case strings.HasPrefix(cmd, "input swipe"):
		f.swipes++
	case strings.Contains(cmd, "resolve-activity"):
		return "priority=0 preferredOrder=0 match=0x108000 specificIndex=-1 isDefault=true\ncom.home/.Launcher\n", nil
	case strings.Contains(cmd, "mCurrentFocus"):
		i := f.swipes
		if i >= len(f.front) {
			i = len(f.front) - 1
		}
		if f.front[i] == "" {
			return "  mCurrentFocus=null", nil
		}
		return "  mCurrentFocus=Window{1 u0 " + f.front[i] + "/" + f.front[i] + ".Main}", nil
	}
	return "", nil
}

// The keyboard's client process is read from both forms of the line:
// Android 14's and Android 13's.
func TestImeClientPidReadsBothForms(t *testing.T) {
	for _, line := range []string{
		"mCurClient=ClientState{a9bbbf6 mUid=10410 mPid=4242 mSelfReportedDisplayId=0}",
		"  mCurClient=ClientState{4644eec uid=13426 pid=4242 displayId=0} mCurSeq=51",
	} {
		if m := imeClientPid.FindStringSubmatch(line); m == nil || m[1] != "4242" {
			t.Errorf("%q: got %v, want pid 4242", line, m)
		}
	}
}
