package pipeline

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The failure key (P4-11): what makes two failures of a pipeline the same
// for the alert throttle and P4-10's failed-before-start rows. A failure
// that repeats is told at most once an hour; a different one at once. So
// the key keeps what tells failures apart (the state, the steps, the
// words and plain numbers of the error: "HTTP 401" and "HTTP 503",
// "exit 1" and "exit 2", "cell A1" and "cell B7", "[401]" and "[503]")
// and masks only what changes from one run of the same failure to the
// next: times, IDs, addresses, durations.

// keyTextMax bounds the error text a key is made of.
const keyTextMax = 4 << 10

// maskRule is a part of an error that varies between runs. core is
// matched as a whole token: the characters around it aren't letters,
// digits (of any script) or "_", and not one of notAfter before it. keep,
// when set, keeps a match that turns out not to vary. prefix, when set,
// is a capture group of core kept as it is (the "request id: " of an ID).
type maskRule struct {
	re       *regexp.Regexp
	notAfter string
	keep     func(string) bool
	prefix   bool
}

func rule(core, notAfter string) maskRule {
	return maskRule{re: regexp.MustCompile(core), notAfter: notAfter}
}

// d is a digit of any script, and sep a decimal or thousands separator
// (the Arabic ones too: ٫ and ٬).
const (
	d   = `\p{Nd}`
	sep = `[.,٫٬]`
)

// Month and day names of RFC 1123, syslog and ctime dates.
const (
	mon = `(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)`
	dow = `(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun)`
)

// maskRules, in the order they are applied.
var maskRules = []maskRule{
	// Dates and times: RFC 3339 and the like.
	rule(d+`{4}-`+d+`{2}-`+d+`{2}(?:[T ]`+d+`{2}:`+d+`{2}(?::`+d+`{2}(?:`+sep+d+`+)?)?(?:Z|[+-]`+d+`{2}:?`+d+`{2})?)?`, ""),
	// RFC 1123 ("Sat, 27 Sep 2026 08:00:00 GMT"), syslog and ctime
	// ("Sep 27 08:00:00", "Sat Sep 27 08:00:00 2026") dates.
	rule(`(?:`+dow+`,?\s+)?`+d+`{1,2}\s+`+mon+`\s+`+d+`{4}(?:\s+`+d+`{2}:`+d+`{2}(?::`+d+`{2})?)?(?:\s+(?:GMT|UTC|[+-]`+d+`{4}))?`, ""),
	rule(`(?:`+dow+`\s+)?`+mon+`\s+`+d+`{1,2}\s+`+d+`{2}:`+d+`{2}:`+d+`{2}(?:\s+`+d+`{4})?`, ""),
	// Unix times in seconds or milliseconds (2001 to 2033).
	{re: regexp.MustCompile(d + `{10}(?:` + d + `{3})?`), keep: func(m string) bool { r, _ := utf8.DecodeRuneInString(m); return digitValue(r) != 1 }},
	// UUIDs.
	rule(`[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}`, ""),
	// IPv4 with its port; IPv6 in brackets, two colons or more and a
	// zone ("[fe80::1%eth0]:80"), not a slice's "[5:3]"; a local port.
	rule(d+`{1,3}(?:\.`+d+`{1,3}){3}(?::`+d+`+)?|\[[0-9A-Fa-f.]*:[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*(?:%[0-9A-Za-z_.-]+)?\](?::`+d+`+)?|localhost:`+d+`+`, ""),
	// Memory addresses: pointer-length values (9 hex digits or more), not
	// an exit code such as 0xc0000005.
	rule(`0[xX][0-9A-Fa-f]{9,}`, ""),
	// Request, trace and correlation IDs: the value only, one with a
	// digit; and req-…/req_… tokens with a digit.
	{re: regexp.MustCompile(`(?i)((?:request|trace|correlation|req)[-_ ]?id[\s:=#]*)[^\s,;)\]]*` + d + `[^\s,;)\]]*`), prefix: true},
	rule(`req[-_][0-9A-Za-z_-]*`+d+`[0-9A-Za-z_-]*`, ""),
	// Clock times: a valid time with seconds ("08:00:01") or am/pm
	// ("10:30pm"); not a position ("at 3:14", "main.go:12:34").
	{re: regexp.MustCompile(d + `{1,2}:` + d + `{2}(?::` + d + `{2}(?:` + sep + d + `+)?)?(?:\s?[aApP][mM])?`), notAfter: ":.", keep: notClockTime},
	// Hex tokens (keep decides).
	{re: regexp.MustCompile(`[0-9A-Fa-f]+(?:-[0-9A-Fa-f]+)*`), keep: notHexToken},
	// Durations: Go's (30.001s, 1m30s, 250ms; a space only before ms, µs
	// and ns, which can't be anything else), and numbers with a unit
	// written out (3 seconds, 250 milliseconds).
	rule(`(?:`+d+`+(?:`+sep+d+`+)?(?:\s?(?:ms|µs|μs|us|ns)|h|m|s))+`, ""),
	rule(`(?i)`+d+`+(?:`+sep+d+`+)?\s?(?:milliseconds?|millis|seconds?|secs?|minutes?|mins?|hours?|hrs?)`, ""),
}

