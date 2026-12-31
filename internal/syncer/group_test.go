package syncer

import (
	"testing"
	"time"

	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
)

func remote(path string) sftpclient.RemoteFile {
	return sftpclient.RemoteFile{Path: path, MTime: time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC), Size: 10}
}

func groupPaths(groups [][]sftpclient.RemoteFile) [][]string {
	out := make([][]string, 0, len(groups))
	for _, g := range groups {
		var paths []string
		for _, f := range g {
			paths = append(paths, f.Path)
		}
		out = append(out, paths)
	}
	return out
}

func equalGroups(got [][]string, want [][]string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if len(got[i]) != len(want[i]) {
			return false
		}
		for j := range got[i] {
			if got[i][j] != want[i][j] {
				return false
			}
		}
	}
	return true
}

func TestGroupFilesPairsMixedExtensions(t *testing.T) {
	files := []sftpclient.RemoteFile{
		remote("/photos/IMG_1234.CR3"),
		remote("/photos/IMG_1234.JPG"),
		remote("/photos/IMG_1234.XMP"),
	}
	got := groupPaths(groupFiles(files))
	want := [][]string{{"/photos/IMG_1234.CR3", "/photos/IMG_1234.JPG", "/photos/IMG_1234.XMP"}}
	if !equalGroups(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestGroupFilesLivePhoto(t *testing.T) {
	files := []sftpclient.RemoteFile{
		remote("/photos/IMG_5678.HEIC"),
		remote("/photos/IMG_5678.MOV"),
	}
	got := groupPaths(groupFiles(files))
	want := [][]string{{"/photos/IMG_5678.HEIC", "/photos/IMG_5678.MOV"}}
	if !equalGroups(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestGroupFilesDifferentDirsDoNotGroup(t *testing.T) {
	files := []sftpclient.RemoteFile{
		remote("/photos/a/IMG_0001.JPG"),
		remote("/photos/b/IMG_0001.JPG"),
	}
	got := groupPaths(groupFiles(files))
	want := [][]string{{"/photos/a/IMG_0001.JPG"}, {"/photos/b/IMG_0001.JPG"}}
	if !equalGroups(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestGroupFilesDifferentStemsDoNotGroup(t *testing.T) {
	files := []sftpclient.RemoteFile{
		remote("/photos/IMG_0001.JPG"),
		remote("/photos/IMG_0002.JPG"),
	}
	got := groupPaths(groupFiles(files))
	want := [][]string{{"/photos/IMG_0001.JPG"}, {"/photos/IMG_0002.JPG"}}
	if !equalGroups(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestGroupFilesCaseInsensitiveStem(t *testing.T) {
	files := []sftpclient.RemoteFile{
		remote("/photos/IMG_0001.JPG"),
		remote("/photos/img_0001.cr3"),
	}
	got := groupPaths(groupFiles(files))
	want := [][]string{{"/photos/IMG_0001.JPG", "/photos/img_0001.cr3"}}
	if !equalGroups(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestGroupFilesSingletonsPassThrough(t *testing.T) {
	files := []sftpclient.RemoteFile{
		remote("/photos/a.JPG"),
		remote("/photos/b.CR3"),
		remote("/photos/c.JPG"),
	}
	got := groupPaths(groupFiles(files))
	want := [][]string{{"/photos/a.JPG"}, {"/photos/b.CR3"}, {"/photos/c.JPG"}}
	if !equalGroups(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestGroupStem(t *testing.T) {
	if got := groupStem("/photos/IMG_1234.CR3"); got != "IMG_1234" {
		t.Fatalf("groupStem = %q, want IMG_1234", got)
	}
}
