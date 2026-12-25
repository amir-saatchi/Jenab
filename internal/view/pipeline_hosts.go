package view

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The hosts a pipeline writes out where an expression can make them a
// request's host (SPEC 6.7): "https://a.example/x" in an expression, a
// for_each list, an input's default or an earlier step's data. While every
// URL field has its host written out, no other text can become one and
// only those hosts are listed. Once a URL's host comes from an expression,
// so is the host of every URL in the texts that can reach a later step.
// Left out are the fields a step keeps to itself (StepType.Aside), so a
// link in a notification or an LLM's instructions asks for nothing.
//
// A pipeline can still hide a host by building its URL from pieces in
// several steps. 6.7 allows a host that comes from an expression, so that
// can't be closed here.

// hostExprs checks the URL s, whose host comes from an expression, at rel:
// the expression may write out whole URLs, but no scheme or host on its
// own, as those can't be listed for approval. It lists the URLs' hosts, and
// notes a host after an expression that may give the scheme (bareNames).
func (c *StepCheck) hostExprs(rel, s string) {
	pieces, _ := expr.Literals(s)
	parts := expr.Parts(s)
	c.r.hostExpr = true
	whole := pieces[0] == "" // the first expression has the scheme too
	c.r.bareExpr = c.r.bareExpr || !whole
	if whole {
		c.r.bareNames(s)
	}
	for i, p := range parts {
		after := pieces[i+1]
		for _, t := range p.Texts {
			var msg string
			switch {
			case !whole:
				msg = writtenHost(t)
			case i == 0 && !t.Arg && !t.Joined:
				msg = writtenScheme(t, t.Goes || after != "" || len(parts) > 1, t.Goes || after == "" && len(parts) > 1 || after != "" && !strings.ContainsAny(after[:1], "/?#"))
			}
			if msg != "" {
				c.Errorf(StepNetwork, rel, "%s", msg)
				return
			}
			c.r.listURLs(t.Value, false)
		}
		for _, ref := range p.Refs {
			if ref.Kind == "inputs" {
				c.r.hostRefs[ref.Name] = true
			} else {
				c.r.hostStep = true
			}
		}
		if !whole {
			for _, ref := range p.Refs {
				if ref.Kind == "inputs" {
					c.r.hostInputs[ref.Name] = true
				}
			}
			if from, h := c.bareSource(p.Refs); h != "" {
				c.Errorf(StepNetwork, rel, "the URL's host comes from %s, where the pipeline writes %s; write the whole URL there, as https://%s/, and start this URL with the expression, so that the host can be listed for approval", from, h, urlHost(h))
				return
			}
		}
		if strings.ContainsAny(after, "/?#") {
			return // what follows is the path
		}
	}
}

// knownHost reports whether the pipeline writes out every host that the URL
// s can have, in the expression s starts with or in the step's for_each
// list. It knows these plain cases; any other host counts as one from data.
func (c *StepCheck) knownHost(s string) bool {
	pieces, _ := expr.Literals(s)
	starts, ok := expr.Starts(s)
	if !ok || pieces[0] != "" {
		return false
	}
	const more = "${{ x }}"
	rest := strings.Join(pieces[1:], more)
	for _, st := range starts {
		texts, after := []string{st.Text}, rest
		if st.Item {
			if texts, ok = c.itemTexts(st.Field); !ok {
				return false
			}
		}
		if st.Goes {
			after = more + rest
		}
		for _, t := range texts {
			h, err := HostOf(t)
			if err != nil || h == "" {
				return false
			}
			if whole, err := HostOf(t + after); err != nil || whole != h {
				return false // what follows changes the host
			}
			c.r.hosts[h] = true
		}
	}
	return true
}

// itemTexts are the texts that item, or its field, is in the step's
// for_each, or false when that isn't a list with a text in each place.
func (c *StepCheck) itemTexts(field string) ([]string, bool) {
	if c.Step == nil {
		return nil, false
	}
	list, ok := c.Step.ForEach.([]any)
	out := make([]string, len(list))
	for i := 0; ok && i < len(list); i++ {
		v := list[i]
		if field != "" {
			m, _ := v.(map[string]any)
			v = m[field]
		}
		out[i], ok = v.(string)
	}
	return out, ok
}

// writtenHost says what is wrong with t in the expression of
// https://${{ … }}: it writes out the host or a part of it. "" is nothing.
func writtenHost(t expr.Text) string {
	if strings.ContainsAny(t.Before, "/?#") {
		return "" // past the host
	}
	h := t.Value
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if h == "" || portText.MatchString(h) || t.Arg && bareHost(h) == "" {
		return ""
	}
	return fmt.Sprintf("the expression writes out %q as the host or a part of it; write the whole URL out, as https://a.example/path, or whole URLs as the expression's texts, so that the host can be listed for approval", h)
}

