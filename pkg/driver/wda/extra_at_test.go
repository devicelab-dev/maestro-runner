package wda

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

func asTyped(s string) string { return s }

func withAt(s string) string { return s + "@" }

func shortExtraAtWait(t *testing.T) {
	t.Helper()
	oldWait, oldLimit := extraAtWait, extraAtLimit
	extraAtWait, extraAtLimit = 5*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { extraAtWait, extraAtLimit = oldWait, oldLimit })
}

// On a real iPhone the keyboard sometimes adds an "@" to a typed address, up
// to a second after the last key. The field is watched until it holds still,
// and retyped once.
func TestInputTextRemovesAnAtTheKeyboardAdded(t *testing.T) {
	shortExtraAtWait(t)
	noRetype := false
	for _, tc := range []struct {
		name  string
		field *focusedFieldServer
		step  flow.InputTextStep
		want  string // what the field holds in the end
		types int    // retypes
		note  string
	}{
		{"at once", &focusedFieldServer{garble: withAt},
			flow.InputTextStep{Text: focusedEmail}, focusedEmail, 1, `retyped after the keyboard added an "@"`},
		// Read 1 is the check for dropped characters, read 2 the first of the watch.
		{"a moment after typing", &focusedFieldServer{garble: asTyped, lateAt: 2},
			flow.InputTextStep{Text: focusedEmail}, focusedEmail, 1, `retyped after the keyboard added an "@"`},
		{"after text the field held", &focusedFieldServer{garble: withAt, value: "to: "},
			flow.InputTextStep{Text: focusedEmail}, "to: " + focusedEmail, 1, `retyped after the keyboard added an "@"`},
		{"again after the retype", &focusedFieldServer{garble: withAt, alwaysAt: true},
			flow.InputTextStep{Text: focusedEmail}, focusedEmail + "@", 1, `still holds an "@"`},
		{"the retype loses characters", &focusedFieldServer{garble: withAt, retypeDrops: 3},
			flow.InputTextStep{Text: focusedEmail}, focusedEmail[:len(focusedEmail)-3], 1, "does not read back as typed"},
		{"the field already held one", &focusedFieldServer{garble: asTyped, value: "@"},
			flow.InputTextStep{Text: "@name"}, "@@name", 0, ""},
		{"with retype: false", &focusedFieldServer{garble: withAt},
			flow.InputTextStep{Text: focusedEmail, Retype: &noRetype}, focusedEmail + "@", 0, "not retyped"},
		{"text without one", &focusedFieldServer{garble: withAt},
			flow.InputTextStep{Text: "someone"}, "someone@", 0, ""},
		{"nothing added", &focusedFieldServer{garble: asTyped},
			flow.InputTextStep{Text: focusedEmail}, focusedEmail, 0, ""},
		{"the app also changed the text", &focusedFieldServer{garble: func(s string) string { return "<" + s + "@>" }},
			flow.InputTextStep{Text: focusedEmail}, "<" + focusedEmail + "@>", 0, ""},
		{"focus moved on", &focusedFieldServer{garble: withAt, focusMoves: true},
			flow.InputTextStep{Text: focusedEmail}, focusedEmail + "@", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.field
			server := httptest.NewServer(f.handler(t))
			defer server.Close()
			res := createTestDriver(server).inputText(&tc.step)
			if !res.Success {
				t.Fatalf("inputText failed: %s", res.Message)
			}
			if f.value != tc.want || f.retyped != tc.types || f.clears != tc.types {
				t.Errorf("field %q after %d retypes and %d clears, want %q after %d", f.value, f.retyped, f.clears, tc.want, tc.types)
			}
			if tc.note == "" && strings.Contains(res.Message, "@\"") || !strings.Contains(res.Message, tc.note) {
				t.Errorf("message %q, want %q in it", res.Message, tc.note)
			}
		})
	}
}

// A simulator's keyboard does not do this, so nothing is read or waited for.
func TestInputTextOnASimulatorDoesNotWatchForAnAt(t *testing.T) {
	f := &focusedFieldServer{garble: withAt}
	server := httptest.NewServer(f.handler(t))
	defer server.Close()
	d := createTestDriver(server)
	d.info.IsSimulator = true
	if res := d.inputText(&flow.InputTextStep{Text: focusedEmail}); !res.Success || f.clears != 0 {
		t.Fatalf("result %+v after %d clears, want a pass and no clear", res, f.clears)
	}
	if f.reads != 1 {
		t.Errorf("read the field %d times after typing, want 1", f.reads)
	}
}

// The retype for a dropped character is typing too, so the field is watched
// after it as well.
func TestInputTextWatchesForAnAtAfterADroppedCharacter(t *testing.T) {
	shortExtraAtWait(t)
	f := &focusedFieldServer{garble: func(s string) string { return s[:2] + s[3:] }, alwaysAt: true}
	server := httptest.NewServer(f.handler(t))
	defer server.Close()
	res := createTestDriver(server).inputText(&flow.InputTextStep{Text: focusedEmail})
	if !res.Success || f.retyped != 2 || !strings.Contains(res.Message, `still holds an "@"`) {
		t.Errorf("%q after %d retypes, want the second one for the added \"@\"", res.Message, f.retyped)
	}
}
