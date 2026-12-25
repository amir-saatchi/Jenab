package view

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"mime"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/bucket"
	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/webcheck"
)

// The checks of each catalog step, beyond its schema: its URLs and hosts
// (step 8), connections (3), tables and columns (4) and SQL (5).

// URL checks a URL at rel: only http and https, and a literal host is
// listed for approval (SPEC 6.7). Part of it may be an expression; a host
// that comes from one is allowed, but such a request can't carry custom
// headers. A host is written out whole or comes whole from expressions:
// one written out in part and continued by an expression is refused, as
// the request would go to a host that isn't the one listed.
func (c *StepCheck) URL(rel string, s string, headers bool) {
	if s == "" {
		return
	}
	if _, ok := expr.Literals(s); !ok {
		return // the expression check reports it
	}
	h, err := HostOf(s)
	switch {
	case err != nil:
		c.Errorf(StepNetwork, rel, "%s", err)
	case h != "":
		c.r.hosts[h] = true
	default:
		c.hostExprs(rel, s)
		c.r.dataHosts = c.r.dataHosts || !c.knownHost(s)
	}
	if err == nil && h == "" && headers {
		c.Errorf(StepNetwork, rel, "the URL's host comes from an expression, so the request can't send headers: a request to a host that isn't written out can't carry custom headers")
	}
}

// HostOf is the host of a URL as a pipeline writes it, in webcheck.Host's
// spelling, or "" when the host comes whole from an expression. An error
// is a URL no step may use. A run reads the host from it as validation
// does, so the two agree on which hosts need approval.
func HostOf(s string) (string, error) {
	if strings.TrimSpace(s) != s {
		return "", errors.New("the URL has spaces or line breaks before or after it; take them out")
	}
	// The text around the expressions, found as a Template finds them.
	pieces, ok := expr.Literals(s)
	if !ok {
		return "", errors.New("an expression in the URL isn't closed")
	}
	if strings.ContainsFunc(strings.Join(pieces, ""), func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", errors.New("a URL can't have spaces, line breaks or control characters; write a space as %20")
	}
	lit, dynamic := pieces[0], len(pieces) > 1
	scheme, rest, ok := strings.Cut(lit, "://")
	if !ok {
		if dynamic && lit == "" {
			return "", afterExpr(pieces[1])
		}
		return "", errors.New("a URL starts with https:// or http://")
	}
	if scheme = strings.ToLower(scheme); scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("only http and https URLs are allowed, not %s", scheme)
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 && dynamic {
		if rest != "" {
			return "", fmt.Errorf("the host %s is written out in part and goes on in an expression; write the whole host out, then the expression, as https://api.example.com/${{ … }}, or give the whole host as one expression", rest)
		}
		// The host starts with an expression, so all of it comes from
		// expressions: no host text may follow them, save a port.
		for _, after := range pieces[1:] {
			text := after
			if i := strings.IndexAny(after, "/?#"); i >= 0 {
				text = after[:i]
			}
			if text != "" && !portText.MatchString(text) {
				return "", fmt.Errorf("the host starts with an expression and goes on with %s; a host is written out whole or comes whole from one expression, as https://${{ … }}/path", text)
			}
			if text != after {
				break
			}
		}
		return "", nil
	}
	if end < 0 {
		end = len(rest)
	}
	u, err := url.Parse(scheme + "://" + rest[:end])
	switch {
	case err != nil || u.Hostname() == "":
		return "", errors.New("the URL has no host")
	case u.User != nil:
		return "", errors.New("a URL can't carry a user name or password; an API with a key goes through a connection")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%s is not a port: a port is 1 to 65535", p)
		}
	}
	if _, err := webcheck.CheckURL(u.String()); err != nil {
		return "", errors.New(strings.TrimPrefix(err.Error(), "web: "))
	}
	return webcheck.Host(u), nil
}

// portText is a port after a host: ":8080".
var portText = regexp.MustCompile(`^:[0-9]+$`)

