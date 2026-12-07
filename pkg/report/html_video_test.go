package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// videoReport writes a one-flow report whose flow has a recording and steps
// that start 0 s, 4 s (with a sub-step at 5 s) and 9 s into it.
func videoReport(t *testing.T, dir string, withStart bool) {
	t.Helper()
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	at := func(sec int) *time.Time { ts := start.Add(time.Duration(sec) * time.Second); return &ts }
	dur := int64(12000)
	stepDur := int64(1000)

	index := &Index{
		Version: "1.0.0", Status: StatusPassed, StartTime: start, LastUpdated: start,
		Summary: Summary{Total: 1, Passed: 1},
		Flows: []FlowEntry{{
			ID: "flow-000", Name: "Recorded", SourceFile: "recorded.yaml",
			DataFile: "flows/flow-000.json", AssetsDir: "assets/flow-000",
			Status: StatusPassed, Duration: &dur,
		}},
	}
	detail := FlowDetail{
		ID: "flow-000", Name: "Recorded", SourceFile: "recorded.yaml", StartTime: start, Duration: &dur,
		Commands: []Command{
			{ID: "cmd-000", Index: 0, Type: "launchApp", Status: StatusPassed, StartTime: at(0), Duration: &stepDur},
			{ID: "cmd-001", Index: 1, Type: "runFlow", Status: StatusPassed, StartTime: at(4), Duration: &stepDur,
				SubCommands: []Command{
					{ID: "cmd-001-000", Index: 0, Type: "tapOn", Status: StatusPassed, StartTime: at(5), Duration: &stepDur},
				}},
			{ID: "cmd-002", Index: 2, Type: "assertVisible", Status: StatusPassed, StartTime: at(9), Duration: &stepDur},
		},
		Artifacts: FlowArtifacts{Video: "assets/flow-000/recording.mp4"},
	}
	if withStart {
		detail.Artifacts.VideoStartTime = &start
	}
	writeTestReport(t, dir, index, []FlowDetail{detail})
}

func TestHTMLCarriesTheRecordingsStartForItsSteps(t *testing.T) {
	dir := t.TempDir()
	videoReport(t, dir, true)
	if err := GenerateHTML(dir, HTMLConfig{}); err != nil {
		t.Fatalf("GenerateHTML: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	for _, want := range []string{
		`"videoStartTime":"2026-11-20T10:00:00Z"`,
		"function seekVideo(",
		"function highlightPlayingStep(",
		`id="flow-body"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("report.html lacks %s", want)
		}
	}
}

func TestFlowWriterSetVideoStart(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "flows"), 0o755); err != nil {
		t.Fatal(err)
	}
	detail := &FlowDetail{ID: "flow-000", Name: "Recorded"}
	w := NewFlowWriter(detail, dir, nil)
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	w.SetVideoStart(start)
	w.SetVideo()

	if detail.Artifacts.VideoStartTime == nil || !detail.Artifacts.VideoStartTime.Equal(start) {
		t.Errorf("VideoStartTime = %v, want %v", detail.Artifacts.VideoStartTime, start)
	}
	data, err := os.ReadFile(filepath.Join(dir, "flows", "flow-000.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"videoStartTime"`) {
		t.Errorf("flow file lacks videoStartTime: %s", data)
	}
}
