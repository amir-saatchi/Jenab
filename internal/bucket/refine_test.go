package bucket

import "testing"

func TestRefineText(t *testing.T) {
	for _, c := range []struct{ detected, want, out string }{
		{"text/plain; charset=utf-8", "text/csv", "text/csv; charset=utf-8"},
		{"text/plain; charset=utf-8", "application/json; charset=utf-8", "application/json; charset=utf-8"},
		{"text/plain", "text/markdown", "text/markdown"},
		{"text/plain; charset=utf-8", "text/plain", "text/plain; charset=utf-8"},
		// Never a type that a browser would run or render.
		{"text/plain; charset=utf-8", "text/html", "text/plain; charset=utf-8"},
		{"text/plain; charset=utf-8", "image/svg+xml", "text/plain; charset=utf-8"},
		{"text/plain; charset=utf-8", "not a type", "text/plain; charset=utf-8"},
		// Only plain text is refined.
		{"image/png", "text/csv", "image/png"},
		{"text/html; charset=utf-8", "text/plain", "text/html; charset=utf-8"},
	} {
		if got := RefineText(c.detected, c.want); got != c.out {
			t.Errorf("RefineText(%q, %q) = %q, want %q", c.detected, c.want, got, c.out)
		}
	}
}
