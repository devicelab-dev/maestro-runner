package devicelab

import (
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// A task row: the title sits in a column next to the row's ⋮, and nothing in
// the row is clickable. A second list behind it has a clickable row with its
// own ⋮.
const taskRows = `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy rotation="0">
<node index="0" text="" resource-id="" class="android.widget.FrameLayout" bounds="[0,0][1080,2000]" displayed="true" enabled="true">
<node index="0" text="" resource-id="behind" class="android.widget.LinearLayout" bounds="[0,400][1080,2000]" displayed="true" enabled="true">
<node index="0" text="" resource-id="item" class="android.widget.LinearLayout" bounds="[0,480][1080,670]" displayed="true" enabled="true" clickable="true">
<node index="0" text="Folder" resource-id="title" class="android.widget.TextView" bounds="[40,500][900,600]" displayed="true" enabled="true"/>
<node index="1" text="" resource-id="more" class="android.widget.ImageView" bounds="[920,510][1080,630]" displayed="true" enabled="true" clickable="true"/>
</node>
</node>
<node index="1" text="" resource-id="list" class="android.widget.LinearLayout" bounds="[0,260][1080,2000]" displayed="true" enabled="true">
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,260][1080,520]" displayed="true" enabled="true">
<node index="0" text="" resource-id="column" class="android.widget.LinearLayout" bounds="[45,300][920,490]" displayed="true" enabled="true">
<node index="0" text="Upload : a.dat" resource-id="title" class="android.widget.TextView" bounds="[45,300][920,420]" displayed="true" enabled="true"/>
</node>
<node index="1" text="" resource-id="more" class="android.widget.ImageView" bounds="[940,330][1060,450]" displayed="true" enabled="true" clickable="true"/>
</node>
</node>
</node>
</hierarchy>`

// childOf: {containsChild: {containsChild: title}} is the row whose child holds
// the title, as in Maestro: the anchor resolved from the inner relative
// selector must keep its place in the tree, so the outer containsChild picks
// the row around it and not the column itself.
func TestChildOfNestedContainsChild(t *testing.T) {
	elements, err := ParsePageSource(taskRows)
	if err != nil {
		t.Fatal(err)
	}
	d := &Driver{}
	sel := flow.Selector{
		ID: "more",
		ChildOf: &flow.Selector{
			ContainsChild: &flow.Selector{
				ContainsChild: &flow.Selector{ID: "title", Text: "Upload : a.dat"},
			},
		},
	}
	_, info, err := d.findElementRelativeWithElements(sel, elements)
	if err != nil || info == nil {
		t.Fatalf("got %+v, %v; want the task row's more button", info, err)
	}
	if want := (struct{ x, y int }{940, 330}); info.Bounds.X != want.x || info.Bounds.Y != want.y {
		t.Errorf("tapped %+v, want the task row's more button at %v", info.Bounds, want)
	}
}
