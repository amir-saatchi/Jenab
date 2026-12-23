package webcheck

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

func parsed(t testing.TB, src string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

const selectorPage = `<html lang="en"><head><title>T</title></head><body>
<div id="a" class="x y"><p class="p1">one</p><p>two</p><span>s</span><p class="p1 last">three</p></div>
<div class="x"><section><p data-k="a b">four</p><a href="/q">link</a></section><p>five</p></div>
<ul><li>1</li><li class="on">2<ul><li>2.1</li></ul></li><li>3</li></ul>
<table><tr><td>c1</td><td>c2</td></tr></table>
<input type="checkbox" checked><div class="a:b">esc</div><div data-q="x > y, z">q</div></body></html>`

// The own matcher finds what cascadia finds, save for matches inside a
// match.
func TestSelectorMatchesAsCascadia(t *testing.T) {
	doc := parsed(t, selectorPage)
	for _, s := range []string{
		"p", "*", "div p", "div > p", "div > p + p", "p ~ p", "p ~ span + p", "div section > p, li.on", ".x.y p.last",
		"#a, table td:first-child", "div  p , span", "li:nth-child(2n+1)", "li:nth-last-child(1)", "li:not(.on)", "p:not(.p1, [data-k])",
		"div:has(a[href])", "div:has( a , span )", "div:haschild(span)", `p:contains("our")`, "p:containsOwn(one)", `[data-k~="a"]`,
		`div[data-q="x > y, z"]`, `.a\:b`, `.a\3a b`, `[data-k="A B" i]`, "body>div>section>a", "input:checked", ":root > body > ul li",
		"html body div p", "section\n>\tp", "p:lang(en)", "td+td", "h9", "div:empty", `p[data-k=a\ b]`,
	} {
		sel, err := ParseSelector(s)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		got, err := sel.Find(t.Context(), doc)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		g, err := cascadia.ParseGroup(s)
		if err != nil {
			t.Fatal(s, err)
		}
		var want []*html.Node
		for _, n := range cascadia.QueryAll(doc, g) {
			inside := false
			for p := n.Parent; p != nil; p = p.Parent {
				inside = inside || slices.Contains(want, p)
			}
			if !inside {
				want = append(want, n)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: found %d elements, cascadia %d", s, len(got), len(want))
		}
	}
}

func TestSelectorRefused(t *testing.T) {
	for s, want := range map[string]string{
		"":                                "missing",
		"div >":                           "missing",
		"> p":                             "missing",
		"a,,b":                            "missing",
		"div[":                            "not closed",
		`div[a="x]`:                       "quote is not closed",
		"p:not(.a":                        "not closed",
		"p)":                              "no ( before it",
		"p]":                              "out of place",
		"a /* x */ b":                     "out of place",
		"p::before":                       "pseudo-element",
		"p:before":                        "pseudo-element",
		"p:nope":                          "nope",
		"p:":                              "name is written out",
		`p:\6d atches(a)`:                 "name is written out",
		`p:m\61tches(a)`:                  "name is written out",
		"p:matches(a+)":                   "regular expression",
		"p:MatchesOwn(a+)":                "regular expression",
		"a[href#=(x+)+]":                  "regular expression",
		"div:has(a b)":                    "single parts",
		"div:not(a > b)":                  "single parts",
		"div:has(:has(a))":                "can't stand inside",
		"div:not(:not(a))":                "can't stand inside",
		`div:has(p:contains("x"))`:        "can't stand inside",
		"div:has(p:only-of-type)":         "can't stand inside",
		"p:nth-child(x)":                  "an+b",
		"a[href=/x/y]":                    "in quotes",
		"p{}":                             "",
		strings.Repeat("a", 501):          "over 500",
		strings.Repeat("a ", 64) + "a":    "over 64 parts",
		strings.Repeat(":not(", 90) + "a": "can't stand inside",
	} {
		_, err := ParseSelector(s)
		if err == nil {
			t.Errorf("%q: no error", s)
		} else if !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", s, err, want)
		}
	}
}

func FuzzParseSelector(f *testing.F) {
	for _, s := range []string{"div > p", `a[b="c"]:not(.d, #e) ~ f`, `.a\3a b`, "p:contains(x), q:nth-child(2n+1)", ":has(", "\\"} {
		f.Add(s)
	}
	doc := parsed(f, selectorPage)
	f.Fuzz(func(t *testing.T, s string) {
		sel, err := ParseSelector(s)
		if err != nil {
			return
		}
		for _, p := range sel.parts {
			// A combinator left in a part would go to cascadia's own matching.
			if strings.HasPrefix(fmt.Sprintf("%T", p.match), "cascadia.combined") {
				t.Fatalf("%q: a part with a combinator: %s", s, p.match)
			}
		}
		if _, err := sel.Find(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	})
}

// Pages made to be slow: cascadia alone takes minutes or more for these.
func TestSelectorHostile(t *testing.T) {
	flat := parsed(t, "<body>"+strings.Repeat("<i></i>", 300_000))
	deep := parsed(t, "<body>"+strings.Repeat("<div>", 400)+strings.Repeat("<b></b>", 100_000))
	for _, c := range []struct {
		doc *html.Node
		sel string
	}{
		{flat, "i ~ i ~ i ~ u"},
		{flat, "i + i + i + u"},
		{deep, "div div div div div div div div u"},
		{deep, "div > div div > div div u"},
	} {
		sel, err := ParseSelector(c.sel)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if got, err := sel.Find(t.Context(), c.doc); err != nil || len(got) != 0 {
			t.Errorf("%s: %d found, %v", c.sel, len(got), err)
		}
		t.Logf("%s: %v", c.sel, time.Since(start).Round(time.Millisecond))
	}

	// What stays slow stops at the time limit, and at a cancel.
	slow, err := ParseSelector("i:nth-last-child(2n+1):not(i)")
	if err != nil {
		t.Fatal(err)
	}
	old := selectorTime
	selectorTime = 50 * time.Millisecond
	defer func() { selectorTime = old }()
	if _, err := slow.Find(t.Context(), flat); !errors.Is(err, ErrSelectorTime) {
		t.Errorf("slow selector: %v", err)
	}
	selectorTime = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := slow.Find(ctx, flat); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancel: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("a cancel took %v", d)
	}
}
