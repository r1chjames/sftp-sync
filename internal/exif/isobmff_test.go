package exif

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"time"
)

// --- synthetic fixture builders (no binary blobs in git) ---

func be16(v uint16) []byte {
	b := make([]byte, 2)
	binary.BigEndian.PutUint16(b, v)
	return b
}

func be32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func be64(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// mkbox builds a standard 8-byte-header ISO BMFF box.
func mkbox(typ string, payload ...[]byte) []byte {
	p := concat(payload...)
	return concat(be32(uint32(8+len(p))), []byte(typ), p)
}

// mkboxExtended builds a box using the 64-bit largesize form (size == 1).
func mkboxExtended(typ string, payload ...[]byte) []byte {
	p := concat(payload...)
	return concat(be32(1), []byte(typ), be64(uint64(16+len(p))), p)
}

func ftypBox(brand string) []byte {
	return mkbox("ftyp", []byte(brand), be32(0))
}

func mvhdBoxV0(creation uint32) []byte {
	return mkbox("mvhd",
		[]byte{0, 0, 0, 0}, // version 0 + flags
		be32(creation),
		be32(0), // modification_time
		be32(1000),
		be32(0),
	)
}

func mvhdBoxV1(creation uint64) []byte {
	return mkbox("mvhd",
		[]byte{1, 0, 0, 0}, // version 1 + flags
		be64(creation),
		be64(0), // modification_time
		be32(1000),
		be64(0),
	)
}

// buildTIFF builds a minimal TIFF with one IFD0 entry holding an ASCII date
// value, as goexif sees in TIFF-based RAWs (DNG/ARW/NEF) and embedded Exif.
func buildTIFF(bigEndian bool, tag uint16, dateTime string) []byte {
	var bo binary.ByteOrder = binary.LittleEndian
	header := []byte{'I', 'I', 0x2A, 0x00}
	if bigEndian {
		bo = binary.BigEndian
		header = []byte{'M', 'M', 0x00, 0x2A}
	}
	buf := append([]byte(nil), header...)
	u32 := func(v uint32) {
		var b [4]byte
		bo.PutUint32(b[:], v)
		buf = append(buf, b[:]...)
	}
	u16 := func(v uint16) {
		var b [2]byte
		bo.PutUint16(b[:], v)
		buf = append(buf, b[:]...)
	}
	u32(8) // IFD0 offset
	u16(1) // entry count
	u16(tag)
	u16(2)                         // type ASCII
	u32(uint32(len(dateTime) + 1)) // count
	u32(8 + 2 + 12 + 4)            // string offset from TIFF start
	u32(0)                         // next IFD offset
	buf = append(buf, []byte(dateTime)...)
	buf = append(buf, 0)
	return buf
}

func infeBoxV2(id uint16, itemType string) []byte {
	return mkbox("infe",
		[]byte{2, 0, 0, 0}, // version 2 + flags
		be16(id),
		be16(0), // item_protection_index
		[]byte(itemType),
	)
}

func iinfBoxV0(entries ...[]byte) []byte {
	return mkbox("iinf",
		[]byte{0, 0, 0, 0},
		be16(uint16(len(entries))),
		concat(entries...),
	)
}

// ilocBoxV0 builds an iloc box with file offsets (construction method 0).
func ilocBoxV0(id uint16, offset, length uint32) []byte {
	return mkbox("iloc",
		[]byte{0, 0, 0, 0}, // version 0 + flags
		[]byte{0x44, 0x00}, // offset_size 4, length_size 4; base_offset 0, reserved
		be16(1),            // item_count
		be16(id),
		be16(0), // data_reference_index
		be16(1), // extent_count
		be32(offset),
		be32(length),
	)
}

// ilocBoxV1Idat builds an iloc box addressing bytes inside the idat box
// (construction method 1).
func ilocBoxV1Idat(id uint16, offset, length uint32) []byte {
	return mkbox("iloc",
		[]byte{1, 0, 0, 0}, // version 1 + flags
		[]byte{0x44, 0x00}, // offset_size 4, length_size 4; base_offset 0, index_size 0
		be16(1),            // item_count
		be16(id),
		be16(1), // construction_method 1 = idat
		be16(0), // data_reference_index
		be16(1), // extent_count
		be32(offset),
		be32(length),
	)
}

// exifItem wraps a TIFF payload the way HEIF does: 4-byte offset to TIFF header.
func exifItem(tiff []byte) []byte {
	return concat(be32(0), tiff)
}

// buildHEICMdat lays the Exif item inside an mdat box and points iloc at it.
func buildHEICMdat(tiff []byte, itemType string) []byte {
	brand := ftypBox("heic")
	item := exifItem(tiff)
	pad := []byte{0xAA, 0xBB}
	ilocProbe := ilocBoxV0(1, 0, uint32(len(item)))
	metaProbe := mkbox("meta", []byte{0, 0, 0, 0}, iinfBoxV0(infeBoxV2(1, itemType)), ilocProbe)
	mdatPayloadStart := int64(len(brand) + len(metaProbe) + 8)
	itemOffset := uint32(mdatPayloadStart + int64(len(pad)))
	meta := mkbox("meta", []byte{0, 0, 0, 0}, iinfBoxV0(infeBoxV2(1, itemType)), ilocBoxV0(1, itemOffset, uint32(len(item))))
	return concat(brand, meta, mkbox("mdat", pad, item))
}

// buildHEICIdat lays the Exif item inside the meta box's idat box.
func buildHEICIdat(tiff []byte, itemType string) []byte {
	item := exifItem(tiff)
	pad := []byte{1, 2, 3, 4}
	// Method 1 offsets are relative to the start of the idat payload.
	meta := mkbox("meta",
		[]byte{0, 0, 0, 0},
		iinfBoxV0(infeBoxV2(1, itemType)),
		ilocBoxV1Idat(1, uint32(len(pad)), uint32(len(item))),
		mkbox("idat", pad, item),
	)
	return concat(ftypBox("heic"), meta)
}

func buildCR3WithCMT(cmtType string, tiff []byte) []byte {
	uuid := mkbox("uuid", []byte(canonCMTUUID), mkbox(cmtType, tiff))
	moov := mkbox("moov", uuid)
	return concat(ftypBox("crx "), moov)
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "exif-test-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func quickTime(secs int64) uint64 { return uint64(secs + quickTimeEpoch) }

func assertDate(t *testing.T, got time.Time, want time.Time) {
	t.Helper()
	// EXIF dates are parsed in local time; container dates are UTC. Compare the
	// calendar fields and clock values so both are asserted the same way.
	gy, gm, gd := got.Date()
	wy, wm, wd := want.Date()
	gh, gmin, gs := got.Clock()
	wh, wmin, ws := want.Clock()
	if gy != wy || gm != wm || gd != wd || gh != wh || gmin != wmin || gs != ws {
		t.Fatalf("Date = %v, want %v", got, want)
	}
}

// --- TIFF-based RAW (goexif path) ---

func TestDate_TIFFBasedRAW(t *testing.T) {
	for _, bigEndian := range []bool{false, true} {
		name := "little-endian (II)"
		if bigEndian {
			name = "big-endian (MM)"
		}
		t.Run(name, func(t *testing.T) {
			// DateTimeOriginal tag 0x9003 in IFD0, as DNG/ARW/NEF carry it.
			data := buildTIFF(bigEndian, 0x9003, "2021:07:04 12:00:00")
			path := writeTemp(t, data)
			d, err := Date(path)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertDate(t, d, time.Date(2021, time.July, 4, 12, 0, 0, 0, time.Local))
		})
	}
}

func TestDate_TIFFDateTimeFallback(t *testing.T) {
	// DateTime tag 0x0132 when DateTimeOriginal is absent.
	data := buildTIFF(false, 0x0132, "2020:01:02 03:04:05")
	path := writeTemp(t, data)
	d, err := Date(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertDate(t, d, time.Date(2020, time.January, 2, 3, 4, 5, 0, time.Local))
}

// --- MOV / MP4 / M4V (moov/mvhd) ---

func TestDate_MVHDVersion0(t *testing.T) {
	want := time.Date(2024, time.March, 5, 10, 15, 30, 0, time.UTC)
	data := concat(ftypBox("isom"), mkbox("moov", mvhdBoxV0(uint32(quickTime(want.Unix())))))
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !d.Equal(want) {
		t.Fatalf("Date = %v, want %v", d, want)
	}
}

func TestDate_MVHDVersion1(t *testing.T) {
	// 2041 is past the 32-bit QuickTime range, so this only passes with the
	// 64-bit mvhd v1 creation_time.
	want := time.Date(2041, time.January, 2, 3, 4, 5, 0, time.UTC)
	data := concat(ftypBox("qt  "), mkbox("moov", mvhdBoxV1(quickTime(want.Unix()))))
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !d.Equal(want) {
		t.Fatalf("Date = %v, want %v", d, want)
	}
}

func TestDate_MVHDRejectsUnsetAndPre1970(t *testing.T) {
	cases := []struct {
		name     string
		box      []byte
		wantText string
	}{
		{"zero", mvhdBoxV0(0), "unset"},
		{"all ones v0", mvhdBoxV0(0xFFFFFFFF), "unset"},
		{"all ones v1", mvhdBoxV1(0xFFFFFFFFFFFFFFFF), "unset"},
		{"pre-1970", mvhdBoxV0(uint32(quickTimeEpoch - 3600)), "before 1970"},
		{"exact 1970", mvhdBoxV0(uint32(quickTimeEpoch)), "before 1970"},
		{"1904 epoch", mvhdBoxV0(0), "unset"},
		{"huge uint64 v1", mvhdBoxV1(1<<63 + 1), "implausibly far in the future"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := concat(ftypBox("qt  "), mkbox("moov", tc.box))
			_, err := Date(writeTemp(t, data))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %q, want it to mention %q", err, tc.wantText)
			}
		})
	}
}

func TestDate_BoxExtendedSize(t *testing.T) {
	want := time.Date(2023, time.May, 6, 7, 8, 9, 0, time.UTC)
	moov := mkboxExtended("moov", mvhdBoxV1(quickTime(want.Unix())))
	data := concat(ftypBox("mp42"), moov)
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !d.Equal(want) {
		t.Fatalf("Date = %v, want %v", d, want)
	}
}

func TestDate_BoxSizeZeroExtendsToEnd(t *testing.T) {
	want := time.Date(2022, time.February, 3, 4, 5, 6, 0, time.UTC)
	// Size 0 means "to end of container": patch the moov size field to zero.
	moov := mkbox("moov", mvhdBoxV0(uint32(quickTime(want.Unix()))))
	binary.BigEndian.PutUint32(moov[0:4], 0)
	data := concat(ftypBox("isom"), moov)
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !d.Equal(want) {
		t.Fatalf("Date = %v, want %v", d, want)
	}
}

// --- HEIC / HEIF ---

func TestDate_HEICExifInMdat(t *testing.T) {
	tiff := buildTIFF(false, 0x9003, "2022:11:20 09:08:07")
	data := buildHEICMdat(tiff, "Exif")
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertDate(t, d, time.Date(2022, time.November, 20, 9, 8, 7, 0, time.Local))
}

func TestDate_HEICExifInIdat(t *testing.T) {
	tiff := buildTIFF(true, 0x9003, "2023:04:21 18:17:16")
	data := buildHEICIdat(tiff, "Exif")
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertDate(t, d, time.Date(2023, time.April, 21, 18, 17, 16, 0, time.Local))
}

func TestDate_HEICNoExifItem(t *testing.T) {
	// iinf only advertises an image item; no Exif item to resolve.
	brand := ftypBox("mif1")
	meta := mkbox("meta",
		[]byte{0, 0, 0, 0},
		iinfBoxV0(infeBoxV2(1, "hvc1")),
		ilocBoxV0(1, 0, 10),
	)
	data := concat(brand, meta, mkbox("mdat", make([]byte, 10)))
	_, err := Date(writeTemp(t, data))
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "no Exif item") {
		t.Fatalf("error = %q, want it to mention no Exif item", err)
	}
}