// writtenScheme says what is wrong with t at the start of a URL that is an
// expression: it writes out the scheme alone, or a host that goes on.
// more says the URL has anything after t, open that it goes on without a
// slash.
func writtenScheme(t expr.Text, more, open bool) string {
	switch m := urlStart.FindStringSubmatch(t.Value); {
	case more && schemeText.MatchString(t.Value):
		return fmt.Sprintf("the expression writes out %q without the host; write https:// before the expression, as https://${{ … }}/path, or the whole URL in it", t.Value)
	case open && m != nil:
		return fmt.Sprintf("the expression writes out the host %q and goes on right after it, which may change the host; end the host with a slash, as https://a.example/", m[1])
	}
	return ""
}

var (
	schemeText = regexp.MustCompile(`(?i)^\s*https?(:/{0,2})?\s*$`)
	schemeEnd  = regexp.MustCompile(`(?i)https?://$`)
	urlStart   = regexp.MustCompile(`(?i)^\s*https?://([^/?#]*)$`)
	// urlText finds a URL's host in a text, port and all.
	urlText = regexp.MustCompile("(?i)https?://(\\[[^\\]\\s]*\\](?::[0-9]+)?|[^\\s/?#\"'<>\\\\`,;|(){}\\[\\]]+)")
	// bareText is a host as HostOf spells it that is written as one: a word
	// alone, but for localhost, isn't.
	bareText = regexp.MustCompile(`^(?:localhost|[\p{L}\p{N}_-]+(?:\.[\p{L}\p{N}_-]+)+|[0-9a-f:]*:[0-9a-f:.]*)$`)
)

// bareHost is the host that s is or starts with, as a.example/feed, where
// it isn't a URL; "" for none. It reads s as https://${{ … }} would, so
// other spellings of a host, as an address in brackets or a name with a
// full-width dot, give that host.
func bareHost(s string) string {
	s = strings.TrimLeft(strings.TrimSpace(s), ":/")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	h, err := HostOf("https://" + s)
	if err != nil || !bareText.MatchString(h) {
		return ""
	}
	return h
}

