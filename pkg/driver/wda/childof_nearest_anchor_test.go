package wda

import (
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// A list of three rows, each a title and a menu button. The title sits two
// levels below the row, so every container of "Row B" up to the root holds it.
const nearestAnchorRows = `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
<XCUIElementTypeApplication type="XCUIElementTypeApplication" name="TestApp" label="TestApp" enabled="true" visible="true" x="0" y="0" width="390" height="844">
<XCUIElementTypeTable type="XCUIElementTypeTable" name="list" enabled="true" visible="true" x="0" y="100" width="390" height="300">
<XCUIElementTypeCell type="XCUIElementTypeCell" name="row" enabled="true" visible="true" x="0" y="100" width="390" height="80">
<XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" visible="true" x="10" y="110" width="300" height="60">
<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" name="title" label="Row A" enabled="true" visible="true" x="10" y="110" width="300" height="60"/>
</XCUIElementTypeOther>
<XCUIElementTypeButton type="XCUIElementTypeButton" name="more" label="mA" enabled="true" visible="true" x="320" y="110" width="60" height="60"/>
</XCUIElementTypeCell>
<XCUIElementTypeCell type="XCUIElementTypeCell" name="row" enabled="true" visible="true" x="0" y="200" width="390" height="80">
<XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" visible="true" x="10" y="210" width="300" height="60">
<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" name="title" label="Row B" enabled="true" visible="true" x="10" y="210" width="300" height="60"/>
</XCUIElementTypeOther>
<XCUIElementTypeButton type="XCUIElementTypeButton" name="more" label="mB" enabled="true" visible="true" x="320" y="210" width="60" height="60"/>
</XCUIElementTypeCell>
<XCUIElementTypeCell type="XCUIElementTypeCell" name="row" enabled="true" visible="true" x="0" y="300" width="390" height="80">
<XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" visible="true" x="10" y="310" width="300" height="60">
<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" name="title" label="Row C" enabled="true" visible="true" x="10" y="310" width="300" height="60"/>
</XCUIElementTypeOther>
<XCUIElementTypeButton type="XCUIElementTypeButton" name="more" label="mC" enabled="true" visible="true" x="320" y="310" width="60" height="60"/>
</XCUIElementTypeCell>
</XCUIElementTypeTable>
</XCUIElementTypeApplication>
</AppiumAUT>`

// The same list with Row B wrapped in one more container.
const wrappedRowB = `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
<XCUIElementTypeApplication type="XCUIElementTypeApplication" name="TestApp" label="TestApp" enabled="true" visible="true" x="0" y="0" width="390" height="844">
<XCUIElementTypeTable type="XCUIElementTypeTable" name="list" enabled="true" visible="true" x="0" y="100" width="390" height="300">
<XCUIElementTypeCell type="XCUIElementTypeCell" name="row" enabled="true" visible="true" x="0" y="100" width="390" height="80">
<XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" visible="true" x="10" y="110" width="300" height="60">
<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" name="title" label="Row A" enabled="true" visible="true" x="10" y="110" width="300" height="60"/>
</XCUIElementTypeOther>
<XCUIElementTypeButton type="XCUIElementTypeButton" name="more" label="mA" enabled="true" visible="true" x="320" y="110" width="60" height="60"/>
</XCUIElementTypeCell>
<XCUIElementTypeOther type="XCUIElementTypeOther" name="wrap" enabled="true" visible="true" x="0" y="200" width="390" height="80">
<XCUIElementTypeCell type="XCUIElementTypeCell" name="row" enabled="true" visible="true" x="0" y="200" width="390" height="80">
<XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" visible="true" x="10" y="210" width="300" height="60">
<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" name="title" label="Row B" enabled="true" visible="true" x="10" y="210" width="300" height="60"/>
</XCUIElementTypeOther>
<XCUIElementTypeButton type="XCUIElementTypeButton" name="more" label="mB" enabled="true" visible="true" x="320" y="210" width="60" height="60"/>
</XCUIElementTypeCell>
</XCUIElementTypeOther>
<XCUIElementTypeCell type="XCUIElementTypeCell" name="row" enabled="true" visible="true" x="0" y="300" width="390" height="80">
<XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" visible="true" x="10" y="310" width="300" height="60">
<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" name="title" label="Row C" enabled="true" visible="true" x="10" y="310" width="300" height="60"/>
</XCUIElementTypeOther>
<XCUIElementTypeButton type="XCUIElementTypeButton" name="more" label="mC" enabled="true" visible="true" x="320" y="310" width="60" height="60"/>
</XCUIElementTypeCell>
</XCUIElementTypeTable>
</XCUIElementTypeApplication>
</AppiumAUT>`

// childOf with an anchor that is only containsDescendants acts inside the
// nearest container that holds a match (the row), not inside the root, which
// also holds every other row's button (#309). An anchor with an id is not
// reordered.
func TestChildOfContainsDescendantsOnlyPicksNearestAnchor(t *testing.T) {
	resolve := func(source string, sel flow.Selector) (*core.ElementInfo, error) {
		elements, err := ParsePageSource(source)
		if err != nil {
			t.Fatal(err)
		}
		return (&Driver{}).resolveRelativeSelector(sel, elements)
	}

	containsOnly := func(title string) flow.Selector {
		return flow.Selector{
			ID:      "more",
			ChildOf: &flow.Selector{ContainsDescendants: []*flow.Selector{{Text: title}}},
		}
	}
	for title, want := range map[string]string{
		"Row A": "mA",
		"Row B": "mB",
		"Row C": "mC",
	} {
		info, err := resolve(nearestAnchorRows, containsOnly(title))
		if err != nil || info == nil || info.Text != want {
			t.Errorf("childOf containsDescendants %q = %+v, %v; want %s", title, info, err, want)
		}
	}
	if info, err := resolve(nearestAnchorRows, containsOnly("Row Z")); err == nil || !strings.Contains(err.Error(), "anchor element not found") {
		t.Errorf("descendant that matches nothing = %+v, %v; want anchor element not found", info, err)
	}

	// An anchor with an id keeps its order: the rows sit at different depths
	// here (Row B is wrapped), and the first row in document order still wins.
	if info, err := resolve(wrappedRowB, flow.Selector{ID: "more", ChildOf: &flow.Selector{ID: "row"}}); err != nil || info == nil || info.Text != "mA" {
		t.Errorf("childOf id row = %+v, %v; want mA", info, err)
	}

	// An anchor that holds only another relative selector is not reordered: as
	// before, its matches start at the root, so index 1 counts every more on
	// the screen and gives Row B's.
	sel := flow.Selector{ID: "more", Index: "1", ChildOf: &flow.Selector{ContainsChild: &flow.Selector{Text: "Row A"}}}
	if info, err := resolve(nearestAnchorRows, sel); err != nil || info == nil || info.Text != "mB" {
		t.Errorf("childOf containsChild Row A, index 1 = %+v, %v; want mB", info, err)
	}
}
