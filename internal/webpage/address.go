package webpage

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/amir-saatchi/jenab/internal/webcheck"
)

// Addresses from outside: a page's links, and in web a feed's items and a
// search's results.

// LinkBase is u for resolving links: without its query, which only a link
// that is empty or a fragment takes, when it is longer than MaxBase. One
// that is still longer gives an empty URL, so only links written out whole
// are kept.
func LinkBase(u *url.URL) *url.URL {
	if len(u.String()) <= MaxBase {
		return u
	}
	v := *u
	v.RawQuery, v.Fragment, v.RawFragment = "", "", ""
	if len(v.String()) <= MaxBase {
		return &v
	}
	return &url.URL{}
}

// Absolute is link resolved against base, or "" unless it is http or
// https and at most MaxLinkURL bytes.
func Absolute(base *url.URL, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	u, err := base.Parse(EscapeRaw(link))
	if err != nil {
		return ""
	}
	return OutsideURL(u)
}

// OutsideURL is u, parsed from an EscapeRaw text, as the model reads it: ""
// unless http or https with a host and at most MaxLinkURL bytes; the host
// in ASCII (punycode), the name host approval uses too; without user info,
// which a link has no use for and could carry words.
func OutsideURL(u *url.URL) string {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	v := *u
	v.User = nil
	if h := v.Hostname(); strings.ContainsFunc(h, func(r rune) bool { return r > unicode.MaxASCII }) {
		a, ok := webcheck.ASCIIHost(h)
		if !ok {
			return ""
		}
		v.Host = a
		if p := u.Port(); p != "" {
			v.Host += ":" + p
		}
	}
	if EscapeRaw(v.Host) != v.Host {
		return "" // url.Parse lets quotes and angle brackets into a host
	}
	if s := v.String(); len(s) <= MaxLinkURL {
		return s
	}
	return ""
}

// EscapeRaw percent-encodes what a URL can't hold as it is: spaces,
// control characters, everything outside ASCII (format characters such as
// U+202E included), quotes, angle brackets and the few signs that make
// url.URL encode a path again, which would turn its %2F into a slash.
// What is encoded already stays as it is.
func EscapeRaw(s string) string {
	var b strings.Builder
	for i := range len(s) {
		if c := s[i]; c <= ' ' || c >= 0x7f || strings.IndexByte("\"<>\\^`{|}", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}
