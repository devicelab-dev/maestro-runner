package cdp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/go-rod/rod"
	rodcdp "github.com/go-rod/rod/lib/cdp"
)

// silentClient is a CDP client whose calls get no reply while stalled: each
// waits until its context ends, as go-rod's does on a page that has stopped
// answering. With inner set, calls go there until it is stalled.
type silentClient struct {
	inner   rod.CDPClient
	stalled atomic.Bool
	calls   atomic.Int32
}

func (s *silentClient) Event() <-chan *rodcdp.Event {
	if s.inner != nil {
		return s.inner.Event()
	}
	return make(chan *rodcdp.Event)
}

func (s *silentClient) Call(ctx context.Context, sessionID, method string, params interface{}) ([]byte, error) {
	s.calls.Add(1)
	if s.inner != nil && !s.stalled.Load() {
		return s.inner.Call(ctx, sessionID, method, params)
	}
	if !s.stalled.Load() {
		return []byte(`{}`), nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func stalledClient() *silentClient {
	s := &silentClient{}
	s.stalled.Store(true)
	return s
}

func TestACallWithNoDeadlineStopsAtTheCeiling(t *testing.T) {
	c := newBoundedClient(stalledClient())
	c.ceiling = 80 * time.Millisecond

	start := time.Now()
	_, err := c.Call(context.Background(), "", "Runtime.callFunctionOn", nil)
	took := time.Since(start)

	var silent *noAnswerError
	if !errors.As(err, &silent) {
		t.Fatalf("err = %v, want a noAnswerError", err)
	}
	if silent.Method != "Runtime.callFunctionOn" || silent.Waited < 80*time.Millisecond {
		t.Errorf("error = %+v", silent)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a call that ran out of time should read as a deadline error")
	}
	if !strings.Contains(err.Error(), "did not answer Runtime.callFunctionOn") {
		t.Errorf("message = %q", err)
	}
	if took > 2*time.Second {
		t.Errorf("the call took %v with an 80 ms ceiling", took)
	}
}

func TestACallThatIsAnsweredPassesThrough(t *testing.T) {
	inner := &silentClient{}
	c := newBoundedClient(inner)
	res, err := c.Call(context.Background(), "", "Page.enable", nil)
	if err != nil || string(res) != `{}` {
		t.Fatalf("res = %s, err = %v", res, err)
	}
	if c.Event() == nil {
		t.Error("events are passed through")
	}
}

func TestACallKeepsItsOwnDeadlineAndItsOwnError(t *testing.T) {
	c := newBoundedClient(stalledClient())
	c.ceiling = 20 * time.Millisecond

	// Its own, longer deadline: the ceiling does not cut it short.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Call(ctx, "", "Runtime.evaluate", nil)
	if took := time.Since(start); took < 150*time.Millisecond {
		t.Errorf("a call with its own 200 ms deadline ended after %v", took)
	}
	var silent *noAnswerError
	if errors.As(err, &silent) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the context's own deadline error", err)
	}

	// A cancelled caller gets its cancellation, not "the page did not answer".
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel2() }()
	c.ceiling = time.Minute
	if _, err := c.Call(ctx2, "", "Runtime.evaluate", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestAScriptsCallHasNoCeiling(t *testing.T) {
	c := newBoundedClient(stalledClient())
	c.ceiling = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(withoutCeiling(context.Background()))
	done := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, "", "Runtime.callFunctionOn", nil)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the call ended on its own: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestCallsInALookupGetWhatIsLeftOfIt(t *testing.T) {
	inner := stalledClient()
	c := newBoundedClient(inner)
	c.ceiling = time.Minute

	end := c.lookupUntil(time.Now().Add(400 * time.Millisecond))
	start := time.Now()
	// Even a call with a longer deadline of its own stops with the lookup.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := c.Call(ctx, "", "DOM.querySelector", nil)
	first := time.Since(start)
	var silent *noAnswerError
	if !errors.As(err, &silent) {
		t.Fatalf("err = %v", err)
	}
	if first < 300*time.Millisecond || first > 3*time.Second {
		t.Errorf("the first call took %v, want about 400 ms", first)
	}

	// The rest of the lookup does not wait again.
	before := inner.calls.Load()
	start = time.Now()
	for i := 0; i < 5; i++ {
		if _, err := c.Call(context.Background(), "", "DOM.querySelector", nil); !errors.As(err, &silent) {
			t.Fatalf("call %d: err = %v", i, err)
		}
	}
	if took := time.Since(start); took > 100*time.Millisecond {
		t.Errorf("five more calls took %v, want them to fail at once", took)
	}
	if inner.calls.Load() != before {
		t.Error("calls after the first unanswered one should not be sent")
	}

	got := end()
	if got == nil || got.Method != "DOM.querySelector" || got.Waited < 300*time.Millisecond {
		t.Fatalf("end() = %+v, want the unanswered call and its wait", got)
	}

	// After the lookup the ceiling applies again, and nothing is remembered.
	c.ceiling = 30 * time.Millisecond
	if _, err := c.Call(context.Background(), "", "Page.reload", nil); !errors.As(err, &silent) || silent.Method != "Page.reload" {
		t.Errorf("after the lookup: err = %v", err)
	}
	if again := c.lookupUntil(time.Now().Add(time.Second))(); again != nil {
		t.Errorf("a new lookup starts clean, got %+v", again)
	}
}

func TestALookupCountsOnlyTheSilenceAtItsEnd(t *testing.T) {
	inner := &silentClient{}
	c := newBoundedClient(inner)
	end := c.lookupUntil(time.Now().Add(5 * time.Second))

	// Calls with a shorter deadline of their own run out: counted, and the
	// caller gets its own deadline error.
	inner.stalled.Store(true)
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		_, err := c.Call(ctx, "", "DOM.getDocument", nil)
		cancel()
		var silent *noAnswerError
		if errors.As(err, &silent) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the call's own deadline error", err)
		}
	}
	// An answer in between starts the count again.
	inner.stalled.Store(false)
	if _, err := c.Call(context.Background(), "", "DOM.getDocument", nil); err != nil {
		t.Fatal(err)
	}
	if got := end(); got != nil {
		t.Errorf("the page answered last: end() = %+v", got)
	}

	end = c.lookupUntil(time.Now().Add(5 * time.Second))
	inner.stalled.Store(true)
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		_, _ = c.Call(ctx, "", "Accessibility.queryAXTree", nil)
		cancel()
	}
	got := end()
	if got == nil || got.Method != "Accessibility.queryAXTree" || got.Waited < 110*time.Millisecond {
		t.Errorf("end() = %+v, want both waits added up", got)
	}
}

