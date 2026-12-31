package exif

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/rwcarlsen/goexif/exif"
)

// Date extracts the capture date from a media file's metadata.
//
// JPEG and TIFF-based files — including TIFF-based RAW formats such as DNG,
// ARW and NEF — are decoded with goexif first. ISO BMFF containers fall back
// to internal container parsing: HEIC/HEIF Exif items, Canon CR3 CMT boxes,
// and MOV/MP4/M4V mvhd creation times.
// Returns a zero time and an error if no capture date can be found.
func Date(path string) (time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}

	var hdr [16]byte
	n, _ := io.ReadFull(f, hdr[:])

	// ISO BMFF containers skip the goexif path: its APP1 marker scan reads
	// byte-by-byte and would crawl through a large video file.
	if isBMFFMagic(hdr[:n]) {
		return dateFromBMFF(f, info.Size())
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return time.Time{}, err
	}
	x, exifErr := exif.Decode(f)
	if exifErr == nil {
		d, dtErr := x.DateTime()
		if dtErr == nil && !d.IsZero() {
			return d, nil
		}
		if dtErr != nil {
			exifErr = dtErr
		}
	}

	d, bmffErr := dateFromBMFF(f, info.Size())
	if bmffErr == nil {
		return d, nil
	}
	return time.Time{}, fmt.Errorf("no capture date: %v; %v", exifErr, bmffErr)
}
