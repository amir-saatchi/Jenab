package webcheck

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultFeedSince is how far back a feed is read when since is empty.
const DefaultFeedSince = 7 * 24 * time.Hour

// ParseSince reads since: a span back from now (24h, 7d, 2w), a date, or
// all; "" is 7 days.
func ParseSince(s string, now time.Time) (time.Time, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "":
		return now.Add(-DefaultFeedSince), nil
	case "all", "any":
		return time.Time{}, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	bad := fmt.Errorf("since %q is not a span such as 24h, 7d or 2w, a date such as 2006-01-02, or all", s)
	if len(s) < 2 {
		return time.Time{}, bad
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n <= 0 || n > 3660 {
		return time.Time{}, bad
	}
	unit := map[byte]time.Duration{'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[s[len(s)-1]]
	if unit == 0 {
		return time.Time{}, bad
	}
	return now.Add(-time.Duration(n) * unit), nil
}

var longSpan = regexp.MustCompile(`^([1-9][0-9]{0,3})([my])$`)

// ParseSpan reads a pipeline's since: as ParseSince, and also m and y,
// which are months and years, as the periods a pipeline writes elsewhere
// have them.
func ParseSpan(s string, now time.Time) (time.Time, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if m := longSpan.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "y" {
			return now.AddDate(-n, 0, 0), nil
		}
		return now.AddDate(0, -n, 0), nil
	}
	t, err := ParseSince(s, now)
	if err != nil {
		return time.Time{}, fmt.Errorf("since %q is not a span such as 24h, 7d, 2w or 3m (months), with a number up to 3660 for h, d and w and up to 9999 for m and y, or a date such as 2006-01-02", s)
	}
	return t, nil
}
