package expr

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"math"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func mustEnv(t testing.TB, v Vars) *Env {
	t.Helper()
	env, err := NewEnv(v)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func eval(t testing.TB, src string, env *Env) (any, error) {
	t.Helper()
	return run(t, Config{}, src, env)
}

// Refused syntax fails when compiled, with the place of the problem.
func TestRefusedSyntaxHasPosition(t *testing.T) {
	cases := []struct {
		src, msg  string
		line, col int
	}{
		{`1 + $env`, `name "$env" is not allowed`, 1, 5},
		{`inputs.coin.Year()`, "method calls are not allowed", 1, 13},
		{`1 + (let x = 2; x)`, `"let" is not allowed`, 1, 6},
		{`"a" matches "b"`, `"matches" is not allowed`, 1, 5},
		{`1..3`, `".." is not allowed`, 1, 2},
		{`__try(1, "x")`, `function __try is not allowed`, 1, 1},
		{`len(__budget)`, `name "__budget" is not allowed`, 1, 5},
		{"1 +\n  keys({a: 1})", "function keys is not allowed", 2, 3},
		// Positions count characters, so Persian text before the error
		// doesn't move it.
		{`"سلام" + $env`, `name "$env" is not allowed`, 1, 10},
		{`inputs?.coin`, "?. is not allowed", 1, 9},
		{`2 ** 3`, `operator "**" is not allowed`, 1, 3},
	}
	for _, c := range cases {
		_, err := Compile(c.src, Config{})
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s: got %v, want an *Error", c.src, err)
			continue
		}
		if !strings.Contains(e.Msg, c.msg) || e.Line != c.line || e.Column != c.col {
			t.Errorf("%s: got line %d col %d %q, want line %d col %d %q", c.src, e.Line, e.Column, e.Msg, c.line, c.col, c.msg)
		}
	}
}

// Every refused piece is reported, not just the first.
func TestAllProblemsTogether(t *testing.T) {
	_, err := Compile(`keys($env) + repeat("x", 2)`, Config{})
	if n := len(List(err)); n != 3 {
		t.Fatalf("got %d errors (%v), want 3", n, err)
	}
}

func TestHints(t *testing.T) {
	env := mustEnv(t, spikeVars())
	cases := []struct{ src, hint string }{
		{`map(steps.coins.json, {a: .id})`, "map(list, ({k: v}))"},
		{`steps.price.json.close`, "?? for a default"},
		{`steps.coins.json.id`, "map(list, .id)"},
		{`null`, "write nil for null"},
		{`filter(steps.big.items, any(steps.big.items, true))`, "earlier step"},
		{`"n=" + 3`, "string(x)"},
		{`format_date(today(), "%d.%m.%Y")`, "YYYY"},
		{`date("27.09.2026")`, "2026-09-27"},
		{`9223372036854775807 + 1`, "float(x)"},
	}
	for _, c := range cases {
		_, err := eval(t, c.src, env)
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s: got %v, want an *Error", c.src, err)
			continue
		}
		if !strings.Contains(e.Hint, c.hint) {
			t.Errorf("%s: hint %q, want %q in it (error %q)", c.src, e.Hint, c.hint, e.Msg)
		}
	}
}

// A runtime error points at the access that failed.
func TestRuntimeErrorPosition(t *testing.T) {
	env := mustEnv(t, spikeVars())
	_, err := eval(t, `1 + steps.price.json.close`, env)
	var e *Error
	if !errors.As(err, &e) || e.Column == 0 {
		t.Fatalf("got %#v, want an *Error with a column", err)
	}
	if e.Column != 22 {
		t.Errorf("column %d, want 22, the field that is missing", e.Column)
	}
}

