package apksim

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// apksim's adbd has no `cmd package resolve-activity`, and `dumpsys package`
// lists activities only while the app runs. The launcher activity is read
// from the installed APK's binary manifest instead: apksim keeps the
// instance's /data on the host, so `pm path` maps to a host file.

// HostPath maps a device path of an instance (e.g. /data/app/x/base.apk) to
// its host file under the instance directory.
func HostPath(instance, devicePath string) string {
	return filepath.Join(RunDir(), instance, filepath.FromSlash(strings.TrimPrefix(devicePath, "/")))
}

// LauncherActivity returns "pkg/activity" for the MAIN/LAUNCHER activity (or
// activity-alias) declared in the APK at apkPath.
func LauncherActivity(apkPath string) (string, error) {
	zr, err := zip.OpenReader(apkPath)
	if err != nil {
		return "", fmt.Errorf("open apk: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 16<<20))
		rc.Close()
		if err != nil {
			return "", err
		}
		return launcherFromManifest(data)
	}
	return "", errors.New("apk has no AndroidManifest.xml")
}

// launcherFromManifest finds the launcher activity in a binary AndroidManifest.xml.
func launcherFromManifest(data []byte) (string, error) {
	elems, err := parseAXML(data)
	if err != nil {
		return "", err
	}
	var pkg string
	appEnabled := true
	type comp struct {
		name     string
		enabled  bool
		launcher bool // one intent-filter has both MAIN and LAUNCHER
	}
	var cur *comp
	var found []comp
	depthOfComp, depthOfFilter := -1, -1
	var hasMain, hasLauncher bool // within the current intent-filter
	depth := 0
	for _, e := range elems {
		if e.end {
			depth--
			if cur != nil && depth == depthOfFilter {
				if hasMain && hasLauncher {
					cur.launcher = true
				}
				depthOfFilter = -1
			}
			if cur != nil && depth == depthOfComp {
				found = append(found, *cur)
				cur = nil
				depthOfComp = -1
			}
			continue
		}
		switch e.name {
		case "manifest":
			pkg = e.attrs["package"]
		case "application":
			appEnabled = e.attrs["enabled"] != "false"
		case "activity", "activity-alias":
			if cur == nil {
				cur = &comp{name: e.attrs["name"], enabled: e.attrs["enabled"] != "false"}
				depthOfComp = depth
			}
		case "intent-filter":
			if cur != nil && depthOfFilter < 0 {
				depthOfFilter = depth
				hasMain, hasLauncher = false, false
			}
		case "action":
			if depthOfFilter >= 0 && e.attrs["name"] == "android.intent.action.MAIN" {
				hasMain = true
			}
		case "category":
			if depthOfFilter >= 0 && e.attrs["name"] == "android.intent.category.LAUNCHER" {
				hasLauncher = true
			}
		}
		depth++
	}
	if pkg == "" {
		return "", errors.New("manifest has no package")
	}
	for _, c := range found {
		if appEnabled && c.enabled && c.launcher && c.name != "" {
			name := c.name
			switch {
			case strings.HasPrefix(name, "."):
				name = pkg + name
			case !strings.Contains(name, "."):
				name = pkg + "." + name
			}
			return pkg + "/" + name, nil
		}
	}
	return "", fmt.Errorf("no MAIN/LAUNCHER activity in the manifest of %s", pkg)
}

type axmlElem struct {
	name  string
	end   bool
	attrs map[string]string // local attribute name → string value
}

const (
	axmlStringPool = 0x0001
	axmlTree       = 0x0003
	axmlResMap     = 0x0180
	axmlStartElem  = 0x0102
	axmlEndElem    = 0x0103
	noIndex        = 0xFFFFFFFF
)

// Resource ids of android: attributes whose names may be stripped from the
// string pool (aapt2 --no-xml-namespaces / obfuscators keep only the id).
var androidAttrIDs = map[uint32]string{
	0x01010003: "name",
	0x0101000e: "enabled",
}

// parseAXML walks the start/end element chunks of an Android binary XML file.
func parseAXML(data []byte) ([]axmlElem, error) {
	le := binary.LittleEndian
	if len(data) < 8 || le.Uint16(data) != axmlTree {
		return nil, errors.New("not an Android binary XML file")
	}
	var strs []string
	var resIDs []uint32
	var out []axmlElem
	str := func(i uint32) string {
		if i == noIndex || int(i) >= len(strs) {
			return ""
		}
		return strs[i]
	}
	off := int(le.Uint16(data[2:]))
	for off+8 <= len(data) {
		typ := le.Uint16(data[off:])
		hsize := int(le.Uint16(data[off+2:]))
		size := int(le.Uint32(data[off+4:]))
		if size < 8 || off+size > len(data) {
			return nil, fmt.Errorf("bad chunk at %d", off)
		}
		chunk := data[off : off+size]
		switch typ {
		case axmlStringPool:
			var err error
			if strs, err = parseStringPool(chunk); err != nil {
				return nil, err
			}
		case axmlResMap:
			for p := hsize; p+4 <= len(chunk); p += 4 {
				resIDs = append(resIDs, le.Uint32(chunk[p:]))
			}
		case axmlStartElem:
			if hsize+20 > len(chunk) {
				return nil, fmt.Errorf("short element chunk at %d", off)
			}
			ext := chunk[hsize:]
			e := axmlElem{name: str(le.Uint32(ext[4:])), attrs: map[string]string{}}
			attrStart := int(le.Uint16(ext[8:]))
			attrSize := int(le.Uint16(ext[10:]))
			attrCount := int(le.Uint16(ext[12:]))
			for i := 0; i < attrCount; i++ {
				p := attrStart + i*attrSize
				if p+20 > len(ext) {
					break
				}
				nameIdx := le.Uint32(ext[p+4:])
				name := str(nameIdx)
				if int(nameIdx) < len(resIDs) {
					if n, ok := androidAttrIDs[resIDs[nameIdx]]; ok {
						name = n
					}
				}
				val := str(le.Uint32(ext[p+8:]))
				switch dataType := ext[p+15]; {
				case val == "" && dataType == 0x03: // TYPE_STRING
					val = str(le.Uint32(ext[p+16:]))
				case val == "" && dataType == 0x12: // TYPE_INT_BOOLEAN
					val = boolStr(le.Uint32(ext[p+16:]) != 0)
				}
				if name != "" {
					e.attrs[name] = val
				}
			}
			out = append(out, e)
		case axmlEndElem:
			out = append(out, axmlElem{end: true})
		}
		off += size
	}
	return out, nil
}

func parseStringPool(chunk []byte) ([]string, error) {
	le := binary.LittleEndian
	if len(chunk) < 28 {
		return nil, errors.New("short string pool")
	}
	count := int(le.Uint32(chunk[8:]))
	flags := le.Uint32(chunk[16:])
	start := int(le.Uint32(chunk[20:]))
	utf8 := flags&0x100 != 0
	hsize := int(le.Uint16(chunk[2:]))
	if hsize+count*4 > len(chunk) {
		return nil, errors.New("bad string pool")
	}
	strs := make([]string, count)
	for i := 0; i < count; i++ {
		p := start + int(le.Uint32(chunk[hsize+i*4:]))
		if p >= len(chunk) {
			continue
		}
		if utf8 {
			_, n1 := utf8Len(chunk[p:])
			p += n1
			l, n2 := utf8Len(chunk[p:])
			p += n2
			if p+l <= len(chunk) {
				strs[i] = string(chunk[p : p+l])
			}
		} else {
			if p+2 > len(chunk) {
				continue
			}
			l := int(le.Uint16(chunk[p:]))
			p += 2
			if l&0x8000 != 0 && p+2 <= len(chunk) {
				l = (l&0x7FFF)<<16 | int(le.Uint16(chunk[p:]))
				p += 2
			}
			if p+2*l > len(chunk) {
				continue
			}
			u := make([]uint16, l)
			for j := range u {
				u[j] = le.Uint16(chunk[p+2*j:])
			}
			strs[i] = string(utf16.Decode(u))
		}
	}
	return strs, nil
}

// utf8Len reads a string-pool UTF-8 length (1 or 2 bytes).
func utf8Len(b []byte) (int, int) {
	if len(b) == 0 {
		return 0, 0
	}
	if b[0]&0x80 != 0 && len(b) > 1 {
		return int(b[0]&0x7F)<<8 | int(b[1]), 2
	}
	return int(b[0]), 1
}
