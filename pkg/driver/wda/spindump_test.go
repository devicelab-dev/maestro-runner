package wda

import (
	"reflect"
	"testing"
)

// The runner is started with XCTest's spindump off, and a second start of the
// same file does not add the arguments again.
func TestDisableSpindumpAddsTheArgumentsOnce(t *testing.T) {
	target := map[string]interface{}{"CommandLineArguments": []interface{}{"-keep", "this"}}
	disableSpindump(target)
	disableSpindump(target)
	want := []interface{}{"-keep", "this", "-XCTDisableSpindump", "YES"}
	if got := target["CommandLineArguments"]; !reflect.DeepEqual(got, want) {
		t.Errorf("arguments %v, want %v", got, want)
	}

	bare := map[string]interface{}{}
	disableSpindump(bare)
	if got := bare["CommandLineArguments"]; !reflect.DeepEqual(got, []interface{}{"-XCTDisableSpindump", "YES"}) {
		t.Errorf("a target without arguments got %v", got)
	}
	disableSpindump("not a target") // must not panic
}
