package expr

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// spikeVars is SPIKE-005's environment, with whole numbers as int64, as
// the loader and the JSON decoding give them (6.4 Numbers).
func spikeVars() Vars {
	coins := []any{
		map[string]any{"id": "btc", "price": 100.5, "tags": []any{"top"}},
		map[string]any{"id": "eth", "price": 50.25, "tags": []any{}},
		map[string]any{"id": "doge", "price": 0.1, "tags": []any{"meme"}},
	}
	big := make([]any, 10_000)
	for i := range big {
		big[i] = map[string]any{"id": int64(i), "price": float64(i) * 1.5}
	}
	return Vars{
		Steps: map[string]any{
			"price": map[string]any{"status": int64(200), "json": map[string]any{"open": 101.5, "high": 110.5, "low": nil}},
			"coins": map[string]any{"json": coins, "count": int64(3)},
			"page":  map[string]any{"body": strings.Repeat("p", 10_000)},
			"huge":  map[string]any{"body": strings.Repeat("h", 512<<10)},
			"big":   map[string]any{"items": big},
			"mid":   map[string]any{"items": big[:100]},
		},
		Inputs: map[string]any{"coin": "BTC", "days": int64(7)},
	}
}

type tcase struct {
	expr   string
	want   any    // the result; ignored when errHas is set
	errHas string // expected error text
}

// spikeCases are SPIKE-005's cases, kept because the sandbox depends on
// the engine's syntax tree types (6.4 Engine upgrades). Changes from the
// spike: whole numbers are integers, so inputs.days % 2 works; secrets
// and Go values are no longer in the environment (NewEnv refuses them,
// TestNoGoValues); the expr-default runs that showed the gaps are left
// out. Review of P4-01: whole results are integers (round gives 152),
// division by zero is an error, and the text limit is 1 MB per text and
// 8 MB in all.
var spikeCases = []tcase{
	// 1. only the allowed functions
	{expr: `upper(trim("  btc "))`, want: "BTC"},
	{expr: `round(steps.price.json.open * 1.5)`, want: int64(152)},
	{expr: `join(split("a,b,c", ","), "-")`, want: "a-b-c"},
	{expr: `len(steps.coins.json)`, want: int64(3)},
	{expr: `add_days("2026-09-27", inputs.days)`, want: "2026-10-04"},
	{expr: `format_date("2026-09-27", "DD.MM.YYYY")`, want: "27.09.2026"},
	{expr: `today() == date(today())`, want: true},
	{expr: `"btc" | upper()`, want: "BTC"},
	{expr: `if steps.price.status == 200 { "ok" } else { "bad" }`, want: "ok"},
	{expr: `repeat("x", 3)`, errHas: "function repeat is not allowed"},
	{expr: `toJSON(inputs)`, errHas: "function toJSON is not allowed"},
	{expr: `keys(inputs)`, errHas: "function keys is not allowed"},
	{expr: `max(1, 2)`, errHas: "function max is not allowed"},
	{expr: `$env`, errHas: `name "$env" is not allowed`},
	{expr: `$env.inputs`, errHas: `name "$env" is not allowed`},
	{expr: `inputs.coin.Year()`, errHas: "method calls are not allowed"},
	{expr: `"aaa" matches "a+"`, errHas: `"matches" is not allowed`},
	{expr: `1..3`, errHas: `".." is not allowed`},
	{expr: `let x = 2; x * x`, errHas: `"let" is not allowed`},
	{expr: `__get(steps, "price")`, errHas: "not allowed"},

	// 2. ?? and missing fields
	{expr: `steps.price.json.open`, want: 101.5},
	{expr: `steps.price.json.close`, errHas: `missing field "close"`},
	{expr: `steps.price.json.close ?? 0`, want: int64(0)},
	{expr: `steps.price.json.low`, want: nil},
	{expr: `steps.price.json.low ?? 5`, want: int64(5)},
	{expr: `steps.nosuch.json.close ?? 0`, want: int64(0)},
	{expr: `steps.coins.json[5].id`, errHas: "missing index 5"},
	{expr: `steps.coins.json[5].id ?? "none"`, want: "none"},
	{expr: `(steps.price.json.close ?? 0) + 1`, want: int64(1)},
	{expr: `stepz.price`, errHas: "unknown name stepz"},
	{expr: `inputs.coin + "-USD"`, want: "BTC-USD"},
	{expr: `inputs.days + 1`, want: int64(8)},
	{expr: `"n=" + 3`, errHas: "cannot add number to text"},
	{expr: `inputs.days % 2`, want: int64(1)},
	{expr: `int(inputs.days) % 2`, want: int64(1)},

	// 3. map and per-item evaluation
	{expr: `map(steps.coins.json, .id)`, want: []any{"btc", "eth", "doge"}},
	{expr: `map(steps.coins.json, #.id)`, want: []any{"btc", "eth", "doge"}},
	{expr: `map(filter(steps.coins.json, "top" in .tags), .id)`, want: []any{"btc"}},
	{expr: `len(filter(steps.coins.json, .price > 1))`, want: int64(2)},
	{expr: `all(steps.coins.json, .price > 0)`, want: true},
	{expr: `map(steps.coins.json, {symbol: upper(.id), value: .price * 2})`, errHas: "unexpected token"},
	{expr: `map(steps.coins.json, ({symbol: upper(.id), value: .price * 2}))`, want: []any{
		map[string]any{"symbol": "BTC", "value": int64(201)},
		map[string]any{"symbol": "ETH", "value": 100.5},
		map[string]any{"symbol": "DOGE", "value": 0.2},
	}},
	{expr: `map(steps.coins.json, .rank)`, errHas: `missing field "rank"`},
	{expr: `map(steps.coins.json, .rank ?? 0)`, want: []any{int64(0), int64(0), int64(0)}},

	// 4. hostile expressions
	{expr: `filter(steps.big.items, any(steps.big.items, .id == -1))`, errHas: "inside the predicate of another list function"},
	{expr: `len(filter(steps.big.items, .price > 10 and int(.id) % 3 == 0 and .price < 1e6 and string(.id) != "x"))`, want: int64(3331)},
	{expr: `len(map(steps.mid.items, steps.huge.body + steps.huge.body))`, errHas: "more than 8388608 bytes of text in all"},
	{expr: `len(map(steps.mid.items, lower(steps.huge.body)))`, errHas: "more than 8388608 bytes of text in all"},
	{expr: `len(join(map(steps.big.items, steps.page.body), ""))`, errHas: "longer than 1048576 bytes"},
	{expr: strings.Repeat("1 + ", 600) + "1", errHas: "more than 500 parts"},
	{expr: strings.Repeat("x", 5000), errHas: "longer than 4096 bytes"},
	{expr: strings.Repeat("(", 1500) + "1" + strings.Repeat(")", 1500), want: int64(1)},
	{expr: `1 / 0`, errHas: "division by zero"},
	{expr: `1 % 0`, errHas: "integer divide by zero"},
	{expr: `9223372036854775807 + 1`, errHas: "integer overflow"},
	{expr: `9223372036854775807 * 2`, errHas: "integer overflow"},
	{expr: `"x" * 1000000`, errHas: "cannot multiply text and number"},
}

