package devicelab

import (
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// deviceFindClient answers the device's own lookup with an element that has
// no text, as the agent does for a node with only a content-desc.
type deviceFindClient struct {
	*splitClient
}

func (c *deviceFindClient) FindElement(string, string) (*uiautomator2.Element, error) {
	return uiautomator2.NewCachedElement("el-1", "", uiautomator2.ElementRect{X: 0, Y: 300, Width: 1080, Height: 60}), nil
}

// The case seen on a Samsung M16 for #300: the device's own lookup finds the
// element and hands back an empty text; the content-desc comes from the
// screen snapshot.
func TestCopyTextFrom_ContentDescOnly_DeviceLookup(t *testing.T) {
	c := &deviceFindClient{&splitClient{trackingClient: newTrackingClient(), snapshot: slotsScreen, source: slotsScreen}}
	d := New(c, &core.PlatformInfo{}, &mockShell{})

	res := d.copyTextFrom(&flow.CopyTextFromStep{BaseStep: flow.BaseStep{TimeoutMs: 500}, Selector: flow.Selector{Text: ".*SLOTS.*", Index: "0"}})
	if text, _ := res.Data.(string); !res.Success || text != "3/8 SLOTS" {
		t.Errorf("copied %q (%v), want the content-desc \"3/8 SLOTS\"", res.Data, res.Error)
	}
}

// slotsScreen is the screen from #300: a label that has no text, only a
// content-desc, as Compose and React Native apps often expose one.
const slotsScreen = `<hierarchy rotation="0">
<node index="0" text="" resource-id="" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" displayed="true" enabled="true">
<node index="0" text="Garage" resource-id="title" class="android.widget.TextView" bounds="[0,100][1080,160]" displayed="true" enabled="true"/>
<node index="1" text="" content-desc="3/8 SLOTS" resource-id="slots" class="android.view.View" bounds="[0,300][1080,360]" displayed="true" enabled="true"/>
</node>
</hierarchy>`

// copyTextFrom on an element matched by its content-desc copies the
// content-desc, with and without an index and for a relative selector (#300).
func TestCopyTextFrom_ContentDescOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		sel  flow.Selector
	}{
		{"text", flow.Selector{Text: `.*\d+/\d+ SLOTS.*`}},
		{"text and index", flow.Selector{Text: `.*\d+/\d+ SLOTS.*`, Index: "0"}},
		{"below", flow.Selector{Text: ".*SLOTS.*", Below: &flow.Selector{Text: "Garage"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &splitClient{trackingClient: newTrackingClient(), snapshot: slotsScreen, source: slotsScreen}
			d := New(c, &core.PlatformInfo{}, &mockShell{})

			res := d.copyTextFrom(&flow.CopyTextFromStep{BaseStep: flow.BaseStep{TimeoutMs: 500}, Selector: tc.sel})
			if !res.Success {
				t.Fatalf("copyTextFrom: %v", res.Error)
			}
			if text, _ := res.Data.(string); text != "3/8 SLOTS" {
				t.Errorf("copied %q, want the content-desc \"3/8 SLOTS\"", res.Data)
			}
		})
	}
}

// An element that has a text still copies the text.
func TestCopyTextFrom_TextWinsOverContentDesc(t *testing.T) {
	c := &splitClient{trackingClient: newTrackingClient(), snapshot: slotsScreen, source: slotsScreen}
	d := New(c, &core.PlatformInfo{}, &mockShell{})

	res := d.copyTextFrom(&flow.CopyTextFromStep{BaseStep: flow.BaseStep{TimeoutMs: 500}, Selector: flow.Selector{Text: "Garage", Index: "0"}})
	if text, _ := res.Data.(string); !res.Success || text != "Garage" {
		t.Errorf("copied %q (%v), want \"Garage\"", res.Data, res.Error)
	}
}
