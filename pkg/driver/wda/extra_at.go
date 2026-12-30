package wda

import (
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// How long a field that was typed an "@" is watched for a second one: two
// reads extraAtWait apart must agree, and past extraAtLimit no further read is
// waited for.
// Variables so tests can shorten them.
var (
	extraAtWait  = 1200 * time.Millisecond
	extraAtLimit = 3 * time.Second
)

// removeExtraAt retypes a field in which a real iPhone's keyboard added an "@"
// of its own. It returns the note for the step result, empty when the field
// holds what was typed.
//
// Typing "someone@example.com" sometimes leaves one more "@" in the field than
// was typed. It arrives up to a second after the last key, so the read-back
// that follows typing sees the right value, and the flow fails later on a
// rejected address. Hence the wait: only for text with an "@", only on a real
// device, and only while the field holds what was typed.
//
// Everything else a field may gain is left to the app that added it, as in
// focusedReadBack: a mask, a formatter or a smart dash gives the same result
// when typed again.
func (d *Driver) removeExtraAt(fieldID, text, before string, retype bool) string {
	if fieldID == "" || d.info == nil || d.info.IsSimulator ||
		!strings.Contains(text, "@") || strings.ContainsAny(text, "\n\t") {
		return ""
	}
	kept, held := d.watchForExtraAt(fieldID, text, before)
	if held != heldExtraAt {
		return ""
	}
	if !retype {
		return ` (field gained an "@" that was not typed; not retyped)`
	}
	logger.Warn(`inputText: the keyboard added an "@" that was not typed, retyping`)
	if err := d.client.ElementClear(fieldID); err != nil {
		return ` (warning: field gained an "@" that was not typed and could not be cleared)`
	}
	if err := d.client.ElementSendKeys(fieldID, kept+text, d.typingFrequency); err != nil {
		return ` (warning: field gained an "@" that was not typed and retyping failed)`
	}
	switch _, held := d.watchForExtraAt(fieldID, text, kept); held {
	case heldAsTyped:
		return ` (retyped after the keyboard added an "@")`
	case heldExtraAt:
		return ` (warning: field still holds an "@" that was not typed after retyping)`
	default:
		return ` (warning: retyped after the keyboard added an "@", and the field does not read back as typed)`
	}
}

// What a watched field held when it came to rest.
type extraAtHeld int

const (
	heldOther   extraAtHeld = iota // anything else, unreadable, or no longer in focus
	heldAsTyped                    // what was typed
	heldExtraAt                    // what was typed with one or more "@" added
)

// watchForExtraAt reads the field until it holds still and reports what it
// then holds, and what stands in front of text from before. It stops at the
// first read that is neither text nor text with an "@" added.
func (d *Driver) watchForExtraAt(fieldID, text, before string) (kept string, held extraAtHeld) {
	deadline := time.Now().Add(extraAtLimit)
	last := ""
	for first := true; ; first = false {
		if active, err := d.client.GetActiveElement(); err != nil || active != fieldID {
			return "", heldOther
		}
		value, err := d.client.ElementText(fieldID)
		if err != nil {
			return "", heldOther
		}
		// Typing appends, so what the field held before stays in front. What
		// it read as before may also have been a hint, gone with the first key.
		kept, held = "", compareExtraAt(text, value)
		if before != "" && strings.HasPrefix(value, before) {
			if behind := compareExtraAt(text, value[len(before):]); behind != heldOther && held != heldAsTyped {
				kept, held = before, behind
			}
		}
		if held == heldOther {
			return "", heldOther
		}
		if !first && (value == last || time.Now().Add(extraAtWait).After(deadline)) {
			return kept, held
		}
		last = value
		select {
		case <-d.parentContext().Done():
			return "", heldOther
		case <-time.After(extraAtWait):
		}
	}
}

func compareExtraAt(text, value string) extraAtHeld {
	switch {
	case value == text:
		return heldAsTyped
	case strings.Count(value, "@") > strings.Count(text, "@") &&
		strings.ReplaceAll(value, "@", "") == strings.ReplaceAll(text, "@", ""):
		return heldExtraAt
	default:
		return heldOther
	}
}
