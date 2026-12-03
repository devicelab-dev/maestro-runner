package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func createTestFlowWriter(t *testing.T) (*FlowWriter, *IndexWriter, string) {
	tmpDir := t.TempDir()

	index := &Index{
		Version: Version,
		Status:  StatusRunning,
		Flows: []FlowEntry{
			{ID: "flow-000", Name: "Test Flow", Status: StatusPending},
		},
	}

	indexWriter := NewIndexWriter(tmpDir, index)

	flowDetail := &FlowDetail{
		ID:   "flow-000",
		Name: "Test Flow",
		Commands: []Command{
			{Index: 0, Type: "launchApp", Status: StatusPending},
			{Index: 1, Type: "tapOn", Status: StatusPending},
			{Index: 2, Type: "assertVisible", Status: StatusPending},
		},
	}

	// Create flows directory
	if err := os.MkdirAll(filepath.Join(tmpDir, "flows"), 0o755); err != nil {
		t.Fatalf("failed to create flows directory: %v", err)
	}

	flowWriter := NewFlowWriter(flowDetail, tmpDir, indexWriter)

	return flowWriter, indexWriter, tmpDir
}

func TestNewFlowWriter(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()

	if fw.flow.ID != "flow-000" {
		t.Errorf("flow.ID = %q, want %q", fw.flow.ID, "flow-000")
	}

	expectedPath := filepath.Join(tmpDir, "flows", "flow-000.json")
	if fw.path != expectedPath {
		t.Errorf("path = %q, want %q", fw.path, expectedPath)
	}

	expectedAssetsDir := filepath.Join(tmpDir, "assets", "flow-000")
	if fw.assetsDir != expectedAssetsDir {
		t.Errorf("assetsDir = %q, want %q", fw.assetsDir, expectedAssetsDir)
	}

	// Check assets directory was created
	if _, err := os.Stat(expectedAssetsDir); err != nil {
		t.Errorf("assets directory not created: %v", err)
	}
}

func TestFlowWriter_Start(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	before := time.Now()
	fw.Start()
	after := time.Now()

	if fw.flow.StartTime.Before(before) || fw.flow.StartTime.After(after) {
		t.Error("StartTime not set correctly")
	}
}

func TestFlowWriter_CommandStart(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()

	before := time.Now()
	fw.CommandStart(0)
	after := time.Now()

	cmd := fw.flow.Commands[0]
	if cmd.Status != StatusRunning {
		t.Errorf("cmd.Status = %q, want %q", cmd.Status, StatusRunning)
	}
	if cmd.StartTime == nil {
		t.Error("StartTime not set")
	} else if cmd.StartTime.Before(before) || cmd.StartTime.After(after) {
		t.Error("StartTime not in expected range")
	}
}

func TestFlowWriter_CommandStart_InvalidIndex(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	// Should not panic with invalid index
	fw.CommandStart(-1)
	fw.CommandStart(100)
}

func TestFlowWriter_CommandEnd(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)

	time.Sleep(10 * time.Millisecond)

	element := &Element{Found: true, ID: "login_btn", Class: "Button"}
	artifacts := CommandArtifacts{
		ScreenshotBefore: "assets/flow-000/cmd-000-before.png",
	}

	fw.CommandEnd(0, StatusPassed, element, nil, artifacts)

	cmd := fw.flow.Commands[0]
	if cmd.Status != StatusPassed {
		t.Errorf("cmd.Status = %q, want %q", cmd.Status, StatusPassed)
	}
	if cmd.EndTime == nil {
		t.Error("EndTime not set")
	}
	if cmd.Duration == nil || *cmd.Duration < 10 {
		t.Error("Duration not calculated correctly")
	}
	if cmd.Element == nil || cmd.Element.ID != "login_btn" || !cmd.Element.Found {
		t.Error("Element not set correctly")
	}
	if cmd.Artifacts.ScreenshotBefore != "assets/flow-000/cmd-000-before.png" {
		t.Errorf("Artifacts not set correctly")
	}
}

