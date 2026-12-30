package devicelab

import "testing"

// A display that turns only after setOrientation returned (the launcher was in
// front) is seen at the next size lookup.
func TestScreenSizeFollowsLateRotation(t *testing.T) {
	d := &Driver{cachedScreenW: 1080, cachedScreenH: 2400, wantRotation: 1}
	d.noteRotation(0)
	d.device = &mockShell{out: "mCurrentOrientation=1"}

	w, h, ok := d.physicalScreenSize()
	if !ok || w != 2400 || h != 1080 {
		t.Fatalf("size = %dx%d (%v), want 2400x1080", w, h, ok)
	}
}