func TestACallAtTheEndOfALookupStillGetsTheFloor(t *testing.T) {
	inner := stalledClient()
	c := newBoundedClient(inner)
	end := c.lookupUntil(time.Now().Add(-time.Second)) // already over
	defer func() { _ = end() }()
	start := time.Now()
	_, _ = c.Call(context.Background(), "", "DOM.querySelector", nil)
	if took := time.Since(start); took < lookupCallFloor-20*time.Millisecond || took > 2*time.Second {
		t.Errorf("took %v, want about %v", took, lookupCallFloor)
	}
}

func TestBoundLookupWithoutAClient(t *testing.T) {
	d := &Driver{}
	if got := d.boundLookup(time.Now().Add(time.Second))(); got != nil {
		t.Errorf("got %+v", got)
	}
}

// The #294 case on a real browser: the page answers until the lookup starts,
// then no call to it gets a reply.
func TestFindElementFailsWithinItsTimeoutWhenThePageStopsAnswering(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()
	d := newTestDriver(t, ts.URL)
	defer d.Close()

	stall := &silentClient{inner: d.calls.inner}
	d.calls.mu.Lock()
	d.calls.inner = stall
	d.calls.mu.Unlock()
	// Let the browser close at the end of the test.
	defer stall.stalled.Store(false)

	for _, sel := range []flow.Selector{
		{ID: "no-such-id"},
		{CSS: "#no-such-id"},
		{Text: "No such text"},
	} {
		stall.stalled.Store(true)
		start := time.Now()
		_, _, err := d.findElement(sel, false, 4000)
		took := time.Since(start)
		stall.stalled.Store(false)

		if err == nil {
			t.Fatalf("%s: found an element on a page that does not answer", sel.Describe())
		}
		if took > 7*time.Second {
			t.Errorf("%s: the lookup took %v with a 4 s timeout", sel.Describe(), took)
		}
		if !strings.Contains(err.Error(), "the page stopped answering") {
			t.Errorf("%s: error should say the page stopped answering: %v", sel.Describe(), err)
		}
	}

	// The page answers again: the same driver finds elements as before.
	if _, _, err := d.findElement(flow.Selector{CSS: "body"}, false, 4000); err != nil {
		t.Errorf("after the page answers again: %v", err)
	}
}
