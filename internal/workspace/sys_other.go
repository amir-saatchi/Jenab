//go:build !windows && !linux

package workspace

import (
	"errors"
	"os"
)

// finalPath can't be told here, so opened checks the path again instead.
func finalPath(*os.File) (string, error) { return "", errors.ErrUnsupported }