func TestDate_HEICExtentOutOfBounds(t *testing.T) {
	brand := ftypBox("heic")
	meta := mkbox("meta",
		[]byte{0, 0, 0, 0},
		iinfBoxV0(infeBoxV2(1, "Exif")),
		ilocBoxV0(1, 0xFFFF0000, 128),
	)
	_, err := Date(writeTemp(t, concat(brand, meta)))
	if err == nil {
		t.Fatal("expected error for out-of-bounds extent, got nil")
	}
}

// --- CR3 ---

func TestDate_CR3CMT1(t *testing.T) {
	tiff := buildTIFF(false, 0x9003, "2024:08:09 10:11:12")
	d, err := Date(writeTemp(t, buildCR3WithCMT("CMT1", tiff)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertDate(t, d, time.Date(2024, time.August, 9, 10, 11, 12, 0, time.Local))
}

func TestDate_CR3CMT2(t *testing.T) {
	tiff := buildTIFF(true, 0x9003, "2024:09:10 11:12:13")
	d, err := Date(writeTemp(t, buildCR3WithCMT("CMT2", tiff)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertDate(t, d, time.Date(2024, time.September, 10, 11, 12, 13, 0, time.Local))
}

func TestDate_CR3FallsBackToMVHD(t *testing.T) {
	want := time.Date(2024, time.October, 11, 12, 13, 14, 0, time.UTC)
	// Canon uuid box present but without usable CMT boxes.
	uuid := mkbox("uuid", []byte(canonCMTUUID), mkbox("THMB", make([]byte, 16)))
	moov := mkbox("moov", uuid, mvhdBoxV1(quickTime(want.Unix())))
	data := concat(ftypBox("crx "), moov)
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !d.Equal(want) {
		t.Fatalf("Date = %v, want %v", d, want)
	}
}

func TestDate_NonCanonUUIDIgnored(t *testing.T) {
	// A uuid box with a foreign UUID must not be treated as Canon metadata.
	tiff := buildTIFF(false, 0x9003, "2024:08:09 10:11:12")
	uuid := mkbox("uuid", []byte("0123456789abcdef"), mkbox("CMT1", tiff))
	want := time.Date(2024, time.March, 5, 10, 15, 30, 0, time.UTC)
	moov := mkbox("moov", uuid, mvhdBoxV1(quickTime(want.Unix())))
	data := concat(ftypBox("isom"), moov)
	d, err := Date(writeTemp(t, data))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !d.Equal(want) {
		t.Fatalf("Date = %v, want %v", d, want)
	}
}

// --- corrupt / truncated inputs ---

func TestDate_CorruptInputsNeverPanic(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"random bytes", []byte("this is not a media file at all")},
		{"truncated box header", concat(ftypBox("isom"), []byte{0, 0, 0, 0x20})},
		{"box size overruns file", concat(ftypBox("isom"), be32(999999), []byte("moov"), make([]byte, 8))},
		{"invalid box size", concat(ftypBox("isom"), be32(4), []byte("moov"))},
		{"size zero with empty tail", []byte{0, 0, 0, 0, 'm', 'o', 'o', 'v'}},
		{"largesize truncated", concat(ftypBox("isom"), be32(1), []byte("moov"), be32(0))},
		{"largesize too small", concat(ftypBox("isom"), be32(1), []byte("moov"), be64(8))},
		{"moov with tiny mvhd", concat(ftypBox("isom"), mkbox("moov", mkbox("mvhd", []byte{0})))},
		{"meta truncated", concat(ftypBox("heic"), mkbox("meta", []byte{0, 0}))},
		{"heic empty iinf", concat(ftypBox("heic"), mkbox("meta", []byte{0, 0, 0, 0}, mkbox("iinf", []byte{0, 0, 0, 0})))},
		{"iloc truncated", concat(ftypBox("heic"), mkbox("meta", []byte{0, 0, 0, 0},
			iinfBoxV0(infeBoxV2(1, "Exif")), mkbox("iloc", []byte{0, 0, 0, 0, 0x44, 0x00})))},
		{"iloc bad field width", concat(ftypBox("heic"), mkbox("meta", []byte{0, 0, 0, 0},
			iinfBoxV0(infeBoxV2(1, "Exif")), mkbox("iloc", []byte{0, 0, 0, 0, 0x33, 0x00, 0, 0})))},
		{"exif item no tiff", concat(ftypBox("heic"), mkbox("meta", []byte{0, 0, 0, 0},
			iinfBoxV0(infeBoxV2(1, "Exif")),
			ilocBoxV0(1, 0, 4),
			mkbox("mdat", []byte{0, 0, 0, 0})))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTemp(t, tc.data)
			if _, err := Date(path); err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}