func TestFlowWriter_CommandEnd_WithError(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)

	err := &Error{
		Type:    "ElementNotFound",
		Message: "Could not find element with id 'login_btn'",
	}

	fw.CommandEnd(0, StatusFailed, nil, err, CommandArtifacts{})

	cmd := fw.flow.Commands[0]
	if cmd.Status != StatusFailed {
		t.Errorf("cmd.Status = %q, want %q", cmd.Status, StatusFailed)
	}
	if cmd.Error == nil {
		t.Error("Error not set")
	} else if cmd.Error.Type != "ElementNotFound" {
		t.Errorf("Error.Type = %q, want %q", cmd.Error.Type, "ElementNotFound")
	}
}

func TestFlowWriter_End(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)
	fw.CommandEnd(0, StatusPassed, nil, nil, CommandArtifacts{})
	fw.CommandStart(1)
	fw.CommandEnd(1, StatusPassed, nil, nil, CommandArtifacts{})
	fw.CommandStart(2)
	fw.CommandEnd(2, StatusPassed, nil, nil, CommandArtifacts{})

	fw.End(StatusPassed)

	if fw.flow.EndTime == nil {
		t.Error("EndTime not set")
	}
	if fw.flow.Duration == nil {
		t.Error("Duration not set")
	}
}

func TestFlowWriter_End_WithFailure(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)
	fw.CommandEnd(0, StatusFailed, nil, &Error{Message: "Test error"}, CommandArtifacts{})

	fw.End(StatusFailed)

	// Wait for index update
	time.Sleep(50 * time.Millisecond)

	index := iw.GetIndex()
	if index.Flows[0].Status != StatusFailed {
		t.Errorf("index flow status = %q, want %q", index.Flows[0].Status, StatusFailed)
	}
}

func TestFlowWriter_SetFlowArtifacts(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	artifacts := FlowArtifacts{
		Video:     "assets/flow-000/video.mp4",
		DeviceLog: "assets/flow-000/device.log",
	}

	fw.SetFlowArtifacts(artifacts)

	if fw.flow.Artifacts.Video != "assets/flow-000/video.mp4" {
		t.Errorf("Video = %q, want %q", fw.flow.Artifacts.Video, "assets/flow-000/video.mp4")
	}
	if fw.flow.Artifacts.DeviceLog != "assets/flow-000/device.log" {
		t.Errorf("DeviceLog = %q, want %q", fw.flow.Artifacts.DeviceLog, "assets/flow-000/device.log")
	}
}

func TestFlowWriter_SetConsoleLogs(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	logs := []ConsoleLog{
		{Level: "error", Message: "boom"},
		{Level: "warning", Message: "hot stove"},
		{Level: "exception", Message: "Error: kaboom"},
	}

	fw.SetConsoleLogs(logs)

	if got := len(fw.flow.ConsoleLogs); got != 3 {
		t.Fatalf("ConsoleLogs length = %d, want 3", got)
	}
	if fw.flow.ConsoleLogs[0].Level != "error" || fw.flow.ConsoleLogs[0].Message != "boom" {
		t.Errorf("ConsoleLogs[0] = %+v, want {error, boom}", fw.flow.ConsoleLogs[0])
	}
	if fw.flow.ConsoleLogs[2].Level != "exception" {
		t.Errorf("ConsoleLogs[2].Level = %q, want exception", fw.flow.ConsoleLogs[2].Level)
	}
}

func TestFlowWriter_AddVideoTimestamp(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.AddVideoTimestamp(0, 1000)
	fw.AddVideoTimestamp(1, 2500)

	if len(fw.flow.Artifacts.VideoTimestamps) != 2 {
		t.Fatalf("VideoTimestamps length = %d, want 2", len(fw.flow.Artifacts.VideoTimestamps))
	}
	if fw.flow.Artifacts.VideoTimestamps[0].CommandIndex != 0 {
		t.Errorf("VideoTimestamps[0].CommandIndex = %d, want 0", fw.flow.Artifacts.VideoTimestamps[0].CommandIndex)
	}
	if fw.flow.Artifacts.VideoTimestamps[0].VideoTimeMs != 1000 {
		t.Errorf("VideoTimestamps[0].VideoTimeMs = %d, want 1000", fw.flow.Artifacts.VideoTimestamps[0].VideoTimeMs)
	}
}

