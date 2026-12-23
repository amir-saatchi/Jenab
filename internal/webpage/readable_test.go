package webpage

import (
	"bytes"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReadableDropsData(t *testing.T) {
	b64 := strings.Repeat("iVBORw0KGgo", 1000)
	p := strings.Repeat("<p>The widget runs on the frontend and the check runs on the backend of the site.</p>\n", 5)
	page := `<html><head><title>Flow</title></head><body><article><h1>Flow</h1>` + p +
		`<p><img src="data:image/png;base64,` + b64 + `" alt="Flow diagram"> and <img src=" DATA:image/gif;base64,R0lG"></p>` +
		`<p><a href="data:text/html,hi">a data link</a> and <a href="https://example.com/docs">the docs</a>.</p></article></body></html>`
	u, _ := url.Parse("https://site.test/a")
	_, text, err := readable([]byte(page), u)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(text), "data:") || strings.Contains(text, "iVBOR") {
		t.Errorf("data URL kept:\n%s", text)
	}
	for _, want := range []string{"Flow diagram", "a data link", "[the docs](https://example.com/docs)"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

// FuzzReadable: hostile HTML doesn't panic, and the page comes back as
// valid UTF-8 with a one-line title.
func FuzzReadable(f *testing.F) {
	for _, s := range []string{
		"",
		"<html><head><title>T</title></head><body><article><p>Hi</p></article></body></html>",
		"<table><tr><td>a<br>b<td rowspan=999999 colspan=999999>c</table>",
		"<p>\xff\xfe broken \xc3 utf8</p><title>\x80</title>",
		"<meta charset=windows-1256><title>\xed\xc7</title><p>\xc8\xe5</p>",
		"<img src=data:image/png;base64,AAAA alt=x><a href=data:,x>y</a><svg><foreignObject><math><mi><style><!--</style>",
		strings.Repeat("<div>", 3000) + "deep" + strings.Repeat("</div>", 3000),
		"<base href=javascript:alert(1)><a href=//x>z</a><a href=\"http://[::1\">bad</a>",
	} {
		f.Add([]byte(s))
	}
	u, _ := url.Parse("https://site.test/a")
	f.Fuzz(func(t *testing.T, body []byte) {
		text := bytes.ToValidUTF8(body, []byte("�"))
		title, md, err := readable(text, u)
		if err != nil {
			return
		}
		if !utf8.ValidString(title) || !utf8.ValidString(md) || strings.Contains(title, "\n") {
			t.Errorf("title %q, text %q", title, md)
		}
	})
}

func TestBoundTables(t *testing.T) {
	intro := strings.Repeat("<p>Prices of the coins this week, from the exchange, in euros and dollars.</p>\n", 4)
	row := func(cells ...string) string { return "<tr><td>" + strings.Join(cells, "</td><td>") + "</td></tr>" }
	for _, tc := range []struct {
		name, table string
		md          bool   // kept as a Markdown table
		want        string // text that must stay
	}{
		{"plain", "<table>" + row("Coin", "Price") + row("Bitcoin", "60,000") + "</table>", true, "| Bitcoin | 60,000 |"},
		{"spans", `<table><tr><th>Coin</th><th colspan="2">Price</th></tr><tr><td rowspan="2">Bitcoin</td><td>EUR</td><td>60,000</td></tr>` +
			row("USD", "65,000") + "</table>", true, "| Bitcoin | USD | 65,000 |"},
		{"huge rowspan", `<table><tr><td rowspan="999999" colspan="999999">Bitcoin</td><td>60,000</td></tr></table>`, false, "Bitcoin 60,000"},
		{"wide", "<table>" + row(strings.Split(strings.Repeat("x,", 1200)+"Bitcoin", ",")...) + "</table>", false, "x x Bitcoin"},
		{"ragged", "<table>" + row(strings.Split(strings.Repeat("x,", 600)+"Bitcoin", ",")...) + strings.Repeat(row("y"), 500) + "</table>", false, "Bitcoin"},
		{"span text", `<table>` + row("Coin", "Note") + `<tr><td>Bitcoin</td><td colspan="900">` + strings.Repeat("long note ", 400) + `</td></tr></table>`, false, "Bitcoin long note"},
		// Row 1 has 600 cells of its own and 600 reaching down from row 0.
		{"rowspans widen", "<table><tr>" + strings.Repeat(`<td rowspan="2">x</td>`, 600) + "<td>Bitcoin</td></tr>" + row(strings.Split(strings.Repeat("y,", 599)+"y", ",")...) + "</table>", false, "x x Bitcoin"},
		{"nested", "<table><tr><td>Outer</td><td><table>" + row(`<span>Bitcoin</span>`, "60,000") + `<tr><td rowspan="999999">deep</td></tr></table></td></tr></table>`, true, "| Outer | Bitcoin 60,000"}, // only the inner table is flattened
	} {
		page := "<html><head><title>Coins</title></head><body><article><h1>Coins</h1>" + intro + tc.table + intro + "</article></body></html>"
		u, _ := url.Parse("https://site.test/a")
		_, text, err := readable([]byte(page), u)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if strings.Contains(text, "|---") != tc.md || !strings.Contains(text, tc.want) {
			t.Errorf("%s: markdown table %v, want %v, %q:\n%.600s", tc.name, strings.Contains(text, "|---"), tc.md, tc.want, text)
		}
	}
}
