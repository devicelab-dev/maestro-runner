package devicelab_ios

import (
	"strings"
	"sync/atomic"
	"testing"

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

// An element that is nowhere costs two aboveModal reads however long the
// wait: the one after the first miss and the last one.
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

// Absence checks stay on the plain tree when nothing is known to be drawn
// over a modal view.
func TestAssertNotVisibleAsksPlain(t *testing.T) {
	d, fa, _ := newTestDriver(t, aboveModalAgent(new(atomic.Bool)))
	if res := d.Execute(&flow.AssertNotVisibleStep{Selector: flow.Selector{Text: "Nowhere"}}); !res.Success {
		t.Fatal(res.Message)
	}
	if flags := aboveModalFlags(fa); len(flags) != 1 || flags[0] {
		t.Fatalf("lookups = %v, want one plain lookup", flags)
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