func TestFlowWriter_SaveScreenshot(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	// Fake PNG data
	data := []byte{0x89, 0x50, 0x4E, 0x47}

	path, err := fw.SaveScreenshot(0, "before", data)
	if err != nil {
		t.Fatalf("SaveScreenshot() error = %v", err)
	}

	expected := filepath.Join("assets", "flow-000", "cmd-000-before.png")
	if path != expected {
		t.Errorf("path = %q, want %q", path, expected)
	}

	// Check file exists
	absPath := filepath.Join(fw.assetsDir, "cmd-000-before.png")
	if _, err := os.Stat(absPath); err != nil {
		t.Errorf("screenshot file not created: %v", err)
	}
}

func TestFlowWriter_SaveViewHierarchy(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	data := []byte("<hierarchy><node /></hierarchy>")

	path, err := fw.SaveViewHierarchy(0, data)
	if err != nil {
		t.Fatalf("SaveViewHierarchy() error = %v", err)
	}

	expected := filepath.Join("assets", "flow-000", "cmd-000-hierarchy.xml")
	if path != expected {
		t.Errorf("path = %q, want %q", path, expected)
	}

	// Check file exists
	absPath := filepath.Join(fw.assetsDir, "cmd-000-hierarchy.xml")
	if _, err := os.Stat(absPath); err != nil {
		t.Errorf("hierarchy file not created: %v", err)
	}
}

func TestFlowWriter_SaveDeviceLog(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	data := []byte("log line 1\nlog line 2\n")

	path, err := fw.SaveDeviceLog(data)
	if err != nil {
		t.Fatalf("SaveDeviceLog() error = %v", err)
	}

	expected := filepath.Join("assets", "flow-000", "device.log")
	if path != expected {
		t.Errorf("path = %q, want %q", path, expected)
	}

	// Check file exists
	absPath := filepath.Join(fw.assetsDir, "device.log")
	if _, err := os.Stat(absPath); err != nil {
		t.Errorf("log file not created: %v", err)
	}
}

func TestFlowWriter_GetFlowDetail(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	detail := fw.GetFlowDetail()
	if detail.ID != "flow-000" {
		t.Errorf("ID = %q, want %q", detail.ID, "flow-000")
	}
}

func TestFlowWriter_SkipRemainingCommands(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)
	fw.CommandEnd(0, StatusFailed, nil, &Error{Message: "failed"}, CommandArtifacts{})

	fw.SkipRemainingCommands(1)

	if fw.flow.Commands[1].Status != StatusSkipped {
		t.Errorf("Commands[1].Status = %q, want %q", fw.flow.Commands[1].Status, StatusSkipped)
	}
	if fw.flow.Commands[2].Status != StatusSkipped {
		t.Errorf("Commands[2].Status = %q, want %q", fw.flow.Commands[2].Status, StatusSkipped)
	}
}

func TestFlowWriter_flush_writesJSON(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()

	// Start triggers a flush
	fw.Start()

	// Verify that the flow detail JSON file was written
	flowPath := filepath.Join(tmpDir, "flows", "flow-000.json")
	data, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("failed to read flow detail file: %v", err)
	}

	if len(data) == 0 {
		t.Error("flow detail file should not be empty after flush")
	}

	// The file should contain valid JSON with the flow ID
	content := string(data)
	if !contains(content, "flow-000") {
		t.Error("flow detail file should contain the flow ID")
	}
}

func TestFlowWriter_flush_afterCommandEnd(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)
	fw.CommandEnd(0, StatusPassed, nil, nil, CommandArtifacts{})

	// Read the flushed file and verify command status
	flowPath := filepath.Join(tmpDir, "flows", "flow-000.json")
	data, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("failed to read flow detail file: %v", err)
	}

	content := string(data)
	if !contains(content, `"passed"`) {
		t.Error("flushed file should contain passed status")
	}
}

func TestFlowWriter_flush_afterSkipRemaining(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.CommandStart(0)
	fw.CommandEnd(0, StatusFailed, nil, &Error{Message: "fail"}, CommandArtifacts{})
	fw.SkipRemainingCommands(1)

	// Read the flushed file and verify skipped commands
	flowPath := filepath.Join(tmpDir, "flows", "flow-000.json")
	data, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("failed to read flow detail file: %v", err)
	}

	content := string(data)
	if !contains(content, `"skipped"`) {
		t.Error("flushed file should contain skipped status")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsSubstring(s, substr))
}

func containsSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestFlowWriter_SaveNamedScreenshot(t *testing.T) {
	tests := []struct {
		name           string
		cmdIndex       int
		screenshotName string
		wantFilename   string
	}{
		{
			name:           "empty name defaults to screenshot.png",
			cmdIndex:       0,
			screenshotName: "",
			wantFilename:   "cmd-000-screenshot.png",
		},
		{
			name:           "name with .png extension",
			cmdIndex:       1,
			screenshotName: "login-screen.png",
			wantFilename:   "cmd-001-login-screen.png",
		},
		{
			name:           "name without extension gets .png appended",
			cmdIndex:       2,
			screenshotName: "dashboard",
			wantFilename:   "cmd-002-dashboard.png",
		},
		{
			name:           "name with .jpg extension kept as-is",
			cmdIndex:       0,
			screenshotName: "capture.jpg",
			wantFilename:   "cmd-000-capture.jpg",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fw, iw, _ := createTestFlowWriter(t)
			defer iw.Close()

			data := []byte{0x89, 0x50, 0x4E, 0x47} // PNG magic bytes

			path, err := fw.SaveNamedScreenshot(tt.cmdIndex, tt.screenshotName, data)
			if err != nil {
				t.Fatalf("SaveNamedScreenshot() error = %v", err)
			}

			expected := filepath.Join("assets", "flow-000", tt.wantFilename)
			if path != expected {
				t.Errorf("path = %q, want %q", path, expected)
			}

			// Check file exists on disk
			absPath := filepath.Join(fw.assetsDir, tt.wantFilename)
			stat, err := os.Stat(absPath)
			if err != nil {
				t.Errorf("screenshot file not created: %v", err)
			} else if stat.Size() != int64(len(data)) {
				t.Errorf("file size = %d, want %d", stat.Size(), len(data))
			}
		})
	}
}

func TestFlowWriter_SaveNamedScreenshot_WriteError(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	// Point assets dir to a non-existent deep path that can't be created
	fw.assetsDir = "/dev/null/impossible/path"

	data := []byte{0x89, 0x50, 0x4E, 0x47}
	_, err := fw.SaveNamedScreenshot(0, "test.png", data)
	if err == nil {
		t.Error("SaveNamedScreenshot() expected error for invalid path, got nil")
	}
}

func TestFlowWriter_commandSummary(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()

	fw.flow.Commands[0].Status = StatusPassed
	fw.flow.Commands[1].Status = StatusRunning
	fw.flow.Commands[2].Status = StatusPending

	summary := fw.commandSummary()

	if summary.Total != 3 {
		t.Errorf("Total = %d, want 3", summary.Total)
	}
	if summary.Passed != 1 {
		t.Errorf("Passed = %d, want 1", summary.Passed)
	}
	if summary.Running != 1 {
		t.Errorf("Running = %d, want 1", summary.Running)
	}
	if summary.Pending != 1 {
		t.Errorf("Pending = %d, want 1", summary.Pending)
	}
	if summary.Current == nil || *summary.Current != 1 {
		t.Errorf("Current = %v, want 1", summary.Current)
	}
}

// subsOf is a CommandSubs list builder that counts its calls.
func subsOf(calls *int, cs ...Command) func() []Command {
	return func() []Command {
		*calls++
		return cs
	}
}

func readSubs(t *testing.T, tmpDir string) []Command {
	t.Helper()
	d, err := ReadFlowDetail(filepath.Join(tmpDir, "flows", "flow-000.json"))
	if err != nil {
		t.Fatal(err)
	}
	return d.Commands[1].SubCommands
}