func TestStrictFields(t *testing.T) {
	env := mustEnv(t, Vars{
		Steps: map[string]any{"a": map[string]any{
			"list": []any{int64(1), int64(2)},
			"obj":  map[string]any{"x": nil},
			"n":    int64(4),
		}},
		Inputs: map[string]any{"coin": "BTC"},
	})
	cases := []tcase{
		{expr: `steps.a.obj.x`, want: nil},
		{expr: `steps.a.obj.x.y`, errHas: `cannot read "y" of null`},
		{expr: `steps.a.obj.x.y ?? "d"`, want: "d"},
		{expr: `steps.a.obj.y`, errHas: `missing field "y"`},
		{expr: `steps.a.obj["y"]`, errHas: `missing field "y"`},
		{expr: `steps.a.list[2]`, errHas: "missing index 2 (the list has 2 items)"},
		{expr: `steps.a.list[-1]`, want: int64(2)},
		{expr: `steps.a.list[-3]`, errHas: "missing index -3"},
		{expr: `steps.a.list[2] ?? 0`, want: int64(0)},
		{expr: `steps.a.list[0] ?? 9`, want: int64(1)},
		{expr: `steps.a.list["x"]`, errHas: `cannot read field "x" of a list`},
		{expr: `steps.a.n.x`, errHas: `cannot read "x" of number`},
		// ?? forgives a missing field, not reading a field of a number.
		{expr: `steps.a.n.x ?? 0`, errHas: `cannot read "x" of number`},
		// Only the chain on the left of ?? is lenient.
		{expr: `upper(steps.a.obj.y) ?? "d"`, errHas: `missing field "y"`},
		{expr: `steps.b.x ?? steps.a.obj.y`, errHas: `missing field "y"`},
		{expr: `inputs.days`, errHas: `missing field "days"`},
		{expr: `inputs.days ?? 7`, want: int64(7)},
		{expr: `map(steps.a.list, # * 2)`, want: []any{int64(2), int64(4)}},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

func TestFunctions(t *testing.T) {
	env := mustEnv(t, Vars{Steps: map[string]any{"s": map[string]any{
		"each": []any{
			map[string]any{"item": "a", "rows": []any{int64(1), int64(2)}},
			map[string]any{"item": "b", "rows": []any{}},
			map[string]any{"item": "c", "rows": []any{int64(3)}},
		},
	}}})
	cases := []tcase{
		{expr: `flatten(map(steps.s.each, .rows))`, want: []any{int64(1), int64(2), int64(3)}},
		{expr: `flatten([[1, [2]], [3]])`, want: []any{int64(1), []any{int64(2)}, int64(3)}},
		{expr: `flatten([[1], 2])`, errHas: "flatten: item 1 is number, not a list"},
		{expr: `string({b: 1, a: [true, nil, "x"]})`, want: `{"a":[true,null,"x"],"b":1}`},
		{expr: `string(1.5) + string(2) + string(nil)`, want: "1.52"},
		{expr: `int("42")`, want: int64(42)},
		{expr: `int(" 7.9 ")`, want: int64(7)},
		{expr: `int(-7.9)`, want: int64(-7)},
		{expr: `int(1e30)`, errHas: "integer overflow"},
		{expr: `int("x")`, errHas: `int: "x" is not a number`},
		{expr: `float("2.5") * 3`, want: 7.5},
		// A whole result is an integer, however it was made.
		{expr: `float("2.5") * 2`, want: int64(5)},
		{expr: `float(3) + 0.5`, want: 3.5},
		{expr: `round(2.5)`, want: int64(3)},
		{expr: `len("سلام")`, want: int64(4)},
		{expr: `join([1, "a", true], "/")`, want: "1/a/true"},
		{expr: `join(["a", "b"])`, want: "ab"},
		{expr: `split("a", "")`, want: []any{"a"}},
		{expr: `upper(3)`, errHas: "upper needs text, not a number"},
		{expr: `join(1)`, errHas: "join needs a list, not a number"},
		{expr: `join(["a"], ",", "x")`, errHas: "join takes a list and a separator"},
		{expr: `lower()`, errHas: "lower"},
		{expr: `"btc" contains "t" and "btc" startsWith "b" and not ("btc" endsWith "x")`, want: true},
		{expr: `"b" in ["a", "b"]`, want: true},
		{expr: `true ? 1 : 2`, want: int64(1)},
		{expr: `7 / 2`, want: 3.5},
		{expr: `-(3)`, want: int64(-3)},
		{expr: `[1, 2, 3][0:2]`, errHas: "slicing is not allowed"},
		{expr: `{a: 1}.a`, want: int64(1)},
		// Keys named like the variables stay keys.
		{expr: `{steps: 1, item: 2, inputs: 3}.item`, want: int64(2)},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

// Integer +, - and * report overflow; floats don't overflow into wrong
// numbers either.
func TestIntegerOverflow(t *testing.T) {
	env := mustEnv(t, Vars{Inputs: map[string]any{"max": int64(1<<63 - 1), "min": int64(-1 << 63)}})
	cases := []tcase{
		{expr: `inputs.max + 1`, errHas: "integer overflow"},
		{expr: `inputs.min - 1`, errHas: "integer overflow"},
		{expr: `inputs.max * 2`, errHas: "integer overflow"},
		{expr: `inputs.min * -1`, errHas: "integer overflow"},
		{expr: `-1 * inputs.min`, errHas: "integer overflow"},
		{expr: `-inputs.min`, errHas: "integer overflow"},
		{expr: `inputs.max - 1 + 1`, want: int64(1<<63 - 1)},
		{expr: `inputs.min + 0`, want: int64(-1 << 63)},
		{expr: `inputs.max * 1`, want: int64(1<<63 - 1)},
		{expr: `inputs.max + 1.0`, want: 9.223372036854775807e18},
		{expr: `3037000500 * 3037000500`, errHas: "integer overflow"},
		{expr: `3037000499 * 3037000499`, want: int64(9223372030926249001)},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

// The result must be a finite number, also inside a list or object.
func TestNonFiniteResult(t *testing.T) {
	// Arithmetic can't make a number that isn't finite: / refuses zero,
	// and a float that overflows is an error.
	for src, msg := range map[string]string{
		`1 / 0`: "division by zero", `-1 / 0.0`: "division by zero", `[1, 1 / 0]`: "division by zero",
		`{a: {b: 0 / 0}}`: "division by zero", `1 / 0 > 5`: "division by zero", `string(1 / 0)`: "division by zero",
		`1e308 * 10`: "too large", `1e308 + 1e308`: "too large", `-1e308 - 1e308`: "too large",
		`1 % 0`: "divide by zero",
	} {
		_, err := eval(t, src, nil)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: got %v, want %q", src, err, msg)
		}
	}
	// The result check and text still refuse one, wherever it came from.
	if _, err := result([]any{map[string]any{"a": math.Inf(1)}}); err == nil || !strings.Contains(err.Error(), "not a finite number") {
		t.Errorf("result: %v", err)
	}
	if _, err := textOf(newBudget(nil, new(atomic.Bool)), math.NaN()); err == nil {
		t.Error("textOf wrote NaN")
	}
	if _, err := textOf(newBudget(nil, new(atomic.Bool)), []any{math.Inf(-1)}); err == nil {
		t.Error("textOf wrote -Inf in a list")
	}
}

func TestLimits(t *testing.T) {
	env := mustEnv(t, spikeVars())
	list := func(n int) string { return "len([" + strings.Repeat("1,", n-1) + "1])" }
	// len([…]) is the builtin, the list, and n items: n+2 nodes.
	if _, err := Compile(list(498), Config{}); err != nil {
		t.Errorf("500 nodes: %v", err)
	}
	if _, err := Compile(list(499), Config{}); err == nil || !strings.Contains(err.Error(), "more than 500 parts") {
		t.Errorf("501 nodes: got %v", err)
	}
	src := strings.Repeat(" ", MaxSource-1) + "1"
	if _, err := Compile(src, Config{}); err != nil {
		t.Errorf("4096 bytes: %v", err)
	}
	if _, err := Compile(src+" ", Config{}); err == nil {
		t.Error("4097 bytes compiled")
	}

	cases := []tcase{
		// A text bomb: each + doubles the text.
		{expr: `steps.huge.body + steps.huge.body + "x"`, errHas: "longer than 1048576 bytes"},
		{expr: `len(steps.huge.body + steps.huge.body)`, want: int64(1 << 20)},
		{expr: `len(map(steps.mid.items, string(steps.big.items)))`, errHas: "more than 8388608 bytes of text in all"},
		{expr: `len(map(steps.mid.items, upper(steps.huge.body)))`, errHas: "more than 8388608 bytes of text in all"},
		// format_date checks room for 3 × its layout before it builds.
		{expr: `format_date("2026-01-01", steps.huge.body + "YYYY")`, errHas: "longer than 1048576 bytes"},
		{expr: `len(map(steps.big.items, format_date("2026-01-01", steps.page.body + "YYYY")))`, errHas: "more than 8388608 bytes of text in all"},
		{expr: `len(map(steps.big.items, split(steps.page.body, "")))`, errHas: "more than"},
		{expr: `len(flatten(map(steps.big.items, steps.mid.items)))`, want: int64(1_000_000)},
		{expr: `len(flatten(map(steps.big.items, steps.big.items)))`, errHas: "more than 1000000 list elements"},
		// List functions nest only outside predicates.
		{expr: `map(filter(steps.big.items, .id < 3), .id)`, want: []any{int64(0), int64(1), int64(2)}},
		{expr: `map(steps.coins.json, len(filter(steps.coins.json, true)))`, errHas: "inside the predicate"},
		{expr: `all(steps.coins.json, all(.tags, # != ""))`, errHas: "inside the predicate"},
		{expr: `map(steps.coins.json, ({a: map(.tags, #)}))`, errHas: "inside the predicate"},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

// A Go value, with methods or not, never reaches the engine.
func TestNoGoValues(t *testing.T) {
	type coin struct{ ID string }
	bad := []Vars{
		{Steps: map[string]any{"a": map[string]any{"when": time.Now()}}},
		{Steps: map[string]any{"a": []any{coin{"btc"}}}},
		{Steps: map[string]any{"a": &coin{"btc"}}},
		{Inputs: map[string]any{"d": time.Second}},
		{Inputs: map[string]any{"m": map[string]string{"a": "b"}}},
		{Inputs: map[string]any{"l": []string{"a"}}},
		{Inputs: map[string]any{"f": func() {}}},
		{Inputs: map[string]any{"e": errors.New("x")}},
		{Inputs: map[string]any{"n": float32(1)}},
	}
	for _, v := range bad {
		if _, err := NewEnv(v); err == nil {
			t.Errorf("NewEnv(%v) accepted a Go value", v)
		}
	}
	env := mustEnv(t, Vars{})
	if _, err := env.WithItem(map[string]any{"when": time.Now()}); err == nil {
		t.Error("WithItem accepted a Go value")
	}
	if _, err := NewEnv(Vars{Inputs: map[string]any{"x": map[string]any{"y": []any{int64(1), 2.5, "a", nil, true, 3}}}}); err != nil {
		t.Errorf("JSON-like values refused: %v", err)
	}
}

func TestNumbers(t *testing.T) {
	env := mustEnv(t, Vars{Inputs: map[string]any{"days": int64(7), "rate": 1.5}})
	cases := []tcase{
		{expr: `inputs.days % 2`, want: int64(1)},
		{expr: `inputs.days == 7`, want: true},
		{expr: `inputs.days > 6.5`, want: true},
		{expr: `inputs.days * inputs.rate`, want: 10.5},
		{expr: `inputs.days - 10`, want: int64(-3)},
		{expr: `inputs.rate % 2`, errHas: "%"},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

// today() and the date helpers use the pipeline's time zone, now() is
// UTC, also across the DST changes of 2026 in Berlin (29 March, 25
// October).
func TestDatesAcrossDST(t *testing.T) {
	loc := berlin(t)
	at := func(s string) func() time.Time {
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return func() time.Time { return tm }
	}
	cases := []struct {
		now       string
		src, want string
	}{
		// 23:30 UTC on 28 March is 00:30 on the 29th in Berlin (CET).
		{"2026-03-28T23:30:00Z", `today()`, "2026-03-29"},
		{"2026-03-28T23:30:00Z", `now()`, "2026-03-28T23:30:00Z"},
		// 22:30 UTC on 29 March is 00:30 on the 30th (CEST, +2).
		{"2026-03-29T22:30:00Z", `today()`, "2026-03-30"},
		{"2026-03-29T21:59:59Z", `today()`, "2026-03-29"},
		// 22:30 UTC on 25 October is 23:30 CET, still the 25th.
		{"2026-10-25T22:30:00Z", `today()`, "2026-10-25"},
		{"2026-10-25T23:00:00Z", `today()`, "2026-10-26"},
		{"2026-03-28T12:00:00Z", `add_days(today(), 1)`, "2026-03-29"},
		{"2026-03-28T12:00:00Z", `add_days(today(), 2)`, "2026-03-30"},
		{"2026-10-24T12:00:00Z", `add_days(today(), 1)`, "2026-10-25"},
		{"2026-10-24T12:00:00Z", `add_days(today(), 2)`, "2026-10-26"},
		{"2026-03-30T12:00:00Z", `add_days(today(), -1)`, "2026-03-29"},
		{"2026-01-01T00:00:00Z", `add_days("2026-03-29", 1.0)`, "2026-03-30"},
		// A time is read in the pipeline's zone: 01:30 UTC on 29 March is
		// 03:30 CEST, just after the gap.
		{"2026-01-01T00:00:00Z", `format_date("2026-03-29T01:30:00Z", "YYYY-MM-DD HH:mm")`, "2026-03-29 03:30"},
		{"2026-01-01T00:00:00Z", `format_date("2026-03-29T00:30:00Z", "YYYY-MM-DD HH:mm")`, "2026-03-29 01:30"},
		// 00:30 and 01:30 UTC on 25 October are both 02:30 in Berlin.
		{"2026-01-01T00:00:00Z", `format_date("2026-10-25T00:30:00Z", "HH:mm")`, "02:30"},
		{"2026-01-01T00:00:00Z", `format_date("2026-10-25T01:30:00Z", "HH:mm")`, "02:30"},
		{"2026-01-01T00:00:00Z", `date("2026-10-24T22:30:00Z")`, "2026-10-25"},
		{"2026-01-01T00:00:00Z", `date("2026-10-25T23:30:00+00:00")`, "2026-10-26"},
		{"2026-01-01T00:00:00Z", `date("2026-03-29 02:30")`, "2026-03-29"},
		{"2026-01-01T00:00:00Z", `format_date("2026-03-29", "dddd, D MMMM YYYY")`, "Sunday, D March 2026"},
		{"2026-01-01T00:00:00Z", `format_date("2026-03-29", "ddd DD MMM YY")`, "Sun 29 Mar 26"},
	}
	for _, c := range cases {
		got, err := run(t, Config{Location: loc, Now: at(c.now)}, c.src, nil)
		if err != nil || got != c.want {
			t.Errorf("at %s, %s = %v, %v; want %s", c.now, c.src, got, err, c.want)
		}
	}
	for _, src := range []string{`add_days(today(), 1.5)`, `add_days(today(), 99999999)`, `date(5)`, `format_date(today(), "")`} {
		if v, err := run(t, Config{Location: loc}, src, nil); err == nil {
			t.Errorf("%s = %v, want an error", src, v)
		}
	}
}

// slowVars has n items and n ids: slowExpr reads every item a few times,
// a slow expression that the limits allow; quadExpr looks each item up
// in the ids, which costs the square of n.
func slowVars(n int) Vars {
	ids := make([]any, n)
	items := make([]any, n)
	for i := range ids {
		ids[i] = int64(-i - 1)
		items[i] = map[string]any{"id": int64(i)}
	}
	return Vars{Steps: map[string]any{"s": map[string]any{"ids": ids, "items": items}}}
}

const (
	slowExpr = `len(filter(steps.s.items, .id % 7 == 0 and string(.id) != "x" and .id > -1 and upper("a") == "A"))`
	quadExpr = `len(filter(steps.s.items, .id in steps.s.ids))`
)

// The watchdog stops waiting at the deadline, and the abandoned
// evaluation ends at its next field access instead of running on.
func TestWatchdog(t *testing.T) {
	env := mustEnv(t, slowVars(300_000))
	p, err := Compile(slowExpr, Config{})
	if err != nil {
		t.Fatal(err)
	}
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = p.Eval(ctx, env)
	waited := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "took too long") {
		t.Fatalf("got %v, want a timeout", err)
	}
	if waited > 500*time.Millisecond {
		t.Errorf("waited %v after a 50ms deadline", waited)
	}
	// The abandoned goroutine notices the stop at its next item.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines after the timeout, %d before: the evaluation runs on", n, before)
	}

	// A context that is already done doesn't start an evaluation.
	if _, err := p.Eval(ctx, env); err == nil {
		t.Error("evaluated with a done context")
	}
}

// EvalStart has its own watchdog: 1 s, shortened here.
func TestStartWatchdog(t *testing.T) {
	defer func(d time.Duration) { startTimeout = d }(startTimeout)
	startTimeout = 30 * time.Millisecond
	env := mustEnv(t, slowVars(300_000))
	p, err := Compile(slowExpr, Config{})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := CompileTemplate("${{ "+slowExpr+" }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	for name, eval := range map[string]func() (any, error){
		"Program":  func() (any, error) { return p.EvalStart(context.Background(), env) },
		"Template": func() (any, error) { return tpl.EvalStart(context.Background(), env) },
	} {
		start := time.Now()
		_, err = eval()
		if err == nil || !strings.Contains(err.Error(), "took too long") {
			t.Fatalf("%s: got %v, want a timeout", name, err)
		}
		if d := time.Since(start); d < startTimeout || d > startTimeout+400*time.Millisecond {
			t.Errorf("%s: stopped after %v, want about %v", name, d, startTimeout)
		}
	}
	if StartTimeout != time.Second {
		t.Errorf("StartTimeout is %v; SPEC 6.4 says 1 s", StartTimeout)
	}
}

func TestItem(t *testing.T) {
	_, err := Compile(`item.id`, Config{Scope: &Scope{}})
	if err == nil || !strings.Contains(err.Error(), "item is not available here") {
		t.Errorf("item outside for_each: %v", err)
	}
	if _, err := Compile(`item.id`, Config{Scope: &Scope{Item: true}}); err != nil {
		t.Errorf("item in for_each: %v", err)
	}
	p, err := Compile(`item.id`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Eval(context.Background(), mustEnv(t, Vars{})); err == nil || !strings.Contains(err.Error(), "item is not set") {
		t.Errorf("item without one: %v", err)
	}
}

// With a Scope, names are checked against the steps, outputs and inputs
// that exist (SPEC 10, step 6), and every problem is reported.
func TestScope(t *testing.T) {
	scope := &Scope{
		Steps:  map[string][]string{"price": {"status", "json"}, "pages": {"each", "count"}, "free": nil},
		Inputs: []string{"coin"},
	}
	ok := []string{
		`steps.price.json.close ?? 0`,
		`steps.pages.each[0].text`,
		`steps["price"].status`,
		`steps.free.anything`,
		`inputs.coin`,
		`steps.price`,
	}
	for _, src := range ok {
		if _, err := Compile(src, Config{Scope: scope}); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
	bad := []struct{ src, msg string }{
		{`steps.later.json`, `"later" is not an earlier step`},
		{`steps.later.json ?? 0`, `"later" is not an earlier step`},
		{`steps.price.body`, `step "price" has no output "body"`},
		{`inputs.days`, `input "days" is not declared`},
		{`steps[inputs.coin].json`, "steps needs a name after it"},
		{`steps.price[inputs.coin]`, "steps.price needs an output name"},
		// A whole steps would read later steps too, past the check.
		{`len(steps)`, "steps needs a name after it"},
		{`map([steps], .later)`, "steps needs a name after it"},
		{`steps ?? 0`, "steps needs a name after it"},
		{`len(inputs)`, "inputs needs a name after it"},
	}
	for _, c := range bad {
		_, err := Compile(c.src, Config{Scope: scope})
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: got %v, want %q", c.src, err, c.msg)
		}
	}
	_, err := Compile(`steps.later.json + inputs.days + item`, Config{Scope: scope})
	if n := len(List(err)); n != 3 {
		t.Errorf("got %d errors (%v), want 3", n, err)
	}
}

func TestRefs(t *testing.T) {
	p, err := Compile(`(steps.price.json.close ?? inputs.coin) + string(item) + string(steps.pages)`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Ref{
		{Kind: "steps", Name: "price", Output: "json", Line: 1, Column: 2},
		{Kind: "inputs", Name: "coin", Line: 1, Column: 28},
		{Kind: "item", Line: 1, Column: 50},
		{Kind: "steps", Name: "pages", Line: 1, Column: 65},
	}
	if d := cmp.Diff(want, p.Refs()); d != "" {
		t.Errorf("refs (-want +got)\n%s", d)
	}
}

// The package stays out of pipelines, storage, tools, agents and the
// network (P4-01): only the standard library and the engine.
func TestImports(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if strings.Contains(p, ".") && !strings.HasPrefix(p, "github.com/expr-lang/expr") {
				t.Errorf("%s imports %s; expr may import only the engine and the standard library", f, p)
			}
		}
	}
	// And nothing it pulls in reaches the network.
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command for the dependency check")
	}
	out, err := exec.Command(gobin, "list", "-deps", ".").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		switch {
		case dep == "net" || strings.HasPrefix(dep, "net/") || dep == "os/exec" || dep == "crypto/tls",
			strings.Contains(dep, "/internal/store"), strings.Contains(dep, "/internal/tool"),
			strings.Contains(dep, "/internal/agent"), strings.Contains(dep, "/internal/pipeline"):
			t.Errorf("expr depends on %s", dep)
		}
	}
}

// BenchmarkPerItem is the cost of a per-item template for each item, as
// transform.map pays it through EvalEach.
func BenchmarkPerItem(b *testing.B) {
	env := mustEnv(b, spikeVars())
	tpl, err := CompileTemplate(map[string]any{"symbol": "${{ upper(item.id) }}", "value": "${{ item.price * 2 }}"}, Config{})
	if err != nil {
		b.Fatal(err)
	}
	coins := spikeVars().Steps["coins"].(map[string]any)["json"].([]any)
	items := make([]any, 1000)
	for i := range items {
		items[i] = coins[i%len(coins)]
	}
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		if _, err := tpl.EvalEach(ctx, env, items); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(items)), "ns/item")
}

// BenchmarkInScan is in over a list inside a predicate, 1,000 by 1,000:
// a million units of the comparison budget.
func BenchmarkInScan(b *testing.B) {
	env := mustEnv(b, slowVars(1_000))
	p, err := Compile(quadExpr, Config{})
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := p.Eval(context.Background(), env); err != nil {
			b.Fatal(err)
		}
	}
}

// Messages never show the names the rewrite adds.
func TestNoInternalNamesInErrors(t *testing.T) {
	env := mustEnv(t, spikeVars())
	for _, src := range []string{
		`upper(1, 2)`, `lower()`, `upper(3)`, `join(1)`, `split("a")`, `add_days()`,
		`steps.price.json.close`, `steps.coins.json + 1`, `-"x"`, `map(1, #)`, `len(1)`,
		`item`, `int(true)`, `flatten(1)`, `string()`, `today(1)`, `format_date(1, 2)`,
	} {
		_, err := eval(t, src, env)
		if err == nil {
			t.Errorf("%s: no error", src)
			continue
		}
		if strings.Contains(err.Error(), "__") || strings.Contains(err.Error(), "budget") {
			t.Errorf("%s: %v", src, err)
		}
		t.Logf("%s: %v", src, err)
	}
}

// The rewrite makes the tree bigger; a 500-node expression still
// compiles.
func TestNodeLimitAfterRewrite(t *testing.T) {
	// [ … ] and 99 × steps.price.json, 5 nodes each: 496 nodes.
	src := "[" + strings.Repeat("steps.price.json, ", 98) + "steps.price.json]"
	if _, err := Compile(src, Config{}); err != nil {
		t.Fatal(err)
	}
}