// urlHost is the host h as a URL has it: an IPv6 address in brackets.
func urlHost(h string) string {
	if strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

// bareSource finds a host written out in what refs read, an input's
// default or the step's for_each, and names where.
func (c *StepCheck) bareSource(refs []expr.Ref) (from, host string) {
	find := func(v any) string {
		h := ""
		eachText(v, func(s string) {
			if h == "" {
				h = bareIn(s)
			}
		})
		return h
	}
	for _, r := range refs {
		switch {
		case r.Kind == "inputs" && c.Pipeline != nil:
			from, host = "inputs."+r.Name, find(c.Pipeline.Inputs[r.Name].Default)
		case r.Kind == "item" && c.Step != nil:
			from, host = "for_each", find(c.Step.ForEach)
		}
		if host != "" {
			return from, host
		}
	}
	return "", ""
}

// bareIn is a host the string s writes out bare, itself or in one of its
// expressions; "" for none.
func bareIn(s string) string {
	if !hasExpr(s) {
		return bareHost(s)
	}
	for _, p := range expr.Parts(s) {
		for _, t := range p.Texts {
			if h := bareHost(t.Value); h != "" && !t.Joined && !t.Goes {
				return h
			}
		}
	}
	return ""
}

// eachText calls f with every text in the config value v.
func eachText(v any, f func(string)) {
	switch v := v.(type) {
	case string:
		f(v)
	case []any:
		for _, x := range v {
			eachText(x, f)
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			eachText(v[k], f)
		}
	}
}

// listURLs lists the host of each URL in s, a text written out. goes says
// an expression follows it.
func (r *run) listURLs(s string, goes bool) {
	for _, m := range urlText.FindAllStringSubmatchIndex(s, -1) {
		h := s[m[2]:m[3]]
		if goes && m[3] == len(s) && strings.ContainsAny(h[len(h)-1:], ".-@") {
			continue // https://www.${{ … }}: not a host yet
		}
		if h, err := HostOf("https://" + h); err == nil && h != "" {
			r.hosts[h] = true
		}
	}
}

// writtenHosts lists the hosts p writes out in the texts that can reach a
// URL whose host comes from an expression.
func (r *run) writtenHosts(p *Pipeline) {
	if !r.hostExpr {
		return
	}
	add := func(s string, sql bool) {
		pieces, ok := expr.Literals(s)
		if !ok {
			return
		}
		for i, piece := range pieces {
			goes := i < len(pieces)-1
			r.listURLs(piece, goes)
			r.bareExpr = r.bareExpr || schemeEnd.MatchString(piece)
		}
		for _, part := range expr.Parts(s) {
			for _, ref := range part.Refs {
				if ref.Kind == "inputs" {
					r.readInputs[ref.Name] = true
				}
			}
			for _, t := range part.Texts {
				r.listURLs(t.Value, t.Goes)
				r.bareExpr = r.bareExpr || schemeEnd.MatchString(t.Value)
			}
		}
		// A name in SQL is mostly one it compares with.
		if !sql {
			r.bareNames(s)
		}
	}
	text := func(s string) { add(s, false) }
	for _, in := range p.Inputs {
		eachText(in.Default, text)
	}
	for _, st := range p.Steps {
		eachText(st.ForEach, text)
		t := r.cat.get(st.Use)
		for k, v := range st.With {
			if t != nil && slices.Contains(t.Aside, k) {
				continue
			}
			sql := st.Use == "db.query" && k == "sql" || st.Use == "db.update" && k == "where"
			eachText(v, func(s string) { add(s, sql) })
		}
	}
	if !r.bareExpr { // no text puts a name behind a scheme
		maps.DeleteFunc(r.bare, func(_ string, after bool) bool { return !after })
	}
}

// bareNames notes the hosts that s writes out without a scheme, for the
// run: it refuses one that isn't approved only when it really is a
// request's host, so data.json in ${{ inputs.base }}data.json does no harm.
// A name after an expression counts in any case, as the expression may
// give the scheme.
func (r *run) bareNames(s string) {
	add := func(text string, after bool) {
		if h := bareHost(text); h != "" {
			r.bare[h] = r.bare[h] || after
		}
	}
	// past says that text ends a URL's host, so what follows is its path.
	past := func(text string) bool { return strings.ContainsAny(schemeEnd.ReplaceAllString(text, ""), "/?#") }
	pieces, _ := expr.Literals(s)
	parts := expr.Parts(s)
	for i, piece := range pieces {
		add(piece, i > 0)
		if past(piece) || i == len(parts) {
			return
		}
		for _, t := range parts[i].Texts {
			if !past(t.Before) {
				add(t.Value, i > 0 || piece != "" || t.Joined || t.Arg)
			}
		}
	}
}

// formHosts lists the hosts that the form f writes out for the inputs of
// the pipeline src it runs: in a field's default, a listed option or an
// options query. They are listed as those in the pipeline's own texts are,
// so only when a URL's host there comes from an expression. A host without
// a scheme counts in a field whose input is the host of https://${{ … }}.
// What the user types is theirs, and a button or an action gives no input.
//
// A file field can't give a host: its value is its prefix and the file's
// name, and the form shows only the name. So one is refused on an input
// that is a URL's host. On an input that may get there, by a URL, or by a
// list or a step when a URL's host comes from one, its prefix must be a
// folder that isn't like a host: the file's name could complete any other,
// as evil. and test.
func (c *Check) formHosts(f *Form, src string) {
	r := c.r
	texts := func(find func(field, s string)) {
		for _, fd := range f.Fields {
			text := func(s string) { find(fd.Field, s) }
			eachText(fd.Default, text)
			if fd.Options != nil {
				eachText(fd.Options.List, text)
				text(fd.Options.Query)
			}
		}
	}
	// Most forms write out no host, and then the pipeline isn't checked.
	some := slices.ContainsFunc(f.Fields, func(fd FormField) bool { return fd.Control == "file" })
	texts(func(_, s string) { some = some || urlText.MatchString(s) || bareHost(s) != "" })
	if !some {
		return
	}
	p := r.other(store.KindPipeline)
	p.old = true
	d, ok := p.load([]byte(src))
	if !ok {
		return
	}
	p.pipeline(d.value)
	if p.err != nil {
		r.fail(p.err)
		return
	}
	if !p.hostExpr {
		return
	}
	for i, fd := range f.Fields {
		if fd.Control != "file" {
			continue
		}
		h := bareHost(fd.Prefix)
		may := p.hostRefs[fd.Field] || p.hostStep && p.readInputs[fd.Field]
		switch {
		case p.hostInputs[fd.Field]:
			c.Errorf(StepReferences, Ptr("fields", i, "control"), "the pipeline %s takes a URL's host from the input %s, which a file field can't give; use a text or select field", f.Submit.Pipeline, fd.Field)
		case may && !strings.Contains(fd.Prefix, "/"):
			c.Errorf(StepReferences, Ptr("fields", i, "prefix"), "has no slash, so the file's name goes on right after it, and the input %s may become a URL's host in the pipeline %s, while the form shows only the file's name; use a folder without a dot in its first part, as uploads/", fd.Field, f.Submit.Pipeline)
		case may && h != "":
			c.Errorf(StepReferences, Ptr("fields", i, "prefix"), "starts with what may be a host, %s, and the input %s may become a URL's host in the pipeline %s, while the form shows only the file's name; use a prefix without a dot in its first part, as uploads/", h, fd.Field, f.Submit.Pipeline)
		}
	}
	texts(func(field, s string) {
		r.listURLs(s, false)
		if h := bareHost(s); h != "" && p.hostInputs[field] {
			r.hosts[h] = true
		}
	})
}

// afterExpr checks the text right after the expression a URL starts with:
// it can't write out the rest of a scheme, as ://a.example would. A whole
// host with its port, as a.example:8443, is bareNames'.
func afterExpr(s string) error {
	text := s
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		text = s[:i]
	}
	if strings.HasPrefix(s, "//") || strings.Contains(text, ":") && !portText.MatchString(text) && bareHost(text) == "" {
		return errors.New("the URL starts with an expression and goes on with the rest of a scheme; write https:// out before the expression, or the whole URL without it")
	}
	return nil
}

