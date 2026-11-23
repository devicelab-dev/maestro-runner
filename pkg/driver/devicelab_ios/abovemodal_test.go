package devicelab_ios

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// aboveModalAgent answers lookups as an agent whose screen has a sheet drawn
// on top of a modal view: the sheet's nodes come only with aboveModal, the
// page's always. sheetUp can take the sheet away.
func aboveModalAgent(sheetUp *atomic.Bool) func(string, Args) (*Response, error) {
	return func(cmd string, a Args) (*Response, error) {
		if cmd != "find" && cmd != "snapshot" {
			return ok(nil), nil
		}
		nodes := []Node{node(1, "Switch", "Panel", 300, 100, 60, 30)}
		resp := tree(nodes...)
		if a.AboveModal {
			resp.Phases = map[string]float64{aboveModalPhase: 0}
			if sheetUp == nil || sheetUp.Load() {
				resp.Data.Nodes = append(resp.Data.Nodes, node(2, "Button", "Confirm", 16, 700, 370, 44))
				resp.Phases[aboveModalPhase] = 1
			}
		}
		return resp, nil
	}
}

// aboveModalFlags lists, per lookup sent, whether it asked for aboveModal.
func aboveModalFlags(fa *fakeAgent) []bool {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	var out []bool
	for _, c := range fa.calls {
		if c.cmd == "find" || c.cmd == "snapshot" {
			out = append(out, c.args.AboveModal)
		}
	}
	return out
}

func countTrue(flags []bool) int {
	n := 0
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

// An element on the plain tree is found by one plain lookup: no second read.
func TestFindElementFoundAtOnceAsksPlain(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(nil))
	if _, _, err := d.findElement(flow.Selector{Text: "Panel"}, false, 0); err != nil {
		t.Fatal(err)
	}
	if flags := aboveModalFlags(fa); len(flags) != 1 || flags[0] {
		t.Fatalf("lookups = %v, want one plain lookup", flags)
	}
	if d.overModal {
		t.Fatal("overModal set without an aboveModal read")
	}
}

// #285: an element the app draws on top of a modal view is not in the plain
// tree; the lookup after the first miss asks for it and finds it.
func TestFindElementAsksAboveModalAfterFirstMiss(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(nil))
	n, _, err := d.findElement(flow.Selector{Text: "Confirm"}, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Label != "Confirm" {
		t.Fatalf("found %+v, want the sheet's button", n)
	}
	if flags := aboveModalFlags(fa); len(flags) != 2 || flags[0] || !flags[1] {
		t.Fatalf("lookups = %v, want a plain miss then an aboveModal lookup", flags)
	}
	if !d.overModal {
		t.Fatal("overModal not set after an aboveModal read that added a subtree")
	}
}

// While the sheet is known to be up every lookup reads it, absence checks
// too; the first read that adds nothing ends that.
func TestLookupsReadAboveModalWhileKnown(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	d, fa, _ := newTestDriver(t, aboveModalAgent(&up))
	if _, _, err := d.findElement(flow.Selector{Text: "Confirm"}, false, 0); err != nil {
		t.Fatal(err)
	}
	before := len(aboveModalFlags(fa))
	if _, _, err := d.findElement(flow.Selector{Text: "Confirm"}, false, 0); err != nil {
		t.Fatal(err)
	}
	if flags := aboveModalFlags(fa)[before:]; len(flags) != 1 || !flags[0] {
		t.Fatalf("second find sent %v, want one aboveModal lookup", flags)
	}
	res := d.Execute(&flow.AssertNotVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: 50}, Selector: flow.Selector{Text: "Confirm"}})
	if res.Success {
		t.Fatal("assertNotVisible passed with the sheet's button on screen")
	}

	up.Store(false)
	before = len(aboveModalFlags(fa))
	if res := d.Execute(&flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "Confirm"}}); !res.Success {
		t.Fatal(res.Message)
	}
	if flags := aboveModalFlags(fa)[before:]; len(flags) != 1 || !flags[0] {
		t.Fatalf("assertNotVisible sent %v, want one aboveModal lookup", flags)
	}
	if d.overModal {
		t.Fatal("overModal still set after a read that added nothing")
	}
	before = len(aboveModalFlags(fa))
	if _, _, err := d.findElement(flow.Selector{Text: "Panel"}, false, 0); err != nil {
		t.Fatal(err)
	}
	if flags := aboveModalFlags(fa)[before:]; len(flags) != 1 || flags[0] {
		t.Fatalf("find after the sheet went sent %v, want one plain lookup", flags)
	}
}

// An element that is nowhere costs two aboveModal reads over a 1 s wait: the
// one after the first miss and the last one.
func TestFindElementAbsentCostsTwoAboveModalReads(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(new(atomic.Bool)))
	if _, _, err := d.findElement(flow.Selector{Text: "Nowhere"}, false, 1000); err == nil {
		t.Fatal("found an element that is not there")
	}
	flags := aboveModalFlags(fa)
	if len(flags) < 4 {
		t.Fatalf("only %d lookups in 1s", len(flags))
	}
	if n := countTrue(flags); n != 2 || flags[0] || !flags[1] || !flags[len(flags)-1] {
		t.Fatalf("aboveModal lookups = %d of %v, want the second and the last only", n, flags)
	}
}