// A running command's sub-commands are written at most once every
// liveEvery, and built only when written: the end's write takes the last.
func TestFlowWriter_CommandSubs_WritesAtMostEveryInterval(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()
	fw.liveEvery = time.Hour

	fw.Start()
	fw.CommandStart(1)
	before := fw.Writes()
	var built int
	for i := 0; i < 1000; i++ {
		fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusRunning, Index: i}))
	}
	if got := fw.Writes() - before; got != 0 {
		t.Errorf("1000 calls within the interval wrote the file %d times, want 0", got)
	}
	if built != 0 {
		t.Errorf("the lists were built %d times before a write, want 0", built)
	}
	fw.CommandEndWithSubs(1, StatusPassed, nil, nil, CommandArtifacts{}, []Command{{Type: "tapOn", Status: StatusPassed}})
	if got := fw.Writes() - before; got != 1 {
		t.Errorf("the end wrote the file %d times, want 1", got)
	}
	if subs := readSubs(t, tmpDir); len(subs) != 1 || subs[0].Status != StatusPassed {
		t.Errorf("after the end the file has %+v, want the end's list", subs)
	}
}

// A list given within the interval is written when it is up, without
// another call: the last one given.
func TestFlowWriter_CommandSubs_WritesTheLastListWhenTheIntervalIsUp(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()
	fw.liveEvery = 50 * time.Millisecond

	fw.Start()
	before := fw.Writes()
	var built int
	fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusRunning}))
	fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusPassed}, Command{Type: "assertVisible", Status: StatusRunning}))
	deadline := time.Now().Add(5 * time.Second)
	for fw.Writes() == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // a second write would come by now
	if got := fw.Writes() - before; got != 1 {
		t.Errorf("the file was written %d times, want 1", got)
	}
	if subs := readSubs(t, tmpDir); len(subs) != 2 || subs[1].Status != StatusRunning {
		t.Errorf("the file has %+v, want the last list", subs)
	}
	if built != 1 {
		t.Errorf("the lists were built %d times, want 1", built)
	}
}

// Nothing is written for a running command's list after the flow's end: a
// list left waiting goes into the end's write, and a later one is dropped.
func TestFlowWriter_CommandSubs_NoWriteAfterEnd(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()
	fw.liveEvery = 50 * time.Millisecond

	fw.Start()
	var built int
	fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusRunning}))
	fw.End(StatusFailed)
	after := fw.Writes()
	fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusPassed}))
	time.Sleep(150 * time.Millisecond)
	if got := fw.Writes() - after; got != 0 {
		t.Errorf("the file was written %d times after the end, want 0", got)
	}
	if subs := readSubs(t, tmpDir); len(subs) != 1 || subs[0].Status != StatusRunning {
		t.Errorf("the file has %+v, want the list the end wrote", subs)
	}
}

// Stop writes a list left waiting, once (End wrote it when the flow ended),
// and stops its timer, so nothing is written for the flow from CommandSubs
// once it returns, a later list included, with or without End. It may be
// called again, and after End.
func TestFlowWriter_Stop(t *testing.T) {
	for _, end := range []bool{false, true} {
		fw, iw, tmpDir := createTestFlowWriter(t)
		fw.liveEvery = 50 * time.Millisecond

		fw.Start()
		var built int
		fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusRunning}))
		if end {
			fw.End(StatusPassed)
		}
		fw.Stop()
		after := fw.Writes()
		fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusPassed}))
		fw.Stop()
		time.Sleep(150 * time.Millisecond)
		if got := fw.Writes() - after; got != 0 {
			t.Errorf("end %v: the file was written %d times after Stop, want 0", end, got)
		}
		if subs := readSubs(t, tmpDir); len(subs) != 1 || subs[0].Status != StatusRunning || built != 1 {
			t.Errorf("end %v: the file has %+v after %d lists built, want the running tap of the one list given before Stop", end, subs, built)
		}
		iw.Close()
	}
}

// With no interval each call writes, as before.
func TestFlowWriter_CommandSubs_NoInterval(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()
	fw.liveEvery = 0

	fw.Start()
	before := fw.Writes()
	var built int
	for i := 0; i < 3; i++ {
		fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusRunning}))
	}
	if got := fw.Writes() - before; got != 3 || built != 3 {
		t.Errorf("3 calls wrote %d times and built %d lists, want 3 and 3", got, built)
	}
}