// InputHosts are the hosts that inputs, given to a run of the pipeline src
// by someone other than the user, write out, as URLs or bare. They count
// only when a URL's host comes from an expression, and only in the inputs
// that can get there: those the URL names, and, when it takes its host from
// a for_each or an earlier step, those that a for_each or a step reads for
// more than itself (StepType.Aside). The run takes a host from there as
// data and asks nobody. As in the pipeline itself, a host that an
// expression puts together from pieces isn't found.
func (v *Validator) InputHosts(ctx context.Context, src string, inputs map[string]any) ([]string, error) {
	some := false
	eachText(inputs, func(s string) { some = some || len(hostsIn(s)) > 0 })
	if !some {
		return nil, nil
	}
	r := v.newRun(ctx, store.KindPipeline)
	d, ok := r.load([]byte(src))
	if !ok {
		return nil, nil
	}
	r.pipeline(d.value)
	if r.err != nil || !r.hostExpr {
		return nil, r.err
	}
	r.hosts = map[string]bool{}
	for name, x := range inputs {
		if !r.hostRefs[name] && !(r.hostStep && r.readInputs[name]) {
			continue
		}
		eachText(x, func(s string) {
			for _, h := range hostsIn(s) {
				r.hosts[h] = true
			}
		})
	}
	return slices.Sorted(maps.Keys(r.hosts)), nil
}

// hostsIn are the hosts written in s, in URLs or bare, also in a list or a
// sentence. A word that isn't a host as it stands is split at its signs.
func hostsIn(s string) []string {
	var out []string
	add := func(w string, url bool) bool {
		w = strings.TrimRight(w, ".!?:")
		h := bareHost(w)
		if h == "" && url { // a URL's host can be a word alone
			if i := strings.IndexAny(w, "/?#"); i >= 0 {
				w = w[:i]
			}
			if name, err := HostOf("https://" + w); err == nil && wordHost.MatchString(name) {
				h = name
			}
		}
		if h != "" {
			out = append(out, h)
		}
		return h != ""
	}
	for _, w := range strings.FieldsFunc(s, splitsWords) {
		for i, w := range schemes.Split(w, -1) {
			if add(w, i > 0) {
				continue
			}
			for _, a := range bracketed.FindAllString(w, -1) {
				add(a, false)
			}
			for j, x := range strings.FieldsFunc(bracketed.ReplaceAllString(w, " "), splitsHosts) {
				// What follows the scheme is a URL's host, also before a sign.
				if !add(x, i > 0 && j == 0 && strings.HasPrefix(w, x)) {
					for _, w := range strings.FieldsFunc(x, func(c rune) bool { return c == ':' || c == '@' }) {
						add(w, false)
					}
				}
			}
		}
	}
	return out
}

var (
	schemes  = regexp.MustCompile(`(?i)https?://`)
	wordHost = regexp.MustCompile(`^[\p{L}\p{N}_-]+$`)
	// bracketed is an IPv6 address as a URL has it, with its port.
	bracketed = regexp.MustCompile(`\[[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*\](?::[0-9]+)?`)
)

// splitsWords reports whether c ends a word: a space, a sign that no host
// has, or punctuation of another script, such as the Arabic comma, which a
// name would else take in. Left are the full-width dots, which are dots in
// a host, and the few signs that names may have.
func splitsWords(c rune) bool {
	return unicode.IsSpace(c) || strings.ContainsRune(",;|\"'`<>(){}=", c) ||
		c > unicode.MaxASCII && unicode.IsPunct(c) && !strings.ContainsRune("\u3002\uff0e\uff61\u00b7\u30fb\u05f3\u05f4", c)
}

// splitsHosts is splitsWords for a word that isn't a host: every sign that
// can't be in a host, its port or its path splits it.
func splitsHosts(c rune) bool {
	return unicode.IsSpace(c) || (unicode.IsPunct(c) || unicode.IsSymbol(c)) && !strings.ContainsRune(".-_:/@%\u3002\uff0e\uff61", c)
}
