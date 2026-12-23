package expr

import (
	"fmt"
	"strings"
	"testing"
)

// Parts gives the texts an expression can have in its result, and says
// where each stands.
func TestParts(t *testing.T) {
	for in, want := range map[string]string{
		`${{ "a" }}`:                                 `a`,
		`${{ "a" + "b" + x.y + "c" }}`:               `ab> <c`,
		`${{ x.y + ("a" + "b") }}`:                   `<ab`,
		`${{ x.y == "no" ? "a" : "b" }}`:             `a b`,
		`${{ x.y ?? "a" }}`:                          `a`,
		`${{ ["a", {"no": "b"}][0] }}`:               `a b`,
		`${{ map(x.y, "a" + #) }}`:                   `a>`,
		`${{ filter(["a"], # != "no") }}`:            `a`,
		`${{ split("a", "b") }}`:                     `a? b?`,
		`${{ format_date(now(), "a") }}`:             `a?`,
		`${{ len("no") }} ${{ x["no"] }}`:            ``,
		`${{ any(x.y, # == "no") }} and ${{ "a" }}`:  `a`,
		`a ${{ "unclosed" `:                          ``,
		`${{ "a" + }}${{ "b" }}`:                     `b`,
		`${{ lower("A") + string("b") + x.y + "" }}`: `A> <b>`,
	} {
		var got []string
		for _, p := range Parts(in) {
			for _, x := range p.Texts {
				s := x.Value
				if x.Joined {
					s = "<" + s
				}
				if x.Goes {
					s += ">"
				}
				if x.Arg {
					s += "?"
				}
				got = append(got, s)
			}
		}
		if g := strings.Join(got, " "); g != want {
			t.Errorf("%s: %q, want %q", in, g, want)
		}
	}
	p := Parts(`${{ "a/" + inputs.v + "b" + item.x }}`)
	if len(p) != 1 || len(p[0].Texts) != 2 || p[0].Texts[1].Before != "a/" || len(p[0].Refs) != 2 {
		t.Errorf("parts %s", fmt.Sprintf("%+v", p))
	}
}
