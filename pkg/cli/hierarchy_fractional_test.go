package cli

import (
	"strings"
	"testing"
)

// The legacy DeviceLab iOS runner reports fractional points; the hierarchy
// command failed on them ("cannot unmarshal number 158.33").
func TestFormatHierarchyTakesFractionalRects(t *testing.T) {
	raw := []byte(`{"nodes":[
		{"index":0,"type":"Application","label":"App","rect":{"x":0,"y":0,"width":402,"height":874},"enabled":true},
		{"index":1,"type":"StaticText","label":"Sheet title","identifier":"sheet_title_label","rect":{"x":158.33333333333334,"y":598.6666666666666,"width":85.33333333333333,"height":20.5},"enabled":true,"parentIndex":0}
	]}`)

	out, err := formatHierarchy(raw, false, "")
	if err != nil {
		t.Fatalf("formatHierarchy: %v", err)
	}
	for _, want := range []string{`"sheet_title_label"`, `"x": 158`, `"y": 599`, `"width": 85`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
}
