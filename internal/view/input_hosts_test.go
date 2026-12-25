package view

import (
	"context"
	"strings"
	"testing"
)

// The hosts that a run's inputs write out for the pipeline's URLs are
// listed as those of a form's defaults are (P4-09).
func TestInputHosts(t *testing.T) {
	in := "  u: { type: string, default: x }\n  note: { type: string, default: x }\n"
	get := func(url string) string {
		return pl(in, "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n")
	}
	each := func(list, url string) string {
		return pl(in, "  - { id: g, use: http.get, for_each: \""+list+"\", with: { url: \""+url+"\" } }\n")
	}
	for _, c := range []struct {
		name, src string
		inputs    map[string]any
		want      string
	}{
		{"a URL", get("${{ inputs.u }}"), map[string]any{"u": "https://A.example:8443/x"}, "a.example"},
		{"a URL in another input", get("${{ inputs.u }}"), map[string]any{"note": "see https://a.example/x"}, ""},
		{"a bare host", get("https://${{ inputs.u }}/feed"), map[string]any{"u": "a.example"}, "a.example"},
		{"a bare name in another input", get("https://${{ inputs.u }}/feed"), map[string]any{"note": "node.js releases, e.g. the LTS"}, ""},
		{"a bare host through for_each", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "a.example"}, "a.example"},
		{"a bare host through a step", pl(in, "  - { id: m, use: transform.map, with: { items: [1], fields: { h: \"${{ inputs.u }}\" } } }\n  - { id: g, use: http.get, with: { url: \"https://${{ steps.m.items[0].h }}/\" } }\n"), map[string]any{"u": "a.example"}, "a.example"},
		{"an input that no step reads", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"note": "a.example"}, ""},
		{"an input for a step's own use", pl(in, "  - { id: s, use: web.search, with: { query: \"${{ inputs.note }}\", source: hn } }\n  - { id: g, use: http.get, with: { url: \"${{ steps.s.results[0].url }}\" } }\n"), map[string]any{"note": "node.js"}, ""},
		{"an input that a step passes on", pl(in, "  - { id: q, use: db.query, with: { sql: \"SELECT :h AS h\", params: { h: \"${{ inputs.note }}\" } } }\n  - { id: g, use: http.get, with: { url: \"https://${{ steps.q.rows[0].h }}/\" } }\n"), map[string]any{"note": "a.example"}, "a.example"},
		{"a list of feeds", pl(in, "  - { id: g, use: feed.read, with: { urls: \"${{ split(inputs.u, '~') }}\" } }\n"), map[string]any{"u": "https://a.example/x~https://b.example/y"}, "a.example b.example"},
		{"hosts in one text", each("${{ split(inputs.u, ',') }}", "https://${{ item }}/"), map[string]any{"u": "a.example, b.example/x;c.example"}, "a.example b.example c.example"},
		{"in brackets", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "[a.example, b.example]"}, "a.example b.example"},
		{"in Markdown", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "**a.example** [c](d.example)"}, "a.example d.example"},
		{"with other signs", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "a.example~b.example+c.example•d.example"}, "a.example b.example c.example d.example"},
		{"with an Arabic comma", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "a.example،b.example؛ https://c.example،https://d.example/x"}, "a.example b.example c.example d.example"},
		{"after a word", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "site:a.example me@b.example c.example:8443"}, "a.example b.example c.example"},
		{"full-width dots", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "a。example، b．example"}, "a.example b.example"},
		{"names with other letters and signs", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "paral·lel.example ☃.example"}, "xn--n3h.example xn--parallel-koa.example"},
		{"URLs in a text", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "x=https://intranet/a~https://A.example:8443?q=1 (http://[::1]/)"}, "::1 a.example intranet"},
		{"a URL of one word between signs", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "[http://intranet] **http://wiki:8080** *plain* [http://[::1]](x)"}, "::1 intranet wiki"},
		{"IPv6", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "[[::1]:8080, [2001:db8::2]]"}, "2001:db8::2 ::1"},
		{"a path has no more hosts", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "a.example/b.example~c.example"}, "a.example"},
		{"no host in a text", each("${{ [inputs.u] }}", "https://${{ item }}/"), map[string]any{"u": "Gold and silver. 12:30, 1.5"}, ""},
		{"a bare host with a written one", get("https://b.example/${{ inputs.u }}"), map[string]any{"u": "a.example"}, ""},
		{"a host that is written out", get("https://b.example/${{ inputs.u }}"), map[string]any{"u": "https://a.example/x"}, ""},
		{"numbers", get("${{ inputs.u }}"), map[string]any{"u": 5.0}, ""},
		{"none", get("${{ inputs.u }}"), nil, ""},
		{"not a pipeline", "x: [", map[string]any{"u": "https://a.example/"}, ""},
	} {
		got, err := validator().InputHosts(context.Background(), c.src, c.inputs)
		if s := strings.Join(got, " "); err != nil || s != c.want {
			t.Errorf("%s: hosts %q, %v; want %q", c.name, s, err, c.want)
		}
	}
}
