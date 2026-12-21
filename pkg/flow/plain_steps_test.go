package flow

import "testing"

// A step with nothing of its own to set still takes what every step takes, so
// `optional: true` on it must reach the run.
func TestPlainStepsKeepTheirOptions(t *testing.T) {
	for stepType := range plainSteps {
		t.Run(string(stepType), func(t *testing.T) {
			name := string(stepType)
			f, err := Parse([]byte("- "+name+":\n    optional: true\n    label: Mine\n    platform: iOS\n- "+name+"\n"), "flow.yaml")
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Steps) != 2 {
				t.Fatalf("got %d steps, want 2", len(f.Steps))
			}
			gated, ok := f.Steps[0].(interface{ PlatformGate() string })
			if !ok || gated.PlatformGate() != "ios" {
				t.Error("platform was dropped")
			}
			if !f.Steps[0].IsOptional() || f.Steps[0].Label() != "Mine" || f.Steps[0].Type() != stepType {
				t.Errorf("optional %v, label %q, type %s", f.Steps[0].IsOptional(), f.Steps[0].Label(), f.Steps[0].Type())
			}
			if f.Steps[1].IsOptional() || f.Steps[1].Type() != stepType {
				t.Errorf("bare step: optional %v, type %s", f.Steps[1].IsOptional(), f.Steps[1].Type())
			}
		})
	}
	if _, err := Parse([]byte("- back:\n    optional: perhaps\n"), "flow.yaml"); err == nil {
		t.Error("a value that is not a boolean must fail to parse")
	}
}

func TestInputRandomStepsKeepTheirOptions(t *testing.T) {
	for stepType, dataType := range randomDataTypes {
		name := string(stepType)
		f, err := Parse([]byte("- "+name+":\n    optional: true\n    label: Mine\n    length: 4\n- "+name+"\n"), "flow.yaml")
		if err != nil {
			t.Fatal(err)
		}
		s := f.Steps[0].(*InputRandomStep)
		if !s.Optional || s.StepLabel != "Mine" || s.Length != 4 || s.DataType != dataType {
			t.Errorf("%s: %+v", name, s)
		}
		if bare := f.Steps[1].(*InputRandomStep); bare.Optional || bare.Length != 0 || bare.DataType != dataType {
			t.Errorf("bare %s: %+v", name, bare)
		}
	}
}

// The alert steps wait for an alert, so their timeout has to reach the driver.
func TestAlertStepsKeepTheirTimeout(t *testing.T) {
	f, err := Parse([]byte("- acceptAlert:\n    timeout: 20000\n"), "flow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Steps[0].(*AcceptAlertStep).TimeoutMs; got != 20000 {
		t.Errorf("timeout = %d, want 20000", got)
	}
}
