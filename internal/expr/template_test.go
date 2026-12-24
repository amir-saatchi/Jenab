package expr

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// A value that is only an expression keeps its type; an expression inside
// a string becomes text (6.4).
func TestTemplate(t *testing.T) {
	env := mustEnv(t, Vars{
		Steps: map[string]any{"price": map[string]any{
			"json": map[string]any{"close": 101.5, "list": []any{int64(1), int64(2)}, "name": "بیت‌کوین"},
		}},
		Inputs: map[string]any{"coin": "BTC", "days": int64(7)},
	})
	in := map[string]any{
		"url":    "https://api.example.com/${{ lower(inputs.coin) }}/days/${{ inputs.days }}",
		"close":  "${{ steps.price.json.close }}",
		"list":   "  ${{ steps.price.json.list }}\n",
		"obj":    "${{ {a: inputs.days, b: [1, {c: 2}]} }}",
		"null":   "${{ steps.price.json.open ?? nil }}",
		"in":     "list=${{ steps.price.json.list }} none=${{ nil }} ok=${{ true }} f=${{ 0.5 }}",
		"rtl":    "نام: ${{ steps.price.json.name }}",
		"plain":  "no expressions",
		"dollar": "$ {{ x }} and ${ x }",
		"num":    int64(3),
		"nested": []any{"${{ inputs.days * 2 }}", map[string]any{"k": "${{ upper(inputs.coin) }}"}, true, nil},
	}
	tpl, err := CompileTemplate(in, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.Eval(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"url":    "https://api.example.com/btc/days/7",
		"close":  101.5,
		"list":   []any{int64(1), int64(2)},
		"obj":    map[string]any{"a": int64(7), "b": []any{int64(1), map[string]any{"c": int64(2)}}},
		"null":   nil,
		"in":     "list=[1,2] none= ok=true f=0.5",
		"rtl":    "نام: بیت‌کوین",
		"plain":  "no expressions",
		"dollar": "$ {{ x }} and ${ x }",
		"num":    int64(3),
		"nested": []any{int64(14), map[string]any{"k": "BTC"}, true, nil},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("(-want +got)\n%s", d)
	}
	refs := map[string]bool{}
	for _, r := range tpl.Refs() {
		refs[r.Kind+"."+r.Name+"."+r.Output] = true
	}
	for _, r := range []string{"inputs.coin.", "inputs.days.", "steps.price.json"} {
		if !refs[r] {
			t.Errorf("refs %v lack %s", refs, r)
		}
	}
}

// All compile errors of a value come back together, with the path of
// their string and the offset of their expression in it.
func TestTemplateErrors(t *testing.T) {
	in := map[string]any{
		"a":        "ok ${{ 1 }} then ${{ $env }}",
		"b":        []any{"x", "${{ keys({a: 1}) }}"},
		"c/d":      "${{ item.id }}",
		"e":        "${{ 1 + ",
		"f":        "${{ 'open }}",
		"${{ 1 }}": "key",
	}
	_, err := CompileTemplate(in, Config{Scope: &Scope{}})
	errs := List(err)
	type place struct {
		Path              string
		Offset, Line, Col int
		Msg               string
	}
	var got []place
	for _, e := range errs {
		got = append(got, place{e.Path, e.Offset, e.Line, e.Column, e.Msg})
	}
	want := []place{
		{"/${{ 1 }}", 0, 0, 0, "expressions are not allowed in keys"},
		{"/a", 20, 1, 2, `name "$env" is not allowed`},
		{"/b/1", 3, 1, 2, "function keys is not allowed"},
		{"/c~1d", 3, 1, 2, "item is not available here"},
		// Scan errors point into the whole string: Offset 0.
		{"/e", 0, 1, 1, "${{ is not closed with }}"},
		{"/f", 0, 1, 5, "a quoted string in the expression is not closed"},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("(-want +got)\n%s", d)
	}
}

// A map literal with nested braces and a string with }} in it fit inside
// one ${{ }}; $${{ is a literal ${{.
func TestScan(t *testing.T) {
	cases := []struct {
		s      string
		exprs  []string
		pieces []string
	}{
		{"${{ {a: {b: 1}} }}", []string{" {a: {b: 1}} "}, []string{"", ""}},
		{`${{ "}}" + '}}' }}x${{1}}`, []string{` "}}" + '}}' `, "1"}, []string{"", "x", ""}},
		{`${{ "a\"}}" }}`, []string{` "a\"}}" `}, []string{"", ""}},
		{"${{x}}${{y}}", []string{"x", "y"}, []string{"", "", ""}},
		{"a ${ {b}} ${{ c }}", []string{" c "}, []string{"a ${ {b}} ", ""}},
		{"cost: $${{ x }}", nil, []string{"cost: ${{ x }}"}},
		{"$${{ a }} ${{ b }}", []string{" b "}, []string{"${{ a }} ", ""}},
		{"$$${{ a }}", nil, []string{"$${{ a }}"}},
	}
	for _, c := range cases {
		pieces, spans, err := scan(c.s)
		if err != nil {
			t.Errorf("%s: %v", c.s, err)
			continue
		}
		var exprs []string
		for _, sp := range spans {
			exprs = append(exprs, c.s[sp.from:sp.to])
		}
		if d := cmp.Diff(c.exprs, exprs); d != "" {
			t.Errorf("%s: exprs (-want +got)\n%s", c.s, d)
		}
		if d := cmp.Diff(c.pieces, pieces); d != "" {
			t.Errorf("%s: pieces (-want +got)\n%s", c.s, d)
		}
	}
}

// An escaped ${{ stays text in a template, also next to an expression.
func TestTemplateEscape(t *testing.T) {
	tpl, err := CompileTemplate([]any{"$${{ x }}", "$${{ x }} = ${{ 1 + 1 }}"}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.Eval(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff([]any{"${{ x }}", "${{ x }} = 2"}, got); d != "" {
		t.Errorf("(-want +got)\n%s", d)
	}
}

// Runtime errors carry the path, and the text budget covers the whole
// value: text written into a string counts too.
func TestTemplateEvalErrors(t *testing.T) {
	env := mustEnv(t, spikeVars())
	tpl, err := CompileTemplate(map[string]any{"x": []any{"a", "v=${{ steps.price.json.close }}"}}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tpl.Eval(context.Background(), env)
	var e *Error
	if !errors.As(err, &e) || e.Path != "/x/1" || e.Offset != 5 || !strings.Contains(e.Msg, `missing field "close"`) {
		t.Errorf("got %#v", err)
	}

	// One string of 3 × 512 KiB is longer than 1 MB.
	tpl, err = CompileTemplate("${{ steps.huge.body }}${{ steps.huge.body }}${{ steps.huge.body }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.Eval(context.Background(), env); err == nil || !strings.Contains(err.Error(), "longer than 1048576 bytes") {
		t.Errorf("3 × 512 KiB of text in one string: %v", err)
	}
	// Nine strings of 1 MiB each are more than 8 MB in all, in one value.
	var nine []any
	for range 9 {
		nine = append(nine, "${{ steps.huge.body }}${{ steps.huge.body }}")
	}
	tpl, err = CompileTemplate(nine, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.Eval(context.Background(), env); err == nil || !strings.Contains(err.Error(), "8388608 bytes of text in all") {
		t.Errorf("9 MiB of text in one value: %v", err)
	}
	// A large value passed through whole isn't text built.
	tpl, err = CompileTemplate("${{ steps.huge.body }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := tpl.Eval(context.Background(), env); err != nil || len(v.(string)) != 512<<10 {
		t.Errorf("pass-through: %v", err)
	}
}

// Per-item templates evaluate once per item against one compile.
func TestTemplatePerItem(t *testing.T) {
	env := mustEnv(t, spikeVars())
	tpl, err := CompileTemplate(map[string]any{"symbol": "${{ upper(item.id) }}", "label": "${{ item.id }}: ${{ item.price }}"},
		Config{Scope: &Scope{Item: true, Steps: map[string][]string{}}})
	if err != nil {
		t.Fatal(err)
	}
	var got []any
	for _, coin := range spikeVars().Steps["coins"].(map[string]any)["json"].([]any) {
		e, err := env.WithItem(coin)
		if err != nil {
			t.Fatal(err)
		}
		v, err := tpl.Eval(context.Background(), e)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	want := []any{
		map[string]any{"symbol": "BTC", "label": "btc: 100.5"},
		map[string]any{"symbol": "ETH", "label": "eth: 50.25"},
		map[string]any{"symbol": "DOGE", "label": "doge: 0.1"},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("(-want +got)\n%s", d)
	}
}

// EvalEach runs a per-item template over a list under one watchdog; an
// error names its item.
func TestEvalEach(t *testing.T) {
	env := mustEnv(t, spikeVars())
	coins := spikeVars().Steps["coins"].(map[string]any)["json"].([]any)
	tpl, err := CompileTemplate("${{ item.price > 1 }}", Config{Scope: &Scope{Item: true}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.EvalEach(context.Background(), env, coins)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff([]any{true, true, false}, got); d != "" {
		t.Errorf("(-want +got)\n%s", d)
	}

	tpl, err = CompileTemplate(map[string]any{"rank": "${{ item.rank }}"}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	items := []any{map[string]any{"rank": int64(1)}, map[string]any{}}
	_, err = tpl.EvalEach(context.Background(), env, items)
	var e *Error
	if !errors.As(err, &e) || e.Item != 2 || e.Path != "/rank" || !strings.HasPrefix(err.Error(), "item 2: /rank: col 7: missing field") {
		t.Errorf("got %v", err)
	}
	// A Go value as an item is refused like one in the environment.
	if _, err := tpl.EvalEach(context.Background(), env, []any{struct{}{}}); err == nil {
		t.Error("a Go struct as an item was accepted")
	}
	// The text budget is per item: 3 items of 512 KiB each are fine.
	big := strings.Repeat("x", 512<<10)
	tpl, err = CompileTemplate("${{ item + '!' }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.EvalEach(context.Background(), env, []any{big, big, big}); err != nil {
		t.Errorf("per-item budget: %v", err)
	}
}

// The watchdog covers the whole list, and a slow list stops at once.
func TestEvalEachWatchdog(t *testing.T) {
	env := mustEnv(t, slowVars(300_000))
	tpl, err := CompileTemplate("${{ "+slowExpr+" }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = tpl.EvalEach(ctx, env, []any{1, 2, 3})
	if err == nil || !strings.Contains(err.Error(), "took too long") || time.Since(start) > 500*time.Millisecond {
		t.Errorf("got %v after %v", err, time.Since(start))
	}
}

// Whole is a string a Template turns into the expression's result.
func TestWhole(t *testing.T) {
	for s, want := range map[string]bool{
		"${{ x }}":                     true,
		" ${{ {a: {b: 1}} }}\n":        true,
		"${{ true }} and ${{ false }}": false,
		"${{ 2 }}${{ 3 }}":             false,
		"a ${{ x }}":                   false,
		"$${{ x }}":                    false,
		"${{ x":                        false,
		"plain":                        false,
	} {
		if got := Whole(s); got != want {
			t.Errorf("Whole(%q) = %v", s, got)
		}
	}
}

// Literals is the text around the expressions, found as a Template finds
// them: a }} in a quoted string doesn't end one.
func TestLiterals(t *testing.T) {
	for s, want := range map[string][]string{
		"a${{ x }}b":               {"a", "b"},
		`/${{ "}} " }}/x`:          {"/", "/x"},
		"$${{ x }}":                {"${{ x }}"},
		"${{ {a: {b: 1}} }}${{y}}": {"", "", ""},
		"plain":                    {"plain"},
	} {
		got, ok := Literals(s)
		if !ok || !slices.Equal(got, want) {
			t.Errorf("Literals(%q) = %q, %v; want %q", s, got, ok, want)
		}
	}
	if _, ok := Literals("a ${{ x"); ok {
		t.Error("an unclosed expression is ok")
	}
}

// NoDollar finds the {{ … }} written without the $: outside expressions,
// and closed. The escape $${{, a {{ in an expression's quoted string, JSON
// and a lone {{ are not.
func TestNoDollar(t *testing.T) {
	for s, want := range map[string][]string{
		"{{ steps.a.x }}":                      {"{{ steps.a.x }}"},
		"{{x}} and {{ y }}":                    {"{{x}}", "{{ y }}"},
		"${{ x }} {{ y }} ${{ z }}":            {"{{ y }}"},
		"é {{ y }}":                            {"{{ y }}"},
		"$ {{ y }}":                            {"{{ y }}"},
		"{{\n  y\n}}":                          {"{{\n  y\n}}"},
		"${{ x }}":                             nil,
		"$${{ x }}":                            nil,
		"$${{ x }} {{ y }}":                    {"{{ y }}"},
		"${{ '{{' }} x }}":                     nil,
		"${{ '{{ x }}' }}":                     nil,
		`${{ {a: {b: 1}} }}`:                   nil,
		`{"a":{"b":1}}`:                        nil,
		"a {{ b":                               nil,
		"}} {{":                                nil,
		"{{ a ${{ b }} }}":                     nil,
		"{{ a }} ${{ b":                        {"{{ a }}"},
		"${{ b {{ a }}":                        nil, // the open expression is its own error
		"plain":                                nil,
		"":                                     nil,
		strings.Repeat("{{", 100_000) + "${{x": nil,
	} {
		var got []string
		for _, p := range NoDollar(s) {
			got = append(got, s[p[0]:p[1]])
		}
		if !slices.Equal(got, want) {
			t.Errorf("NoDollar(%.60q) = %q, want %q", s, got, want)
		}
	}
}
