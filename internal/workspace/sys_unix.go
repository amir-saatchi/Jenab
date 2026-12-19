//go:build unix

package workspace

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// links is how many names the open file f has: more than one for a hard
// link.
func links(f *os.File) (uint64, error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if n, ok := linksOf(fi); ok {
		return n, nil
	}
	return 0, errors.ErrUnsupported
}

// linksOf is links from a listing's file info.
func linksOf(fi fs.FileInfo) (uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Nlink), true
}