// A view that comes up over the modal view while polling is found by the last
// lookup.
func TestFindElementLastLookupReadsAboveModal(t *testing.T) {
	var up atomic.Bool
	var asked atomic.Int32
	inner := aboveModalAgent(&up)
	d, _, _ := newTestDriver(t, func(cmd string, a Args) (*Response, error) {
		if cmd == "find" && asked.Add(1) == 3 {
			up.Store(true)
		}
		return inner(cmd, a)
	})
	n, _, err := d.findElement(flow.Selector{Text: "Confirm"}, false, 600)
	if err != nil {
		t.Fatal(err)
	}
	if n.Label != "Confirm" {
		t.Fatalf("found %+v", n)
	}
}

// An absence check polls the plain tree and confirms a miss with one
// aboveModal read before it passes.
func TestAssertNotVisibleConfirmsWithOneAboveModalRead(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(new(atomic.Bool)))
	if res := d.Execute(&flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "Nowhere"}}); !res.Success {
		t.Fatal(res.Message)
	}
	if flags := aboveModalFlags(fa); len(flags) != 2 || flags[0] || !flags[1] {
		t.Fatalf("lookups = %v, want a plain miss and one aboveModal read", flags)
	}
}

// While the element is still on the plain tree the check only polls it: no
// aboveModal read until a miss.
func TestAssertNotVisiblePollsPlainUntilAMiss(t *testing.T) {
	var polls atomic.Int32
	d, fa, _ := newTestDriver(t, func(cmd string, a Args) (*Response, error) {
		if cmd == "find" && !a.AboveModal && polls.Add(1) <= 3 {
			return tree(node(1, "Other", "Spinner", 0, 0, 10, 10)), nil
		}
		resp := tree()
		if a.AboveModal {
			resp.Phases = map[string]float64{aboveModalPhase: 0}
		}
		return resp, nil
	})
	if res := d.Execute(&flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "Spinner"}}); !res.Success {
		t.Fatal(res.Message)
	}
	flags := aboveModalFlags(fa)
	if len(flags) != 5 || countTrue(flags) != 1 || !flags[4] {
		t.Fatalf("lookups = %v, want four plain polls then one aboveModal read", flags)
	}
}

// #285: an element on a view drawn over a modal view is on screen. The first
// step of a flow is an absence check: the plain tree misses the element, the
// confirming read finds it, and the step keeps waiting and fails.
func TestAssertNotVisibleFailsOnElementAboveModal(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(nil))
	res := d.Execute(&flow.AssertNotVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: 400}, Selector: flow.Selector{Text: "Confirm"}})
	if res.Success {
		t.Fatal("assertNotVisible passed with the element on screen above a modal view")
	}
	flags := aboveModalFlags(fa)
	if len(flags) < 3 || flags[0] || countTrue(flags) != len(flags)-1 {
		t.Fatalf("lookups = %v, want a plain miss then aboveModal reads only", flags)
	}
	// extendedWaitUntil notVisible is the same check.
	d2, _, _ := newTestDriver(t, aboveModalAgent(nil))
	res = d2.Execute(&flow.WaitUntilStep{BaseStep: flow.BaseStep{TimeoutMs: 400}, NotVisible: &flow.Selector{Text: "Confirm"}})
	if res.Success {
		t.Fatal("extendedWaitUntil notVisible passed with the element on screen above a modal view")
	}
}

// The check waits for a view drawn over a modal view to go, then passes.
func TestAssertNotVisibleWaitsForViewAboveModalToGo(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	var asked atomic.Int32
	inner := aboveModalAgent(&up)
	d, _, _ := newTestDriver(t, func(cmd string, a Args) (*Response, error) {
		if cmd == "find" && asked.Add(1) == 4 {
			up.Store(false)
		}
		return inner(cmd, a)
	})
	if res := d.Execute(&flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "Confirm"}}); !res.Success {
		t.Fatal(res.Message)
	}
	if asked.Load() < 4 {
		t.Fatalf("passed after %d lookups, with the view still up", asked.Load())
	}
}

// A count is an absence check too when it sets an upper bound.
func TestAssertCountConfirmsAboveModal(t *testing.T) {
	d, _, _ := newTestDriver(t, aboveModalAgent(nil))
	res := d.Execute(&flow.AssertVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: 300}, Selector: flow.Selector{Text: "Confirm"}, Count: "0"})
	if res.Success {
		t.Fatal("count 0 passed with a match on screen above a modal view")
	}
	d2, fa2, _ := newTestDriver(t, aboveModalAgent(nil))
	res = d2.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Confirm"}, Count: "1"})
	if !res.Success {
		t.Fatal(res.Message)
	}
	if flags := aboveModalFlags(fa2); len(flags) != 2 || flags[0] || !flags[1] {
		t.Fatalf("lookups = %v, want a plain miss then an aboveModal read", flags)
	}
	d3, fa3, _ := newTestDriver(t, aboveModalAgent(new(atomic.Bool)))
	res = d3.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Panel"}, Count: "1"})
	if !res.Success {
		t.Fatal(res.Message)
	}
	if flags := aboveModalFlags(fa3); len(flags) != 2 || flags[0] || !flags[1] {
		t.Fatalf("lookups = %v, want the count and one confirming aboveModal read", flags)
	}
}

