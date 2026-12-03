package report

import "testing"

func TestStatus_IsTerminal(t *testing.T) {
	tests := []struct {
		status   Status
		terminal bool
	}{
		{StatusPending, false},
		{StatusRunning, false},
		{StatusPassed, true},
		{StatusFailed, true},
		{StatusSkipped, true},
	}

	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := tt.status.IsTerminal(); got != tt.terminal {
				t.Errorf("Status(%q).IsTerminal() = %v, want %v", tt.status, got, tt.terminal)
			}
		})
	}
}

func TestVersion(t *testing.T) {
	if Version == "" {
		t.Error("Version should not be empty")
	}
	if Version != "1.0.0" {
		t.Errorf("Version = %q, want %q", Version, "1.0.0")
	}
}

// TestAppVersionLabel covers the display rule for #144: a release version alone
// does not identify which CI build was tested, so the build number rides along
// with it wherever the version is shown.
func TestAppVersionLabel(t *testing.T) {
	tests := []struct {
		name string
		app  App
		want string
	}{
		{"version and build", App{Version: "1.16.0", Build: "10009107"}, "v1.16.0 (10009107)"},
		{"version only", App{Version: "1.16.0"}, "v1.16.0"},
		// An app can carry a build number with no marketing version, and the
		// build is the more identifying of the two, so it is still shown.
		{"build only", App{Build: "10009107"}, "build 10009107"},
		{"neither", App{}, ""},
		{"id set but no version", App{ID: "com.example.app"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.app.VersionLabel(); got != tt.want {
				t.Errorf("VersionLabel() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCommandsWithHooks(t *testing.T) {
	ms := func(n int64) *int64 { return &n }
	body := []Command{{ID: "cmd-000", Type: "tapOn", Status: StatusSkipped}}
	detail := FlowDetail{Commands: body}
	if got := detail.CommandsWithHooks(); len(got) != 1 || got[0].ID != "cmd-000" {
		t.Fatalf("without hooks = %+v, want the commands as they are", got)
	}

	detail.OnFlowStart = []Command{
		{Type: "launchApp", Status: StatusPassed, Duration: ms(300)},
		{Type: "tapOn", Status: StatusFailed, Duration: ms(200), Artifacts: CommandArtifacts{ScreenshotAfter: "assets/flow-000/nested-000-after.png"}},
	}
	detail.OnFlowComplete = []Command{{Type: "stopApp", Status: StatusPassed, Duration: ms(50)}}
	got := detail.CommandsWithHooks()
	if len(got) != 3 || got[0].Type != HookOnFlowStart || got[1].ID != "cmd-000" || got[2].Type != HookOnFlowComplete {
		t.Fatalf("with hooks = %+v, want onFlowStart, the body, onFlowComplete", got)
	}
	if got[0].Status != StatusFailed || *got[0].Duration != 500 || len(got[0].SubCommands) != 2 {
		t.Errorf("onFlowStart group = %+v, want failed, 500ms, two steps", got[0])
	}
	if got[2].Status != StatusPassed || *got[2].Duration != 50 {
		t.Errorf("onFlowComplete group = %+v, want passed, 50ms", got[2])
	}
	if len(detail.Commands) != 1 {
		t.Errorf("the flow's own commands changed: %+v", detail.Commands)
	}
	// The failed hook step is what JUnit names and attaches.
	failed := findFailedCommand(got)
	if failed == nil || failed.Type != "tapOn" || failed.Artifacts.ScreenshotAfter == "" {
		t.Errorf("failed command = %+v, want the hook's tapOn with its screenshot", failed)
	}
	atts := junitAttachments(&FlowEntry{Status: StatusFailed}, &detail)
	if len(atts) != 1 || atts[0] != "assets/flow-000/nested-000-after.png" {
		t.Errorf("JUnit attachments = %v, want the hook step's screenshot", atts)
	}
}