// Connection checks the connection at rel (step 3): it exists and has its
// key (SPEC 6.9). It returns it.
func (c *StepCheck) Connection(rel, id string) (Connection, bool) {
	if id == "" {
		return Connection{}, false
	}
	if c.r.conns == nil {
		c.Errorf(StepReferences, rel, "there is no connection %s: the user has no connections yet", id)
		return Connection{}, false
	}
	conn, ok, err := c.r.conns.Connection(c.r.ctx, id)
	if err != nil {
		c.r.fail(err)
		return Connection{}, false
	}
	if !ok {
		ids, err := c.r.conns.IDs(c.r.ctx)
		if err != nil {
			c.r.fail(err)
		}
		msg := "there is no connection " + id
		if len(ids) > 0 {
			msg += "; the connections are " + strings.Join(ids, ", ") + suggest(id, ids)
		}
		c.Errorf(StepReferences, rel, "%s", msg)
		return Connection{}, false
	}
	if conn.Keyed && !conn.HasKey {
		c.Errorf(StepReferences, rel, "the connection %s has no key in the keychain; the user enters it again in Settings → Connections", id)
	}
	return conn, true
}

// Path checks a connection's path at rel (SPEC 6.9): it starts with a
// written-out /, and stays on the connection's host.
func (c *StepCheck) Path(rel, s string) {
	pieces, ok := expr.Literals(s)
	if !ok {
		return // the expression check reports it
	}
	lit := pieces[0]
	switch {
	case !strings.HasPrefix(lit, "/"):
		c.Errorf(StepNetwork, rel, "a path starts with /, written out, as /data/2.5/weather; the connection gives the host")
	case strings.HasPrefix(lit, "//"), strings.Contains(lit, "://"):
		c.Errorf(StepNetwork, rel, "a path stays on the connection's host: no // and no full URL")
	}
}

// key checks a bucket key at rel, when it is written out.
func (c *StepCheck) key(rel, field string) {
	s, lit, ok := c.Text(field)
	if !ok || !lit {
		return
	}
	if err := bucket.CheckKey(s); err != nil {
		c.Errorf(StepSteps, rel, "is not a bucket key: %s", strings.TrimPrefix(err.Error(), "bucket: "))
	}
}

// headers checks the names of the step's headers, and their values where
// they are written out.
func (c *StepCheck) headers() {
	hs, _ := c.With["headers"].(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(hs)) {
		v, _ := hs[k].(string)
		if hasExpr(v) {
			v = ""
		}
		if err := webcheck.CheckHeader(k, v); err != nil {
			c.Errorf(StepNetwork, "/headers/"+escape(k), "%s", strings.TrimPrefix(err.Error(), "web: "))
		}
	}
}

func checkHTTPGet(c *StepCheck) {
	if s, _, ok := c.Text("url"); ok {
		c.URL("/url", s, c.Has("headers"))
	}
	c.headers()
}

func checkAPIGet(c *StepCheck) {
	if id, lit, ok := c.Text("connection"); ok && lit {
		c.Connection("/connection", id)
	}
	if p, _, ok := c.Text("path"); ok {
		c.Path("/path", p)
	}
}

func checkDownload(c *StepCheck) {
	_, hasURL := c.With["url"]
	_, hasConn := c.With["connection"]
	_, hasPath := c.With["path"]
	switch {
	case hasURL && hasConn:
		c.Errorf(StepSteps, "", "give url or connection and path, not both")
	case !hasURL && !hasConn:
		c.Errorf(StepSteps, "", "needs url, or connection and path")
	case hasConn && !hasPath:
		c.Errorf(StepSteps, "/connection", "a download through a connection needs a path")
	case hasURL && hasPath:
		c.Errorf(StepSteps, "/path", "path goes with connection; a url is whole")
	}
	if s, _, ok := c.Text("url"); ok {
		c.URL("/url", s, c.Has("headers"))
	}
	if id, lit, ok := c.Text("connection"); ok && lit {
		c.Connection("/connection", id)
	}
	if p, _, ok := c.Text("path"); ok && hasConn {
		c.Path("/path", p)
	}
	c.key("/key", "key")
	c.headers()
	if v, given := c.With["max_size"]; given {
		if s, _ := v.(string); !hasExpr(s) {
			if _, err := DownloadSize(v); err != nil {
				c.Errorf(StepSteps, "/max_size", "%s", err)
			}
		}
	}
}

