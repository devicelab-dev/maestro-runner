package apksim

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math/big"
	"os"
	"strings"
	"time"
	"unicode/utf16"
)

// On apksim an instance runs one process: the app, or an instrumentation,
// never both. The DeviceLab agent therefore runs inside the app's process, as
// an instrumentation that targets the app. The bundled agent is built against
// a placeholder target; RetargetAgent points a copy at the app under test.

// AgentPlaceholderTarget is the package the bundled apksim agent instruments
// until it is retargeted.
const AgentPlaceholderTarget = "dev.devicelab.apksim.target"

// RetargetAgent writes to dst a copy of the agent APK at src whose
// instrumentation targets appID, signed with a throwaway key. apksim accepts
// any signature but refuses an APK without one.
func RetargetAgent(src, dst, appID string) error {
	if appID == "" {
		return errors.New("retarget agent: no app id")
	}
	zr, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("open agent apk: %w", err)
	}
	defer zr.Close()
	unsigned, err := rewriteAPK(&zr.Reader, appID)
	if err != nil {
		return fmt.Errorf("retarget agent: %w", err)
	}
	signed, err := signV2(unsigned)
	if err != nil {
		return fmt.Errorf("sign agent: %w", err)
	}
	return os.WriteFile(dst, signed, 0o644)
}

