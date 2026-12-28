package kit

import (
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// numberLocales are the locales the number fields are tested in: a point
// or a comma for the decimal, each kind of group separator, and Persian
// and Arabic digits.
var numberLocales = []string{"en", "de", "fa", "fr", "de-CH", "en-IN", "ar-EG", "bn", "en-DE", "en-IR", "es", "pl", "sv", "mr"}

// numbers are values that are easy to write or read back wrong, as
// SQLite gives them.
var numbers = []any{int64(0), int64(1234), int64(-1234567), int64(9007199254740993), int64(math.MaxInt64), int64(math.MinInt64),
	1.5, 1.125, 1.234, -1.234, 1234.5, 0.1 + 0.2, 1e-7, 5e-324, 1e21, -1.7976931348623157e308}

func plain(v any) FormValue {
	switch x := v.(type) {
	case int64:
		f := float64(x)
		return FormValue{Text: strconv.FormatInt(x, 10), Int: &x, Number: &f}
	case float64:
		return FormValue{Text: strconv.FormatFloat(x, 'f', -1, 64), Number: &x}
	}
	return FormValue{}
}

func (v FormValue) number() any {
	switch {
	case v.Int != nil:
		return *v.Int
	case v.Number != nil:
		return *v.Number
	}
	return nil
}

// A number typed in a form is read as the locale writes it: 3,50 is 3.5
// where the comma is the decimal, and no number where it isn't.
func TestFormNumberInLocale(t *testing.T) {
	ft := &formTest{spec: &FormSpec{Fields: []FormField{{Name: "n", Label: "N", Control: FormNumber}}}}
	tt := window(t, false, ft.view)
	for _, tc := range []struct {
		locale, typed string
		want          any // nil: refused
	}{
		{"en", "3,50", nil}, {"en", "1,5", nil}, {"en", "3.50", 3.5}, {"en", "1,234", int64(1234)},
		{"en", "9,007,199,254,740,993", int64(9007199254740993)},
		{"de", "3,50", 3.5}, {"de", "1.234", int64(1234)}, {"de", "1.5", nil}, {"de", "9.007.199.254.740.993", int64(9007199254740993)},
		{"fa", "3,50", nil}, {"fa", "۳٫۵", 3.5}, {"fa", "۱٬۲۳۴٫۵", 1234.5}, {"fa", "٣٫٥", 3.5}, {"fa", "۳٬۵", nil},
		{"fr", "3,50", 3.5}, {"fr", "1 234,5", 1234.5},
		{"de-CH", "3,50", nil}, {"de-CH", "3.50", 3.5}, {"de-CH", "1’234", int64(1234)},
		{"en-IN", "3,50", nil}, {"en-IN", "12,34,567", int64(1234567)},
		{"en", "۳٬۵", nil}, {"en", "۳٫۵", 3.5}, {"en", "−۱۲", int64(-12)}, {"de", "۳٬۵", nil}, {"de", "۳٫۵", 3.5}, {"en-IN", "۳٬۵", nil},
		{"en", "1e5", nil}, {"en", "twelve", nil},
		// No grouped number starts with a zero.
		{"en", "0,500", nil}, {"en", "-0,500", nil}, {"en", "00,500", nil}, {"en", "012,345", nil}, {"de", "0.500", nil},
		{"fa", "0,500", nil}, {"fa", "۰٬۵۰۰", nil}, {"ar-EG", "0,500", nil}, {"de-CH", "0,500", nil}, {"de-CH", "0’500", nil},
		{"en-IN", "0,500", nil}, {"en-IN", "01,00,000", nil}, {"fr", "0 500", nil},
		{"en", "0", int64(0)}, {"en", "0.5", 0.5}, {"en", "007", int64(7)}, {"de", "0,500", 0.5}, {"en", "100,000", int64(100000)},
	} {
		tt.SetLocale(tc.locale)
		ft.spec, ft.got = &FormSpec{Fields: ft.spec.Fields}, nil
		tt.Frame()
		tabTo(t, tt, "N")
		tt.Type(tc.typed)
		pressEnter(tt)
		tt.Frame()
		if tc.want == nil {
			if len(ft.got) != 0 {
				t.Errorf("%s: %q was read as %v", tc.locale, tc.typed, ft.got[0]["n"].number())
			} else if a := focusable(tt, "N"); !Shows(tt, "Not a number") && len(a.Description) == 0 {
				t.Errorf("%s: %q refused without a reason", tc.locale, tc.typed)
			}
			continue
		}
		if len(ft.got) != 1 {
			t.Errorf("%s: %q was refused", tc.locale, tc.typed)
			continue
		}
		if got := ft.got[0]["n"].number(); got != tc.want {
			t.Errorf("%s: %q was read as %v, want %v", tc.locale, tc.typed, got, tc.want)
		}
	}
}

// A number a form shows is written the locale's way and is the same
// number when the form submits: untouched, and typed again as shown.
func TestFormNumberRoundTrip(t *testing.T) {
	ft := &formTest{spec: &FormSpec{}}
	tt := window(t, false, ft.view)
	fields := []FormField{{Name: "n", Label: "N", Control: FormNumber}}
	for _, locale := range numberLocales {
		tt.SetLocale(locale)
		for _, n := range numbers {
			ft.spec, ft.got = &FormSpec{Fields: fields, Values: map[string]FormValue{"n": plain(n)}}, nil
			tt.Frame()
			tabTo(t, tt, "N")
			shown := focusable(tt, "N").Value
			pressEnter(tt)
			if len(ft.got) != 1 || ft.got[0]["n"].number() != n || ft.got[0]["n"].Text != plain(n).Text {
				t.Errorf("%s: %v shown as %q and left came back as %+v", locale, n, shown, ft.got)
			}
			ft.got = nil
			tt.Key(ui.Ctrl, ui.KeyA)
			tt.Key(0, ui.KeyBackspace)
			tt.Type(shown)
			tt.Type("1")
			tt.Key(0, ui.KeyBackspace)
			pressEnter(tt)
			if len(ft.got) != 1 || ft.got[0]["n"].number() != n {
				t.Errorf("%s: %v shown as %q and typed again came back as %+v", locale, n, shown, ft.got)
			}
		}
	}
	tt.SetLocale("de")
	half := 1.5
	ft.spec = &FormSpec{Fields: fields, Values: map[string]FormValue{"n": {Text: "1.5", Number: &half}}}
	tt.Frame()
	if a := focusable(tt, "N"); a.Value != "1,5" {
		t.Errorf("1.5 shows in German as %q", a.Value)
	}
}

// A number filter keeps its value when the focus enters and leaves it,
// or Enter is pressed on it, whatever the locale, and shows it the
// locale's way.
func TestFilterNumberKeepsItsValue(t *testing.T) {
	specs := []FilterSpec{{Label: "Min", Control: FilterNumber}}
	values := make([]any, 1)
	changes := 0
	tt := window(t, false, filterView(specs, values, &changes))
	for _, locale := range numberLocales {
		tt.SetLocale(locale)
		for _, n := range append([]any{"1.234", "1e5"}, numbers...) {
			values[0], changes = n, 0
			tt.Frame()
			tabTo(t, tt, "Min")
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			tt.Key(0, ui.KeyTab)
			tt.Frame()
			a, _ := tt.AccessByRole(ui.RoleTextField, "Min")
			if values[0] != n || changes != 0 || a.Invalid {
				t.Errorf("%s: %#v shown as %q became %#v, %d changes, %q", locale, n, a.Value, values[0], changes, a.Description)
			}
			if _, text := n.(string); text {
				continue
			}
			// Changed and typed again as it was shown, it is the same value.
			tabTo(t, tt, "Min")
			for _, typed := range []string{"7", a.Value} {
				tt.Key(ui.Ctrl, ui.KeyA)
				tt.Key(0, ui.KeyBackspace)
				tt.Type(typed)
				tt.Key(0, ui.KeyEnter)
				tt.Frame()
			}
			if values[0] != n && plainText(values[0]) != plainText(n) {
				t.Errorf("%s: %#v typed as %q became %#v", locale, n, a.Value, values[0])
			}
		}
	}
	tt.SetLocale("de")
	values[0] = 1.234
	tt.Frame()
	if a, _ := tt.AccessByRole(ui.RoleTextField, "Min"); a.Value != "1,234" {
		t.Errorf("1.234 shows in German as %q", a.Value)
	}
}

// A text filter left as it was keeps its value, blanks around it too.
func TestFilterTextKeepsItsValue(t *testing.T) {
	values := []any{" btc "}
	changes := 0
	tt := window(t, false, filterView([]FilterSpec{{Label: "Coin", Control: FilterText}}, values, &changes))
	tabTo(t, tt, "Coin")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if values[0] != " btc " || changes != 0 {
		t.Errorf("an unchanged filter bound %#v, %d changes", values[0], changes)
	}
}

// What a form is filled with and the user leaves comes back as it was:
// line breaks, blanks, and values the control can't show.
func TestFormKeepsWhatIsLeft(t *testing.T) {
	due := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	held := any("as the row has it")
	in := map[string]FormValue{
		"line": {Loaded: &held, Text: " one\r\ntwo "}, "area": {Text: "one\r\n\r\ntwo\rthree\n"}, "n": {Text: "a dozen"},
		"due": {Date: &due}, "when": {Text: "soon"}, "coin": {Text: "doge"},
	}
	ft := &formTest{spec: &FormSpec{Values: in, Fields: []FormField{
		{Name: "line", Label: "Line", Control: FormText}, {Name: "area", Label: "Area", Control: FormTextarea},
		{Name: "n", Label: "N", Control: FormNumber}, {Name: "due", Label: "Due", Control: FormDate},
		{Name: "when", Label: "When", Control: FormDate, Required: true},
		{Name: "coin", Label: "Coin", Control: FormSelect, Options: []PickerOption{{Value: "btc", Label: "BTC"}}},
	}}}
	tt := window(t, false, ft.view)
	for range 9 { // the focus goes through every field
		tt.Key(0, ui.KeyTab)
		tt.Frame()
	}
	shows(t, tt, "soon")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	got := ft.submitted(t)
	for name, v := range in {
		if g := got[name]; g.Text != v.Text || g.Loaded != v.Loaded || (g.Date == nil) != (v.Date == nil) || g.Number != nil {
			t.Errorf("%s: %+v came back as %+v", name, v, g)
		}
	}
}

// A changed field still says what the row held.
func TestFormChangedFieldKeepsLoaded(t *testing.T) {
	held := any(1.5)
	n := 1.5
	ft := &formTest{spec: &FormSpec{Values: map[string]FormValue{"n": {Text: "1.5", Number: &n, Loaded: &held}},
		Fields: []FormField{{Name: "n", Label: "N", Control: FormNumber}}}}
	tt := window(t, false, ft.view)
	tt.SetLocale("de")
	tabTo(t, tt, "N")
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("2,25")
	pressEnter(tt)
	if v := ft.submitted(t)["n"]; v.Loaded != &held || v.number() != 2.25 || v.Text != "2.25" {
		t.Errorf("submitted %+v", v)
	}
}

// What a refused save gives back fills the form with the same number, and
// a change of the user's formats writes the numbers in it anew.
func TestFormNumberRefilledAndRewritten(t *testing.T) {
	fields := []FormField{{Name: "n", Label: "N", Control: FormNumber}}
	ft := &formTest{spec: &FormSpec{Fields: fields}}
	tt := window(t, false, ft.view)
	tt.SetLocale("de")
	tabTo(t, tt, "N")
	tt.Type("1.234,5")
	pressEnter(tt)
	ft.spec = &FormSpec{Fields: fields, Values: ft.submitted(t)}
	tt.Frame()
	for _, step := range []struct{ locale, shown string }{{"de", "1234,5"}, {"en", "1234.5"}, {"fa", "۱۲۳۴٫۵"}} {
		tt.SetLocale(step.locale)
		tt.Frame()
		if a := focusable(tt, "N"); a.Value != step.shown {
			t.Errorf("%s: shows %q, want %q", step.locale, a.Value, step.shown)
		}
		tabTo(t, tt, "N")
		pressEnter(tt)
		if v := ft.submitted(t)["n"]; v.number() != 1234.5 {
			t.Errorf("%s: submitted %+v", step.locale, v)
		}
	}
	// So does one the user is still typing.
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("۲٫۷۵")
	tt.Frame()
	tt.SetLocale("de")
	tt.Frame()
	pressEnter(tt)
	if v := ft.submitted(t)["n"]; v.number() != 2.75 {
		t.Errorf("typed before the change: %+v", v)
	}
}

// Text in a date field that is no date can be replaced by a date, and
// cleared.
func TestFormDateOverText(t *testing.T) {
	ft := &formTest{}
	tt := window(t, false, ft.view)
	for _, press := range []string{"Choose a date, When", "Clear When"} {
		ft.spec = &FormSpec{Values: map[string]FormValue{"when": {Text: "soon"}}, Fields: []FormField{{Name: "when", Label: "When", Control: FormDate}}}
		tt.Frame()
		if err := tt.Click(press); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click("Save"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if v := ft.submitted(t)["when"]; v.Text != "" || (v.Date != nil) != (press != "Clear When") {
			t.Errorf("%s: %+v", press, v)
		}
	}
}

// A select shows a stored value that is none of its choices, so the user
// sees what a save keeps. It is no choice once they pick another.
func TestFormSelectShowsStoredValue(t *testing.T) {
	ft := &formTest{}
	tt := window(t, false, ft.view)
	for _, tc := range []struct {
		stored, shown string
		required      bool
		picked        string // two down from the top
	}{{"doge", "doge", false, "eth"}, {"doge", "doge", true, "eth"}} {
		ft.spec = &FormSpec{Values: map[string]FormValue{"coin": {Text: tc.stored}}, Fields: []FormField{{Name: "coin", Label: "Coin",
			Control: FormSelect, Required: tc.required, Options: []PickerOption{{Value: "btc", Label: "btc"}, {Value: "eth", Label: "eth"}}}}}
		tt.Frame()
		shows(t, tt, tc.shown)
		if a := focusable(tt, "Coin"); a.Value != tc.shown {
			t.Errorf("%q reads as %q", tc.stored, a.Value)
		}
		if tc.stored == "doge" {
			if err := tt.Click("Save"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if v := ft.submitted(t)["coin"]; v.Text != tc.stored {
				t.Errorf("left, it submitted %+v", v)
			}
		}
		choose := func(label string) {
			t.Helper()
			if err := tt.Click("Coin"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
		}
		choose("eth")
		if a := focusable(tt, "Coin"); a.Value != "eth" {
			t.Errorf("after a choice it reads as %q", a.Value)
		}
		if err := tt.Click("Coin"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if Shows(tt, tc.shown) {
			t.Errorf("%q is still a choice: %q", tc.shown, tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if err := tt.Click("Save"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if v := ft.submitted(t)["coin"]; v.Text != tc.picked {
			t.Errorf("submitted %+v, want %s", v, tc.picked)
		}
	}
}

// Editing a word leaves the text's other line breaks as they are; one the
// user types is \n.
func TestFormTextareaKeepsLineBreaks(t *testing.T) {
	ft := &formTest{spec: &FormSpec{Values: map[string]FormValue{"note": {Text: "one\r\ntwo\r\nthree\rfour"}},
		Fields: []FormField{{Name: "note", Label: "Note", Control: FormTextarea}}}}
	tt := window(t, false, ft.view)
	tabTo(t, tt, "Note")
	tt.Key(ui.Ctrl, ui.KeyEnd)
	tt.Type("s")
	tt.Key(ui.Ctrl, ui.KeyHome)
	tt.Type("the ")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v := ft.submitted(t)["note"]; v.Text != "the \none\r\ntwo\r\nthree\rfours" {
		t.Errorf("submitted %q", v.Text)
	}
}