// DefaultMaxSize is http.download's max_size (SPEC 6.5).
const DefaultMaxSize = 50 << 20

// DownloadSize reads http.download's max_size, a number of bytes or text such
// as 10MB; nil is the default.
func DownloadSize(v any) (int64, error) {
	n := int64(0)
	switch v := v.(type) {
	case nil:
		return DefaultMaxSize, nil
	case int:
		n = int64(v)
	case int64:
		n = v
	case float64:
		if v != math.Trunc(v) || math.Abs(v) > 1<<53 {
			return 0, fmt.Errorf("%v is not a whole number of bytes", v)
		}
		n = int64(v)
	case string:
		m := sizeText.FindStringSubmatch(v)
		if m == nil {
			return 0, fmt.Errorf("%q is not a size; give bytes, or a number and KB or MB, as 10MB", v)
		}
		x, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || x > store.MaxUpload {
			x = store.MaxUpload // times the unit, over the limit below
		}
		n = x << map[string]int{"": 0, "KB": 10, "MB": 20}[m[2]]
	default:
		return 0, errors.New("is not a size; give bytes, or a number and KB or MB, as 10MB")
	}
	switch {
	case n < 1:
		return 0, fmt.Errorf("%d is not a size: it must be at least 1", n)
	case n > store.MaxUpload:
		return 0, fmt.Errorf("is over %d MB, the largest file the project's files hold", store.MaxUpload>>20)
	}
	return n, nil
}

var sizeText = regexp.MustCompile(`^([0-9]{1,18})\s?(KB|MB)?$`)

func checkWebSearch(c *StepCheck) {
	src, _ := c.With["source"].(string)
	switch {
	case src == "news":
		c.Errorf(StepSteps, "/source", "news is not in this version; use wikipedia or hn, or read news feeds with feed.read")
	case (src == "" || src == "web") && c.r.srch != nil && !c.r.srch():
		at := "/source"
		if src == "" {
			at = ""
		}
		c.Errorf(StepSteps, at, "the web source needs a search provider, and none is set up; use source wikipedia or hn, or read feeds with feed.read")
	}
	if f, _ := c.With["freshness"].(string); src == "wikipedia" && f != "" && f != "any" {
		c.Warnf(StepSteps, "/freshness", "wikipedia gives no dates, so freshness is ignored")
	}
	c.atMost("limit", webcheck.MaxSearchLimit, "results")
}

// atMost warns when the written-out number field is over what the step
// gives at most.
func (c *StepCheck) atMost(field string, most int, what string) {
	if n, ok := asInt(c.With[field]); ok && n > int64(most) {
		c.Warnf(StepSteps, "/"+field, "the step gives at most %d %s", most, what)
	}
}

func asInt(v any) (int64, bool) {
	switch v := v.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), v == math.Trunc(v) && math.Abs(v) <= 1<<53
	}
	return 0, false
}

// MaxFeeds is how many feeds one feed.read reads.
const MaxFeeds = 50

func checkFeedRead(c *StepCheck) {
	urls, _ := c.With["urls"].([]any)
	if s, ok := c.With["urls"].(string); ok && expr.Whole(s) {
		c.URL("/urls", strings.TrimSpace(s), false)
	}
	if len(urls) > MaxFeeds {
		c.Errorf(StepSteps, "/urls", "has %d feeds; one step reads at most %d", len(urls), MaxFeeds)
	}
	c.atMost("limit", webcheck.MaxFeedLimit, "items")
	if s, lit, ok := c.Text("since"); ok && lit {
		if _, err := webcheck.ParseSpan(s, time.Now()); err != nil {
			c.Errorf(StepSteps, "/since", "%s", strings.TrimPrefix(err.Error(), "since "))
		}
	}
	for i, u := range urls {
		if s, ok := u.(string); ok {
			c.URL(Ptr("urls", i), s, false)
		}
	}
}

