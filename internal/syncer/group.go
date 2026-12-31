package syncer

import (
	"path"
	"strings"

	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
)

// groupKey identifies the files that should be downloaded together: the same
// directory plus the same stem (filename without extension), compared
// case-insensitively.
//
// Remote paths use slash separators, so the path package is used rather than
// filepath.
type groupKey struct {
	dir  string
	stem string
}

func fileGroupKey(remotePath string) groupKey {
	base := path.Base(remotePath)
	return groupKey{dir: path.Dir(remotePath), stem: strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))}
}

// groupStem returns the display stem for a remote path, used in the group
// completion log line.
func groupStem(remotePath string) string {
	base := path.Base(remotePath)
	return strings.TrimSuffix(base, path.Ext(base))
}

// groupFiles groups the selected files by directory plus case-insensitive
// stem, so sidecars sharing a stem (RAW+JPEG, HEIC+MOV, XMP/AAE) form a group
// without maintaining an extension list. Singletons pass through as a group
// of one. Group order follows first occurrence; members keep input order.
func groupFiles(files []sftpclient.RemoteFile) [][]sftpclient.RemoteFile {
	var order []groupKey
	byKey := make(map[groupKey][]sftpclient.RemoteFile, len(files))
	for _, f := range files {
		key := fileGroupKey(f.Path)
		if _, ok := byKey[key]; !ok {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], f)
	}
	groups := make([][]sftpclient.RemoteFile, 0, len(order))
	for _, key := range order {
		groups = append(groups, byKey[key])
	}
	return groups
}