// Over the default 17 s wait with nothing found, the schedule asks five
// times: after the first miss, then past 1, 2, 4 and 8 s. With the read made
// when the budget has run out that is 6 aboveModal reads, against ~80 polls.
func TestAboveModalScheduleOverDefaultWait(t *testing.T) {
	var s aboveModalSchedule
	var at []time.Duration
	step := 200 * time.Millisecond // pollInterval plus a lookup
	attempt := 0
	for elapsed := time.Duration(0); elapsed <= defaultFindTimeout; elapsed += step {
		if s.due(attempt, elapsed, defaultFindTimeout) {
			at = append(at, elapsed)
		}
		attempt++
	}
	want := []time.Duration{step, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	if len(at) != len(want) {
		t.Fatalf("aboveModal reads at %v, want %v", at, want)
	}
	for i := range want {
		if at[i] != want[i] {
			t.Fatalf("aboveModal reads at %v, want %v", at, want)
		}
	}
	// A slow lookup that skips past several marks asks once, not once per mark.
	s = aboveModalSchedule{}
	s.due(0, 0, defaultFindTimeout)
	s.due(1, step, defaultFindTimeout)
	if !s.due(2, 5*time.Second, defaultFindTimeout) || s.due(3, 5200*time.Millisecond, defaultFindTimeout) {
		t.Fatal("after a 5 s gap the schedule should ask once and wait for 8 s")
	}
}

// The same over a real wait: 2.5 s with nothing found is three aboveModal
// reads (after the first miss, past 1 s, and the last one).
func TestFindElementAboveModalReadsOverAWait(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(new(atomic.Bool)))
	if _, _, err := d.findElement(flow.Selector{Text: "Nowhere"}, false, 2500); err == nil {
		t.Fatal("found an element that is not there")
	}
	flags := aboveModalFlags(fa)
	if n := countTrue(flags); n != 3 || !flags[len(flags)-1] {
		t.Fatalf("aboveModal lookups = %d of %d (%v), want 3 with the last one", n, len(flags), flags)
	}
}

// A view that comes up over a modal view 1.2 s into the wait is found by the
// read past 2 s, not at the end of a 10 s budget.
func TestFindElementFindsLateViewAboveModalSoon(t *testing.T) {
	var up atomic.Bool
	d, _, _ := newTestDriver(t, aboveModalAgent(&up))
	timer := time.AfterFunc(1200*time.Millisecond, func() { up.Store(true) })
	defer timer.Stop()
	start := time.Now()
	n, _, err := d.findElement(flow.Selector{Text: "Confirm"}, false, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); n.Label != "Confirm" || took < 1200*time.Millisecond || took > 3*time.Second {
		t.Fatalf("found %q after %v, want the sheet's button between 1.2 s and 3 s", n.Label, took)
	}
}

// Relative selectors read the whole tree with `snapshot`; the miss path asks
// the same way.
func TestRelativeSelectorAsksAboveModalAfterFirstMiss(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(nil))
	sel := flow.Selector{Text: "Confirm", Below: &flow.Selector{Text: "Panel"}}
	if _, _, err := d.findElement(sel, false, 0); err != nil {
		t.Fatal(err)
	}
	snaps := fa.sent("snapshot")
	if len(snaps) != 2 || snaps[0].AboveModal || !snaps[1].AboveModal {
		t.Fatalf("snapshots = %+v, want a plain one then an aboveModal one", snaps)
	}
}

// The hierarchy a person reads includes what is drawn over a modal view.
func TestHierarchyAsksAboveModal(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(nil))
	raw, err := d.Hierarchy()
	if err != nil {
		t.Fatal(err)
	}
	snaps := fa.sent("snapshot")
	if len(snaps) != 1 || !snaps[0].AboveModal || !snaps[0].Alerts {
		t.Fatalf("snapshot args = %+v, want aboveModal and alerts", snaps)
	}
	if !strings.Contains(string(raw), `"label":"Confirm"`) || !strings.Contains(string(raw), `"label":"Panel"`) {
		t.Fatalf("hierarchy = %s, want the page and the sheet", raw)
	}
}

func TestScrollUntilVisibleAsksAboveModalAfterFirstScroll(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(nil))
	res := d.Execute(&flow.ScrollUntilVisibleStep{Element: flow.Selector{Text: "Confirm"}})
	if !res.Success {
		t.Fatal(res.Message)
	}
	if flags := aboveModalFlags(fa); len(flags) < 2 || flags[0] || !flags[1] {
		t.Fatalf("lookups = %v, want a plain one then an aboveModal one", flags)
	}
}
