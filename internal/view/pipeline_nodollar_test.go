package view

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// {{ … }} without the $ is text to a Template, so a step would store or
// request the literal text: the validator refuses it at its place and
// says what to write (TASK-094).
func TestNoDollar(t *testing.T) {
	const get = "  - { id: get, use: http.get, with: { url: \"https://api.example.com/btc\" } }\n"
	const no = "has no $ before it, so it is only text; write "
	for _, c := range []struct {
		name, steps, path string
		parts             []string
		n                 int
	}{
		{"a row's value", get + "  - { id: s, use: db.insert, with: { table: btc_prices, on_conflict: skip, row: { date: \"${{ today() }}\", price: \"{{ steps.get.json.price }}\" } } }\n",
			"/steps/1/with/row/price", []string{"{{ steps.get.json.price }} " + no + "${{ steps.get.json.price }}", "for a literal {{ write ${{ '{{' }}"}, 1},
		{"no spaces", get + "  - { id: s, use: json.extract, with: { input: \"{{steps.get.body}}\", path: \"$.price\" } }\n",
			"/steps/1/with/input", []string{"{{steps.get.body}} " + no + "${{steps.get.body}}"}, 1},
		{"a typed field", "  - { id: s, use: transform.filter, with: { items: \"{{ [1, 2] }}\", condition: \"${{ item > 1 }}\" } }\n",
			"/steps/0/with/items", []string{no + "${{ [1, 2] }}"}, 1},
		{"if", "  - { id: g, if: \"{{ 1 > 2 }}\", use: http.get, with: { url: \"https://example.com\" } }\n", "/steps/0/if", []string{no + "${{ 1 > 2 }}"}, 1},
		{"for_each", "  - { id: g, for_each: \"{{ [1] }}\", use: http.get, with: { url: \"https://example.com/${{ item }}\" } }\n", "/steps/0/for_each", []string{no + "${{ [1] }}"}, 1},
		{"in a list", "  - { id: g, for_each: [a, \"{{ today() }}\"], use: http.get, with: { url: \"https://example.com/${{ item }}\" } }\n", "/steps/0/for_each/1", []string{no}, 1},
		// A URL with spaces isn't told to write them as %20.
		{"a URL", "  - { id: g, use: http.get, with: { url: \"https://example.com/{{ today() }}\" } }\n", "/steps/0/with/url", []string{no + "${{ today() }}"}, 1},
		{"a selector", get + "  - { id: s, use: html.extract, with: { html: \"${{ steps.get.body }}\", selector: \"a[title='{{ today() }}']\" } }\n", "/steps/1/with/selector", []string{no}, 1},
		{"two in one text", "  - { id: n, use: app.notify, with: { title: \"{{ today() }} and {{ now() }}\", message: hi } }\n", "/steps/0/with/title",
			[]string{"{{ today() }} " + no + "${{ today() }}", "1 more"}, 1},
		{"a long one", "  - { id: n, use: app.notify, with: { title: hi, message: \"{{ '" + strings.Repeat("x", 200) + "' }}\" } }\n", "/steps/0/with/message", []string{"{{ … }} " + no + "${{ … }}"}, 1},
		// A }} in quotes ends the {{ early, so the piece is not quoted.
		{"a }} in quotes", "  - { id: n, use: app.notify, with: { title: hi, message: \"{{ '}}' }}\" } }\n", "/steps/0/with/message", []string{"{{ … }} " + no + "${{ … }}"}, 1},
		{"in a prompt", "  - { id: s, use: llm.extract, with: { input: \"{{ today() }}\", instruction: get it, output: { t: string } } }\n", "/steps/0/with/input", []string{no}, 1},
		// What the $ would bring is reported in the same try.
		{"not a call", "  - { id: n, use: app.notify, with: { title: \"{{ today }}\", message: hi } }\n", "/steps/0/with/title", []string{no}, 2},
		{"no such step", "  - { id: n, use: app.notify, with: { title: \"{{ steps.gone.x }}\", message: hi } }\n", "/steps/0/with/title", []string{no}, 2},
		{"a type that isn't there", "  - { id: n, use: app.shout, with: { title: \"{{ today() }}\" } }\n", "/steps/0/with/title", []string{no}, 2},
		{"a key", "  - { id: s, use: db.insert, with: { table: btc_prices, on_conflict: skip, row: { \"{{ today() }}\": 1 } } }\n", "/steps/0/with/row/{{ today() }}", []string{"expressions are not allowed in keys"}, 0},
		{"a quote that would not close", "  - { id: n, use: app.notify, with: { title: \"{{ user's name }}\", message: hi } }\n", "/steps/0/with/title", []string{no}, 1},
		// Fields that take no expression.
		{"sql", "  - { id: q, use: db.query, with: { sql: \"SELECT date FROM btc_prices WHERE date = '{{ today() }}'\" } }\n", "/steps/0/with/sql",
			[]string{"sql is written out: an expression can't give it", ":name", "params"}, 1},
		{"a table", "  - { id: s, use: db.insert, with: { table: \"{{ inputs.t }}\", on_conflict: skip, row: { date: x } } }\n", "/steps/0/with/table", []string{"table is written out: an expression can't give it"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := checkPipeline(t, pl("", c.steps))
			wantErr(t, res, c.path, c.parts...)
			if c.n > 0 {
				wantN(t, res, c.n)
			}
		})
	}
	res := checkPipeline(t, pl("", "  - { id: n, use: app.notify, with: { title: \"{{ today }}\", message: hi } }\n"))
	wantErr(t, res, "/steps/0/with/title", "today is a function, call it")
}

