package main

import (
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pagespeed"
)

// TestWantRows: a run whose page answered too few blocks, or the wrong
// rows, fails (P3-12 review).
func TestWantRows(t *testing.T) {
	rows := map[string]int{pagespeed.TablePlace: pagespeed.PageSize, pagespeed.LinePlace: pagespeed.Rows}
	full := pageShown{Blocks: map[string]pageBlock{
		pagespeed.TablePlace: {Rows: pagespeed.PageSize}, pagespeed.StatPlace: {}, pagespeed.LinePlace: {Rows: pagespeed.Rows},
		pagespeed.BarPlace: {Rows: 8}, pagespeed.FormPlace: {},
	}}
	if err := wantRows(full, len(pagespeed.Blocks), rows); err != nil {
		t.Fatal(err)
	}
	short := pageShown{Blocks: map[string]pageBlock{pagespeed.TablePlace: {Rows: pagespeed.PageSize}, pagespeed.LinePlace: {Rows: pagespeed.LaterRows}}}
	for name, c := range map[string]struct {
		s      pageShown
		blocks int
		want   string
	}{
		"a block missing": {short, len(pagespeed.Blocks), "2 blocks answered"},
		"too few points":  {short, 2, "block 1.1 has 8584 rows, want 10000"},
		"no table":        {pageShown{Blocks: map[string]pageBlock{pagespeed.LinePlace: {Rows: pagespeed.Rows}, "x": {}}}, 2, "block 0.0 has 0 rows"},
	} {
		if err := wantRows(c.s, c.blocks, rows); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
