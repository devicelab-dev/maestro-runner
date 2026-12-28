package apksim

import (
	"encoding/json"
	"fmt"
)

// ViewDump is the parsed `dump-views` reply: the display and every window of
// the app process, bottom to top.
type ViewDump struct {
	Display Display  `json:"display"`
	Windows []Window `json:"windows"`
}

// Window is one window of the app (activity, dialog, popup).
type Window struct {
	Name          string `json:"name"`
	Title         string `json:"title"`
	DrawsFinished int    `json:"drawsFinished"`
	Root          *Node  `json:"root"`
}

// Node is one view, or one Compose semantics node (Virtual).
//
// Optional booleans are pointers: apksim leaves out what a node does not
// report (checked, selected, scrollable, ... are not reported at the time of
// writing), and absent must not read as false where it matters.
type Node struct {
	Class      string  `json:"class"`
	ID         *string `json:"id"`
	ResourceID *string `json:"resourceId"`
	TestTag    *string `json:"testTag"`
	Bounds     []int   `json:"bounds"`
	Visibility string  `json:"visibility"`
	Shown      *bool   `json:"shown"`
	Virtual    bool    `json:"virtual"`
	VirtualID  int64   `json:"virtualId"`

	Text *string `json:"text"`
	Desc *string `json:"desc"`
	Hint *string `json:"hint"`
	// Error is the field's validation error, when reported.
	Error *string `json:"error"`

	Focused       bool  `json:"focused"`
	Focusable     bool  `json:"focusable"`
	Enabled       *bool `json:"enabled"`
	Clickable     bool  `json:"clickable"`
	LongClickable bool  `json:"longClickable"`
	Checkable     *bool `json:"checkable"`
	Checked       *bool `json:"checked"`
	Selected      *bool `json:"selected"`
	Scrollable    *bool `json:"scrollable"`
	Password      *bool `json:"password"`

	Children []*Node `json:"children"`
}

// ParseViewDump decodes a `dump-views` payload.
func ParseViewDump(data []byte) (*ViewDump, error) {
	var d ViewDump
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("apksim: dump-views: %w", err)
	}
	return &d, nil
}

// isShown reports whether the node is drawn: shown (when reported) and
// VISIBLE (when reported).
func (n *Node) isShown() bool {
	if n.Shown != nil && !*n.Shown {
		return false
	}
	return n.Visibility == "" || n.Visibility == "VISIBLE"
}

// isEnabled reports enabled, true when not reported.
func (n *Node) isEnabled() bool { return n.Enabled == nil || *n.Enabled }

// Rect returns left, top, right, bottom (zeros when missing).
func (n *Node) Rect() (l, t, r, b int) {
	if len(n.Bounds) != 4 {
		return 0, 0, 0, 0
	}
	return n.Bounds[0], n.Bounds[1], n.Bounds[2], n.Bounds[3]
}

// str returns *p or "".
func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// FocusedNode returns the deepest focused node, searching windows top first.
func (d *ViewDump) FocusedNode() *Node {
	for i := len(d.Windows) - 1; i >= 0; i-- {
		if n := deepestFocused(d.Windows[i].Root); n != nil {
			return n
		}
	}
	return nil
}

func deepestFocused(n *Node) *Node {
	if n == nil || !n.isShown() {
		return nil
	}
	for _, c := range n.Children {
		if f := deepestFocused(c); f != nil {
			return f
		}
	}
	if n.Focused {
		return n
	}
	return nil
}

// WindowsDrawn reports whether the dump has at least one window that has
// finished a draw.
func (d *ViewDump) WindowsDrawn() bool {
	for _, w := range d.Windows {
		if w.DrawsFinished > 0 && w.Root != nil {
			return true
		}
	}
	return false
}