// Text with braces that isn't {{ … }}, and the two ways to write a literal
// {{, pass.
func TestNoDollarText(t *testing.T) {
	for _, s := range []string{
		`'${{ "{{" }} name }} is filled in'`,
		`"${{ '{{' }} name }} is filled in"`,
		`"${{ '{{ name }}' }}"`,
		`"$${{ name }} is an expression"`,
		`'{"a":{"b":1}}'`,
		`"a lone {{ is text"`,
		`"${{ {a: {b: 1}} }}"`,
	} {
		wantOK(t, checkPipeline(t, pl("", "  - { id: s, use: llm.extract, with: { input: "+s+", instruction: get it, output: { t: string } } }\n")))
	}
}

// The place is the {{ itself, and an expression's own error after it
// still points at the text as it is written.
func TestNoDollarPlace(t *testing.T) {
	line := `      title: "on {{ today() }} {{ nope }}"`
	res := checkPipeline(t, pl("", "  - id: n\n    use: app.notify\n    with:\n"+line+"\n      message: hi\n"))
	var cols []int
	for _, i := range res.Errors() {
		if i.Line != 8 {
			t.Errorf("line %d: %s", i.Line, i)
		}
		cols = append(cols, i.Col)
	}
	slices.Sort(cols)
	want := []int{strings.Index(line, "{{") + 1, strings.Index(line, "nope") + 1}
	if !slices.Equal(cols, want) {
		t.Errorf("columns %v, want %v\n%s", cols, want, res)
	}
}

// Without quotes too, YAML reads {{ x }} as a mapping: the message says
// how an expression is written, so the next try isn't "{{ x }}".
func TestNoDollarUnquoted(t *testing.T) {
	res := checkPipeline(t, pl("", "  - id: n\n    use: app.notify\n    with:\n      title: {{ today() }}\n      message: hi\n"))
	if res.OK() || !strings.Contains(res.String(), "${{ … }}") {
		t.Errorf("%s", res)
	}
}

const noDollarSaved = `version: 1
id: old_notify
description: Saved before the check
trigger: { manual: true }
inputs:
  topic: { type: string, default: btc }
steps:
  - { id: q, use: db.query, with: { sql: "SELECT date, price FROM btc_prices" } }
  - { id: n, use: app.notify, with: { title: "{{ steps.q.rows }}", message: "${{ inputs.topic }}" } }
`

