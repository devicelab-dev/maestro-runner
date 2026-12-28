package apksim

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const bundledAgent = "../../drivers/android/devicelab-android-driver-apksim.apk"

func manifestStrings(t *testing.T, apk string) []string {
	t.Helper()
	zr, err := zip.OpenReader(apk)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		data, err := readEntry(f)
		if err != nil {
			t.Fatal(err)
		}
		size := int(binary.LittleEndian.Uint32(data[12:]))
		strs, err := parseStringPool(data[8 : 8+size])
		if err != nil {
			t.Fatal(err)
		}
		return strs
	}
	t.Fatal("no manifest")
	return nil
}

func has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The bundled agent, retargeted: it instruments the app, keeps its own
// package, carries no stale JAR signature, keeps stored entries aligned, and
// the result still parses as the manifest it was.
func TestRetargetAgentPointsTheBundledAgentAtTheApp(t *testing.T) {
	before := manifestStrings(t, bundledAgent)
	if !has(before, AgentPlaceholderTarget) {
		t.Fatalf("the bundled apksim agent does not instrument %s; build it with -Papksim", AgentPlaceholderTarget)
	}
	dst := filepath.Join(t.TempDir(), "agent.apk")
	if err := RetargetAgent(bundledAgent, dst, "com.example.shop"); err != nil {
		t.Fatal(err)
	}
	after := manifestStrings(t, dst)
	if !has(after, "com.example.shop") || has(after, AgentPlaceholderTarget) {
		t.Errorf("target not replaced: %v", after)
	}
	if len(after) != len(before) {
		t.Errorf("string pool has %d strings, had %d", len(after), len(before))
	}
	for i := range before {
		if before[i] != AgentPlaceholderTarget && before[i] != after[i] {
			t.Errorf("string %d changed: %q -> %q", i, before[i], after[i])
		}
	}

	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	stored := 0
	for _, f := range zr.File {
		if isJarSignature(f.Name) {
			t.Errorf("stale signature file kept: %s", f.Name)
		}
		if f.Method != zip.Store {
			continue
		}
		stored++
		off, err := f.DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		if off%4 != 0 {
			t.Errorf("%s is stored at offset %d, not on a 4-byte boundary", f.Name, off)
		}
		if _, err := readEntry(f); err != nil {
			t.Errorf("%s does not read back: %v", f.Name, err)
		}
	}
	if stored == 0 {
		t.Error("expected stored entries (resources.arsc) in the agent")
	}
}

// The signature is checked the way a device checks it: the digest is
// recomputed from the file and the signature verified with the signer's key.
func TestRetargetAgentSignatureVerifies(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "agent.apk")
	if err := RetargetAgent(bundledAgent, dst, "com.example.shop"); err != nil {
		t.Fatal(err)
	}
	apk, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyV2(apk); err != nil {
		t.Fatal(err)
	}
	// One changed byte in an entry must break it.
	apk[100] ^= 0xff
	if err := verifyV2(apk); err == nil {
		t.Error("a changed APK still verifies")
	}
}

type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = os.ErrInvalid
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u32() uint32 {
	b := r.take(4)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(b)
}

func (r *reader) prefixed() *reader { return &reader{b: r.take(int(r.u32())), err: r.err} }

func verifyV2(apk []byte) error {
	eocd := findEOCD(apk)
	cd := int(binary.LittleEndian.Uint32(apk[eocd+16:]))
	if string(apk[cd-16:cd]) != sigBlockMagic {
		return os.ErrNotExist
	}
	size := int(binary.LittleEndian.Uint64(apk[cd-24:]))
	start := cd - size - 8
	pairs := &reader{b: apk[start+8 : cd-24]}
	_ = pairs.take(8) // pair length
	if pairs.u32() != sigSchemeV2ID {
		return os.ErrInvalid
	}
	signer := pairs.prefixed().prefixed()
	signedData := signer.prefixed()
	sigs := signer.prefixed().prefixed()
	pubDER := signer.prefixed().b
	if sigs.u32() != sigRSAPKCS1S256 {
		return os.ErrInvalid
	}
	sig := sigs.prefixed().b

	pub, err := x509.ParsePKIXPublicKey(pubDER)
	if err != nil {
		return err
	}
	hashed := sha256.Sum256(signedData.b)
	if err := rsa.VerifyPKCS1v15(pub.(*rsa.PublicKey), crypto.SHA256, hashed[:], sig); err != nil {
		return err
	}

	sd := &reader{b: signedData.b}
	digests := sd.prefixed().prefixed()
	certs := sd.prefixed()
	if digests.u32() != sigRSAPKCS1S256 {
		return os.ErrInvalid
	}
	digest := digests.prefixed().b
	cert, err := x509.ParseCertificate(certs.prefixed().b)
	if err != nil {
		return err
	}
	if !cert.PublicKey.(*rsa.PublicKey).Equal(pub) {
		return os.ErrInvalid
	}
	end := append([]byte(nil), apk[eocd:]...)
	binary.LittleEndian.PutUint32(end[16:], uint32(start))
	if !bytes.Equal(digest, contentDigest(apk[:start], apk[cd:eocd], end)) {
		return os.ErrInvalid
	}
	return sd.err
}

func TestRetargetAgentRefusesWhatItCannotRetarget(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "out.apk")
	if err := RetargetAgent(bundledAgent, dst, ""); err == nil {
		t.Error("no app id: expected an error")
	}
	if err := RetargetAgent("agentapk_test.go", dst, "com.example"); err == nil {
		t.Error("not an APK: expected an error")
	}
	// The normal agent instruments itself, not the placeholder.
	err := RetargetAgent("../../drivers/android/devicelab-android-driver.apk", dst, "com.example")
	if err == nil || !strings.Contains(err.Error(), AgentPlaceholderTarget) {
		t.Errorf("normal agent: %v", err)
	}
}

func TestReplaceManifestStringUTF8Pool(t *testing.T) {
	a := newAXML()
	a.elem(xelem{name: "manifest", children: []xelem{{name: "instrumentation", attrs: []xattr{{name: "name", value: AgentPlaceholderTarget}}}}})
	long := "com.example." + strings.Repeat("verylongname", 20) // over 127 bytes: two-byte lengths
	out, err := replaceManifestString(a.bytes(), AgentPlaceholderTarget, long)
	if err != nil {
		t.Fatal(err)
	}
	if int(binary.LittleEndian.Uint32(out[4:])) != len(out) {
		t.Error("document size not updated")
	}
	elems, err := parseAXML(out)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range elems {
		if e.name == "instrumentation" && e.attrs["name"] == long {
			found = true
		}
	}
	if !found {
		t.Errorf("replaced value not read back: %+v", elems)
	}
	if _, err := replaceManifestString(a.bytes(), "not.there", "x"); err == nil {
		t.Error("missing string: expected an error")
	}
	if _, err := replaceManifestString([]byte("plain text, not a manifest at all......"), "a", "b"); err == nil {
		t.Error("not a manifest: expected an error")
	}
}

func TestIsJarSignature(t *testing.T) {
	for name, want := range map[string]bool{
		"META-INF/MANIFEST.MF":               true,
		"META-INF/CERT.SF":                   true,
		"META-INF/CERT.RSA":                  true,
		"META-INF/ANDROIDD.EC":               true,
		"META-INF/androidx.tracing.version":  false,
		"META-INF/com/android/build/x.props": false,
		"classes.dex":                        false,
	} {
		if got := isJarSignature(name); got != want {
			t.Errorf("isJarSignature(%q) = %v", name, got)
		}
	}
}
