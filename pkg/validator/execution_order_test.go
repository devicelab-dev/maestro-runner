package validator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func baseNames(paths []string) string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return strings.Join(names, ",")
}

func TestValidate_ExecutionOrderRunsListedFlowsFirst(t *testing.T) {
	dir := writeWorkspace(t, map[string]string{
		"config.yaml":  "executionOrder:\n  continueOnFailure: false\n  flowsOrder:\n    - Sign in\n    - b_setup\n",
		"a_first.yaml": "appId: com.test\n---\n- tapOn: a\n",
		"b_setup.yaml": "appId: com.test\n---\n- tapOn: b\n",
		"c_other.yaml": "appId: com.test\n---\n- tapOn: c\n",
		// Listed by its name:, not its file name.
		"d_login.yaml": "appId: com.test\nname: Sign in\n---\n- tapOn: d\n",
	})

	result := New(nil, nil).Validate(dir)
	if !result.IsValid() {
		t.Fatalf("errors: %v", result.Errors)
	}
	if got := baseNames(result.TestCases); got != "d_login.yaml,b_setup.yaml,a_first.yaml,c_other.yaml" {
		t.Errorf("order = %s", got)
	}
	if got := baseNames(result.Sequence); got != "d_login.yaml,b_setup.yaml" {
		t.Errorf("sequence = %s", got)
	}
	if !result.SequenceStopsOnFailure {
		t.Error("continueOnFailure: false was not carried")
	}
	if len(result.Warnings) != 0 {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

func TestValidate_ExecutionOrderContinuesOnFailureByDefault(t *testing.T) {
	dir := writeWorkspace(t, map[string]string{
		"config.yaml": "executionOrder:\n  flowsOrder:\n    - b\n",
		"a.yaml":      "appId: com.test\n---\n- tapOn: a\n",
		"b.yaml":      "appId: com.test\n---\n- tapOn: b\n",
	})

	result := New(nil, nil).Validate(dir)
	if got := baseNames(result.TestCases); got != "b.yaml,a.yaml" {
		t.Errorf("order = %s", got)
	}
	if result.SequenceStopsOnFailure {
		t.Error("the default is to continue on failure")
	}
}

func TestValidate_ExecutionOrderWarnsAboutANameWithNoFlow(t *testing.T) {
	dir := writeWorkspace(t, map[string]string{
		"config.yaml": "executionOrder:\n  flowsOrder:\n    - typo\n    - b\n",
		"a.yaml":      "appId: com.test\n---\n- tapOn: a\n",
		"b.yaml":      "appId: com.test\n---\n- tapOn: b\n",
	})

	result := New(nil, nil).Validate(dir)
	if !result.IsValid() {
		t.Fatalf("errors: %v", result.Errors)
	}
	if got := baseNames(result.TestCases); got != "b.yaml,a.yaml" {
		t.Errorf("order = %s", got)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], `"typo"`) {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

func TestValidate_ExecutionOrderSkipsAFlowTheTagsLeftOut(t *testing.T) {
	dir := writeWorkspace(t, map[string]string{
		"config.yaml": "executionOrder:\n  flowsOrder:\n    - b\n    - a\n",
		"a.yaml":      "appId: com.test\ntags:\n  - smoke\n---\n- tapOn: a\n",
		"b.yaml":      "appId: com.test\n---\n- tapOn: b\n",
		"c.yaml":      "appId: com.test\ntags:\n  - smoke\n---\n- tapOn: c\n",
	})

	result := New([]string{"smoke"}, nil).Validate(dir)
	if got := baseNames(result.TestCases); got != "a.yaml,c.yaml" {
		t.Errorf("order = %s", got)
	}
	if got := baseNames(result.Sequence); got != "a.yaml" {
		t.Errorf("sequence = %s", got)
	}
}

func TestValidate_NoExecutionOrderKeepsTheOrder(t *testing.T) {
	dir := writeWorkspace(t, map[string]string{
		"a.yaml": "appId: com.test\n---\n- tapOn: a\n",
		"b.yaml": "appId: com.test\n---\n- tapOn: b\n",
	})
	result := New(nil, nil).Validate(dir)
	if got := baseNames(result.TestCases); got != "a.yaml,b.yaml" {
		t.Errorf("order = %s", got)
	}
	if result.Sequence != nil {
		t.Errorf("sequence = %v", result.Sequence)
	}
}
