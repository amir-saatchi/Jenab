package workspace

import (
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// GetFinalPathNameByHandle's flags: the path with its long names and its
// drive letter. Both are 0, and x/sys has no names for them.
const (
	fileNameNormalized = 0x0
	volumeNameDOS      = 0x0
)

// finalPath is the path the system has for the open file or folder f now,
// after every link and junction on the way.
func finalPath(f *os.File) (string, error) {
	h := windows.Handle(f.Fd())
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			p := windows.UTF16ToString(buf[:n])
			switch {
			case strings.HasPrefix(p, `\\?\UNC\`):
				return `\\` + p[len(`\\?\UNC\`):], nil
			case strings.HasPrefix(p, `\\?\`):
				return p[len(`\\?\`):], nil
			}
			return p, nil
		}
		buf = make([]uint16, n)
	}
}

// links is how many names the open file f has: more than one for a hard
// link.
func links(f *os.File) (uint64, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, err
	}
	return uint64(info.NumberOfLinks), nil
}

// linksOf is links from a listing's file info, when it has the count; it
// doesn't on Windows, where the file must be opened.
func linksOf(fs.FileInfo) (uint64, bool) { return 0, false }
