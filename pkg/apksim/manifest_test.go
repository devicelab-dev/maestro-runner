package apksim

import (
	"encoding/binary"
	"testing"
)

// axml builds a minimal binary AndroidManifest.xml (UTF-8 string pool,
// resource map for android:name and android:enabled).
type axml struct {
	strs  []string
	index map[string]uint32
	body  []byte
}

type xattr struct {
	name  string
	value string // string value; "true"/"false" for enabled (a boolean)
}

type xelem struct {
	name     string
	attrs    []xattr
	children []xelem
}

func newAXML() *axml {
	a := &axml{index: map[string]uint32{}}
	a.str("name") // 0: android:name
	a.str("enabled")
	return a
}

func (a *axml) str(s string) uint32 {
	if i, ok := a.index[s]; ok {
		return i
	}
	i := uint32(len(a.strs))
	a.strs = append(a.strs, s)
	a.index[s] = i
	return i
}

var le = binary.LittleEndian

func u16(b []byte, v uint16) []byte { return le.AppendUint16(b, v) }
func u32(b []byte, v uint32) []byte { return le.AppendUint32(b, v) }

func (a *axml) elem(e xelem) {
	ext := u32(nil, 0xFFFFFFFF)
	ext = u32(ext, a.str(e.name))
	ext = u16(ext, 20)
	ext = u16(ext, 20)
	ext = u16(ext, uint16(len(e.attrs)))
	ext = u16(ext, 0)
	ext = u16(ext, 0)
	ext = u16(ext, 0)
	for _, at := range e.attrs {
		ext = u32(ext, 0xFFFFFFFF)
		ext = u32(ext, a.str(at.name))
		if at.name == "enabled" {
			ext = u32(ext, 0xFFFFFFFF)
			ext = u16(ext, 8)
			ext = append(ext, 0, 0x12) // TYPE_INT_BOOLEAN
			v := uint32(0)
			if at.value == "true" {
				v = 0xFFFFFFFF
			}
			ext = u32(ext, v)
			continue
		}
		si := a.str(at.value)
		ext = u32(ext, si)
		ext = u16(ext, 8)
		ext = append(ext, 0, 0x03) // TYPE_STRING
		ext = u32(ext, si)
	}
	a.chunk(0x0102, ext)
	for _, c := range e.children {
		a.elem(c)
	}
	end := u32(nil, 0xFFFFFFFF)
	end = u32(end, a.str(e.name))
	a.chunk(0x0103, end)
}

func (a *axml) chunk(typ uint16, ext []byte) {
	c := u16(nil, typ)
	c = u16(c, 16)
	c = u32(c, uint32(16+len(ext)))
	c = u32(c, 1)
	c = u32(c, 0xFFFFFFFF)
	a.body = append(a.body, append(c, ext...)...)
}

func (a *axml) bytes() []byte {
	var data []byte
	var offs []uint32
	for _, s := range a.strs {
		offs = append(offs, uint32(len(data)))
		data = append(data, byte(len(s)), byte(len(s)))
		data = append(data, s...)
		data = append(data, 0)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	start := 28 + 4*len(a.strs)
	pool := u16(nil, 0x0001)
	pool = u16(pool, 28)
	pool = u32(pool, uint32(start+len(data)))
	pool = u32(pool, uint32(len(a.strs)))
	pool = u32(pool, 0)
	pool = u32(pool, 0x100) // UTF-8
	pool = u32(pool, uint32(start))
	pool = u32(pool, 0)
	for _, o := range offs {
		pool = u32(pool, o)
	}
	pool = append(pool, data...)

	res := u16(nil, 0x0180)
	res = u16(res, 8)
	res = u32(res, 16)
	res = u32(res, 0x01010003)
	res = u32(res, 0x0101000e)

	body := append(append(pool, res...), a.body...)
	out := u16(nil, 0x0003)
	out = u16(out, 8)
	out = u32(out, uint32(8+len(body)))
	return append(out, body...)
}

func manifest(app xelem) []byte {
	a := newAXML()
	// Intern every string before the pool is written.
	m := xelem{name: "manifest", attrs: []xattr{{"package", "a.b"}}, children: []xelem{app}}
	a.elem(m)
	return a.bytes()
}

func activity(kind, name string, enabled string, filters ...[]string) xelem {
	e := xelem{name: kind, attrs: []xattr{{"name", name}}}
	if enabled != "" {
		e.attrs = append(e.attrs, xattr{"enabled", enabled})
	}
	for _, f := range filters {
		filter := xelem{name: "intent-filter"}
		for _, x := range f {
			tag := "category"
			if x == "android.intent.action.MAIN" || x == "android.intent.action.VIEW" {
				tag = "action"
			}
			filter.children = append(filter.children, xelem{name: tag, attrs: []xattr{{"name", x}}})
		}
		e.children = append(e.children, filter)
	}
	return e
}

const (
	actMain   = "android.intent.action.MAIN"
	actView   = "android.intent.action.VIEW"
	catLaunch = "android.intent.category.LAUNCHER"
	catBrowse = "android.intent.category.BROWSABLE"
)

func TestLauncherFromManifestEnabledAndPerFilter(t *testing.T) {
	tests := []struct {
		name string
		app  xelem
		want string // "" = error
	}{
		{"plain", xelem{name: "application", children: []xelem{
			activity("activity", ".Main", "", []string{actMain, catLaunch}),
		}}, "a.b/a.b.Main"},
		{"disabled alias skipped", xelem{name: "application", children: []xelem{
			activity("activity-alias", ".Old", "false", []string{actMain, catLaunch}),
			activity("activity-alias", ".New", "true", []string{actMain, catLaunch}),
		}}, "a.b/a.b.New"},
		{"only disabled", xelem{name: "application", children: []xelem{
			activity("activity", ".Main", "false", []string{actMain, catLaunch}),
		}}, ""},
		{"MAIN and LAUNCHER in different filters", xelem{name: "application", children: []xelem{
			activity("activity", ".Split", "", []string{actMain}, []string{actView, catLaunch, catBrowse}),
			activity("activity", ".Real", "", []string{actMain, catLaunch}),
		}}, "a.b/a.b.Real"},
		{"application disabled", xelem{name: "application", attrs: []xattr{{"enabled", "false"}}, children: []xelem{
			activity("activity", ".Main", "", []string{actMain, catLaunch}),
		}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := launcherFromManifest(manifest(tt.app))
			if tt.want == "" {
				if err == nil {
					t.Errorf("got %q, want an error", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}