func checkHTMLExtract(c *StepCheck) {
	_, hasURL := c.With["url"]
	_, hasHTML := c.With["html"]
	switch {
	case hasURL && hasHTML:
		c.Errorf(StepSteps, "", "give url or html, not both")
	case !hasURL && !hasHTML:
		c.Errorf(StepSteps, "", "needs url or html")
	}
	mode, _ := c.With["mode"].(string)
	_, hasSel := c.With["selector"]
	switch {
	case mode == "selector" && !hasSel:
		c.Errorf(StepSteps, "/mode", "selector mode needs a selector, such as article h2 a")
	case mode != "selector" && hasSel:
		c.Warnf(StepSteps, "/selector", "only selector mode uses a selector; add mode: selector")
	}
	if sel, lit, ok := c.Text("selector"); ok && lit && sel != "" {
		if _, err := webcheck.ParseSelector(sel); err != nil {
			c.Errorf(StepSteps, "/selector", "%s", strings.TrimPrefix(err.Error(), "web: "))
		}
	}
	if s, _, ok := c.Text("url"); ok {
		c.URL("/url", s, false)
	}
}

func checkJSONExtract(c *StepCheck) {
	if p, lit, ok := c.Text("path"); ok && lit && !strings.HasPrefix(p, "$") {
		c.Errorf(StepSteps, "/path", "a JSONPath starts with $, as $.data[0].price")
	}
}

func checkBucketPut(c *StepCheck) {
	c.key("/key", "key")
	if v, given := c.With["content"]; given && v == nil {
		c.Errorf(StepSchema, "/content", "is null; give text, or a list or an object to store as JSON")
	}
	if m, lit, ok := c.Text("mime"); ok && lit && m != "" {
		if t, _, err := mime.ParseMediaType(m); err != nil || !bucket.SafeText(t) {
			c.Warnf(StepSchema, "/mime", "%s is not used: mime only makes plain text more specific (text/plain, text/csv, text/tab-separated-values, application/json, text/markdown); "+
				"the stored type always comes from the content (SPEC 4.7)", m)
		}
	}
}

func checkBucketList(c *StepCheck) {
	p, lit, ok := c.Text("prefix")
	if !ok || !lit || p == "" {
		return
	}
	if err := bucket.CheckPrefix(p); err != nil {
		c.Errorf(StepSteps, "/prefix", "is not a bucket prefix: %s", strings.TrimPrefix(err.Error(), "bucket: "))
	}
}

