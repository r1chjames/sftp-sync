package exif

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rwcarlsen/goexif/exif"
)

const (
	// quickTimeEpoch is the number of seconds between the QuickTime epoch
	// (1904-01-01T00:00:00Z) and the Unix epoch (1970-01-01T00:00:00Z).
	quickTimeEpoch = 2082844800
	// maxPlausibleSec caps container timestamps (roughly year 2255) so corrupt
	// values cannot sort into absurd folders.
	maxPlausibleSec = 9_000_000_000
	// maxMetaRead caps any single metadata read (Exif item, CMT box, iloc
	// payload) so corrupt sizes cannot force huge allocations.
	maxMetaRead = 1 << 20
	// canonCMTUUID identifies Canon's CR3 metadata uuid box.
	canonCMTUUID = "\x85\xc0\xb6\x87\x82\x0f\x11\xe0\x81\x11\xf4\xce\x46\x2b\x6a\x48"
)

var errNotCanonUUID = errors.New("not a Canon CMT uuid box")

// box is a parsed ISO BMFF box inside a container.
type box struct {
	typ     string
	payload int64 // offset of the first byte after the box header
	end     int64 // offset just past the box
}

func (b box) size() int64 { return b.end - b.payload }

// bmffReader reads boxes from a file with bounded allocations and bounds checks.
type bmffReader struct {
	r    io.ReaderAt
	size int64
}

func (br bmffReader) readAt(off int64, n int) ([]byte, error) {
	if n < 0 || n > maxMetaRead {
		return nil, fmt.Errorf("refusing to read %d bytes", n)
	}
	if off < 0 || off+int64(n) > br.size {
		return nil, fmt.Errorf("truncated read of %d bytes at offset %d (file is %d bytes)", n, off, br.size)
	}
	b := make([]byte, n)
	if _, err := br.r.ReadAt(b, off); err != nil {
		return nil, err
	}
	return b, nil
}

// readBoxPayload reads up to maxMetaRead bytes of a box payload.
func (br bmffReader) readBoxPayload(b box, what string) ([]byte, error) {
	if b.size() > maxMetaRead {
		return nil, fmt.Errorf("%s %q too large (%d bytes)", what, b.typ, b.size())
	}
	return br.readAt(b.payload, int(b.size()))
}

