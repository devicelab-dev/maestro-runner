package cdp

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/go-rod/rod"
	rodcdp "github.com/go-rod/rod/lib/cdp"
)

// A page can stop answering the DevTools protocol while its browser stays
// up: the websocket is open, the browser's own endpoints answer, and a call
// to the page gets no reply. go-rod waits for a reply as long as the call's
// context lives, and most of the driver's calls carry no deadline, so one
// such call held its step, and the run, for good (#294).
//
// boundedClient sits between go-rod and the websocket and gives every call a
// time limit:
//
//   - a call whose context has no deadline gets callCeiling;
//   - while an element lookup runs, every call gets what is left of the
//     lookup's timeout, and once one has run out the rest of that lookup
//     fails at once instead of each waiting in turn.
//
// A call that already has a deadline (page.Timeout(...)) keeps it.

const (
	// callCeiling is the limit of a call that has none of its own. It is
	// above pageLoadTimeout, the longest wait the driver starts on purpose.
	callCeiling = 60 * time.Second
	// lookupCallFloor is the least a call in a lookup gets, so the attempt
	// that starts just before the timeout can still read the page.
	lookupCallFloor = 250 * time.Millisecond
	// pageSilentAfter is how long a lookup's calls must have gone without
	// one answer, up to its end, for the error to say the page stopped
	// answering rather than plain "not found": a shorter wait is a busy
	// page cut off by the lookup's own timeout.
	pageSilentAfter = 3 * time.Second
)

// noAnswerError is a CDP call that got no reply within its limit.
type noAnswerError struct {
	Method string
	Waited time.Duration
}

func (e *noAnswerError) Error() string {
	return fmt.Sprintf("the page did not answer %s within %v", e.Method, e.Waited.Round(100*time.Millisecond))
}

// Unwrap makes it a deadline error to whatever checks for one.
func (e *noAnswerError) Unwrap() error { return context.DeadlineExceeded }

type noCeilingKey struct{}

// withoutCeiling marks a context whose calls take as long as they take: a
// flow's own script, which may await for longer than any limit we could pick.
func withoutCeiling(ctx context.Context) context.Context {
	return context.WithValue(ctx, noCeilingKey{}, true)
}

// boundedClient is a rod.CDPClient that limits how long each call waits.
type boundedClient struct {
	ceiling time.Duration

	mu    sync.Mutex
	inner rod.CDPClient
	until time.Time // end of the lookup running now; zero when none is
	// ranOut is the call that used up the lookup's time; the calls after it
	// fail with it at once.
	ranOut *noAnswerError
	// silentFor is how long the lookup's calls have waited since the last
	// one that was answered, and silentOn the last of them.
	silentFor time.Duration
	silentOn  string
}

func newBoundedClient(inner rod.CDPClient) *boundedClient {
	return &boundedClient{inner: inner, ceiling: callCeiling}
}

// Event passes the browser's events through.
func (c *boundedClient) Event() <-chan *rodcdp.Event {
	c.mu.Lock()
	inner := c.inner
	c.mu.Unlock()
	return inner.Event()
}

// Call sends a CDP call and waits for its reply, for no longer than limit().
func (c *boundedClient) Call(ctx context.Context, sessionID, method string, params interface{}) ([]byte, error) {
	inner, limit, inLookup, err := c.limit(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return inner.Call(ctx, sessionID, method, params)
	}
	callCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	res, err := inner.Call(callCtx, sessionID, method, params)
	waited := time.Since(start)
	switch {
	case callCtx.Err() == nil:
		// The page replied, with a result or an error of its own.
		c.note(inLookup, method, 0, nil)
		return res, err
	case ctx.Err() == nil:
		// Our limit ran out, not the caller's context.
		silent := &noAnswerError{Method: method, Waited: waited}
		c.note(inLookup, method, waited, silent)
		return nil, silent
	case ctx.Err() == context.DeadlineExceeded:
		// The call's own, shorter deadline ran out: its error, but the
		// lookup still counts the wait.
		c.note(inLookup, method, waited, nil)
	}
	return res, err
}

// note records, for the lookup running, a call that was answered (waited 0)
// or one that waited that long for nothing.
func (c *boundedClient) note(inLookup bool, method string, waited time.Duration, ranOut *noAnswerError) {
	if !inLookup {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until.IsZero() {
		return
	}
	if waited == 0 {
		c.silentFor, c.silentOn = 0, ""
		return
	}
	c.silentFor += waited
	c.silentOn = method
	if ranOut != nil && c.ranOut == nil {
		c.ranOut = ranOut
	}
}

// limit is how long a call may wait (0: only as long as its own context),
// and whether a lookup is running. Once a call has used up the lookup's
// time, it is the error for the rest of that lookup.
func (c *boundedClient) limit(ctx context.Context) (rod.CDPClient, time.Duration, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.until.IsZero() {
		if c.ranOut != nil {
			return nil, 0, true, c.ranOut
		}
		left := time.Until(c.until)
		if left < lookupCallFloor {
			left = lookupCallFloor
		}
		return c.inner, left, true, nil
	}
	if _, has := ctx.Deadline(); has || ctx.Value(noCeilingKey{}) != nil {
		return c.inner, 0, false, nil
	}
	return c.inner, c.ceiling, false, nil
}

// lookupUntil starts a lookup that ends at deadline. The function it returns
// ends it and reports, when the lookup's last calls got no answer, the last
// of them and how long they waited together.
func (c *boundedClient) lookupUntil(deadline time.Time) func() *noAnswerError {
	c.mu.Lock()
	prevUntil, prevRanOut, prevFor, prevOn := c.until, c.ranOut, c.silentFor, c.silentOn
	c.until, c.ranOut, c.silentFor, c.silentOn = deadline, nil, 0, ""
	c.mu.Unlock()
	return func() *noAnswerError {
		c.mu.Lock()
		defer c.mu.Unlock()
		var silent *noAnswerError
		if c.silentFor > 0 {
			silent = &noAnswerError{Method: c.silentOn, Waited: c.silentFor}
		}
		c.until, c.ranOut, c.silentFor, c.silentOn = prevUntil, prevRanOut, prevFor, prevOn
		return silent
	}
}

// boundLookup limits the driver's CDP calls to deadline until the returned
// function is called. A driver built without a bounded client (a test's bare
// Driver) is left as it is.
func (d *Driver) boundLookup(deadline time.Time) func() *noAnswerError {
	if d.calls == nil {
		return func() *noAnswerError { return nil }
	}
	return d.calls.lookupUntil(deadline)
}