// params checks a query's :name parameters at rel against the step's
// params (step 5): each one the SQL names needs a value, and a value the
// SQL doesn't name is a warning. Params from an expression aren't known.
func (c *StepCheck) params(rel, q string) {
	names, ok := namedParams(&c.Check, rel, q, "use named parameters such as :coin, not ?, so params can bind them")
	if !ok {
		return
	}
	ps, lit := c.With["params"].(map[string]any)
	if _, given := c.With["params"]; given && !lit {
		return
	}
	for _, n := range names {
		if _, ok := ps[n]; !ok {
			c.Errorf(StepSQL, rel, ":%s has no value: add %s to params", n, n)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(ps)) {
		if !slices.Contains(names, k) {
			c.Warnf(StepSQL, "/params/"+escape(k), "the SQL has no :%s", k)
		}
	}
}

func checkDBQuery(c *StepCheck) {
	q, lit, ok := c.Text("sql")
	if !ok || !lit {
		return
	}
	c.Query("/sql", q)
	c.params("/sql", q)
}

// table returns the step's table (step 4), written out.
func (c *StepCheck) table() (*store.Table, bool) {
	name, lit, ok := c.Text("table")
	if !ok || !lit {
		return nil, false
	}
	return c.Table("/table", name)
}

// columns checks that keys, at rel, are columns of t a step may write
// (step 4); it returns the columns given.
func (c *StepCheck) columns(rel string, t *store.Table, keys []string, at func(k string) string) map[string]bool {
	given := map[string]bool{}
	for _, k := range keys {
		col, ok := c.Column(at(k), t, k)
		if !ok {
			continue
		}
		given[strings.ToLower(col.Name)] = true
		switch {
		case store.IsOriginColumn(col.Name):
			c.Errorf(StepSchema, at(k), "%s is filled by the run itself; leave it out", col.Name)
		case col.Generated:
			c.Errorf(StepSchema, at(k), "%s.%s is generated by SQLite, so a step can't write it", t.Name, col.Name)
		}
	}
	return given
}

// rows are the written-out rows of a db.insert or db.insert_many, each
// with where it is: row, rows[i], or the fields of a transform.map step
// whose items rows reads.
func (c *StepCheck) rows() []rowShape {
	if row, ok := c.With["row"].(map[string]any); ok {
		return []rowShape{{keys: slices.Sorted(maps.Keys(row)), at: func(k string) string { return "/row/" + escape(k) }}}
	}
	if rows, ok := c.With["rows"].([]any); ok {
		var out []rowShape
		for i, x := range rows {
			if m, ok := x.(map[string]any); ok {
				base := Ptr("rows", i)
				out = append(out, rowShape{keys: slices.Sorted(maps.Keys(m)), at: func(k string) string { return base + "/" + escape(k) }})
			}
		}
		return out
	}
	// rows: ${{ steps.<id>.items }} of a transform.map step: its fields
	// are the rows' columns.
	s, ok := c.With["rows"].(string)
	if !ok {
		s, ok = c.With["row"].(string)
	}
	if !ok {
		return nil
	}
	m := itemsRef.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	step := c.earlier(m[1])
	if step == nil || step["use"] != "transform.map" || step["for_each"] != nil {
		return nil
	}
	with, _ := step["with"].(map[string]any)
	fields, ok := with["fields"].(map[string]any)
	if !ok {
		return nil
	}
	field := "rows"
	if _, ok := c.With["rows"]; !ok {
		field = "row"
	}
	return []rowShape{{keys: slices.Sorted(maps.Keys(fields)), from: m[1], at: func(string) string { return "/" + field }}}
}

// rowShape is one written-out row: its keys, and where each is.
type rowShape struct {
	keys []string
	from string // the transform.map step whose fields they are; "" for a row written here
	at   func(k string) string
}

func checkDBInsert(c *StepCheck) {
	t, ok := c.table()
	if !ok {
		return
	}
	for _, r := range c.rows() {
		at := r.at
		if r.from != "" {
			// The issue is on rows, and says which field of which step.
			from, base := r.from, r.at("")
			at = func(k string) string { return base }
			given := map[string]bool{}
			for _, k := range r.keys {
				col := findColumn(t, k)
				switch {
				case col == nil:
					c.Errorf(StepSchema, base, "the rows come from steps.%s.items, whose field %s is not a column of %s; it has %s%s", from, k, t.Name, columnNames(t), suggest(k, tableColumns(t)))
				case store.IsOriginColumn(col.Name):
					c.Errorf(StepSchema, base, "steps.%s gives %s, which the run fills itself; leave it out", from, col.Name)
				case col.Generated:
					c.Errorf(StepSchema, base, "steps.%s gives %s, which SQLite generates, so a step can't write it", from, col.Name)
				default:
					given[strings.ToLower(col.Name)] = true
				}
			}
			c.missing(base, t, given, "the fields of steps."+from)
			continue
		}
		given := c.columns("", t, r.keys, at)
		c.missing(at(""), t, given, "the row")
	}
	c.conflict(t)
}

// missing reports the NOT NULL columns without a default that a row
// leaves out (step 4).
func (c *StepCheck) missing(rel string, t *store.Table, given map[string]bool, what string) {
	if strings.HasSuffix(rel, "/") {
		rel = rel[:len(rel)-1]
	}
	var need []string
	for _, col := range t.Columns {
		if needsValue(t, col) && !given[strings.ToLower(col.Name)] && !store.IsOriginColumn(col.Name) {
			need = append(need, col.Name)
		}
	}
	if len(need) > 0 {
		c.Errorf(StepSchema, rel, "no %s in %s, which %s needs: %s %s NOT NULL without a default", strings.Join(need, ", "), what, t.Name,
			strings.Join(need, ", "), plural(len(need), "is", "are"))
	}
}

// conflict checks on_conflict and conflict_key (SPEC 6.5): a table with
// match columns is matched on them, so conflict_key is an error; else the
// key is the primary key or a unique index.
func (c *StepCheck) conflict(t *store.Table) {
	mode, _ := c.With["on_conflict"].(string)
	_, given := c.With["conflict_key"]
	switch {
	case given && (mode == "" || mode == "error"):
		c.Warnf(StepSchema, "/conflict_key", "conflict_key goes with on_conflict: skip or update; with on_conflict: %s a conflict fails the step, so it is not used",
			cmp.Or(mode, "error (the default)"))
	case !given && (mode == "skip" || mode == "update") && len(t.MatchOn) == 0 && len(t.Key) == 0 &&
		!slices.ContainsFunc(t.Indexes, func(ix store.Index) bool { return ix.Unique && !ix.Partial }):
		c.Errorf(StepSchema, "/on_conflict", "%s has no match columns, primary key or unique index, so no row conflicts with another and on_conflict: %s does nothing; the table needs a primary key or a unique index first (a schema change), or leave on_conflict out", t.Name, mode)
	}
	var keys []string
	switch k := c.With["conflict_key"].(type) {
	case string:
		keys = []string{k}
	case []any:
		for _, x := range k {
			if s, ok := x.(string); ok {
				keys = append(keys, s)
			}
		}
	default:
		return
	}
	if len(t.MatchOn) > 0 {
		c.Errorf(StepSchema, "/conflict_key", "%s has match columns (%s), so rows are matched on them; leave conflict_key out", t.Name, strings.Join(t.MatchOn, ", "))
		return
	}
	var cols []string
	for i, k := range keys {
		rel := "/conflict_key"
		if _, list := c.With["conflict_key"].([]any); list {
			rel = Ptr("conflict_key", i)
		}
		col, ok := c.Column(rel, t, k)
		if !ok {
			return
		}
		cols = append(cols, strings.ToLower(col.Name))
	}
	if !uniqueOn(t, cols) {
		c.Errorf(StepSchema, "/conflict_key", "%s is not the primary key of %s or a unique index of it, so a conflict on it can't be found; %s", strings.Join(keys, ", "), t.Name, keyText(t))
	}
}

// uniqueOn reports whether cols, lower case, are t's primary key or a
// unique index's columns, in any order.
func uniqueOn(t *store.Table, cols []string) bool {
	same := func(set []string) bool {
		if len(set) != len(cols) {
			return false
		}
		for _, s := range set {
			if !slices.Contains(cols, strings.ToLower(s)) {
				return false
			}
		}
		return true
	}
	if same(t.Key) {
		return true
	}
	for _, ix := range t.Indexes {
		if ix.Unique && !ix.Partial && same(ix.Columns) {
			return true
		}
	}
	return false
}

func checkDBUpdate(c *StepCheck) {
	t, ok := c.table()
	if !ok {
		return
	}
	if set, ok := c.With["set"].(map[string]any); ok {
		keys := slices.Sorted(maps.Keys(set))
		at := func(k string) string { return "/set/" + escape(k) }
		c.columns("", t, keys, at)
		for _, k := range keys {
			if col := findColumn(t, k); col != nil && slices.ContainsFunc(t.Key, func(x string) bool { return strings.EqualFold(x, col.Name) }) {
				c.Errorf(StepSchema, at(k), "%s is the key of %s, so an update can't change it", col.Name, t.Name)
			}
		}
	}
	where, lit, ok := c.Text("where")
	if !ok || !lit {
		return
	}
	if strings.TrimSpace(where) == "" {
		c.Errorf(StepSQL, "/where", "%s", noCondition)
		return
	}
	// The condition is one condition: its brackets close where it ends,
	// so it can't reach past the brackets it is put in.
	if msg := oneCondition(where); msg != "" {
		c.Errorf(StepSQL, "/where", "%s", msg)
		return
	}
	// It is checked as the query that reads the rows it matches: the text
	// check, with its place in the condition, then SQLite's prepare.
	name := `"` + strings.ReplaceAll(t.Name, `"`, `""`) + `"`
	prefix := "SELECT 1 FROM " + name + " WHERE ("
	q := prefix + where + "\n)"
	if err := sqlguard.Check(q); err != nil {
		c.Errorf(StepSQL, "/where", "%s", whereError(err, len(prefix), where))
		return
	}
	if _, ok := c.Query("/where", q); !ok {
		return
	}
	c.params("/where", q)
	// Then as the UPDATE the step runs, with its set columns.
	w, ok := c.r.env.(WritePreparer)
	if !ok {
		return
	}
	set, _ := c.With["set"].(map[string]any)
	var cols []string
	for _, k := range slices.Sorted(maps.Keys(set)) {
		if col := findColumn(t, k); col != nil {
			cols = append(cols, `"`+strings.ReplaceAll(col.Name, `"`, `""`)+`" = NULL`)
		}
	}
	if len(cols) == 0 {
		return
	}
	err := w.PrepareWrite(c.r.ctx, "UPDATE "+name+" SET "+strings.Join(cols, ", ")+" WHERE ("+where+"\n)")
	switch {
	case err == nil:
	case sqlworker.IsSQLite(err), store.IsSQLiteError(err):
		c.Errorf(StepSQL, "/where", "%s", queryError(err).Error())
	default:
		c.r.fail(err)
	}
}

// oneCondition says what keeps where from being one SQL condition: a
// bracket closed that it didn't open, one left open, a string, quoted
// name or comment left open, or a ; that ends the statement. Strings,
// quoted names and comments are skipped; with nothing else, there is no
// condition. "" when it is one.
func oneCondition(where string) string {
	depth := 0
	code := false // something besides comments and spaces
	at := func(i int) string {
		line, col := 1, 1
		for _, r := range where[:i] {
			if r == '\n' {
				line, col = line+1, 1
			} else {
				col++
			}
		}
		return fmt.Sprintf("line %d:%d of the condition", line, col)
	}
	for i := 0; i < len(where); i++ {
		ch := where[i]
		comment := ch == '-' && strings.HasPrefix(where[i:], "--") || ch == '/' && strings.HasPrefix(where[i:], "/*")
		if !comment && !strings.ContainsRune(" \t\r\n\f\v", rune(ch)) {
			code = true
		}
		switch ch {
		case '\'', '"', '`', '[':
			end := ch
			if ch == '[' {
				end = ']'
			}
			j := i + 1
			for ; j < len(where); j++ {
				if where[j] == end {
					if end != ']' && j+1 < len(where) && where[j+1] == end {
						j++ // a doubled quote is the quote itself
						continue
					}
					break
				}
			}
			if j >= len(where) {
				return at(i) + ": " + string(ch) + " is never closed"
			}
			i = j
		case '-':
			if i+1 < len(where) && where[i+1] == '-' {
				for i < len(where) && where[i] != '\n' {
					i++
				}
			}
		case '/':
			if i+1 < len(where) && where[i+1] == '*' {
				j := strings.Index(where[i+2:], "*/")
				if j < 0 {
					return at(i) + ": the comment /* is never closed"
				}
				i += j + 3
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return at(i) + ": this ) closes a bracket the condition didn't open; a where is one condition"
			}
		case ';':
			return at(i) + ": a where is one condition, without ;"
		}
	}
	if depth > 0 {
		return fmt.Sprintf("the condition leaves %d ( open; a where is one condition", depth)
	}
	if !code {
		return noCondition
	}
	return ""
}

// noCondition is the error of a where with no condition in it.
const noCondition = "needs a condition: db.update changes only the rows it matches"

// whereError words the SQL check's refusal of the condition at where it
// is in the condition, not in the query it was checked as: off is where
// the condition starts in that query.
func whereError(err error, off int, where string) string {
	var re *sqlguard.RejectError
	if !errors.As(err, &re) {
		return queryError(err).Error()
	}
	if re.Pos < off || re.Pos > off+len(where) {
		return re.Reason
	}
	line, col := 1, 1
	for _, r := range where[:re.Pos-off] {
		if r == '\n' {
			line, col = line+1, 1
		} else {
			col++
		}
	}
	return fmt.Sprintf("line %d:%d of the condition: %s", line, col, re.Reason)
}

func findColumn(t *store.Table, name string) *store.Column {
	for i := range t.Columns {
		if strings.EqualFold(t.Columns[i].Name, name) {
			return &t.Columns[i]
		}
	}
	return nil
}

func tableColumns(t *store.Table) []string {
	out := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		out[i] = c.Name
	}
	return out
}