// A pipeline saved before the check stays as it is: not marked broken, no
// obstacle to a migration or to a form that runs it. A migration that
// rewrites it is a save, and is refused.
func TestNoDollarSaved(t *testing.T) {
	ctx := context.Background()
	p := pipelineProject(t)
	if _, err := p.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: "old_notify", YAML: noDollarSaved, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	_, res, err := ForProject(p).Pipeline(ctx, []byte(noDollarSaved))
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, res, "/steps/1/with/title", "has no $ before it")
	v := ForProject(p)
	v.Saved = true
	if _, res, err = v.Pipeline(ctx, []byte(noDollarSaved)); err != nil {
		t.Fatal(err)
	}
	wantOK(t, res)

	if b, err := BrokenPipelines(ctx, p); err != nil || len(b) != 0 {
		t.Errorf("broken %v %v", b, err)
	}
	card, err := Card(ctx, p, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	if err != nil || !strings.Contains(card, "- old_notify: manual") || strings.Contains(card, "broken") {
		t.Errorf("card %v\n%s", err, card)
	}
	_, res, err = ForProject(p).View(ctx, []byte("version: 1\nid: run_old\ntitle: Run\ntype: form\nfields:\n  - { field: topic, control: text, default: \"https://example.com\" }\nsubmit: { action: run_pipeline, pipeline: old_notify }\n"))
	if err != nil {
		t.Fatal(err)
	}
	wantOK(t, res)

	src := id.SourceOf("message", "m1")
	rep, err := p.Migrate(ctx, src, migration(addVolume), store.MigrateOptions{})
	if err != nil || len(rep.Broken) != 0 {
		t.Fatalf("a migration it only passes: %v %v", rep, err)
	}
	const drop = `{"op": "add_column", "table": "btc_prices", "column": {"name": "volume2", "type": "REAL"}}`
	_, err = p.Migrate(ctx, src, migration(drop, update(DependentPipeline, "old_notify", noDollarSaved)), store.MigrateOptions{})
	if ps := problems(t, err); len(ps) != 1 || !strings.HasPrefix(ps[0], "updates[0].config: ") || !strings.Contains(ps[0], "has no $ before it") {
		t.Errorf("problems %q", ps)
	}
	fixed := strings.Replace(noDollarSaved, "\"{{", "\"${{", 1)
	if _, err = p.Migrate(ctx, src, migration(drop, update(DependentPipeline, "old_notify", fixed)), store.MigrateOptions{}); err != nil {
		t.Errorf("the fixed update: %v", err)
	}
}

// A schema's error at the same field doesn't hide that the $ is missing.
// With text around the expression the $ alone wouldn't do, and that is
// said in the same try.
func TestNoDollarUnderSchema(t *testing.T) {
	const no = " has no $ before it, so it is only text; write $"
	step := func(cond string) string {
		return "  - { id: n, if: \"" + cond + "\", use: app.notify, with: { title: a, message: b } }\n"
	}
	for _, c := range []struct {
		name, steps, path string
		parts             []string
	}{
		{"text after it", step("{{ 2 }} > 1"), "/steps/0/if", []string{"must be a boolean", "{{ 2 }}" + no + "{{ 2 }}", "if takes true, false or one expression ${{ … }} and nothing else"}},
		{"text before it", step("x {{ y }}"), "/steps/0/if", []string{"must be a boolean", "{{ y }}" + no + "{{ y }}", "if takes true, false or one expression"}},
		{"a quote that would not close", step("{{ user's flag }}"), "/steps/0/if", []string{"must be a boolean", "{{ … }}" + no + "{{ … }}"}},
		{"a step's field", "  - { id: f, use: feed.read, with: { urls: [\"https://a.example/x\"], limit: \"top {{ 3 }}\" } }\n", "/steps/0/with/limit",
			[]string{"must be an integer", "{{ 3 }}" + no + "{{ 3 }}", "limit takes a value or one expression"}},
	} {
		res := checkPipeline(t, pl("", c.steps))
		wantN(t, res, len(c.parts))
		for _, p := range c.parts {
			wantErr(t, res, c.path, p)
		}
	}
	// With the $ written, what it says is as before.
	wantN(t, checkPipeline(t, pl("", step("${{ 2 }} > 1"))), 1)
}

