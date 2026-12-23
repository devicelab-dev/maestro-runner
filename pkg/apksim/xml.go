package apksim

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

// ToUIAutomatorXML renders the dump in the shape `uiautomator dump` and the
// UIAutomator2 server produce (<hierarchy><node .../></hierarchy>), so
// uiautomator2.ParsePageSource and every page-source filter work unchanged.
//
// Rules:
//   - windows are written top first (a dialog before the activity under it),
//     so document order prefers what is on top;
//   - a node that is not shown (shown=false or visibility != VISIBLE) is left
//     out with its subtree;
//   - a disabled node disables its subtree, as merged Compose semantics do;
//   - bounds are clipped to every scrollable ancestor, so a row scrolled
//     under a toolbar reports (and is tapped at) only its visible part, and
//     a node scrolled out entirely is left out with its subtree;
//   - resource-id is resourceId, else testTag, else id;
//   - scrollable is the reported flag, else guessed from the class.
func ToUIAutomatorXML(d *ViewDump) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>`)
	fmt.Fprintf(&b, `<hierarchy index="0" class="hierarchy" rotation="%d" width="%d" height="%d">`,
		RotationIndex(d.Display.Rotation), d.Display.Width, d.Display.Height)
	idx := 0
	for i := len(d.Windows) - 1; i >= 0; i-- {
		w := d.Windows[i]
		if w.Root == nil {
			continue
		}
		writeNode(&b, w.Root, windowPackage(w), idx, true, nil)
		idx++
	}
	b.WriteString(`</hierarchy>`)
	return b.Bytes()
}

// windowPackage is the package part of a window title "pkg/Activity".
func windowPackage(w Window) string {
	t := w.Title
	if t == "" {
		t = w.Name
	}
	if i := strings.Index(t, "/"); i > 0 {
		return t[:i]
	}
	return ""
}

// rect is left, top, right, bottom.
type rect struct{ l, t, r, b int }

func (a rect) empty() bool { return a.r <= a.l || a.b <= a.t }

func (a rect) intersect(o rect) rect {
	return rect{max(a.l, o.l), max(a.t, o.t), min(a.r, o.r), min(a.b, o.b)}
}

// writeNode writes n and its subtree and reports whether it wrote anything;
// clip is the intersection of the scrollable ancestors' bounds (nil: none).
func writeNode(b *bytes.Buffer, n *Node, pkg string, index int, parentEnabled bool, clip *rect) bool {
	if n == nil || !n.isShown() {
		return false
	}
	enabled := parentEnabled && n.isEnabled()
	l, t, r, bt := n.Rect()
	own := rect{l, t, r, bt}
	if clip != nil && !own.empty() {
		c := own.intersect(*clip)
		if c.empty() {
			return false // scrolled out of its container
		}
		l, t, r, bt = c.l, c.t, c.r, c.b
	}
	childClip := clip
	if isScrollable(n) && !own.empty() {
		c := rect{l, t, r, bt}
		childClip = &c
	}

	b.WriteString(`<node`)
	attr(b, "index", strconv.Itoa(index))
	attr(b, "text", str(n.Text))
	attr(b, "resource-id", nodeResourceID(n))
	attr(b, "class", n.Class)
	attr(b, "package", pkg)
	attr(b, "content-desc", str(n.Desc))
	if n.Hint != nil {
		attr(b, "hint", *n.Hint)
	}
	if n.Error != nil {
		attr(b, "error", *n.Error)
	}
	attr(b, "checkable", boolStr(n.Checkable != nil && *n.Checkable || n.Checked != nil))
	attr(b, "checked", boolStr(n.Checked != nil && *n.Checked))
	attr(b, "clickable", boolStr(n.Clickable))
	attr(b, "enabled", boolStr(enabled))
	attr(b, "focusable", boolStr(n.Focusable || isEditable(n)))
	attr(b, "focused", boolStr(n.Focused))
	attr(b, "scrollable", boolStr(isScrollable(n)))
	attr(b, "long-clickable", boolStr(n.LongClickable))
	attr(b, "password", boolStr(n.Password != nil && *n.Password))
	attr(b, "selected", boolStr(n.Selected != nil && *n.Selected))
	attr(b, "bounds", fmt.Sprintf("[%d,%d][%d,%d]", l, t, r, bt))
	attr(b, "displayed", "true")
	if n.Virtual {
		attr(b, "virtual-id", strconv.FormatInt(n.VirtualID, 10))
	}
	if len(n.Children) == 0 {
		b.WriteString(`/>`)
		return true
	}
	b.WriteString(`>`)
	ci := 0
	for _, c := range n.Children {
		if writeNode(b, c, pkg, ci, enabled, childClip) {
			ci++
		}
	}
	b.WriteString(`</node>`)
	return true
}

func attr(b *bytes.Buffer, name, value string) {
	b.WriteByte(' ')
	b.WriteString(name)
	b.WriteString(`="`)
	_ = xml.EscapeText(b, []byte(value))
	b.WriteByte('"')
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// nodeResourceID is resourceId, else the Compose testTag, else the bare id.
func nodeResourceID(n *Node) string {
	if s := str(n.ResourceID); s != "" {
		return s
	}
	if s := str(n.TestTag); s != "" {
		return s
	}
	return str(n.ID)
}

func isEditable(n *Node) bool {
	return strings.HasSuffix(n.Class, "EditText")
}

var scrollableClasses = []string{
	"ScrollView", "HorizontalScrollView", "NestedScrollView", "RecyclerView",
	"ListView", "GridView", "ViewPager", "ViewPager2", "AbsListView",
}

func isScrollable(n *Node) bool {
	if n.Scrollable != nil {
		return *n.Scrollable
	}
	cls := n.Class
	if i := strings.LastIndexAny(cls, ".$"); i >= 0 {
		cls = cls[i+1:]
	}
	for _, s := range scrollableClasses {
		if cls == s {
			return true
		}
	}
	return false
}

// RotationIndex turns a reported rotation into 0-3, accepting either the
// Surface.ROTATION_* index or degrees.
func RotationIndex(r int) int {
	if r > 3 {
		return (r / 90) % 4
	}
	if r < 0 {
		return 0
	}
	return r
}
