// Package webcheck holds the network rules of SPEC 6.7 that need no
// connection: which URLs, hosts, headers, times and selectors a request
// may have. A pipeline's save (internal/view) and its run (internal/web)
// check with the same code here. The view runtime builds on it, so it
// imports nothing that opens sockets (R-48), not even through a library.
//
// Its errors start with "web:", as internal/web gives them on.
package webcheck

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// The most results or items a search or a feed read gives (6.5).
const (
	MaxSearchLimit = 20
	MaxFeedLimit   = 200
)

// BlockedError is a request the network rules refused.
type BlockedError struct {
	URL    string
	Reason string
	// Private: it went to a private address that the host's exceptions
	// don't allow (6.7).
	Private bool
}

func (e *BlockedError) Error() string { return "web: " + e.URL + " is blocked: " + e.Reason }

// CheckURL accepts absolute http and https URLs with a host. Its errors
// never hold a user name or password from raw: they may reach the model.
// A raw that doesn't parse and has an @ isn't quoted at all, since the
// parser may take a part of the password for the port, say.
func CheckURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		if strings.Contains(raw, "@") {
			return nil, errors.New("web: bad URL: it can't be read, and URLs with a user name or password are not allowed")
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // url.Error repeats raw
		}
		return nil, fmt.Errorf("web: bad URL: %w", err)
	}
	shown := *u
	shown.User = nil
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, &BlockedError{URL: shown.String(), Reason: "only http and https URLs are allowed"}
	}
	h := Host(u)
	if h == "" {
		return nil, fmt.Errorf("web: URL %q has no host", shown.String())
	}
	if u.User != nil {
		return nil, &BlockedError{URL: shown.String(), Reason: "URLs with a user name or password are not allowed"}
	}
	// Before Host's spelling, which drops the zone of an IPv4-mapped
	// address. No name has a %, so nothing else is refused by it.
	if strings.Contains(u.Hostname(), "%") {
		return nil, &BlockedError{URL: shown.String(), Reason: "an address with a zone, the part from the % on, is not allowed"}
	}
	if _, err := netip.ParseAddr(h); err != nil && numeric(h) {
		return nil, &BlockedError{URL: raw, Reason: "a numeric host must be an IPv4 address in four dotted parts"}
	}
	return u, nil
}

// Host is u's host in one spelling, so a host is approved or revoked
// under one name: lower case, ASCII (punycode), without trailing dots, and
// an IP address in its standard form.
func Host(u *url.URL) string { return Canonical(u.Hostname()) }

// Canonical is the host h, a name or an address, as Host spells it.
func Canonical(h string) string {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Unmap().String()
	}
	h = strings.ToLower(h)
	if a, ok := ASCIIHost(h); ok {
		h = a
	}
	h = strings.TrimRight(h, ".")
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Unmap().String()
	}
	return h
}

// maxHost is the longest host ASCIIHost converts, in bytes: DNS takes 253
// characters, each at most 4 bytes in UTF-8.
const maxHost = 4 * 253

// ASCIIHost is h in ASCII (punycode); false when it isn't a valid name.
// Punycode takes time in the square of the length, so a longer h, which no
// DNS name is, isn't converted at all.
func ASCIIHost(h string) (string, bool) {
	if len(h) > maxHost {
		return "", false
	}
	a, err := idna.Lookup.ToASCII(h)
	return a, err == nil
}

// numeric reports whether host h ends in a number, such as 16843009,
// 0x01010101 or 1.1, which resolvers may read as an IPv4 address.
func numeric(h string) bool {
	last := h[strings.LastIndexByte(h, '.')+1:]
	digits := "0123456789"
	if x, ok := strings.CutPrefix(last, "0x"); ok {
		if x == "" {
			return true
		}
		last, digits = x, "0123456789abcdef"
	}
	return last != "" && strings.Trim(last, digits) == ""
}

// ParseHost checks a host for the exceptions (6.7): a name or an address,
// without a scheme, path or port. It returns the host as Host spells it.
// An IPv6 address may be in brackets.
func ParseHost(s string) (string, error) {
	s = strings.TrimSpace(s)
	bad := func(why string) (string, error) { return "", fmt.Errorf("web: %q is not a host: %s", s, why) }
	if s == "" {
		return bad("it is empty")
	}
	if strings.ContainsAny(s, "/\\?#@ \t") {
		return bad("give the name or address alone, without a scheme or path")
	}
	inner := s
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner = s[1 : len(s)-1]
		if a, err := netip.ParseAddr(inner); err != nil || !a.Is6() {
			return bad("brackets hold an IPv6 address")
		}
	}
	if a, err := netip.ParseAddr(inner); err == nil {
		if a.Zone() != "" {
			return bad("an address with a zone isn't allowed")
		}
		return a.Unmap().String(), nil
	}
	if strings.Contains(s, ":") {
		return bad("give it without a port")
	}
	// As Canonical spells it; an ASCII name that IDNA refuses, such as
	// one with "_", stays as it is, and the label check decides.
	h := strings.TrimRight(strings.ToLower(s), ".")
	if a, ok := ASCIIHost(h); ok {
		h = a
	} else if strings.ContainsFunc(h, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return bad("it isn't a valid name")
	}
	if h == "" || len(h) > 253 {
		return bad("it isn't a valid name")
	}
	if numeric(h) {
		return bad("a numeric host must be an IPv4 address in four dotted parts")
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" || len(l) > 63 || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return bad("it isn't a valid name")
		}
	}
	return h, nil
}