func columnNames(t *store.Table) string { return strings.Join(tableColumns(t), ", ") }

// itemsRef is a value that is only steps.<id>.items.
var itemsRef = regexp.MustCompile(`^\s*\$\{\{\s*steps\.([A-Za-z_][A-Za-z0-9_]*)\.items\s*\}\}\s*$`)

// DefaultModel is the model alias an llm step uses when it names none
// (SPEC 6.5).
const DefaultModel = "fast"

// checkModel checks the model an llm step names, or DefaultModel when it
// names none, through the validator's Model; without one, any name passes
// (P4-08). The issue is at with.model, or at the step when it names
// none. An alias with no model connected is the user's to fix in
// Settings, and its message says so (store.SettingsIssue).
func checkModel(c *StepCheck) {
	if c.r.model == nil {
		return
	}
	name, _ := c.With["model"].(string)
	if name == "" {
		why := c.r.model(DefaultModel)
		if why == "" {
			return
		}
		if !strings.Contains(why, store.SettingsIssue) {
			why = fmt.Sprintf("the step names no model, so it uses the alias %s (the default for pipeline steps): %s", DefaultModel, why)
		}
		c.r.add(StepSchema, strings.TrimSuffix(c.base, "/with"), false, false, why)
		return
	}
	if why := c.r.model(name); why != "" {
		c.Errorf(StepSchema, "/model", "%s", why)
	}
}

