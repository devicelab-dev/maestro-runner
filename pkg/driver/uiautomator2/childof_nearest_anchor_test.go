package uiautomator2

import (
	"net/http"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// A list of three rows, each a title and a menu button. The title sits two
// levels below the row, so every container of "Row B" up to the root holds it.
const nearestAnchorRows = `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy rotation="0">
<node index="0" text="" resource-id="" class="android.widget.FrameLayout" bounds="[0,0][1080,2000]" displayed="true" enabled="true">
<node index="0" text="" resource-id="list" class="androidx.recyclerview.widget.RecyclerView" bounds="[0,100][1080,700]" displayed="true" enabled="true">
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,100][1080,300]" displayed="true" enabled="true" clickable="true">
<node index="0" text="" resource-id="" class="android.widget.LinearLayout" bounds="[0,100][900,300]" displayed="true" enabled="true">
<node index="0" text="" resource-id="" class="android.view.ViewGroup" bounds="[40,120][900,180]" displayed="true" enabled="true">
<node index="0" text="Row A" resource-id="title" class="android.widget.TextView" bounds="[40,120][900,180]" displayed="true" enabled="true"/>
</node>
</node>
<node index="1" text="mA" resource-id="more" class="android.widget.ImageButton" bounds="[920,140][1060,260]" displayed="true" enabled="true" clickable="true"/>
</node>
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,300][1080,500]" displayed="true" enabled="true" clickable="true">
<node index="0" text="" resource-id="" class="android.widget.LinearLayout" bounds="[0,300][900,500]" displayed="true" enabled="true">
<node index="0" text="" resource-id="" class="android.view.ViewGroup" bounds="[40,320][900,380]" displayed="true" enabled="true">
<node index="0" text="Row B" resource-id="title" class="android.widget.TextView" bounds="[40,320][900,380]" displayed="true" enabled="true"/>
</node>
</node>
<node index="1" text="mB" resource-id="more" class="android.widget.ImageButton" bounds="[920,340][1060,460]" displayed="true" enabled="true" clickable="true"/>
</node>
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,500][1080,700]" displayed="true" enabled="true" clickable="true">
<node index="0" text="" resource-id="" class="android.widget.LinearLayout" bounds="[0,500][900,700]" displayed="true" enabled="true">
<node index="0" text="" resource-id="" class="android.view.ViewGroup" bounds="[40,520][900,580]" displayed="true" enabled="true">
<node index="0" text="Row C" resource-id="title" class="android.widget.TextView" bounds="[40,520][900,580]" displayed="true" enabled="true"/>
</node>
</node>
<node index="1" text="mC" resource-id="more" class="android.widget.ImageButton" bounds="[920,540][1060,660]" displayed="true" enabled="true" clickable="true"/>
</node>
</node>
</node>
</hierarchy>`

// The same list with Row B wrapped in one more container.
const wrappedRowB = `<?xml version="1.0" encoding="UTF-8"?>
<hierarchy rotation="0">
<node index="0" text="" resource-id="" class="android.widget.FrameLayout" bounds="[0,0][1080,2000]" displayed="true" enabled="true">
<node index="0" text="" resource-id="list" class="androidx.recyclerview.widget.RecyclerView" bounds="[0,100][1080,700]" displayed="true" enabled="true">
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,100][1080,300]" displayed="true" enabled="true" clickable="true">
<node index="0" text="" resource-id="" class="android.widget.LinearLayout" bounds="[0,100][900,300]" displayed="true" enabled="true">
<node index="0" text="" resource-id="" class="android.view.ViewGroup" bounds="[40,120][900,180]" displayed="true" enabled="true">
<node index="0" text="Row A" resource-id="title" class="android.widget.TextView" bounds="[40,120][900,180]" displayed="true" enabled="true"/>
</node>
</node>
<node index="1" text="mA" resource-id="more" class="android.widget.ImageButton" bounds="[920,140][1060,260]" displayed="true" enabled="true" clickable="true"/>
</node>
<node index="0" text="" resource-id="wrap" class="android.widget.FrameLayout" bounds="[0,300][1080,500]" displayed="true" enabled="true">
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,300][1080,500]" displayed="true" enabled="true" clickable="true">
<node index="0" text="" resource-id="" class="android.widget.LinearLayout" bounds="[0,300][900,500]" displayed="true" enabled="true">
<node index="0" text="" resource-id="" class="android.view.ViewGroup" bounds="[40,320][900,380]" displayed="true" enabled="true">
<node index="0" text="Row B" resource-id="title" class="android.widget.TextView" bounds="[40,320][900,380]" displayed="true" enabled="true"/>
</node>
</node>
<node index="1" text="mB" resource-id="more" class="android.widget.ImageButton" bounds="[920,340][1060,460]" displayed="true" enabled="true" clickable="true"/>
</node>
</node>
<node index="0" text="" resource-id="row" class="android.widget.LinearLayout" bounds="[0,500][1080,700]" displayed="true" enabled="true" clickable="true">
<node index="0" text="" resource-id="" class="android.widget.LinearLayout" bounds="[0,500][900,700]" displayed="true" enabled="true">
<node index="0" text="" resource-id="" class="android.view.ViewGroup" bounds="[40,520][900,580]" displayed="true" enabled="true">
<node index="0" text="Row C" resource-id="title" class="android.widget.TextView" bounds="[40,520][900,580]" displayed="true" enabled="true"/>
</node>
</node>
<node index="1" text="mC" resource-id="more" class="android.widget.ImageButton" bounds="[920,540][1060,660]" displayed="true" enabled="true" clickable="true"/>
</node>
</node>
</node>
</hierarchy>`

// childOf with an anchor that is only containsDescendants acts inside the
// nearest container that holds a match (the row), not inside the root, which
// also holds every other row's button (#309). An anchor with an id is not
// reordered.
func TestChildOfContainsDescendantsOnlyPicksNearestAnchor(t *testing.T) {
	// resolveRelativeSelector is the path a tapOn takes.
	resolve := func(source string, sel flow.Selector) (*core.ElementInfo, error) {
		server := setupMockServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
			"GET /source": func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]interface{}{"value": source})
			},
		})
		defer server.Close()
		return New(newMockHTTPClient(server.URL).Client, nil, nil).resolveRelativeSelector(sel)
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

	// A nested relative anchor: the title in Row B, then the button below it.
	// Before the change the inner childOf found Row A's title, so this gave mB.
	nested := flow.Selector{
		ID:    "more",
		Below: &flow.Selector{ID: "title", ChildOf: &flow.Selector{ContainsDescendants: []*flow.Selector{{Text: "Row B"}}}},
	}
	if info, err := resolve(nearestAnchorRows, nested); err != nil || info == nil || info.Text != "mC" {
		t.Errorf("below a childOf-located title = %+v, %v; want mC", info, err)
	}
}
