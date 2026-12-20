//go:build !windows

package power

import "errors"

// Watch reports errors.ErrUnsupported: there is no power source outside
// Windows yet.
func Watch(f func(Event)) (stop func(), err error) {
	return func() {}, errors.ErrUnsupported
}