// itemCases run with item set to the first coin (per-item expressions).
var itemCases = []tcase{
	{expr: `upper(item.id)`, want: "BTC"},
	{expr: `item.price > 1 and len(item.tags) > 0`, want: true},
}

func berlin(t testing.TB) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// run compiles and evaluates one expression, the way the runner does.
func run(t testing.TB, c Config, src string, env *Env) (any, error) {
	t.Helper()
	p, err := Compile(src, c)
	if err != nil {
		return nil, err
	}
	return p.Eval(context.Background(), env)
}

func check(t *testing.T, tc tcase, got any, err error) {
	t.Helper()
	if tc.errHas != "" {
		if err == nil {
			t.Fatalf("%s: got %v, want an error with %q", short(tc.expr), got, tc.errHas)
		}
		if !strings.Contains(err.Error(), tc.errHas) {
			t.Fatalf("%s: error %q, want %q in it", short(tc.expr), err, tc.errHas)
		}
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", short(tc.expr), err)
	}
	if d := cmp.Diff(tc.want, got); d != "" {
		t.Fatalf("%s: (-want +got)\n%s", short(tc.expr), d)
	}
}

func short(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

func TestSpikeCases(t *testing.T) {
	env, err := NewEnv(spikeVars())
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Location: berlin(t)}
	for _, tc := range spikeCases {
		t.Run(short(tc.expr), func(t *testing.T) {
			got, err := run(t, c, tc.expr, env)
			check(t, tc, got, err)
		})
	}
	coin := spikeVars().Steps["coins"].(map[string]any)["json"].([]any)[0]
	withItem, err := env.WithItem(coin)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range itemCases {
		t.Run(short(tc.expr), func(t *testing.T) {
			got, err := run(t, c, tc.expr, withItem)
			check(t, tc, got, err)
		})
	}
}
