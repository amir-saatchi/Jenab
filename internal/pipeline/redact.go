package pipeline

import (
	"bytes"
	"container/heap"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PreviewMax is the most a step's preview holds in the run log (SPEC 6.6).
const PreviewMax = 2048

// cutMark ends a preview that was cut.
const cutMark = "…"

// leafMax bounds how much of one text a preview redacts and encodes. A
// preview shows at most PreviewMax bytes of any text, and the margin keeps
// whole a secret that starts within them, up to 16 KB long, so the
// redactor still knows it.
const leafMax = PreviewMax + 16<<10

// preview is a step's output as the run log keeps it: its own preview, or
// its values as JSON. Each text is redacted before it is encoded, so a
// secret that JSON would escape (a quote, a backslash, &) is found as it
// is; then the whole is cut to PreviewMax bytes. The work is bounded: the
// values are encoded only until they pass PreviewMax, and a long text only
// as far as leafMax, so a for_each of many items or a large output costs
// no more than a small one.
func preview(out Output, redact func(string) string) string {
	if out.Preview != "" {
		return cut(redact(truncate(out.Preview, leafMax)), PreviewMax)
	}
	if len(out.Values) == 0 {
		return ""
	}
	return cut(redactedJSON(out.Values, redact, PreviewMax), PreviewMax)
}

// redactedJSON encodes v as JSON with each text redacted first, without
// HTML escapes. max > 0 stops the encoding once it has passed max bytes
// and takes at most leafMax bytes of each text; 0 encodes it all.
func redactedJSON(v any, redact func(string) string, max int) string {
	w := &jsonWriter{redact: redact, max: max}
	w.value(v)
	// A text split across two values is still caught as a whole here.
	return redact(w.b.String())
}

type jsonWriter struct {
	b      strings.Builder
	redact func(string) string
	max    int
}

func (w *jsonWriter) full() bool { return w.max > 0 && w.b.Len() > w.max }

func (w *jsonWriter) value(v any) {
	if w.full() {
		return
	}
	switch x := v.(type) {
	case nil:
		w.b.WriteString("null")
	case bool:
		w.b.WriteString(strconv.FormatBool(x))
	case int64:
		w.b.WriteString(strconv.FormatInt(x, 10))
	case int:
		w.b.WriteString(strconv.Itoa(x))
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			w.str(strconv.FormatFloat(x, 'g', -1, 64))
			return
		}
		b, _ := json.Marshal(x)
		w.b.Write(b)
	case json.Number:
		w.b.WriteString(x.String())
	case string:
		w.str(x)
	case []any:
		w.b.WriteByte('[')
		for i, e := range x {
			if w.full() {
				return
			}
			if i > 0 {
				w.b.WriteByte(',')
			}
			w.value(e)
		}
		w.b.WriteByte(']')
	case map[string]any:
		w.b.WriteByte('{')
		for i, k := range w.keys(x) {
			if w.full() {
				return
			}
			if i > 0 {
				w.b.WriteByte(',')
			}
			w.str(k)
			w.b.WriteByte(':')
			w.value(x[k])
		}
		w.b.WriteByte('}')
	default:
		// Outputs are JSON-like (expr.Vars checks them), so this doesn't
		// happen; if it did, only the type is shown, which bounds it.
		w.str(fmt.Sprintf("(%T)", x))
	}
}

// keys are m's keys in order: all of them without a limit, else only as
// many of the first as can fit, each entry taking at least 5 bytes
// (`"":0,`), so a map of a million keys costs one pass, not a sort.
func (w *jsonWriter) keys(m map[string]any) []string {
	if w.max <= 0 {
		return slices.Sorted(maps.Keys(m))
	}
	n := (w.max-w.b.Len())/5 + 1
	if len(m) <= n {
		return slices.Sorted(maps.Keys(m))
	}
	// The n smallest keys, in a max-heap of n.
	h := make(keyHeap, 0, n)
	for k := range m {
		switch {
		case len(h) < n:
			heap.Push(&h, k)
		case k < h[0]:
			h[0] = k
			heap.Fix(&h, 0)
		}
	}
	slices.Sort(h)
	return h
}

// keyHeap is a max-heap of keys.
type keyHeap []string

func (h keyHeap) Len() int           { return len(h) }
func (h keyHeap) Less(i, j int) bool { return h[i] > h[j] }
func (h keyHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *keyHeap) Push(x any)        { *h = append(*h, x.(string)) }
func (h *keyHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// str writes s as a JSON string, redacted before it is escaped.
func (w *jsonWriter) str(s string) {
	if w.max > 0 {
		s = truncate(s, leafMax)
	}
	s = w.redact(s)
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s) // a string always encodes
	w.b.Write(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// truncate shortens s to at most max bytes, on a whole character.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := max
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// cut shortens s to at most max bytes, ending in a whole character and
// cutMark when it was cut.
func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return truncate(s, max-len(cutMark)) + cutMark
}

// MaxError is the most a recorded error holds.
const MaxError = 4096

func noRedact(s string) string { return s }