// eachBox walks sibling boxes in [off, end), stopping early when fn returns false.
func (br bmffReader) eachBox(off, end int64, fn func(b box) (bool, error)) error {
	for off < end {
		if end-off < 8 {
			return fmt.Errorf("truncated box header at offset %d", off)
		}
		hdr, err := br.readAt(off, 8)
		if err != nil {
			return err
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		typ := string(hdr[4:8])
		hdrLen := int64(8)
		switch size {
		case 0:
			// Size 0 means the box runs to the end of its container.
			size = end - off
		case 1:
			if end-off < 16 {
				return fmt.Errorf("truncated largesize box %q at offset %d", typ, off)
			}
			ext, err := br.readAt(off+8, 8)
			if err != nil {
				return err
			}
			ls := binary.BigEndian.Uint64(ext)
			if ls < 16 || ls > uint64(end-off) {
				return fmt.Errorf("box %q at offset %d has invalid largesize %d", typ, off, ls)
			}
			size, hdrLen = int64(ls), 16
		}
		if size < hdrLen || size > end-off {
			return fmt.Errorf("box %q at offset %d has invalid size %d", typ, off, size)
		}
		if cont, err := fn(box{typ: typ, payload: off + hdrLen, end: off + size}); err != nil || !cont {
			return err
		}
		off += size
	}
	return nil
}

// isBMFFMagic reports whether a file header looks like an ISO BMFF container,
// so large video files skip goexif's byte-wise JPEG marker scan.
func isBMFFMagic(hdr []byte) bool {
	if len(hdr) < 8 {
		return false
	}
	switch string(hdr[4:8]) {
	case "ftyp", "moov", "meta", "uuid", "wide", "free", "mdat":
		return true
	}
	return false
}

// dateFromBMFF extracts a capture date from an ISO BMFF container: HEIC/HEIF
// (Exif item), CR3 (Canon CMT boxes), and MOV/MP4/M4V (mvhd creation time).
func dateFromBMFF(r io.ReaderAt, size int64) (time.Time, error) {
	if size <= 0 {
		return time.Time{}, errors.New("isobmff: empty file")
	}
	br := bmffReader{r: r, size: size}

	var (
		brand     string
		metaBoxes []box
		moovBoxes []box
		reasons   []string
	)
	walkErr := br.eachBox(0, size, func(b box) (bool, error) {
		switch b.typ {
		case "ftyp":
			if brand == "" && b.size() >= 4 {
				if p, err := br.readAt(b.payload, 4); err == nil {
					brand = string(p)
				}
			}
		case "meta":
			metaBoxes = append(metaBoxes, b)
		case "moov":
			moovBoxes = append(moovBoxes, b)
		}
		return true, nil
	})
	if walkErr != nil {
		reasons = append(reasons, walkErr.Error())
	}

	for _, mb := range metaBoxes {
		d, err := br.dateFromMeta(mb)
		if err == nil {
			return d, nil
		}
		reasons = append(reasons, "meta: "+err.Error())
	}
	for _, mo := range moovBoxes {
		d, err := br.dateFromMoov(mo)
		if err == nil {
			return d, nil
		}
		reasons = append(reasons, "moov: "+err.Error())
	}
	if len(metaBoxes) == 0 && len(moovBoxes) == 0 {
		reasons = append(reasons, "no meta or moov box")
	}

	label := brand
	if label == "" {
		label = "unknown brand"
	} else {
		label = fmt.Sprintf("brand %q", label)
	}
	return time.Time{}, fmt.Errorf("isobmff: %s: %s", label, strings.Join(reasons, "; "))
}

// dateFromMeta finds the Exif item in a meta box and decodes its TIFF payload.
func (br bmffReader) dateFromMeta(mb box) (time.Time, error) {
	if mb.size() < 4 {
		return time.Time{}, errors.New("truncated meta box")
	}

	var (
		exifID    uint32
		haveExif  bool
		locations map[uint32]ilocEntry
		hasIloc   bool
		hasIinf   bool
		idatStart int64
		idatEnd   int64
		hasIdat   bool
	)
	// meta is a FullBox: 4 bytes of version/flags precede its child boxes.
	err := br.eachBox(mb.payload+4, mb.end, func(b box) (bool, error) {
		switch b.typ {
		case "iinf":
			hasIinf = true
			id, ok, err := br.exifItemID(b)
			if err != nil {
				return false, err
			}
			if ok && !haveExif {
				exifID, haveExif = id, true
			}
		case "iloc":
			locs, err := br.ilocEntries(b)
			if err != nil {
				return false, err
			}
			locations, hasIloc = locs, true
		case "idat":
			idatStart, idatEnd, hasIdat = b.payload, b.end, true
		}
		return true, nil
	})
	if err != nil {
		return time.Time{}, err
	}
	switch {
	case !hasIinf:
		return time.Time{}, errors.New("no iinf box")
	case !haveExif:
		return time.Time{}, errors.New("no Exif item in iinf")
	case !hasIloc:
		return time.Time{}, errors.New("no iloc box")
	}
	loc, ok := locations[exifID]
	if !ok {
		return time.Time{}, fmt.Errorf("iloc has no entry for Exif item %d", exifID)
	}
	data, err := br.itemData(loc, idatStart, idatEnd, hasIdat)
	if err != nil {
		return time.Time{}, err
	}
	return parseExifItem(data)
}

// exifItemID scans an iinf box for an infe entry whose item_type is "Exif".
func (br bmffReader) exifItemID(b box) (uint32, bool, error) {
	head, err := br.readAt(b.payload, 6)
	if err != nil {
		return 0, false, err
	}
	version := head[0]
	countLen := 2
	if version != 0 {
		countLen = 4
	}
	childrenStart := b.payload + 4 + int64(countLen)
	if childrenStart > b.end {
		return 0, false, errors.New("truncated iinf box")
	}

	var (
		id uint32
		ok bool
	)
	err = br.eachBox(childrenStart, b.end, func(c box) (bool, error) {
		if c.typ != "infe" {
			return true, nil
		}
		iid, ityp, err := br.infeItem(c)
		if err != nil {
			return false, err
		}
		if ityp == "Exif" {
			id, ok = iid, true
			return false, nil
		}
		return true, nil
	})
	return id, ok, err
}

// infeItem extracts the item_ID and item_type from an infe box.
func (br bmffReader) infeItem(b box) (uint32, string, error) {
	data, err := br.readBoxPayload(b, "infe payload")
	if err != nil {
		return 0, "", err
	}
	if len(data) < 4 {
		return 0, "", errors.New("truncated infe box")
	}
	version := data[0]
	switch version {
	case 2:
		if len(data) < 12 {
			return 0, "", errors.New("truncated infe v2 box")
		}
		return uint32(binary.BigEndian.Uint16(data[4:6])), string(data[8:12]), nil
	case 3:
		if len(data) < 14 {
			return 0, "", errors.New("truncated infe v3 box")
		}
		return binary.BigEndian.Uint32(data[4:8]), string(data[10:14]), nil
	case 0, 1:
		// Legacy form: item_name, content_type and content_encoding are
		// NUL-terminated strings; the content type stands in for item_type.
		if len(data) < 8 {
			return 0, "", errors.New("truncated infe v0/v1 box")
		}
		id := uint32(binary.BigEndian.Uint16(data[4:6]))
		fields := bytes.SplitN(data[8:], []byte{0}, 3)
		if len(fields) < 2 {
			return id, "", nil
		}
		return id, string(fields[1]), nil
	default:
		return 0, "", fmt.Errorf("unsupported infe version %d", version)
	}
}

// ilocEntry describes where one item's bytes live.
type ilocEntry struct {
	method  uint16
	base    uint64
	extents []ilocExtent
}

type ilocExtent struct {
	off    uint64
	length uint64
}

// ilocEntries parses an iloc box into per-item locations.
func (br bmffReader) ilocEntries(b box) (map[uint32]ilocEntry, error) {
	data, err := br.readBoxPayload(b, "iloc payload")
	if err != nil {
		return nil, err
	}
	c := &cursor{b: data}
	version := byte(c.uint(1))
	c.skip(3) // flags
	packed := byte(c.uint(1))
	offsetSize := int(packed >> 4)
	lengthSize := int(packed & 0x0F)
	basePacked := byte(c.uint(1))
	baseOffsetSize := int(basePacked >> 4)
	indexSize := 0
	if version >= 1 {
		indexSize = int(basePacked & 0x0F)
	}
	if err := c.err; err != nil {
		return nil, err
	}
	for _, size := range []int{offsetSize, lengthSize, baseOffsetSize, indexSize} {
		if size != 0 && size != 4 && size != 8 {
			return nil, fmt.Errorf("iloc field width %d is not 0, 4 or 8", size)
		}
	}

	itemIDSize := 2
	countSize := 2
	if version == 2 {
		itemIDSize, countSize = 4, 4
	}
	itemCount := c.uint(countSize)
	if c.err != nil {
		return nil, c.err
	}
	if itemCount > uint64(len(data)) {
		return nil, fmt.Errorf("iloc item count %d exceeds box size", itemCount)
	}

	entries := make(map[uint32]ilocEntry, itemCount)
	for i := uint64(0); i < itemCount; i++ {
		id := uint32(c.uint(itemIDSize))
		var method uint16
		if version >= 1 {
			method = uint16(c.uint(2)) & 0x000F
		}
		c.uint(2) // data_reference_index
		base := c.uint(baseOffsetSize)
		extentCount := c.uint(2)
		if c.err != nil {
			return nil, c.err
		}
		if extentCount > uint64(len(data)) {
			return nil, fmt.Errorf("iloc extent count %d exceeds box size", extentCount)
		}
		entry := ilocEntry{method: method, base: base}
		for j := uint64(0); j < extentCount; j++ {
			c.uint(indexSize) // extent_index, only meaningful for method 2
			entry.extents = append(entry.extents, ilocExtent{
				off:    c.uint(offsetSize),
				length: c.uint(lengthSize),
			})
		}
		if c.err != nil {
			return nil, c.err
		}
		entries[id] = entry
	}
	return entries, nil
}

// itemData reads the bytes of an item described by an iloc entry.
func (br bmffReader) itemData(loc ilocEntry, idatStart, idatEnd int64, hasIdat bool) ([]byte, error) {
	if len(loc.extents) == 0 {
		return nil, errors.New("item has no extents")
	}
	var out []byte
	for _, e := range loc.extents {
		if e.length > maxMetaRead || uint64(len(out))+e.length > maxMetaRead {
			return nil, fmt.Errorf("item too large (%d bytes)", e.length)
		}
		var off int64
		switch loc.method {
		case 0:
			total := loc.base + e.off
			if total > uint64(br.size) {
				return nil, fmt.Errorf("extent offset %d beyond file size %d", total, br.size)
			}
			off = int64(total)
		case 1:
			if !hasIdat {
				return nil, errors.New("construction method 1 but no idat box")
			}
			off = idatStart + int64(loc.base+e.off)
			if off+int64(e.length) > idatEnd {
				return nil, fmt.Errorf("extent [%d,%d) outside idat box", off-idatStart, off-idatStart+int64(e.length))
			}
		default:
			return nil, fmt.Errorf("unsupported iloc construction method %d", loc.method)
		}
		chunk, err := br.readAt(off, int(e.length))
		if err != nil {
			return nil, err
		}
		out = append(out, chunk...)
	}
	return out, nil
}

// parseExifItem decodes a HEIF Exif item: a 4-byte offset to the TIFF header,
// optionally followed by an "Exif\0\0" prefix, then the TIFF/EXIF payload.
func parseExifItem(data []byte) (time.Time, error) {
	if len(data) < 4 {
		return time.Time{}, errors.New("Exif item too short")
	}
	off := int(binary.BigEndian.Uint32(data[:4]))
	var lastErr error
	// Try the spec position (4 + offset), then offset-relative-to-item and the
	// unshifted positions some writers produce.
	for _, start := range []int{4 + off, off, 4, 0} {
		if start < 0 || start >= len(data) {
			continue
		}
		d, err := decodeTIFFDate(data[start:])
		if err == nil {
			return d, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no TIFF header")
	}
	return time.Time{}, fmt.Errorf("Exif item: %v", lastErr)
}

// dateFromMoov extracts a capture date from a moov box: Canon CMT Exif boxes
// in a uuid box (CR3) first, then the mvhd creation time (MOV/MP4/CR3).
func (br bmffReader) dateFromMoov(mb box) (time.Time, error) {
	var (
		exifDate  time.Time
		mvhdDate  time.Time
		sawMvhd   bool
		mvhdErr   error
		cmtErrors []string
	)
	walkErr := br.eachBox(mb.payload, mb.end, func(b box) (bool, error) {
		switch b.typ {
		case "mvhd":
			sawMvhd = true
			d, err := br.mvhdCreationTime(b)
			if err != nil {
				if mvhdErr == nil {
					mvhdErr = err
				}
			} else {
				mvhdDate = d
			}
		case "uuid":
			d, err := br.canonCMTDate(b)
			switch {
			case err == nil:
				exifDate = d
				return false, nil
			case errors.Is(err, errNotCanonUUID):
			default:
				cmtErrors = append(cmtErrors, err.Error())
			}
		}
		return true, nil
	})

	if !exifDate.IsZero() {
		return exifDate, nil
	}
	if !mvhdDate.IsZero() {
		return mvhdDate, nil
	}

	var reasons []string
	reasons = append(reasons, cmtErrors...)
	if walkErr != nil {
		reasons = append(reasons, walkErr.Error())
	}
	switch {
	case sawMvhd && mvhdErr != nil:
		reasons = append(reasons, "mvhd: "+mvhdErr.Error())
	case sawMvhd:
		reasons = append(reasons, "mvhd: no usable creation_time")
	default:
		reasons = append(reasons, "no mvhd box")
	}
	return time.Time{}, errors.New(strings.Join(reasons, "; "))
}

// mvhdCreationTime reads the mvhd box's creation_time (seconds since the
// QuickTime epoch, UTC) for both version 0 (32-bit) and version 1 (64-bit).
func (br bmffReader) mvhdCreationTime(b box) (time.Time, error) {
	if b.size() < 8 {
		return time.Time{}, errors.New("truncated mvhd box")
	}
	head, err := br.readAt(b.payload, 4)
	if err != nil {
		return time.Time{}, err
	}
	var ct uint64
	switch version := head[0]; version {
	case 0:
		v, err := br.readAt(b.payload+4, 4)
		if err != nil {
			return time.Time{}, err
		}
		ct = uint64(binary.BigEndian.Uint32(v))
		if ct == 0xFFFFFFFF {
			return time.Time{}, errors.New("creation_time unset")
		}
	case 1:
		if b.size() < 12 {
			return time.Time{}, errors.New("truncated mvhd v1 box")
		}
		v, err := br.readAt(b.payload+4, 8)
		if err != nil {
			return time.Time{}, err
		}
		ct = binary.BigEndian.Uint64(v)
		if ct == 0xFFFFFFFFFFFFFFFF {
			return time.Time{}, errors.New("creation_time unset")
		}
	default:
		return time.Time{}, fmt.Errorf("unsupported mvhd version %d", version)
	}
	if ct == 0 {
		return time.Time{}, errors.New("creation_time unset (0)")
	}
	if ct <= quickTimeEpoch {
		return time.Time{}, fmt.Errorf("creation_time %d is before 1970", ct)
	}
	if ct-quickTimeEpoch > maxPlausibleSec {
		return time.Time{}, fmt.Errorf("creation_time %d is implausibly far in the future", ct)
	}
	secs := int64(ct - quickTimeEpoch)
	return time.Unix(secs, 0).UTC(), nil
}

// canonCMTDate extracts DateTimeOriginal from a Canon CR3 uuid box, whose
// payload after the Canon UUID holds nested CMT1 (IFD0) and CMT2 (ExifIFD)
// boxes that each carry a TIFF structure.
func (br bmffReader) canonCMTDate(b box) (time.Time, error) {
	if b.size() < 16 {
		return time.Time{}, errNotCanonUUID
	}
	uuid, err := br.readAt(b.payload, 16)
	if err != nil {
		return time.Time{}, err
	}
	if string(uuid) != canonCMTUUID {
		return time.Time{}, errNotCanonUUID
	}

	var (
		date    time.Time
		reasons []string
	)
	walkErr := br.eachBox(b.payload+16, b.end, func(c box) (bool, error) {
		if c.typ != "CMT1" && c.typ != "CMT2" {
			return true, nil
		}
		data, err := br.readBoxPayload(c, "CMT payload")
		if err != nil {
			return false, err
		}
		d, err := decodeTIFFDate(data)
		if err != nil {
			reasons = append(reasons, fmt.Sprintf("%s: %v", c.typ, err))
			return true, nil
		}
		date = d
		return false, nil
	})
	if !date.IsZero() {
		return date, nil
	}
	if walkErr != nil {
		reasons = append(reasons, walkErr.Error())
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "no CMT1/CMT2 box")
	}
	return time.Time{}, errors.New("Canon CMT: " + strings.Join(reasons, "; "))
}

// decodeTIFFDate decodes a TIFF/EXIF structure (with or without an "Exif\0\0"
// prefix) and returns its DateTimeOriginal (falling back to DateTime).
func decodeTIFFDate(b []byte) (time.Time, error) {
	b = bytes.TrimPrefix(b, []byte("Exif\x00\x00"))
	if !bytes.HasPrefix(b, []byte("II*\x00")) && !bytes.HasPrefix(b, []byte("MM\x00*")) {
		return time.Time{}, errors.New("not a TIFF header")
	}
	x, err := exif.Decode(bytes.NewReader(b))
	if err != nil {
		return time.Time{}, err
	}
	d, err := x.DateTime()
	if err != nil {
		return time.Time{}, err
	}
	if d.IsZero() {
		return time.Time{}, errors.New("empty DateTime")
	}
	return d, nil
}

// cursor reads big-endian fields of arbitrary byte width from a slice.
type cursor struct {
	b   []byte
	i   int
	err error
}

func (c *cursor) skip(n int) {
	if c.err != nil {
		return
	}
	if c.i+n > len(c.b) {
		c.err = errors.New("truncated iloc box")
		return
	}
	c.i += n
}

func (c *cursor) uint(n int) uint64 {
	if c.err != nil || n == 0 {
		return 0
	}
	if n != 1 && n != 2 && n != 4 && n != 8 {
		c.err = fmt.Errorf("invalid field width %d", n)
		return 0
	}
	if c.i+n > len(c.b) {
		c.err = errors.New("truncated iloc box")
		return 0
	}
	var v uint64
	for _, x := range c.b[c.i : c.i+n] {
		v = v<<8 | uint64(x)
	}
	c.i += n
	return v
}