// An unquoted {{ x }} with text after it doesn't parse as YAML: the error
// says how an expression is written, not to look at the indentation.
func TestNoDollarParse(t *testing.T) {
	const want = "an expression in a pipeline has a $ before it, and the whole value goes in quotes, as \"${{ … }} text\""
	with := "  - id: n\n    use: app.notify\n    with:\n"
	for _, s := range []string{
		with + "      title: a\n      message: {{ today() }} items\n",
		with + "      message: {{ today() }} items\n      title: a\n",
		with + "      url: {{ inputs.base }}/x\n",
		with + "      message: {{ join([1, 2], ', ') }}\n",
		with + "      message: {{ today() }} at: x\n",
		with + "      message:\n        {{ today() }} items\n",
		with + "      message: \"it's {{ x }}\"\n      title: {{ today() }} items\n",
		"  - id: n\n    for_each:\n      - {{ today() }} x\n      - b\n    use: app.notify\n",
		"  - id: n\n    for_each: [{{ today() }} x]\n",
		"  - { id: n, use: app.notify, with: { title: a, message: {{ today() }}/x } }\n",
	} {
		if res := checkPipeline(t, pl("", s)); res.OK() || !strings.Contains(res.String(), want) || strings.Contains(res.String(), "indentation") {
			t.Errorf("%s=> %s", s, res)
		}
	}
	// YAML finds text on the next line there; that line may also have a
	// mistake of its own, so its hint stays.
	for _, s := range []string{
		with + "      message: {{ today() }}\n        items\n",
		with + "      message: {{ today() }}\n      title b\n",
	} {
		if res := checkPipeline(t, pl("", s)); !strings.Contains(res.String(), "indentation") || !strings.Contains(res.String(), "; on line 8, "+want) {
			t.Errorf("%s=> %s", s, res)
		}
	}
	// Nothing about expressions where none is the mistake.
	for _, s := range []string{
		with + "      message: \"{{ today() }}\" items\n",
		with + "      message: ${{ today() }}\n        title: x\n",
		with + "      message: |\n        {{ today() }}\n     title: x\n",
		with + "      message: 'see: {{ x }}' items\n",
	} {
		if res := checkPipeline(t, pl("", s)); res.OK() || strings.Contains(res.String(), want) {
			t.Errorf("%s=> %s", s, res)
		}
	}
}

// Validating a config with many errors reads its text once, not once for
// each error: near the size limit that took most of a minute.
func TestManyErrorsWork(t *testing.T) {
	work := func(n int) uint64 {
		src := pl("", "  - { id: s, use: db.insert, with: { table: btc_prices, on_conflict: skip, row: { date: x } } }\n"+
			"  - id: m\n    use: transform.map\n    with:\n      items: [1]\n      fields:\n"+manyFields(n))
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		res := checkPipeline(t, src)
		runtime.ReadMemStats(&b)
		if res.OK() || res.MoreErrors < n-MaxIssues {
			t.Fatalf("%d fields: %d more errors", n, res.MoreErrors)
		}
		return b.TotalAlloc - a.TotalAlloc
	}
	work(10) // what is made once
	small, large := work(500), work(4000)
	t.Logf("%d KB, %d KB", small>>10, large>>10)
	if large > 16*small {
		t.Errorf("8 times the errors allocate %d times the memory", large/small)
	}
}

func manyFields(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "        f%d: \"{{ nope }} ${{ nope }}\"\n", i)
	}
	return b.String()
}

// A saved pipeline's {{ … }} gives a URL no host at run time, as it is
// only text: neither a form that runs it nor a migration that adds the $
// may read it as if the $ were there.
func TestNoDollarSavedHosts(t *testing.T) {
	ctx := context.Background()
	p := pipelineProject(t)
	saved := func(id, url string) string {
		return "version: 1\nid: " + id + "\ntrigger: { manual: true }\ninputs:\n  h: { type: string }\nsteps:\n" +
			"  - { id: g, use: http.get, with: { url: \"" + url + "\" } }\n" +
			"  - { id: m, use: transform.map, with: { items: [1], fields: { u: \"https://b.example/x\" } } }\n"
	}
	open, whole := saved("open_host", "https://{{ inputs.h }}/x"), saved("open_url", "{{ inputs.h }}")
	for cid, y := range map[string]string{"open_host": open, "open_url": whole} {
		if _, err := p.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: cid, YAML: y, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
	}
	// With the $ this form is refused: a file can't give a host.
	_, res, err := ForProject(p).View(ctx, []byte("version: 1\nid: run_old\ntitle: Run\ntype: form\nfields:\n  - { field: h, control: file, prefix: a.example/ }\nsubmit: { action: run_pipeline, pipeline: open_host }\n"))
	if err != nil {
		t.Fatal(err)
	}
	wantOK(t, res)

	// With the $ the URL can be the one in the other step, which it couldn't
	// before, so b.example is a new host and a migration can't bring it in.
	fixed := strings.Replace(whole, "\"{{", "\"${{", 1)
	_, err = p.Migrate(ctx, id.SourceOf("message", "m1"), migration(addVolume, update(DependentPipeline, "open_url", fixed)), store.MigrateOptions{})
	if ps := problems(t, err); len(ps) != 1 || !strings.Contains(ps[0], "would call b.example, not approved") {
		t.Errorf("problems %q", ps)
	}
}