// rewriteAPK copies the APK entry by entry with the manifest's target package
// replaced and the old JAR signature left out. Stored entries are aligned to
// four bytes, which Android requires of resources.arsc.
func rewriteAPK(zr *zip.Reader, appID string) ([]byte, error) {
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	offset := int64(0)
	patched := false
	for _, f := range zr.File {
		if isJarSignature(f.Name) {
			continue
		}
		fh := zip.FileHeader{
			Name:               f.Name,
			Method:             f.Method,
			CRC32:              f.CRC32,
			CompressedSize64:   f.CompressedSize64,
			UncompressedSize64: f.UncompressedSize64,
			Modified:           f.Modified,
		}
		var body io.Reader
		if f.Name == "AndroidManifest.xml" {
			data, err := readEntry(f)
			if err != nil {
				return nil, err
			}
			data, err = replaceManifestString(data, AgentPlaceholderTarget, appID)
			if err != nil {
				return nil, err
			}
			packed, err := deflate(data)
			if err != nil {
				return nil, err
			}
			fh.Method = zip.Deflate
			fh.CRC32 = crc32.ChecksumIEEE(data)
			fh.CompressedSize64 = uint64(len(packed))
			fh.UncompressedSize64 = uint64(len(data))
			body = bytes.NewReader(packed)
			patched = true
		} else {
			raw, err := f.OpenRaw()
			if err != nil {
				return nil, err
			}
			body = raw
		}
		const localHeader = 30
		if fh.Method == zip.Store {
			if pad := (4 - (offset+localHeader+int64(len(fh.Name)))%4) % 4; pad > 0 {
				fh.Extra = make([]byte, pad)
			}
		}
		w, err := zw.CreateRaw(&fh)
		if err != nil {
			return nil, err
		}
		if _, err := io.Copy(w, body); err != nil {
			return nil, err
		}
		offset += localHeader + int64(len(fh.Name)) + int64(len(fh.Extra)) + int64(fh.CompressedSize64)
	}
	if !patched {
		return nil, errors.New("apk has no AndroidManifest.xml")
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func isJarSignature(name string) bool {
	if !strings.HasPrefix(name, "META-INF/") || strings.Contains(name[len("META-INF/"):], "/") {
		return false
	}
	if name == "META-INF/MANIFEST.MF" {
		return true
	}
	for _, ext := range []string{".SF", ".RSA", ".DSA", ".EC"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 16<<20))
}

func deflate(data []byte) ([]byte, error) {
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// replaceManifestString replaces every string equal to old in a binary
// AndroidManifest.xml's string pool. The pool is rebuilt, since the new
// string may have another length; the rest of the document refers to strings
// by index and is copied as it is.
func replaceManifestString(data []byte, old, new string) ([]byte, error) {
	const (
		xmlChunk  = 0x0003
		poolChunk = 0x0001
		utf8Flag  = 0x100
	)
	if len(data) < 36 || binary.LittleEndian.Uint16(data) != xmlChunk || binary.LittleEndian.Uint16(data[2:]) != 8 {
		return nil, errors.New("not a binary AndroidManifest.xml")
	}
	pool := data[8:]
	if binary.LittleEndian.Uint16(pool) != poolChunk {
		return nil, errors.New("binary manifest does not start with a string pool")
	}
	headerSize := int(binary.LittleEndian.Uint16(pool[2:]))
	chunkSize := int(binary.LittleEndian.Uint32(pool[4:]))
	if headerSize < 28 || chunkSize > len(pool) || headerSize > chunkSize {
		return nil, errors.New("binary manifest string pool is malformed")
	}
	count := int(binary.LittleEndian.Uint32(pool[8:]))
	styles := binary.LittleEndian.Uint32(pool[12:])
	flags := binary.LittleEndian.Uint32(pool[16:])
	if styles != 0 {
		return nil, errors.New("binary manifest has styled strings")
	}
	strs, err := parseStringPool(pool[:chunkSize])
	if err != nil {
		return nil, err
	}
	if len(strs) != count {
		return nil, errors.New("binary manifest string pool is malformed")
	}
	hits := 0
	for i, s := range strs {
		if s == old {
			strs[i] = new
			hits++
		}
	}
	if hits == 0 {
		return nil, fmt.Errorf("the agent's manifest does not name %s", old)
	}

	var blob bytes.Buffer
	offsets := make([]uint32, count)
	for i, s := range strs {
		offsets[i] = uint32(blob.Len())
		if flags&utf8Flag != 0 {
			writeUTF8Len(&blob, len(utf16.Encode([]rune(s))))
			writeUTF8Len(&blob, len(s))
			blob.WriteString(s)
			blob.WriteByte(0)
		} else {
			units := utf16.Encode([]rune(s))
			if len(units) > 0x7fff {
				return nil, errors.New("manifest string too long")
			}
			_ = binary.Write(&blob, binary.LittleEndian, uint16(len(units)))
			_ = binary.Write(&blob, binary.LittleEndian, units)
			blob.Write([]byte{0, 0})
		}
	}
	for blob.Len()%4 != 0 {
		blob.WriteByte(0)
	}

	stringsStart := headerSize + 4*count
	var out bytes.Buffer
	out.Write(data[:8])
	head := make([]byte, headerSize)
	copy(head, pool[:headerSize])
	binary.LittleEndian.PutUint32(head[4:], uint32(stringsStart+blob.Len()))
	binary.LittleEndian.PutUint32(head[20:], uint32(stringsStart))
	binary.LittleEndian.PutUint32(head[24:], 0)
	out.Write(head)
	_ = binary.Write(&out, binary.LittleEndian, offsets)
	out.Write(blob.Bytes())
	out.Write(pool[chunkSize:])
	res := out.Bytes()
	binary.LittleEndian.PutUint32(res[4:], uint32(len(res)))
	return res, nil
}

func writeUTF8Len(b *bytes.Buffer, n int) {
	if n > 0x7f {
		b.WriteByte(byte(0x80 | n>>8))
	}
	b.WriteByte(byte(n))
}

// --- APK Signature Scheme v2

const (
	sigSchemeV2ID   = 0x7109871a
	sigRSAPKCS1S256 = 0x0103
	sigBlockMagic   = "APK Sig Block 42"
	eocdSignature   = 0x06054b50
	eocdMinSize     = 22
	digestChunkSize = 1 << 20
)

// signV2 signs a ZIP that has no signing block with a fresh self-signed key
// and returns the signed APK.
func signV2(apk []byte) ([]byte, error) {
	eocd := findEOCD(apk)
	if eocd < 0 {
		return nil, errors.New("zip end record not found")
	}
	cdOffset := int(binary.LittleEndian.Uint32(apk[eocd+16:]))
	if cdOffset > eocd {
		return nil, errors.New("zip central directory is out of range")
	}
	entries, central, end := apk[:cdOffset], apk[cdOffset:eocd], apk[eocd:]

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	cert, err := selfSignedCert(key)
	if err != nil {
		return nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}

	// The end record is digested with its central-directory offset pointing
	// at the signing block, which is where the directory starts today.
	digest := contentDigest(entries, central, end)
	signedData := concat(
		prefixed(prefixed(concat(le32(sigRSAPKCS1S256), prefixed(digest)))), // digests
		prefixed(prefixed(cert)), // certificates
		prefixed(nil),            // additional attributes
	)
	hashed := sha256.Sum256(signedData)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hashed[:])
	if err != nil {
		return nil, err
	}
	signer := concat(
		prefixed(signedData),
		prefixed(prefixed(concat(le32(sigRSAPKCS1S256), prefixed(sig)))),
		prefixed(pub),
	)
	value := prefixed(prefixed(signer))

	pair := concat(le64(uint64(4+len(value))), le32(sigSchemeV2ID), value)
	blockSize := uint64(len(pair) + 8 + len(sigBlockMagic))
	block := concat(le64(blockSize), pair, le64(blockSize), []byte(sigBlockMagic))

	newEnd := append([]byte(nil), end...)
	binary.LittleEndian.PutUint32(newEnd[16:], uint32(cdOffset+len(block)))
	return concat(entries, block, central, newEnd), nil
}

func findEOCD(apk []byte) int {
	for i := len(apk) - eocdMinSize; i >= 0 && i >= len(apk)-eocdMinSize-0xffff; i-- {
		if binary.LittleEndian.Uint32(apk[i:]) == eocdSignature &&
			int(binary.LittleEndian.Uint16(apk[i+20:])) == len(apk)-i-eocdMinSize {
			return i
		}
	}
	return -1
}

// contentDigest is the v2 scheme's digest of the APK: each section is cut
// into 1 MB chunks, every chunk is hashed, and the chunk hashes are hashed.
func contentDigest(sections ...[]byte) []byte {
	var chunks [][]byte
	for _, s := range sections {
		for len(s) > 0 {
			n := len(s)
			if n > digestChunkSize {
				n = digestChunkSize
			}
			chunks = append(chunks, s[:n])
			s = s[n:]
		}
	}
	top := sha256.New()
	top.Write([]byte{0x5a})
	top.Write(le32(uint32(len(chunks))))
	for _, c := range chunks {
		h := sha256.New()
		h.Write([]byte{0xa5})
		h.Write(le32(uint32(len(c))))
		h.Write(c)
		top.Write(h.Sum(nil))
	}
	return top.Sum(nil)
}

func selfSignedCert(key *rsa.PrivateKey) ([]byte, error) {
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "maestro-runner apksim agent"},
		NotBefore:    now.Add(-24 * time.Hour),
		NotAfter:     now.AddDate(30, 0, 0),
	}
	return x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
}

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
func le64(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }

// prefixed returns b behind its length as a little-endian uint32.
func prefixed(b []byte) []byte { return concat(le32(uint32(len(b))), b) }

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