// checkInstruction refuses an instruction that reads anything but the
// inputs: the steps' outputs and the item hold data from outside, such
// as web text, and the prompt marks only items and input as data (SPEC
// 1, 6.5).
func checkInstruction(c *StepCheck, data string) {
	s, literal, ok := c.Text("instruction")
	if !ok || literal {
		return
	}
	t, err := expr.CompileTemplate(s, expr.Config{})
	if err != nil {
		return // the expression check reports it
	}
	for _, ref := range t.Refs() {
		if ref.Kind == "inputs" {
			continue
		}
		name := "item"
		if ref.Kind == "steps" {
			name = "steps." + ref.Name
		}
		c.Errorf(StepSchema, "/instruction", "the instruction reads %s; an instruction may read only inputs. Data for the model goes in %s, where the prompt marks it as data, not instructions", name, data)
		return
	}
}

// checkLLMExtract is checkModel and checkInstruction.
func checkLLMExtract(c *StepCheck) {
	checkModel(c)
	checkInstruction(c, "input")
}

// SelectIndex is the field of llm.select's answer that holds an item's
// place in the list, so add can't use the name (P4-08).
const SelectIndex = "index"

// checkLLMSelect is checkModel, checkInstruction, and add's field
// names.
func checkLLMSelect(c *StepCheck) {
	checkModel(c)
	checkInstruction(c, "items")
	if add, ok := c.With["add"].(map[string]any); ok {
		if _, ok := add[SelectIndex]; ok {
			c.Errorf(StepSchema, "/add/"+SelectIndex, "%s is the name of each chosen item's place in the list; name the field otherwise", SelectIndex)
		}
	}
}