// The interval starts once a write is done, index included: a write slower
// than the interval (a large flow on a slow machine) does not let the next
// call write at once, which wrote at every step again.
func TestFlowWriter_CommandSubs_IntervalStartsAfterTheWrite(t *testing.T) {
	fw, iw, _ := createTestFlowWriter(t)
	defer iw.Close()
	fw.liveEvery = 100 * time.Millisecond

	fw.Start()
	time.Sleep(150 * time.Millisecond) // the next call writes at once
	var built int
	iw.mu.Lock() // the index is busy: the write's index update waits for it
	done := make(chan struct{})
	go func() {
		fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusRunning}))
		close(done)
	}()
	time.Sleep(300 * time.Millisecond)
	iw.mu.Unlock()
	<-done
	before := fw.Writes()
	fw.CommandSubs(1, subsOf(&built, Command{Type: "tapOn", Status: StatusPassed}))
	if got := fw.Writes() - before; got != 0 {
		t.Errorf("a call right after a write that took 300 ms wrote %d times, want 0 (it waits for the interval)", got)
	}
}

// A passed command's outcome message reaches the flow detail (and so
// report.json's flow files); an empty one or a bad index changes nothing.
func TestFlowWriter_CommandMessage(t *testing.T) {
	fw, _, _ := createTestFlowWriter(t)
	fw.CommandMessage(1, "Airplane mode already enabled")
	fw.CommandMessage(2, "")
	fw.CommandMessage(9, "ignored")

	cmds := fw.GetFlowDetail().Commands
	if cmds[1].Message != "Airplane mode already enabled" {
		t.Errorf("message = %q", cmds[1].Message)
	}
	if cmds[2].Message != "" {
		t.Errorf("empty message set %q", cmds[2].Message)
	}
}

// CommandMessage changes the flow under the writer's lock, as the other
// writers do: CommandSubs' timer may be writing the same commands meanwhile
// (go test -race).
func TestFlowWriter_CommandMessage_WhileTheTimerWrites(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()
	fw.liveEvery = time.Millisecond

	fw.Start()
	subs := func() []Command { return []Command{{Type: "tapOn", Status: StatusRunning}} }
	for deadline := time.Now().Add(100 * time.Millisecond); time.Now().Before(deadline); {
		fw.CommandSubs(1, subs)
		fw.CommandMessage(2, "Airplane mode already enabled")
		time.Sleep(200 * time.Microsecond)
	}
	fw.End(StatusPassed)
	d, err := ReadFlowDetail(filepath.Join(tmpDir, "flows", "flow-000.json"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Commands[2].Message != "Airplane mode already enabled" {
		t.Errorf("message = %q", d.Commands[2].Message)
	}
}

func TestFlowWriter_SetHookCommands(t *testing.T) {
	fw, iw, tmpDir := createTestFlowWriter(t)
	defer iw.Close()

	fw.Start()
	fw.SetHookCommands(HookOnFlowStart, []Command{{Type: "tapOn", Status: StatusFailed, Error: &Error{Message: "not found"}}})
	fw.SetHookCommands(HookOnFlowComplete, []Command{{Type: "stopApp", Status: StatusPassed}})
	fw.SetHookCommands("onSomethingElse", []Command{{Type: "back"}})
	fw.SkipRemainingCommands(0)
	fw.End(StatusFailed, "onFlowStart failed: not found")

	raw, err := os.ReadFile(filepath.Join(tmpDir, "flows", "flow-000.json"))
	if err != nil {
		t.Fatal(err)
	}
	var detail FlowDetail
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.OnFlowStart) != 1 || detail.OnFlowStart[0].Error == nil || detail.OnFlowStart[0].Error.Message != "not found" {
		t.Errorf("onFlowStart = %+v, want the failed tap with its error", detail.OnFlowStart)
	}
	if len(detail.OnFlowComplete) != 1 || detail.OnFlowComplete[0].Type != "stopApp" {
		t.Errorf("onFlowComplete = %+v, want the stopApp", detail.OnFlowComplete)
	}
	if len(detail.Commands) != 3 {
		t.Fatalf("commands = %d, want the flow's own three", len(detail.Commands))
	}
	for i, cmd := range detail.Commands {
		if cmd.Status != StatusSkipped {
			t.Errorf("command %d status = %q, want skipped", i, cmd.Status)
		}
	}
}
