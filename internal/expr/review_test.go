package expr

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// The tests in this file cover the findings of the P4-01 review.

// Finding 1: a bare steps or inputs would read every step, later ones
// too, past the scope check; it's refused, also without a Scope, and so
// never missing from Refs.
func TestBareStepsRefused(t *testing.T) {
	scope := &Scope{Steps: map[string][]string{"s1": nil}}
	for _, src := range []string{`len(steps)`, `map([steps], .later)`, `steps`, `inputs`, `{a: inputs}`, `steps == nil`} {
		for _, c := range []Config{{Scope: scope}, {}} {
			_, err := Compile(src, c)
			if err == nil || !strings.Contains(err.Error(), "needs a name after it") {
				t.Errorf("%s (scope %v): got %v", src, c.Scope != nil, err)
			}
		}
	}
	p, err := Compile(`steps.s1.x + inputs.a`, Config{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Refs()) != 2 {
		t.Errorf("refs %v", p.Refs())
	}
}

// Finding 2: in a ?? b ?? c every access chain before the last default is
// lenient; ?? covers only access chains.
func TestDefaultChains(t *testing.T) {
	env := mustEnv(t, Vars{Steps: map[string]any{"a": map[string]any{"x": nil, "y": int64(2), "list": []any{}}}})
	cases := []tcase{
		{expr: `steps.a.m ?? steps.a.n ?? 7`, want: int64(7)},
		{expr: `steps.a.m ?? steps.a.y ?? 7`, want: int64(2)},
		{expr: `steps.a.m ?? steps.a.n ?? steps.a.o ?? 7`, want: int64(7)},
		{expr: `steps.a.m ?? (steps.a.n ?? 7)`, want: int64(7)},
		{expr: `steps.a.x ?? steps.a.list[3] ?? "d"`, want: "d"},
		{expr: `steps.b.c.d ?? steps.a.y`, want: int64(2)},
		// The last default stays strict, and ?? covers only access chains.
		{expr: `steps.a.m ?? steps.a.n`, errHas: `missing field "n"`},
		{expr: `len(steps.a.missing) ?? 0`, errHas: `missing field "missing"`},
		{expr: `upper(steps.a.m) ?? steps.a.n ?? 0`, errHas: `missing field "m"`},
		// A field of a number or of text stays an error under ??.
		{expr: `steps.a.y.z ?? 0`, errHas: `cannot read "z" of number`},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

// Finding 4: whole numbers are int64 everywhere: in the environment also
// when they came as float64, in results however they were made, and in
// template literals.
func TestWholeNumbers(t *testing.T) {
	var decoded map[string]any
	if err := json.Unmarshal([]byte(`{"n": 3, "f": 2.5, "big": 1e300, "list": [1, 2.0, {"k": 4}]}`), &decoded); err != nil {
		t.Fatal(err)
	}
	env := mustEnv(t, Vars{Steps: map[string]any{"a": decoded}, Inputs: map[string]any{"i": 5}})
	cases := []tcase{
		{expr: `steps.a.n % 2`, want: int64(1)},
		{expr: `steps.a.list`, want: []any{int64(1), int64(2), map[string]any{"k": int64(4)}}},
		{expr: `steps.a.f`, want: 2.5},
		{expr: `steps.a.big`, want: 1e300},
		{expr: `inputs.i`, want: int64(5)},
		{expr: `10 / 2`, want: int64(5)},
		{expr: `round(2.5)`, want: int64(3)},
		{expr: `[1.0, 1.5, -0.0]`, want: []any{int64(1), 1.5, int64(0)}},
		{expr: `9007199254740992.0`, want: int64(1 << 53)},
		{expr: `18014398509481984.0`, want: float64(1 << 54)}, // past 2^53 a float stays one
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
	// The environment copies only what changes: an all-int64 step output
	// is used as it is.
	same := map[string]any{"x": []any{int64(1), "a"}}
	e := mustEnv(t, Vars{Steps: map[string]any{"s": same}})
	if reflect.ValueOf(e.steps["s"]).Pointer() != reflect.ValueOf(same).Pointer() {
		t.Error("NewEnv copied a value that needed no change")
	}
	// The decoded value itself is not changed.
	if _, ok := decoded["n"].(float64); !ok {
		t.Errorf("NewEnv changed the caller's value: %T", decoded["n"])
	}
	tpl, err := CompileTemplate(map[string]any{"a": 3, "b": []any{2.0, 2.5}}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.Eval(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(map[string]any{"a": int64(3), "b": []any{int64(2), 2.5}}, got); d != "" {
		t.Errorf("template literals (-want +got)\n%s", d)
	}
	if _, err := CompileTemplate(map[string]any{"a": time.Second}, Config{}); err == nil {
		t.Error("a Go value in a template was accepted")
	}
}

// Finding 5: slicing is refused; it cut text by bytes.
func TestSlicingRefused(t *testing.T) {
	for _, src := range []string{`"سلام"[0:1]`, `[1, 2][0:1]`, `inputs.list[1:]`, `inputs.list[:1]`} {
		_, err := Compile(src, Config{})
		var e *Error
		if !asError(err, &e) || !strings.Contains(e.Msg, "slicing is not allowed") || !strings.Contains(e.Hint, "list[0]") {
			t.Errorf("%s: %v", src, err)
		}
	}
}

func asError(err error, e **Error) bool {
	for _, x := range List(err) {
		*e = x
		return true
	}
	return false
}

// Finding 6: a chain of + is bounded by the 1 MB per text and the 8 MB in
// all, not by the sum of its copies against 1 MB.
func TestTextChains(t *testing.T) {
	piece := strings.Repeat("p", 50_000)
	env := mustEnv(t, Vars{Inputs: map[string]any{"p": piece, "q": strings.Repeat("q", 300_000)}})
	got, err := eval(t, strings.TrimSuffix(strings.Repeat("inputs.p + ", 7), " + "), env)
	if err != nil || len(got.(string)) != 350_000 {
		t.Fatalf("seven 50 KB pieces: %v", err)
	}
	// 21 pieces: each + copies the text so far, and the copies pass 8 MB
	// at the 18th, before the text reaches 1 MB.
	_, err = eval(t, strings.TrimSuffix(strings.Repeat("inputs.p + ", 21), " + "), env)
	if err == nil || !strings.Contains(err.Error(), "8388608 bytes of text in all") {
		t.Errorf("21 pieces: %v", err)
	}
	// Four 300 KB pieces: 1.5 MB copied, but a text of 1.2 MB.
	_, err = eval(t, `inputs.q + inputs.q + inputs.q + inputs.q`, env)
	if err == nil || !strings.Contains(err.Error(), "longer than 1048576") {
		t.Errorf("4 × 300 KB: %v", err)
	}
	// Short texts each, but too many copies together.
	_, err = eval(t, `len(join(map([1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28], inputs.q + "!"), ""))`, env)
	if err == nil || !strings.Contains(err.Error(), "in all") {
		t.Errorf("28 × 300 KB: %v", err)
	}
}

// Finding 7: comparisons count against a budget, so in, contains and ==
// inside a predicate can't cost the square of a list; the budget, not the
// watchdog, stops them.
func TestComparisonBudget(t *testing.T) {
	env := mustEnv(t, slowVars(10_000))
	start := time.Now()
	_, err := run(t, Config{}, quadExpr, env)
	if err == nil || !strings.Contains(err.Error(), "compares too much") {
		t.Fatalf("10k × 10k in: %v", err)
	}
	if d := time.Since(start); d > 900*time.Millisecond {
		t.Errorf("took %v: the 1 s watchdog, not the budget, would have stopped it", d)
	}
	t.Logf("10k × 10k in stopped after %v", time.Since(start))

	big := strings.Repeat("x", 1<<20)
	bigEnv := mustEnv(t, Vars{Steps: map[string]any{"s": slowVars(10_000).Steps["s"], "t": map[string]any{"body": big, "same": strings.Clone(big)}}})
	for _, src := range []string{
		`len(filter(steps.s.items, steps.t.body contains "y"))`,
		`len(filter(steps.s.items, steps.t.body == steps.t.same))`,
		`len(filter(steps.s.items, steps.t.body < steps.t.same))`,
		`len(filter(steps.s.items, steps.t.body endsWith steps.t.same))`,
	} {
		start := time.Now()
		_, err := run(t, Config{}, src, bigEnv)
		if err == nil || !strings.Contains(err.Error(), "compares too much") || time.Since(start) > 900*time.Millisecond {
			t.Errorf("%s: %v after %v", src, err, time.Since(start))
		}
	}
	// Ordinary use stays well inside it.
	cases := []tcase{
		{expr: `len(filter(steps.s.items, .id in [1, 2, 3]))`, want: int64(3)},
		{expr: `"a" in {a: 1}`, want: true},
		{expr: `1 in {a: 1}`, errHas: "in looks up a field name"},
		{expr: `[1, [2, {a: 3}]] == [1.0, [2, {a: 3.0}]]`, want: true},
		{expr: `[1, 2] != [1, 2, 3]`, want: true},
		{expr: `nil == nil and nil != 0 and "1" != 1`, want: true},
		{expr: `1 < 2.5 and "a" < "b" and 2 >= 2`, want: true},
		{expr: `1 < "a"`, errHas: "cannot compare number < text"},
		{expr: `1 contains "a"`, errHas: "contains needs text"},
		{expr: `1 in 2`, errHas: "in needs a list or an object"},
		{expr: `1 not in [2]`, want: true},
		{expr: `not ("ab" contains "c")`, want: true},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, mustEnv(t, slowVars(1_000)))
		check(t, tc, got, err)
	}
}

// Finding 8: a large list or object fails before its JSON is written.
func TestTextOfLargeValueFailsEarly(t *testing.T) {
	piece := strings.Repeat("y", 512<<10)
	list := make([]any, 30) // 15 MB as JSON
	for i := range list {
		list[i] = piece
	}
	env := mustEnv(t, Vars{Inputs: map[string]any{"l": list}})
	p, err := Compile(`string(inputs.l)`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err = p.Eval(context.Background(), env)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "longer than 1048576") {
		t.Fatalf("got %v", err)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
		t.Errorf("allocated %d bytes before failing", n)
	}
	// The measure is never below the real size.
	for _, v := range []any{
		[]any{"a\"b\\c\n\x01\u2028é", int64(-1 << 63), 1.2345678901234567e-300, true, nil, map[string]any{"k\t": []any{}}},
		map[string]any{"\xff": "\x00"},
	} {
		s, err := marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := jsonSize(v, 1<<30, 0); n < len(s) {
			t.Errorf("jsonSize %d < %d for %s", n, len(s), s)
		}
	}
}

// Finding 9: Compile doesn't change a shared Scope, and compiles safely
// from many goroutines with one Scope.
func TestSharedScope(t *testing.T) {
	scope := &Scope{
		Steps:  map[string][]string{"b": {"z", "y"}, "a": nil},
		Inputs: []string{"zeta", "alpha", "mid"},
	}
	before := fmt.Sprint(scope.Inputs, scope.Steps["b"])
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 50 {
				_, _ = Compile(`inputs.nope + steps.b.nope + steps.c.x`, Config{Scope: scope})
			}
		})
	}
	wg.Wait()
	if after := fmt.Sprint(scope.Inputs, scope.Steps["b"]); after != before {
		t.Errorf("Scope changed: %s, was %s", after, before)
	}
}

// One Program, evaluated from many goroutines with different items.
func TestConcurrentEval(t *testing.T) {
	env := mustEnv(t, spikeVars())
	p, err := Compile(`upper(item.id) + ":" + string(item.price * 2) + ":" + string(len(filter(steps.coins.json, .price > item.price)))`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := CompileTemplate(map[string]any{"v": "${{ item.id }}-${{ len(item.tags) }}"}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	coins := spikeVars().Steps["coins"].(map[string]any)["json"].([]any)
	want := []string{"BTC:201:0", "ETH:100.5:1", "DOGE:0.2:2"}
	wantTpl := []any{map[string]any{"v": "btc-1"}, map[string]any{"v": "eth-0"}, map[string]any{"v": "doge-1"}}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := range 32 {
		wg.Go(func() {
			for i := range 100 {
				k := (g + i) % len(coins)
				e, err := env.WithItem(coins[k])
				if err != nil {
					errs <- err
					return
				}
				v, err := p.Eval(context.Background(), e)
				if err != nil || v != want[k] {
					errs <- fmt.Errorf("item %d: %v, %v", k, v, err)
					return
				}
			}
			got, err := tpl.EvalEach(context.Background(), env, coins)
			if err != nil || !cmp.Equal(wantTpl, got) {
				errs <- fmt.Errorf("EvalEach: %v, %v", got, err)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// Finding 10: a function's name alone is an error, not nil.
func TestBareFunctionName(t *testing.T) {
	for src, name := range map[string]string{`upper`: "upper", `map(inputs.l, upper)`: "upper", `[len]`: "len", `today == nil`: "today"} {
		_, err := Compile(src, Config{})
		want := name + " is a function, call it: " + name + "(x)"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", src, err, want)
		}
	}
}

// Finding 11: a date is a calendar day, not bound to the pipeline's zone,
// even where a zone skips a day or starts DST at midnight; a time is read
// in the zone.
func TestDatesInOddZones(t *testing.T) {
	apia, err := time.LoadLocation("Pacific/Apia") // skipped 30 December 2011
	if err != nil {
		t.Fatal(err)
	}
	cairo, err := time.LoadLocation("Africa/Cairo") // DST starts at midnight, 24 April 2026
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		loc       *time.Location
		src, want string
	}{
		{apia, `date("2011-12-30")`, "2011-12-30"},
		{apia, `add_days("2011-12-29", 1)`, "2011-12-30"},
		{apia, `add_days("2011-12-29", 2)`, "2011-12-31"},
		{apia, `format_date("2011-12-30", "YYYY-MM-DD HH:mm")`, "2011-12-30 00:00"},
		{apia, `date("2011-12-30T12:00:00Z")`, "2011-12-31"},
		{cairo, `format_date("2026-04-24", "HH:mm")`, "00:00"},
		{cairo, `format_date("2026-04-24", "dddd DD MMMM")`, "Friday 24 April"},
		{cairo, `add_days("2026-04-23", 1)`, "2026-04-24"},
		{cairo, `format_date("2026-04-23T22:30:00Z", "YYYY-MM-DD HH:mm")`, "2026-04-24 01:30"},
		{cairo, `add_days("2026-04-23T22:30:00Z", 1)`, "2026-04-25"},
	}
	for _, c := range cases {
		got, err := run(t, Config{Location: c.loc}, c.src, nil)
		if err != nil || got != c.want {
			t.Errorf("%s in %s = %v, %v; want %s", c.src, c.loc, got, err, c.want)
		}
	}
}

// Finding 12: split counts the list it makes, not its input as text.
func TestSplitLargeText(t *testing.T) {
	env := mustEnv(t, Vars{Inputs: map[string]any{"page": strings.Repeat("line\n", 400_000)}}) // 2 MB
	got, err := eval(t, `len(split(inputs.page, "\n"))`, env)
	if err != nil || got != int64(400_001) {
		t.Errorf("split of 2 MB: %v, %v", got, err)
	}
	if _, err := eval(t, `len(split(inputs.page, ""))`, env); err == nil || !strings.Contains(err.Error(), "list elements") {
		t.Errorf("2 million one-letter parts: %v", err)
	}
}

// Finding 16: an abandoned EvalEach stops at its next item.
func TestEvalEachStopsWhenAbandoned(t *testing.T) {
	env := mustEnv(t, slowVars(20_000))
	tpl, err := CompileTemplate("${{ "+slowExpr+" }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	items := make([]any, 1_000)
	for i := range items {
		items[i] = int64(i)
	}
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := tpl.EvalEach(ctx, env, items); err == nil || !strings.Contains(err.Error(), "took too long") {
		t.Fatalf("got %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines after the timeout, %d before", n, before)
	}
}

// Second review, finding 1: numbers in JSON are sized exactly, so a long
// list of small numbers isn't refused as text over 1 MB.
func TestJSONSizeExact(t *testing.T) {
	ints := make([]any, 60_000)
	for i := range ints {
		ints[i] = int64(i % 100)
	}
	env := mustEnv(t, Vars{Steps: map[string]any{"a": map[string]any{"big": ints}}})
	got, err := eval(t, `len(string(steps.a.big))`, env)
	if err != nil {
		t.Fatalf("60k small ints: %v", err)
	}
	if n := got.(int64); n > 200_000 {
		t.Errorf("JSON of 60k small ints is %d bytes", n)
	}
	tpl, err := CompileTemplate("list: ${{ steps.a.big }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.Eval(context.Background(), env); err != nil {
		t.Errorf("60k small ints in a string: %v", err)
	}
	// Exact for numbers, true, false and null, at least the size for text.
	for _, v := range []any{
		[]any{int64(0), int64(-1), int64(math.MaxInt64), int64(math.MinInt64), 1, -12},
		[]any{1.5, -0.25, 1e-7, 1.2345678901234567e-300, 1e21, -1e300, 123456.789},
		[]any{true, false, nil, map[string]any{}, []any{}, map[string]any{"a": int64(1), "bc": []any{nil}}},
	} {
		s, err := marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := jsonSize(v, 1<<30, 0); n != len(s) {
			t.Errorf("jsonSize %d, JSON %d bytes: %s", n, len(s), s)
		}
	}
	// Text agrees with JSON for floats.
	for _, f := range []float64{1e-7, 1e21, 123456.789, 0.1, -2.5e-300} {
		s, _ := marshal(f)
		if formatFloat(f) != s {
			t.Errorf("formatFloat(%v) = %s, JSON %s", f, formatFloat(f), s)
		}
	}
}

// Second review, finding 2: -0 is written 0, alone and inside lists and
// objects.
func TestNegativeZero(t *testing.T) {
	cases := []tcase{
		{expr: `string(-0.0)`, want: "0"},
		{expr: `string(0 * -1.5)`, want: "0"},
		{expr: `string([0 * -1.5, {a: -0.0}])`, want: `[0,{"a":0}]`},
		{expr: `0 * -1.5`, want: int64(0)},
		{expr: `[0 * -1.5]`, want: []any{int64(0)}},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, nil)
		check(t, tc, got, err)
	}
	tpl, err := CompileTemplate("x=${{ 0 * -1.5 }} l=${{ [0 * -1.5] }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := tpl.Eval(context.Background(), nil); err != nil || v != "x=0 l=[0]" {
		t.Errorf("template: %v, %v", v, err)
	}
}

// Second review, finding 3: unary + is refused, on text above all.
func TestUnaryPlusRefused(t *testing.T) {
	for _, src := range []string{`+inputs.s`, `+[1]`, `+1`} {
		_, err := Compile(src, Config{})
		if err == nil || !strings.Contains(err.Error(), `operator "+" is not allowed`) {
			t.Errorf("%s: %v", src, err)
		}
	}
	if v, err := eval(t, `-(-2)`, nil); err != nil || v != int64(2) {
		t.Errorf("-(-2) = %v, %v", v, err)
	}
}

// Second review, finding 4: a nil Env is an empty one, for WithItem too.
func TestNilEnvWithItem(t *testing.T) {
	var env *Env
	e, err := env.WithItem(map[string]any{"id": "btc"})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := eval(t, `upper(item.id)`, e); err != nil || v != "BTC" {
		t.Errorf("got %v, %v", v, err)
	}
	tpl, err := CompileTemplate("${{ item }}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := tpl.EvalEach(context.Background(), nil, []any{int64(1)}); err != nil || !cmp.Equal(v, []any{int64(1)}) {
		t.Errorf("EvalEach with a nil Env: %v, %v", v, err)
	}
}

// Second review, finding 5: an integer and a float compare exactly, also
// above 2^53, where a float no longer holds every integer.
func TestExactNumberComparison(t *testing.T) {
	env := mustEnv(t, Vars{Inputs: map[string]any{
		"i":   int64(9007199254740993), // 2^53 + 1
		"f":   9007199254740992.5 + 0,  // rounds to 2^53 as a float64
		"big": float64(1 << 60),
		"max": int64(math.MaxInt64),
	}})
	cases := []tcase{
		{expr: `inputs.i == 9007199254740992.0`, want: false},
		{expr: `inputs.i > 9007199254740992.0`, want: true},
		{expr: `9007199254740992.0 < inputs.i`, want: true},
		{expr: `inputs.i - 1 == 9007199254740992.0`, want: true},
		{expr: `inputs.i in [9007199254740992.0]`, want: false},
		{expr: `[inputs.i] == [9007199254740992.0]`, want: false},
		{expr: `inputs.max < 9223372036854775807.0`, want: true}, // the float is 2^63
		{expr: `inputs.max == 9223372036854775807.0`, want: false},
		{expr: `inputs.big == 1152921504606846976`, want: true},
		{expr: `1 == 1.0 and 1 != 1.5 and 2 > 1.5 and -2 < -1.5 and 1.5 <= 2 and 2 >= 2.0`, want: true},
		{expr: `1 == true`, want: false},
		{expr: `true == true and false != true`, want: true},
	}
	for _, tc := range cases {
		got, err := eval(t, tc.expr, env)
		check(t, tc, got, err)
	}
}

// Second review, finding 6: a literal $ just before an expression is
// written as an expression; an unclosed ${{ or quote points at its line
// and column in the string.
func TestEscapeEdges(t *testing.T) {
	env := mustEnv(t, Vars{Inputs: map[string]any{"x": int64(5)}})
	tpl, err := CompileTemplate([]any{`${{ "$" }}${{ inputs.x }}`, "$$${{ 1 }}"}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.Eval(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff([]any{"$5", "$${{ 1 }}"}, got); d != "" {
		t.Errorf("(-want +got)\n%s", d)
	}
	for s, want := range map[string][2]int{
		"a\nbb ${{ x":                    {2, 4},
		"a\nسلام ${{ 'x }}":              {2, 10},
		"line\n\n  ${{ ok }} ${{ \"open": {3, 17},
	} {
		_, err := CompileTemplate(s, Config{})
		var e *Error
		if !asError(err, &e) || e.Offset != 0 || e.Line != want[0] || e.Column != want[1] {
			t.Errorf("%q: got %v (line %d col %d offset %d), want line %d col %d", s, err, e.Line, e.Column, e.Offset, want[0], want[1])
		}
	}
}
