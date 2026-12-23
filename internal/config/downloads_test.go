package config

import (
	"slices"
	"testing"
)

func TestDownloadsAllowedMIME(t *testing.T) {
	d := Defaults().Downloads
	for mt, want := range map[string]bool{"application/pdf": true, "image/png": true, "text/csv": true,
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": true,
		"text/html": false, "application/octet-stream": false, "image/svg+xml": false, "application/x-msdownload": false, "": false} {
		if d.Allows(mt) != want {
			t.Errorf("%q: %v, want %v", mt, !want, want)
		}
	}

	// The user's list replaces the default one; a pattern that isn't a
	// type is dropped with its problem.
	s, probs, err := ParseSettings([]byte("downloads:\n  allowed_mime: [\"image/*\", text/html, \"*/*\", pdf]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Downloads.Allows("image/avif") || !s.Downloads.Allows("text/html") || s.Downloads.Allows("application/pdf") || s.Downloads.Allows("imagex/png") {
		t.Errorf("%q", s.Downloads.AllowedMIME)
	}
	if len(probs) == 0 || slices.Contains(s.Downloads.AllowedMIME, "*/*") || slices.Contains(s.Downloads.AllowedMIME, "pdf") {
		t.Errorf("%q, problems %v", s.Downloads.AllowedMIME, probs)
	}
}
