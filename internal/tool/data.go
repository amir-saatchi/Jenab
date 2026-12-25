package tool

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Data tools (SPEC 8.1): query, describe_table and insert. query runs the
// agent's SQL through the guard (2.2); insert writes through the typed
// Insert with the change log (2.5), so Undo turn reverts it.

// Limits of the data tools (SPEC 8.1).
const (
	// QueryRows and QueryTokens bound the rows a query shows; a result
	// over either is stored with a preview of its first rows (3.7).
	QueryRows   = 200
	QueryTokens = 4000
	// queryKeep is the most rows a stored result holds; the 8 MiB of
	// AgentQuery bound it too.
	queryKeep = 10_000
	// InsertRows is the most rows an insert takes.
	InsertRows = 50
	// maxFieldErrors is the most errors an insert lists.
	maxFieldErrors = 50
)

// DataTools are the data tools.
func DataTools() []Tool { return []Tool{queryTool(), describeTable(), insertTool()} }

type queryArgs struct {
	SQL    string                     `json:"sql"`
	Params map[string]json.RawMessage `json:"params"`
}

func queryTool() Tool {
	return Func(Spec{
		Name: "query",
		Description: "Run one read-only SQLite query (SELECT, WITH or VALUES) on the project's tables. " +
			"The project card lists the tables and, for the tables it shows, their columns and keys; " +
			"use describe_table for a table it names without columns. sqlite_schema and Jenab's own tables can't be queried. " +
			"Returns up to 200 rows or 4,000 tokens and the total row count; a larger result comes as a preview " +
			"and a ref, read on with read_ref or search_ref.",
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"sql": {"type": "string", "minLength": 1, "description": "One SQLite query, without a trailing semicolon."},
				"params": {"type": "object", "description": "Values for the query's parameters by name, such as {\"coin\": \"BTC\"} for :coin, or by number, such as {\"1\": 5} for ?1. A bare ? takes the number after the one before it, so in SELECT :c, ? the ? is ?2."}
			},
			"required": ["sql"],
			"additionalProperties": false
		}`),
		Effects: ReadsDB,
		Areas:   Tables,
		When:    WhenTables,
		// The query's own 10 s, and up to 30 s for a worker to start (2.2).
		Timeout: 45 * time.Second,
	}, runQuery)
}

func runQuery(ctx context.Context, env *Env, a queryArgs) (Result, error) {
	args, err := queryParams(a.SQL, a.Params)
	if err != nil {
		return Result{}, err
	}
	rows, err := env.Project.DB.AgentQuery(ctx, a.SQL, args, queryKeep)
	if err != nil {
		return Result{}, queryError(ctx, env, err)
	}
	return queryResult(rows, env.PreviewTokens), nil
}

// queryParams matches the params object to the query's own parameters
// (sqlguard.Params), so no value binds to the wrong place: ?N, and a bare
// ? that SQLite numbers N (the number after the parameter before it), take
// "N", and :name, @name and $name take "name", with or without the prefix. A parameter without a value, a key the query has no parameter
// for, and two keys for one parameter are errors. A query layer 1 refuses
// gets no arguments; AgentQuery says why it is refused.
func queryParams(q string, ps map[string]json.RawMessage) ([]any, error) {
	want, err := sqlguard.Params(q)
	if err != nil {
		return nil, nil
	}
	given := make([]string, 0, len(ps))
	for k := range ps {
		given = append(given, k)
	}
	slices.Sort(given)
	keys := map[string]string{} // the parameter a key names → the key
	for _, k := range given {
		p := paramKey(k)
		if p == "" {
			return nil, Errorf("params: %q is not a parameter's name or number", k)
		}
		if other, ok := keys[p]; ok {
			return nil, Errorf("params: %q and %q are the same parameter; give it once", other, k)
		}
		keys[p] = k
	}
	var pos, named []any
	var missing, labels []string
	used := map[string]bool{}
	for _, p := range want {
		key, label := strconv.Itoa(p.Number), "?"+strconv.Itoa(p.Number)
		if p.Name != "" {
			key, label = p.Name[1:], p.Name
		}
		labels = append(labels, label)
		k, ok := keys[key]
		if !ok {
			missing = append(missing, label)
			continue
		}
		v, err := paramValue(k, ps[k])
		if err != nil {
			return nil, err
		}
		if p.Name == "" {
			for len(pos) < p.Number {
				pos = append(pos, nil)
			}
			pos[p.Number-1] = v
		} else if !used[key] { // :a and @a are two parameters with one name
			named = append(named, sql.Named(key, v))
		}
		used[key] = true
	}
	if len(missing) > 0 {
		return nil, Errorf("params has no value for %s; give each of the query's parameters a value", strings.Join(missing, ", "))
	}
	for _, k := range given {
		if p := paramKey(k); !used[p] {
			has := "it has none"
			if len(labels) > 0 {
				has = "its parameters are " + strings.Join(labels, ", ")
			}
			return nil, Errorf("params.%s: the query has no parameter %s; %s", k, k, has)
		}
	}
	// Positional values come first, so their places are their numbers.
	return append(pos, named...), nil
}

// paramKey is the parameter a key of params names: a number without its
// ? or leading zeros, or a name without its :, @ or $; "" for neither.
func paramKey(k string) string {
	if k != "" && strings.ContainsRune(":@$?", rune(k[0])) {
		k = k[1:]
	}
	if n, err := strconv.Atoi(k); err == nil {
		if n < 1 {
			return ""
		}
		return strconv.Itoa(n)
	}
	return k
}

// paramValue is one parameter's value from its JSON.
func paramValue(k string, raw json.RawMessage) (any, error) {
	v, err := jsonValue(raw)
	if err != nil {
		return nil, Errorf("params.%s: %v", k, err)
	}
	switch x := v.(type) {
	case []any, map[string]any:
		return nil, Errorf("params.%s: a list or an object can't be a parameter; give JSON as a string", k)
	case json.Number:
		if v, err = numberValue(x); err != nil {
			return nil, Errorf("params.%s: %v", k, err)
		}
	}
	return v, nil
}

// jsonValue decodes one JSON value, keeping numbers as json.Number.
func jsonValue(raw json.RawMessage) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

// numberValue is n as an int64, or a float64 if it has a fraction or is
// too large.
func numberValue(n json.Number) (any, error) {
	if i, err := n.Int64(); err == nil {
		return i, nil
	}
	f, err := n.Float64()
	if err != nil || math.IsInf(f, 0) {
		return nil, fmt.Errorf("%s is not a number SQLite can hold", n)
	}
	return f, nil
}

// queryError turns what the model can fix into an *Error: a refusal of the
// guard, an error of SQLite, a query that ran too long or used too much
// memory. Any other error is a system failure.
func queryError(ctx context.Context, env *Env, err error) error {
	var re *sqlguard.RejectError
	var me *sqlworker.MemoryError
	switch {
	case errors.As(err, &re):
		msg := "the query was refused: " + re.Error()
		if re.Schema {
			msg = cardPointer(ctx, env) + " The query was refused: " + re.Error() +
				". Jenab's own tables, sqlite_schema and PRAGMA functions can't be queried." +
				" Use describe_table for a table's columns, keys and row count."
		}
		return &Error{Msg: msg, Err: err}
	case errors.As(err, &me):
		return &Error{Msg: me.Error() + "; make the query smaller, such as with fewer rows or columns, or an aggregate", Err: err}
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		msg := strings.TrimSuffix(err.Error(), ": "+context.DeadlineExceeded.Error())
		return &Error{Msg: msg + "; make the query cheaper, such as with a WHERE on an indexed column or fewer joins", Err: err}
	case sqlworker.IsSQLite(err):
		msg := sqliteText(err.Error())
		if strings.Contains(msg, "no such table") {
			msg += "; " + tableList(ctx, env)
		}
		return &Error{Msg: "the query failed: " + msg, Err: err}
	case errors.Is(err, store.ErrClosed):
		return &Error{Msg: "the project is closing, so the query can't run", Err: err}
	}
	return err
}

// sqliteText is SQLite's message without the driver's class and code,
// "SQL logic error: no such column: x (1)" as "no such column: x".
func sqliteText(s string) string {
	if i := strings.LastIndex(s, " ("); i >= 0 && strings.HasSuffix(s, ")") {
		if _, err := strconv.Atoi(s[i+2 : len(s)-1]); err == nil {
			s = s[:i]
		}
	}
	return strings.TrimPrefix(s, "SQL logic error: ")
}

// tableList is a sentence naming the project's tables, for an error.
func tableList(ctx context.Context, env *Env) string {
	names, err := env.Project.DB.Tables(ctx)
	switch {
	case err != nil:
		return ""
	case len(names) == 0:
		return "the project has no tables yet."
	}
	return "the project's tables are: " + strings.Join(names, ", ") + "."
}

// cardPointer starts a refusal for a reserved name: it points to the
// project card, which lists the tables, and names them.
func cardPointer(ctx context.Context, env *Env) string {
	names, err := env.Project.DB.Tables(ctx)
	switch {
	case err != nil:
		return "The project card lists the tables."
	case len(names) == 0:
		return "The project has no tables yet."
	}
	return "The project card lists the tables: " + strings.Join(names, ", ") + "."
}

// queryResult is the rows as text: the columns, then one line a row,
// with the values split by " | ". A result within QueryRows and
// QueryTokens enters whole; over previewTokens it is also stored, under
// a header with its ref, so a cut can make it a stub (3.7). A larger
// result is stored, and its Preview shows its first rows.
func queryResult(r store.Rows, previewTokens int) Result {
	var b strings.Builder
	b.WriteString(strings.Join(r.Columns, " | "))
	b.WriteByte('\n')
	head := b.Len()                       // the columns' line
	ends := make([]int, 0, len(r.Values)) // where each row's line ends
	for _, row := range r.Values {
		for i, v := range row {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(cell(v))
		}
		b.WriteByte('\n')
		ends = append(ends, b.Len())
	}
	text := b.String()
	total := rowCount(r)
	if len(ends) <= QueryRows && tokens(text) <= QueryTokens && !r.Cut {
		whole := text + "(" + total + ")"
		if tokens(whole) <= previewTokens {
			return Result{Text: whole, Whole: true}
		}
		return Result{Text: whole, Preview: func(ref string) string {
			return fmt.Sprintf("[query result — %s — %s tokens — ref: %s]\n%s", total, count(tokens(whole)), ref, strings.TrimRight(text, "\n"))
		}}
	}
	// The preview: as many whole rows as fit, at least the start of one.
	shown := 0
	for shown < len(ends) && shown < QueryRows && tokens(text[:ends[shown]]) <= QueryTokens {
		shown++
	}
	cutAt := head
	if shown > 0 {
		cutAt = ends[shown-1]
	} else if len(ends) > 0 {
		cutAt = len(cut(text, QueryTokens*4))
	}
	stored := len(r.Values)
	full := text
	if stored < r.Total || r.Capped {
		why := ""
		if r.Full {
			why = ", as rows past 8 MiB are left out"
		}
		full += fmt.Sprintf("(the first %s of %s%s)", count(stored), total, why)
	} else {
		full += "(" + total + ")"
	}
	return Result{Text: full, Preview: func(ref string) string {
		showing := fmt.Sprintf("showing the first %s", plural(shown, "row"))
		if shown == 0 {
			showing = "showing the start of the first row"
		}
		var p strings.Builder
		fmt.Fprintf(&p, "[query result — %s — %s tokens, %s — ref: %s]\n", total, count(tokens(full)), showing, ref)
		p.WriteString(strings.TrimRight(text[:cutAt], "\n"))
		p.WriteString("\n[")
		if stored < r.Total || r.Capped {
			fmt.Fprintf(&p, "the ref holds the first %s. ", plural(stored, "row"))
		}
		p.WriteString("Narrow the query with WHERE, GROUP BY or LIMIT, or " +
			strings.TrimPrefix(strings.TrimSuffix(more(cutAt), "]"), "[") + "]")
		return p.String()
	}}
}

// rowCount is the query's rows in all, as "1,234 rows".
func rowCount(r store.Rows) string {
	if r.Capped {
		return "more than " + plural(r.Total, "row")
	}
	return plural(r.Total, "row")
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return count(n) + " " + word + "s"
}

// cell is a value as a row's line shows it. Text keeps its characters,
// with \, | and line breaks escaped so each row stays on its line.
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return cellEscaper.Replace(x)
	case []byte:
		return fmt.Sprintf("[blob, %s bytes]", count(len(x)))
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		if a := math.Abs(x); a != 0 && (a < 1e-6 || a >= 1e15) {
			return strconv.FormatFloat(x, 'g', -1, 64)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return fmt.Sprint(v)
}

var cellEscaper = strings.NewReplacer(`\`, `\\`, "|", `\|`, "\n", `\n`, "\r", `\r`)

type describeArgs struct {
	Name string `json:"name"`
}

func describeTable() Tool {
	return Func(Spec{
		Name: "describe_table",
		Description: "A table's columns with their types, its keys, indexes and foreign keys, column annotations such as object_ref, and its row count. " +
			"The project card already lists these for each table it shows with columns; call this for a table it names without them.",
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {"name": {"type": "string", "minLength": 1, "description": "The table's name."}},
			"required": ["name"],
			"additionalProperties": false
		}`),
		Effects: ReadsDB,
		Areas:   Tables,
		When:    WhenTables,
	}, func(ctx context.Context, env *Env, a describeArgs) (Result, error) {
		t, err := env.Project.DB.DescribeTable(ctx, a.Name)
		if err != nil {
			return Result{}, tableError(ctx, env, a.Name, err)
		}
		return Result{Text: Describe(t)}, nil
	})
}

