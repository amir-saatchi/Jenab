package webcheck

import (
	"fmt"
	"strings"
)

// ownHeaders are the ones the client sets itself: they frame the message,
// name the host the checks are for, say who asks (6.5), or pick an
// encoding the client then wouldn't undo.
var ownHeaders = map[string]bool{ // in lower case
	"accept-encoding": true, "connection": true, "content-length": true, "expect": true, "host": true, "keep-alive": true,
	"te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "user-agent": true,
	"proxy-authorization": true, "proxy-connection": true,
}

// CheckHeader reports why a request can't carry the header name with
// value. The error never holds the value, which may be a key.
func CheckHeader(name, value string) error {
	switch {
	case !headerName(name):
		return fmt.Errorf("web: %q is not a header name", name)
	case ownHeaders[strings.ToLower(name)]:
		return fmt.Errorf("web: Jenab sets the header %s itself; leave it out", name)
	case !headerValue(strings.TrimSpace(value)):
		return fmt.Errorf("web: the value of the header %s has characters a header can't hold, such as a line break", name)
	}
	return nil
}

// headerName and headerValue are httpguts.ValidHeaderFieldName and
// ValidHeaderFieldValue, which net/http checks with again: that package
// imports net. A test in internal/web compares them.
func headerName(s string) bool {
	for i := range len(s) {
		if b := s[i]; !(b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'z' || strings.IndexByte("!#$%&'*+-.^_`|~", b) >= 0) {
			return false
		}
	}
	return s != ""
}

func headerValue(s string) bool {
	for i := range len(s) {
		if b := s[i]; b < ' ' && b != '\t' || b == 0x7f {
			return false
		}
	}
	return true
}
