package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

// sequenceFlows builds one-step flows; a tapOn's text is the flow's name so
// the mock driver can tell which flow a step belongs to.
func sequenceFlows(seq *flow.Sequence, sequenced map[string]bool, names ...string) []flow.Flow {
	flows := make([]flow.Flow, len(names))
	for i, name := range names {
		flows[i] = flow.Flow{
			SourcePath: name + ".yaml",
			Config:     flow.Config{Name: name},
			Steps: []flow.Step{&flow.TapOnStep{
				BaseStep: flow.BaseStep{StepType: flow.StepTapOn},
				Selector: flow.Selector{Text: name},
			}},
		}
		if sequenced[name] {
			flows[i].Sequence = seq
		}
	}
	return flows
}

// failingDriver fails the step of the named flow and records which flows ran.
func failingDriver(failName string, ran *[]string) *mockDriver {
	var mu sync.Mutex
	return &mockDriver{
		executeFunc: func(step flow.Step) *core.CommandResult {
			name := step.(*flow.TapOnStep).Selector.Text
			mu.Lock()
			*ran = append(*ran, name)
			mu.Unlock()
			if name == failName {
				return &core.CommandResult{Success: false, Error: &testError{msg: "boom"}}
			}
			return &core.CommandResult{Success: true}
		},
		platformFunc: func() *core.PlatformInfo { return &core.PlatformInfo{Platform: "android", DeviceID: "dev-a"} },
	}
}

func sequenceRunnerConfig(dir string) RunnerConfig {
	return RunnerConfig{
		OutputDir:     dir,
		Artifacts:     ArtifactNever,
		Device:        report.Device{ID: "test"},
		App:           report.App{ID: "com.test"},
		RunnerVersion: "test",
		DriverName:    "mock",
	}
}

func TestRunner_SequenceStopsAtAFailure(t *testing.T) {
	dir := t.TempDir()
	seq := &flow.Sequence{StopOnFailure: true}
	flows := sequenceFlows(seq, map[string]bool{"a": true, "b": true, "c": true}, "a", "b", "c", "d")
	var ran []string

	result, err := New(failingDriver("a", &ran), sequenceRunnerConfig(dir)).Run(context.Background(), flows)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := strings.Join(ran, ","); got != "a,d" {
		t.Errorf("flows run = %s, want a,d (b and c are after the failure in the sequence; d is outside it)", got)
	}
	if result.FailedFlows != 1 || result.SkippedFlows != 2 || result.PassedFlows != 1 {
		t.Errorf("failed/skipped/passed = %d/%d/%d, want 1/2/1", result.FailedFlows, result.SkippedFlows, result.PassedFlows)
	}
	if msg := result.FlowResults[1].Error; !strings.Contains(msg, `"a" failed`) || !strings.Contains(msg, "continueOnFailure") {
		t.Errorf("skipped flow's error = %q", msg)
	}

	// The report says the same.
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var index report.Index
	if err := json.Unmarshal(data, &index); err != nil {
		t.Fatal(err)
	}
	if st := index.Flows[2].Status; st != report.StatusSkipped {
		t.Errorf("report status of c = %v, want skipped", st)
	}
	if index.Flows[2].Error == nil || !strings.Contains(*index.Flows[2].Error, "continueOnFailure") {
		t.Errorf("report error of c = %v", index.Flows[2].Error)
	}
	if index.Status != report.StatusFailed {
		t.Errorf("run status = %v, want failed", index.Status)
	}
}

func TestRunner_SequenceContinuesByDefault(t *testing.T) {
	seq := &flow.Sequence{}
	flows := sequenceFlows(seq, map[string]bool{"a": true, "b": true}, "a", "b", "c")
	var ran []string

	if _, err := New(failingDriver("a", &ran), sequenceRunnerConfig(t.TempDir())).Run(context.Background(), flows); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(ran, ","); got != "a,b,c" {
		t.Errorf("flows run = %s, want a,b,c", got)
	}
}

func TestRunner_AFailureOutsideTheSequenceStopsNothing(t *testing.T) {
	seq := &flow.Sequence{StopOnFailure: true}
	flows := sequenceFlows(seq, map[string]bool{"a": true, "b": true}, "a", "b", "c", "d")
	var ran []string

	if _, err := New(failingDriver("c", &ran), sequenceRunnerConfig(t.TempDir())).Run(context.Background(), flows); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(ran, ","); got != "a,b,c,d" {
		t.Errorf("flows run = %s, want a,b,c,d", got)
	}
}

func TestParallelRunner_SequenceGoesFirstAndStopsAtAFailure(t *testing.T) {
	dir := t.TempDir()
	// A previous report that would schedule "z" (slowest) first.
	seq := &flow.Sequence{StopOnFailure: true}
	flows := sequenceFlows(seq, map[string]bool{"a": true, "b": true}, "z", "a", "b")
	var ran []string
	drv := failingDriver("a", &ran)

	pr := NewParallelRunner([]DeviceWorker{{ID: 0, DeviceID: "dev-a", Driver: drv, Cleanup: func() {}}}, sequenceRunnerConfig(dir))
	result, err := pr.Run(context.Background(), flows)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(ran, ","); got != "a,z" {
		t.Errorf("flows run = %s, want a,z (the sequence first, b skipped after a failed)", got)
	}
	if result.SkippedFlows != 1 || result.FailedFlows != 1 || result.PassedFlows != 1 {
		t.Errorf("failed/skipped/passed = %d/%d/%d, want 1/1/1", result.FailedFlows, result.SkippedFlows, result.PassedFlows)
	}
}

func TestSequenceFirst(t *testing.T) {
	seq := &flow.Sequence{}
	flows := sequenceFlows(seq, map[string]bool{"b": true, "d": true}, "a", "b", "c", "d")

	got := sequenceFirst(flows, []int{2, 3, 0, 1})
	want := []int{1, 3, 2, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}

	plain := sequenceFlows(nil, nil, "a", "b")
	if got := sequenceFirst(plain, []int{1, 0}); got[0] != 1 || got[1] != 0 {
		t.Errorf("order without a sequence = %v, want it unchanged", got)
	}
}

func TestExpandSuites_TestCasesKeepTheSuitesSequence(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"one.yaml", "two.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("appId: com.test\n---\n- tapOn: x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	suitePath := filepath.Join(dir, "suite.yaml")
	if err := os.WriteFile(suitePath, []byte("appId: com.test\n---\n- runFlow: one.yaml\n- runFlow: two.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	suite, err := flow.ParseFile(suitePath)
	if err != nil {
		t.Fatal(err)
	}
	if !suite.IsSuite() {
		t.Skip("a runFlow-only file is not split into flows here")
	}
	suite.Sequence = &flow.Sequence{StopOnFailure: true}

	expanded := expandSuites([]flow.Flow{*suite})
	if len(expanded) != 2 {
		t.Fatalf("expanded to %d flows, want 2", len(expanded))
	}
	for _, f := range expanded {
		if f.Sequence != suite.Sequence {
			t.Errorf("%s lost the suite's sequence", f.SourcePath)
		}
	}
}