// tableError is the error for a table that isn't there or is internal.
func tableError(ctx context.Context, env *Env, name string, err error) error {
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	l := strings.ToLower(name)
	if strings.HasPrefix(l, "_jenab_") || strings.HasPrefix(l, "sqlite_") {
		return &Error{Msg: fmt.Sprintf("%s is internal to Jenab and has no description here; %s", name, tableList(ctx, env)), Err: err}
	}
	return &Error{Msg: fmt.Sprintf("there is no table %q; %s", name, tableList(ctx, env)), Err: err}
}

// Describe is a table as describe_table shows it; the schema agent gets
// the project's tables this way too (8.2).
func Describe(t store.Table) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Table %s: %s", t.Name, plural(t.Rows, "row"))
	var kind []string
	if t.Strict {
		kind = append(kind, "STRICT")
	}
	if t.WithoutRowid {
		kind = append(kind, "WITHOUT ROWID")
	}
	if len(kind) > 0 {
		b.WriteString(" (" + strings.Join(kind, ", ") + ")")
	}
	b.WriteString("\nColumns:")
	for _, c := range t.Columns {
		typ := c.Type
		if typ == "" {
			typ = "(no type)"
		}
		fmt.Fprintf(&b, "\n- %s %s", c.Name, typ)
		if c.NotNull {
			b.WriteString(" NOT NULL")
		}
		if c.Default != nil {
			b.WriteString(" DEFAULT " + *c.Default)
		}
		if c.Check != "" {
			b.WriteString(" CHECK (" + strings.Join(strings.Fields(c.Check), " ") + ")")
		}
		var notes []string
		if slices.Contains(t.Key, c.Name) {
			n := "primary key"
			if t.AutoKey {
				n += ", picked by SQLite when left out"
			}
			notes = append(notes, n)
		}
		if c.Generated {
			notes = append(notes, "generated: SQLite computes it")
		}
		switch c.Kind {
		case "":
		case "object_ref":
			notes = append(notes, "object_ref: holds bucket keys")
		default:
			notes = append(notes, c.Kind)
		}
		if len(notes) > 0 {
			b.WriteString(" — " + strings.Join(notes, "; "))
		}
	}
	if len(t.Key) > 0 {
		fmt.Fprintf(&b, "\nPrimary key: (%s)", strings.Join(t.Key, ", "))
	} else {
		b.WriteString("\nPrimary key: none, so insert can't write to it")
	}
	if len(t.MatchOn) > 0 {
		fmt.Fprintf(&b, "\nMatch columns: (%s): one row per item, compared folded (case, accents, spacing and punctuation aside); insert's on_conflict compares on them", strings.Join(t.MatchOn, ", "))
	}
	for _, ix := range t.Indexes {
		cols := slices.Clone(ix.Columns)
		for i, c := range cols {
			if c == "" {
				cols[i] = "(expression)"
			}
		}
		what := "Index"
		if ix.Unique {
			what = "Unique index"
		}
		fmt.Fprintf(&b, "\n%s %s: (%s)", what, ix.Name, strings.Join(cols, ", "))
		if ix.Partial {
			b.WriteString(", partial")
		}
	}
	for _, fk := range t.ForeignKeys {
		to := ""
		if len(fk.To) > 0 {
			to = " (" + strings.Join(fk.To, ", ") + ")"
		}
		fmt.Fprintf(&b, "\nForeign key: (%s) references %s%s", strings.Join(fk.Columns, ", "), fk.Table, to)
		if fk.OnDelete != "NO ACTION" && fk.OnDelete != "" {
			b.WriteString(", on delete " + strings.ToLower(fk.OnDelete))
		}
		if fk.OnUpdate != "NO ACTION" && fk.OnUpdate != "" {
			b.WriteString(", on update " + strings.ToLower(fk.OnUpdate))
		}
	}
	return b.String()
}

