package workspace

import (
	"os"
	"strconv"
)

// finalPath is the path the system has for the open file or folder f now,
// after every link on the way.
func finalPath(f *os.File) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(f.Fd()), 10))
}