// digitValue is a digit's value in any script, or -1. A script's digits
// are ten code points in a row from its zero.
func digitValue(r rune) int {
	if !unicode.IsDigit(r) {
		return -1
	}
	// n digits before r in its run: blocks of ten in a row (such as the
	// mathematical digits) each count from their own zero.
	n := 0
	for n < 100 && unicode.IsDigit(r-rune(n+1)) {
		n++
	}
	return n % 10
}

// number is the value of a run of digits of any script.
func number(s string) int {
	v := 0
	for _, r := range s {
		v = v*10 + digitValue(r)
	}
	return v
}

// notClockTime keeps a match of the clock rule that isn't a time of day:
// out of range, or with neither seconds nor am/pm, as a parser's "3:14".
func notClockTime(m string) bool {
	low := strings.ToLower(m)
	ampm := strings.HasSuffix(low, "am") || strings.HasSuffix(low, "pm")
	if ampm {
		m = strings.TrimSpace(m[:len(m)-2])
	}
	parts := strings.Split(m, ":")
	if len(parts) < 2 || len(parts) == 2 && !ampm {
		return true
	}
	if i := strings.IndexAny(parts[len(parts)-1], ".,٫٬"); i >= 0 {
		parts[len(parts)-1] = parts[len(parts)-1][:i]
	}
	h, min := number(parts[0]), number(parts[1])
	if h > 23 || min > 59 || ampm && (h < 1 || h > 12) {
		return true
	}
	return len(parts) == 3 && number(parts[2]) > 60
}

// notHexToken keeps a match of the hex rule that is a word or a number,
// not a token: a token has a group of 12 or more characters with a
// digit, or of 8 or more where digits and letters change places at
// least twice ("3f2a9c1e", not "facade12" or "decade10").
func notHexToken(m string) bool {
	for g := range strings.SplitSeq(m, "-") {
		digits, changes := 0, 0
		for i := 0; i < len(g); i++ {
			isDigit := g[i] >= '0' && g[i] <= '9'
			if isDigit {
				digits++
			}
			if i > 0 && isDigit != (g[i-1] >= '0' && g[i-1] <= '9') {
				changes++
			}
		}
		if digits > 0 && (len(g) >= 12 || len(g) >= 8 && changes >= 2) {
			return false
		}
	}
	return true
}

// wordRune is a letter, a digit of any script or "_": what a masked
// token mustn't touch. (Go's \b knows ASCII only.)
func wordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// apply masks r's tokens in s with "#".
func (r maskRule) apply(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range r.re.FindAllStringSubmatchIndex(s, -1) {
		start, end := m[0], m[1]
		if r.prefix {
			start = m[3] // after the kept prefix
		}
		if m[0] > 0 {
			before, _ := utf8.DecodeLastRuneInString(s[:m[0]])
			if wordRune(before) || strings.ContainsRune(r.notAfter, before) {
				continue
			}
		}
		if end < len(s) {
			if after, _ := utf8.DecodeRuneInString(s[end:]); wordRune(after) {
				continue
			}
		}
		if r.keep != nil && r.keep(s[start:end]) {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteByte('#')
		last = end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// maskVariable is s with what varies between runs of the same failure
// as "#".
func maskVariable(s string) string {
	for _, r := range maskRules {
		s = r.apply(s)
	}
	return s
}

// failureKey is what makes two failures the same for the throttle: the
// run's state, the steps that failed ("step a failed", "steps a, b
// failed") and the error with what varies between runs masked
// (maskVariable) or, for the fields a missing field's error lists, left
// out, at most keyTextMax of it once masked. A failed and a partial run
// are never the same.
func failureKey(state store.RunStatus, s string) string {
	// Cut before masking, but well past keyTextMax, so a long text's
	// varying parts are masked before the cut that keys it: the same
	// failure stays the same when an early time or address is longer.
	s = cutRunes(failureText(s), 4*keyTextMax)
	step := ""
	for _, prefix := range []string{"step ", "steps "} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			if i := strings.Index(rest, " failed"); i > 0 {
				step, s = rest[:i], rest[i:]
			}
			break
		}
	}
	return string(state) + "\x00" + step + "\x00" + cutRunes(maskVariable(expr.WithoutFields(s)), keyTextMax)
}

// cutRunes is s cut to at most n bytes on a rune boundary; s with no
// rune start before n (it isn't UTF-8) is cut at n.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := n
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	if i == 0 {
		i = n
	}
	return s[:i]
}