type insertArgs struct {
	Table      string            `json:"table"`
	Rows       []json.RawMessage `json:"rows"`
	OnConflict string            `json:"on_conflict"`
}

// InsertMatching is what insert's description says about on_conflict and
// possible duplicates; insert over MCP says it too (SPEC 8.12).
const InsertMatching = "Each row is compared with the rows there: on the table's match columns if it has them (compared folded: case, accents, spacing and punctuation aside), " +
	"else on its unique columns, then its primary key. on_conflict says what happens to a row that is there: error (the default) fails the call, " +
	"skip leaves the row there as it is, update sets only the columns given and keeps the rest. With match columns, a row whose unique columns or primary key " +
	"hold the values of another row is there too for skip, and fails the call otherwise. Use skip to add the items a re-run finds again. " +
	"The result counts the rows added, already there and updated, and lists possible duplicates: rows there or in the call that share every match column but one, " +
	"where that one is close (most words of the shorter one are in the other). Nothing is written to rows there; decide whether each is the same item, and say so to the user."

// OnConflictSchema is insert's on_conflict property.
const OnConflictSchema = `"on_conflict": {"type": "string", "enum": ["error", "skip", "update"], "description": "What happens to a row that is there already: error (the default), skip or update."}`

func insertTool() Tool {
	return Func(Spec{
		Name: "insert",
		Description: "Add rows to a table, at most 50 a call, for small entries by hand. Each row is an object of column names and values. " +
			"Every row is checked against the column types and NOT NULL first; then all errors come back at once and nothing is written. " +
			InsertMatching + " Undo turn reverts what was written. " +
			"Facts that need a source (prices, measurements, news) come from the user, a tool result or a calculation from those, never from memory or a guess. " +
			"If no source gave them, say so and leave them out. Add example rows only when the user asks, and call them examples.",
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"table": {"type": "string", "minLength": 1, "description": "The table's name."},
				"rows": {"type": "array", "minItems": 1, "items": {"type": "object"}, "description": "The rows, each an object of column names and values, such as {\"date\": \"2026-10-18\", \"price\": 61240.5}."},
				` + OnConflictSchema + `
			},
			"required": ["table", "rows"],
			"additionalProperties": false
		}`),
		Effects: WritesDB,
		Areas:   Tables,
		Answers: true,
	}, runInsert)
}

func runInsert(ctx context.Context, env *Env, a insertArgs) (Result, error) {
	t, rows, c, note, err := checkInsert(ctx, env, a)
	if err != nil {
		return Result{}, err
	}
	res, err := env.Project.DB.InsertMatched(ctx, env.Priority, env.Source, t.Name, rows, c)
	if err != nil {
		return Result{}, writeError(t.Name, len(rows), res.WriteResult, err)
	}
	return Result{Text: withNote(InsertText(t.Name, res), note), Change: res.Change}, nil
}

// conflictRule reads on_conflict.
func conflictRule(s string) (store.Conflict, error) {
	switch s {
	case "", "error":
		return store.ConflictFail, nil
	case "skip":
		return store.ConflictSkip, nil
	case "update":
		return store.ConflictUpsert, nil
	}
	return 0, Errorf("on_conflict is error, skip or update, not %q; nothing was written", s)
}

// InsertText says what an insert did: rows added, already there and
// updated, what they were compared on, and the possible duplicates.
func InsertText(table string, r store.InsertResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Inserted %s into %s", plural(r.Inserted, "row"), table)
	if r.Updated > 0 {
		fmt.Fprintf(&b, ", updated %s", plural(r.Updated, "row"))
	}
	// Rows found by a unique column or the key rather than the match key
	// say by which (SPEC 8.1). Rows that repeat an earlier row of the call
	// weren't there, so they are told apart: by a unique value, or as the
	// same item.
	type repeat struct {
		row  int
		text string
	}
	var by []string
	var reps []repeat
	for _, tk := range r.Taken {
		cols := strings.Join(tk.Columns, ", ")
		if tk.Other >= 0 {
			reps = append(reps, repeat{tk.Row, fmt.Sprintf("rows[%d] has the same %s as rows[%d]", tk.Row, cols, tk.Other)})
		} else {
			by = append(by, fmt.Sprintf("rows[%d] by the same %s", tk.Row, cols))
		}
	}
	for _, rp := range r.Repeats {
		reps = append(reps, repeat{rp.Row, fmt.Sprintf("rows[%d] names the same item as rows[%d]", rp.Row, rp.Of)})
	}
	slices.SortStableFunc(reps, func(x, y repeat) int { return x.row - y.row })
	var inCall []string
	for _, rp := range reps {
		inCall = append(inCall, rp.text)
	}
	there := r.Stored()
	taken := ""
	if len(by) > 0 {
		taken = "; " + strings.Join(by, ", ") + ", not by the match columns"
	}
	switch n := len(there); {
	case n == 1:
		fmt.Fprintf(&b, "; 1 row was there already (%s%s) and was left as it was", rowList(there), taken)
	case n > 1:
		fmt.Fprintf(&b, "; %s were there already (%s%s) and were left as they were", plural(n, "row"), rowList(there), taken)
	}
	if len(inCall) > 0 {
		fmt.Fprintf(&b, "; not added, as they repeat a row of this call: %s", strings.Join(inCall, ", "))
	}
	b.WriteString(".")
	switch {
	case r.Against == store.AgainstMatch:
		fmt.Fprintf(&b, " Rows were compared on the match columns %s, folded.", strings.Join(r.MatchOn, ", "))
	case r.Against == store.AgainstUnique && len(r.There)+r.Updated > 0:
		b.WriteString(" Rows were compared on the unique columns, then the primary key.")
	}
	if len(r.Possible) > 0 {
		fmt.Fprintf(&b, "\nPossible duplicates (%d): rows that share every match column but one, where that one is close, and rows there whose unique values a row has. "+
			"Nothing was written to the rows there; decide whether each is the same item:", len(r.Possible))
		for _, p := range r.Possible {
			ex := p.Existing
			if rs := []rune(ex); len(rs) > 400 {
				ex = string(rs[:400]) + "…"
			}
			switch {
			case p.Taken:
				fmt.Fprintf(&b, "\n- rows[%d] wasn't added: it has the %s of the row %s there, but other match columns: %s", p.Row, p.Column, p.Key, ex)
			case p.Key == "":
				fmt.Fprintf(&b, "\n- rows[%d] and rows[%d] of this call differ in %s; both were added", p.Row, p.Other, p.Column)
			default:
				fmt.Fprintf(&b, "\n- rows[%d] and the row %s there differ in %s: %s", p.Row, p.Key, p.Column, ex)
			}
		}
	}
	return b.String()
}

// rowList names request rows compactly: rows[0-3], rows[7].
func rowList(rows []int) string {
	var parts []string
	for i := 0; i < len(rows); {
		j := i
		for j+1 < len(rows) && rows[j+1] == rows[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, fmt.Sprintf("rows[%d-%d]", rows[i], rows[j]))
		} else {
			parts = append(parts, fmt.Sprintf("rows[%d]", rows[i]))
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// checkInsert is insert's checks before it writes: the row cap, the
// conflict rule, the table and its key, and every row against the column
// types and NOT NULL. It leaves the origin columns out of the rows: their
// values are a pipeline run's, so rows written by hand can't look fetched
// (SPEC 6.6). The string says so when a row gave one, and is "" otherwise.
func checkInsert(ctx context.Context, env *Env, a insertArgs) (store.Table, []store.Row, store.Conflict, string, error) {
	if len(a.Rows) > InsertRows {
		return store.Table{}, nil, 0, "", Errorf("insert takes at most %d rows a call, not %d; nothing was written. Send the rows in calls of %d or fewer",
			InsertRows, len(a.Rows), InsertRows)
	}
	c, err := conflictRule(a.OnConflict)
	if err != nil {
		return store.Table{}, nil, 0, "", err
	}
	t, err := env.Project.DB.DescribeTable(ctx, a.Table)
	if err != nil {
		return store.Table{}, nil, 0, "", tableError(ctx, env, a.Table, err)
	}
	if len(t.Key) == 0 {
		return store.Table{}, nil, 0, "", Errorf("%s has no primary key, so insert can't write to it: the change log knows rows by their key", t.Name)
	}
	in := make([]map[string]any, len(a.Rows))
	for i, raw := range a.Rows {
		v, err := jsonValue(raw)
		if err != nil {
			return store.Table{}, nil, 0, "", Errorf("rows[%d]: %v", i, err)
		}
		m, ok := v.(map[string]any) // the schema makes each row an object
		if !ok {
			return store.Table{}, nil, 0, "", Errorf("rows[%d]: a row is an object of column names and values", i)
		}
		in[i] = m
	}
	rows, note, errs := t.CheckHandRows(in)
	if len(errs) > 0 {
		return store.Table{}, nil, 0, "", &Error{Msg: fieldErrors(errs)}
	}
	return t, rows, c, note, nil
}

// withNote is an insert's text with a line more, when there is one.
func withNote(text, note string) string {
	if note == "" {
		return text
	}
	return text + "\n" + note
}

// CheckInsert runs insert's checks on its arguments without writing, for
// a caller that asks the user first, such as a write from another app
// (SPEC 8.12): it asks only for rows that can go in. A mistake the model
// can fix is an *Error, the same as insert's. It returns the table as it
// is now, and what insert's result will say of values it leaves out, ""
// when it takes all.
func CheckInsert(ctx context.Context, env *Env, args json.RawMessage) (store.Table, string, error) {
	t, _, _, note, err := insertCall(ctx, env, args)
	return t, note, err
}

// PlanInsert runs insert's checks and says what it would write, without
// writing: rows to add and update, and the rows there already (SPEC
// 8.12: a write that changes nothing asks nothing).
func PlanInsert(ctx context.Context, env *Env, args json.RawMessage) (store.Table, store.InsertResult, error) {
	t, rows, c, _, err := insertCall(ctx, env, args)
	if err != nil {
		return t, store.InsertResult{}, err
	}
	r, err := env.Project.DB.PlanInsert(ctx, t.Name, rows, c)
	if err != nil {
		return t, r, writeError(t.Name, len(rows), store.WriteResult{}, err)
	}
	return t, r, nil
}

// InsertUnchanged runs an insert call that PlanInsert found would write
// nothing, for a caller that runs it without asking (SPEC 8.12): if it
// would now add or change a row, it writes nothing and returns
// store.ErrWouldWrite, so the caller asks after all.
func InsertUnchanged(ctx context.Context, env *Env, args json.RawMessage) (string, error) {
	t, rows, c, note, err := insertCall(ctx, env, args)
	if err != nil {
		return "", err
	}
	res, err := env.Project.DB.InsertUnchanged(ctx, env.Priority, env.Source, t.Name, rows, c)
	switch {
	case errors.Is(err, store.ErrWouldWrite):
		return "", err
	case err != nil:
		return "", writeError(t.Name, len(rows), res.WriteResult, err)
	}
	return withNote(InsertText(t.Name, res), note), nil
}

// insertCall reads and checks an insert call's arguments.
func insertCall(ctx context.Context, env *Env, args json.RawMessage) (store.Table, []store.Row, store.Conflict, string, error) {
	var a insertArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return store.Table{}, nil, 0, "", &Error{Msg: fmt.Sprintf("wrong arguments: %v", err), Err: ErrArgs}
	}
	if a.Table == "" || len(a.Rows) == 0 {
		return store.Table{}, nil, 0, "", &Error{Msg: "wrong arguments: insert needs table and at least one row", Err: ErrArgs}
	}
	return checkInsert(ctx, env, a)
}

// fieldErrors lists the rows' errors, by row and column.
func fieldErrors(errs []store.FieldError) string {
	var b strings.Builder
	fmt.Fprintf(&b, "nothing was written; %s:", plural(len(errs), "error"))
	for i, e := range errs {
		if i == maxFieldErrors {
			fmt.Fprintf(&b, "\n- and %s more", count(len(errs)-i))
			break
		}
		at := fmt.Sprintf("rows[%d]", e.Row)
		if e.Column != "" {
			at += "." + e.Column
		}
		fmt.Fprintf(&b, "\n- %s: %s", at, e.Msg)
	}
	return b.String()
}

// writeError is the error of a failed insert of n rows. The store writes
// a request in chunks of 500 rows, each in its own transaction, so a row
// that only the write can check, such as against a CHECK constraint or a
// partial unique index, can fail a later chunk after earlier ones were
// written (P2-02). res counts those; they stay, and the error says so.
func writeError(table string, n int, res store.WriteResult, err error) error {
	var re *store.RowError
	at, msg := "", err.Error()
	if errors.As(err, &re) {
		at, msg = fmt.Sprintf("rows[%d]: ", re.Row), re.Err.Error()
	}
	msg = strings.TrimPrefix(sqliteText(strings.ReplaceAll(msg, "store: ", "")), "constraint failed: ")
	written := res.Inserted + res.Updated
	if written == 0 && res.Change == "" {
		switch {
		case errors.Is(err, store.ErrReadOnly):
			return &Error{Msg: "the project is open read-only after damage, so nothing can be changed; tell the user", Err: err}
		case errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrNotFound):
			return &Error{Msg: "nothing was written: " + at + msg, Err: err}
		}
		return err
	}
	return &Error{Msg: fmt.Sprintf("only part of the rows were written: %s of %d went into %s before %s%s. "+
		"The written rows stay, and Undo turn reverts them; the other rows were not written.",
		plural(written, "row"), n, table, at, msg), Err: err}
}
