package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/bucket"
	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// The steps that need no network and no LLM (SPEC 6.5, P4-04): transform,
// database, bucket and app.

// DataSteps are what the data steps need from the app.
type DataSteps struct {
	// Notify shows an app.notify entry on the desktop once it is stored
	// (P4-11); nil shows none. It must not block.
	Notify func(p *project.Project, n store.Notification)
}

// RegisterDataSteps puts the data steps' runtimes in cat's slots.
func RegisterDataSteps(cat *view.Catalog, d DataSteps) error {
	ins := &resumes{m: map[string]resume{}}
	steps := map[string]Step{
		"json.extract":     {Run: runJSONExtract, Inside: true},
		"transform.map":    {Run: runTransformMap, Inside: true},
		"transform.filter": {Run: runTransformFilter, Inside: true},
		"db.query":         {Run: runDBQuery, Inside: true},
		"db.insert":        {Run: func(ctx context.Context, in *Input) (Output, error) { return ins.runDBInsert(ctx, in, false) }, Writes: true, Inside: true},
		"db.insert_many":   {Run: func(ctx context.Context, in *Input) (Output, error) { return ins.runDBInsert(ctx, in, true) }, Writes: true, Inside: true},
		"db.update":        {Run: runDBUpdate, Writes: true, Inside: true},
		"bucket.put":       {Run: runBucketPut, Inside: true},
		// The names of files can come from anywhere, so not Inside.
		"bucket.list": {Run: runBucketList},
		"app.notify":  {Run: d.runNotify, Inside: true},
	}
	for _, name := range slices.Sorted(maps.Keys(steps)) {
		if err := Register(cat, name, steps[name]); err != nil {
			return err
		}
	}
	return nil
}

// writeCtx is ctx for a step's writes: the wait in the writer's queue
// doesn't count toward the step's timeout (7.5, Input.Hold).
func writeCtx(ctx context.Context, in *Input) context.Context {
	return store.WithQueueHold(ctx, in.Hold)
}

// text is with's text field k; "" when it is missing.
func text(in *Input, k string) (string, error) {
	switch v := in.With[k].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	default:
		return "", Permanent(fmt.Errorf("%s is %s, not text", k, kindOf(v)))
	}
}

// ---- transform ----

func runJSONExtract(ctx context.Context, in *Input) (Output, error) {
	path, err := text(in, "path")
	if err != nil {
		return Output{}, err
	}
	p, err := parseJSONPath(path)
	if err != nil {
		return Output{}, Permanent(fmt.Errorf("path: %w", err))
	}
	v := in.With["input"]
	// Text that holds a JSON object or list, such as http.get's body, is
	// read as JSON; other text is a value of its own.
	if s, ok := v.(string); ok {
		if t := strings.TrimSpace(s); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			var x any
			if err := json.Unmarshal([]byte(t), &x); err != nil {
				// A body cut short or an error page is no value to go on
				// with: failing here names the cause.
				return Output{}, Permanent(fmt.Errorf("input is text that starts with %c, so it was read as JSON, but it isn't JSON: %v", t[0], err))
			}
			v = x
		}
	}
	out, err := p.eval(ctx, v)
	if err != nil {
		if ctx.Err() != nil {
			return Output{}, err
		}
		return Output{}, Permanent(err)
	}
	return Output{Values: map[string]any{"value": out}}, nil
}

// list is with's list field k.
func list(in *Input, k string) ([]any, error) {
	l, ok := in.With[k].([]any)
	if !ok {
		return nil, Permanent(fmt.Errorf("%s is %s, not a list", k, kindOf(in.With[k])))
	}
	return l, nil
}

// perItem evaluates the per-item field k once for each item (6.4).
func perItem(ctx context.Context, in *Input, k string, items []any) ([]any, error) {
	t := in.PerItem[k]
	if t == nil {
		return nil, Permanent(fmt.Errorf("%s is missing", k))
	}
	out, err := t.EvalEach(ctx, in.Env, items)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, Permanent(err)
	}
	return out, nil
}

func runTransformMap(ctx context.Context, in *Input) (Output, error) {
	items, err := list(in, "items")
	if err != nil {
		return Output{}, err
	}
	out, err := perItem(ctx, in, "fields", items)
	if err != nil {
		return Output{}, err
	}
	return Output{Values: map[string]any{"items": out}}, nil
}

func runTransformFilter(ctx context.Context, in *Input) (Output, error) {
	items, err := list(in, "items")
	if err != nil {
		return Output{}, err
	}
	keep, err := perItem(ctx, in, "condition", items)
	if err != nil {
		return Output{}, err
	}
	out := []any{}
	for i, k := range keep {
		b, ok := k.(bool)
		if !ok {
			return Output{}, Permanent(&expr.Error{Msg: fmt.Sprintf("the condition gave %s, not true or false", kindOf(k)), Item: i + 1})
		}
		if b {
			out = append(out, items[i])
		}
	}
	return Output{Values: map[string]any{"items": out}}, nil
}

// ---- database ----

// sqlValue is v as a value to bind or store: a list or an object becomes
// its JSON text, as SQLite's JSON functions read it.
func sqlValue(v any) (any, error) {
	switch v.(type) {
	case map[string]any, []any:
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
		return strings.TrimSuffix(b.String(), "\n"), nil
	}
	return v, nil
}

// sqlArgs are the :name parameters of q, bound from params (6.5).
func sqlArgs(q string, params map[string]any) ([]any, error) {
	ps, err := sqlguard.Params(q)
	if err != nil {
		return nil, Permanent(err)
	}
	var args []any
	for _, p := range ps {
		if p.Name == "" || p.Name[0] != ':' {
			return nil, Permanent(fmt.Errorf("the SQL has the parameter %s; only :name parameters are bound", cmp(p.Name, fmt.Sprintf("?%d", p.Number))))
		}
		v, ok := params[p.Name[1:]]
		if !ok {
			return nil, Permanent(fmt.Errorf("%s has no value: add %s to params", p.Name, p.Name[1:]))
		}
		sv, err := sqlValue(v)
		if err != nil {
			return nil, Permanent(fmt.Errorf("params.%s: %w", p.Name[1:], err))
		}
		args = append(args, sql.Named(p.Name[1:], sv))
	}
	return args, nil
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func params(in *Input) (map[string]any, error) {
	switch p := in.With["params"].(type) {
	case nil:
		return nil, nil
	case map[string]any:
		return p, nil
	default:
		return nil, Permanent(fmt.Errorf("params is %s, not an object", kindOf(p)))
	}
}

// DBQueryMax is the most rows db.query gives. A query with more fails:
// a pipeline that went on with part of them would be wrong without a word.
const DBQueryMax = 10_000

var dbQueryMax = DBQueryMax // tests lower it

// sqlErr marks an error of the SQL itself, which a retry can't fix.
func sqlErr(err error) error {
	var rej *sqlguard.RejectError
	if errors.As(err, &rej) || sqlworker.IsSQLite(err) || store.IsSQLiteError(err) || errors.Is(err, store.ErrInvalid) {
		return Permanent(err)
	}
	return err
}

func runDBQuery(ctx context.Context, in *Input) (Output, error) {
	q, err := text(in, "sql")
	if err != nil {
		return Output{}, err
	}
	ps, err := params(in)
	if err != nil {
		return Output{}, err
	}
	args, err := sqlArgs(q, ps)
	if err != nil {
		return Output{}, err
	}
	rows, err := in.DB.AgentQuery(ctx, q, args, dbQueryMax)
	if err != nil {
		return Output{}, sqlErr(err)
	}
	if rows.Cut || rows.Full {
		return Output{}, Permanent(fmt.Errorf("the query gives more than %d rows or 8 MiB, and db.query fails rather than go on with part of them; add a LIMIT or narrow its WHERE", dbQueryMax))
	}
	// The workers run the query as a subquery, so SQLite has named a
	// repeated column apart already ("id:1"): no row loses a value.
	out := make([]any, len(rows.Values))
	for i, r := range rows.Values {
		m := make(map[string]any, len(r))
		for j, v := range r {
			if b, ok := v.([]byte); ok {
				// Bytes aren't JSON: text when they are UTF-8, else base64.
				if utf8.Valid(b) {
					v = string(b)
				} else {
					v = base64.StdEncoding.EncodeToString(b)
				}
			}
			m[rows.Columns[j]] = v
		}
		out[i] = m
	}
	return Output{Values: map[string]any{"rows": out, "count": int64(len(out))}}, nil
}

// conflict reads on_conflict and conflict_key (6.5): the rule, and the
// key a table without match columns is compared on (nil for its unique
// columns, then its primary key, as the insert tool). With error, a
// conflict fails the step and the key isn't used.
func conflict(in *Input) (store.Conflict, []string, error) {
	mode, err := text(in, "on_conflict")
	if err != nil {
		return 0, nil, err
	}
	var c store.Conflict
	switch mode {
	case "", "error":
		return store.ConflictFail, nil, nil
	case "skip":
		c = store.ConflictSkip
	case "update":
		c = store.ConflictUpsert
	default:
		return 0, nil, Permanent(fmt.Errorf("on_conflict is error, skip or update, not %s", mode))
	}
	var key []string
	switch k := in.With["conflict_key"].(type) {
	case nil:
	case string:
		key = []string{k}
	case []any:
		for _, x := range k {
			s, ok := x.(string)
			if !ok {
				return 0, nil, Permanent(fmt.Errorf("conflict_key lists column names, not %s", kindOf(x)))
			}
			key = append(key, s)
		}
	default:
		return 0, nil, Permanent(fmt.Errorf("conflict_key is a column or a list of columns, not %s", kindOf(k)))
	}
	return c, key, nil
}

// MaxInsertRows is the most rows one db.insert_many writes.
const MaxInsertRows = 100_000

// insertChunk is the rows of one transaction of db.insert_many (6.6).
const insertChunk = 500

// toRow is one row of a db.insert, at where.
func toRow(v any, where string) (store.Row, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, Permanent(fmt.Errorf("%s is %s, not an object of column values", where, kindOf(v)))
	}
	r := make(store.Row, len(m))
	for k, x := range m {
		sv, err := sqlValue(x)
		if err != nil {
			return nil, Permanent(fmt.Errorf("%s.%s: %w", where, k, err))
		}
		r[k] = sv
	}
	return r, nil
}

// resume is how far an earlier try of a db.insert_many got before a
// failure that a retry may fix: the rows its chunks wrote, and their
// counts.
type resume struct {
	rows   int
	total  store.InsertResult
	dups   []any
	cut    bool
	stored time.Time
}

// resumes are the db.insert_many tries to resume, by resumeKey. An entry
// lives until the retry takes it, or an hour.
type resumes struct {
	mu sync.Mutex
	m  map[string]resume
}

func (r *resumes) put(k string, x resume) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for o, y := range r.m {
		if time.Since(y.stored) > time.Hour {
			delete(r.m, o)
		}
	}
	x.stored = time.Now()
	r.m[k] = x
}

func (r *resumes) take(k string) (resume, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.m[k]
	delete(r.m, k)
	return x, ok
}

// resumeKey names one step's rows in one run, and in a for_each one
// item: a retry with the same rows, table and rule goes on where the
// earlier try stopped. It is built from the rows' values, so rows that
// differ from try to try (a value from now(), or an earlier step that
// gives new values on its retry) don't match it, and the retry starts at
// the first row again, as without a resume. The item is counted by its
// place, so a retry whose for_each list came out in another order misses
// it the same way.
func resumeKey(in *Input, table string, c store.Conflict, key []string, rows []store.Row) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode([]any{in.Project.ID, string(in.Run), in.Step, in.HasItem, in.ItemIndex, table, int(c), key, rows})
	return hex.EncodeToString(h.Sum(nil))
}

// insertHook, when set, runs before each chunk of a db.insert_many, with
// its first row (tests fail a chunk there); insertDone runs after each
// chunk that committed, with the rows written so far (tests stop the step
// there).
var (
	insertHook func(from int) error
	insertDone func(to int)
)

// runDBInsert runs db.insert (many false) and db.insert_many: the rows go
// in chunks of 500, each its own request and transaction (6.6), compared
// with the rows there on the table's match columns, or on conflict_key
// (InsertMatchedWith). _run_id and _fetched_at are stamped when the table
// has them. A chunk that fails leaves the chunks before it. If a retry
// can fix the failure, the step's next try goes on after the rows written
// (resume), so a retry never writes a row twice, whatever on_conflict is
// and whether or not the table can tell rows apart. That holds when the
// retry has the same rows: they are matched by value (resumeKey), so rows
// with a value that changes from try to try (now(), or an earlier step's
// output that changed) start again at the first row, and only skip or
// update keep a table that can tell rows apart from getting them twice.
// A stop while a chunk is in flight also starts again at the first row.
// A row that is there already with on_conflict: error fails the step for
// good.
func (ins *resumes) runDBInsert(ctx context.Context, in *Input, many bool) (Output, error) {
	table, err := text(in, "table")
	if err != nil {
		return Output{}, err
	}
	c, key, err := conflict(in)
	if err != nil {
		return Output{}, err
	}
	var rows []store.Row
	name := func(i int) string { return fmt.Sprintf("rows[%d]", i) }
	if many {
		l, err := list(in, "rows")
		if err != nil {
			return Output{}, err
		}
		if len(l) > MaxInsertRows {
			return Output{}, Permanent(fmt.Errorf("rows has %d rows; db.insert_many writes at most %d", len(l), MaxInsertRows))
		}
		rows = make([]store.Row, len(l))
		for i, x := range l {
			if rows[i], err = toRow(x, name(i)); err != nil {
				return Output{}, err
			}
		}
	} else {
		name = func(int) string { return "row" }
		r, err := toRow(in.With["row"], "row")
		if err != nil {
			return Output{}, err
		}
		rows = []store.Row{r}
	}
	opts := store.InsertOptions{Key: key, Stamp: stamp(in)}
	wctx := writeCtx(ctx, in)
	var total store.InsertResult
	var dups []any
	cut := false
	start := 0
	rk := "" // resumeKey, worked out only for a retry or a failure
	if len(rows) > insertChunk && in.Attempt > 1 {
		rk = resumeKey(in, table, c, key, rows)
		if r, ok := ins.take(rk); ok && r.rows < len(rows) {
			start, total, dups, cut = r.rows, r.total, r.dups, r.cut
		}
	}
	// keep records how far this try got, for the retry: only when that is
	// known (resumeKey worked out once).
	keep := func(from int) {
		if rk == "" {
			rk = resumeKey(in, table, c, key, rows)
		}
		ins.put(rk, resume{rows: from, total: total, dups: dups, cut: cut})
	}
	for from := start; from < len(rows); from += insertChunk {
		if from > start {
			if err := ctx.Err(); err != nil {
				// A stop (the step's timeout, the run's, the user) between
				// chunks: no chunk is in flight, so exactly the rows before
				// from are written, and a retry goes on from there.
				keep(from)
				return Output{}, fmt.Errorf("stopped after %d of %d rows: %w", from, len(rows), err)
			}
		}
		to := min(from+insertChunk, len(rows))
		var res store.InsertResult
		var err error
		if insertHook != nil {
			err = insertHook(from)
		}
		if err == nil {
			res, err = in.DB.InsertMatchedWith(wctx, in.Priority, in.Source, table, rows[from:to], c, opts)
		}
		if err != nil {
			err = insertErr(err, from, len(rows), name, c)
			// A failure of the chunk itself rolled it back, so the rows
			// before from are written. A stop while the chunk was in flight
			// is not kept: the chunk may have committed as the stop came,
			// and a retry from from could write it twice; the retry starts
			// at the first row, and skip or update find the rows there.
			if from > 0 && !IsPermanent(err) && ctx.Err() == nil {
				keep(from)
			}
			return Output{}, err
		}
		total.Inserted += res.Inserted
		total.Updated += res.Updated
		total.Skipped += res.Skipped
		if total.Against == "" {
			total.Against, total.MatchOn = res.Against, res.MatchOn
		}
		for _, p := range res.Possible {
			dups = append(dups, duplicate(p, from))
		}
		cut = cut || res.PossibleCut
		if !many {
			total.Keys = res.Keys
		}
		if insertDone != nil {
			insertDone(to)
		}
	}
	vals := map[string]any{"inserted": int64(total.Inserted), "updated": int64(total.Updated), "skipped": int64(total.Skipped)}
	if many {
		if dups == nil {
			dups = []any{}
		}
		vals["duplicates"] = dups
		vals["duplicates_truncated"] = cut
	} else {
		// A row skipped because an earlier row of the step took its unique
		// values has no id: there is none to give (null).
		vals["id"] = rowID(total.Keys[0])
		if total.Inserted == 0 {
			// The id is the one of the row there.
			in.DB.NoteRead(ctx, table)
		}
	}
	pv := insertPreview(total, dups, cut)
	if start > 0 {
		pv = fmt.Sprintf("went on after the %d rows an earlier try wrote; %s", start, pv)
	}
	return Output{Values: vals, Preview: pv}, nil
}

// insertErr says which row failed, counted in the whole step.
func insertErr(err error, from, n int, name func(int) string, c store.Conflict) error {
	var re *store.RowError
	if errors.As(err, &re) {
		msg := fmt.Sprintf("%s: %v", name(from+re.Row), re.Err)
		if errors.Is(err, store.ErrRowExists) && c == store.ConflictFail {
			msg += "; with on_conflict: skip or update a row that is there doesn't fail the step"
		}
		if errors.Is(err, store.ErrRowExists) || errors.Is(err, store.ErrNotUnique) {
			// The row is there: a retry would find it there again.
			err = Permanent(&rowErr{msg: msg, err: err})
			if from > 0 {
				err = Permanent(fmt.Errorf("after %d of %d rows were written: %w", from, n, err))
			}
			return err
		}
		err = &rowErr{msg: msg, err: err}
	}
	if from > 0 {
		err = fmt.Errorf("after %d of %d rows were written: %w", from, n, err)
	}
	if errors.Is(err, store.ErrSchemaMoved) {
		return err // the runner decides (6.6)
	}
	if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrNotFound) {
		return Permanent(err)
	}
	return err
}

// rowErr is a store.RowError with the step's own row name.
type rowErr struct {
	msg string
	err error
}

func (e *rowErr) Error() string { return e.msg }
func (e *rowErr) Unwrap() error { return e.err }

// duplicate is a possible duplicate as db.insert_many gives it: the row,
// the match column whose values are close, and the row there (its key and
// values) or the earlier row of the step (other_row). taken marks a row
// skip left out because its unique values are another row's.
func duplicate(p store.PossibleDuplicate, from int) map[string]any {
	d := map[string]any{"row": int64(from + p.Row), "column": p.Column}
	if p.Key == "" {
		d["other_row"] = int64(from + p.Other)
	} else {
		var k, ex any
		_ = json.Unmarshal([]byte(p.Key), &k)
		_ = json.Unmarshal([]byte(p.Existing), &ex)
		d["key"], d["existing"] = k, ex
	}
	if p.Taken {
		d["taken"] = true
	}
	return d
}

// rowID is a row's primary key from its key array: the value for a key
// of one column, else the list; nil for none.
func rowID(key string) any {
	if key == "" {
		return nil
	}
	var k []any
	if err := json.Unmarshal([]byte(key), &k); err != nil {
		return nil
	}
	if len(k) == 1 {
		return k[0]
	}
	return k
}

// insertPreview is what the run log shows for an insert: the counts, what
// the rows were compared on, and the possible duplicates (6.5).
func insertPreview(r store.InsertResult, dups []any, cut bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "inserted %d, updated %d, skipped %d", r.Inserted, r.Updated, r.Skipped)
	switch r.Against {
	case store.AgainstMatch:
		fmt.Fprintf(&b, " (compared on the match columns %s)", strings.Join(r.MatchOn, ", "))
	case store.AgainstUnique:
		b.WriteString(" (compared on the unique columns, then the primary key)")
	case store.AgainstKey:
		b.WriteString(" (compared on the primary key)")
	}
	if len(dups) == 0 {
		return b.String()
	}
	more := ""
	if cut {
		more = ", the first of each chunk of 500 rows; there are more"
	}
	fmt.Fprintf(&b, "\npossible duplicates (%d%s), added; decide whether each is the same item:", len(dups), more)
	for _, x := range dups {
		d := x.(map[string]any)
		switch {
		case d["taken"] == true:
			k, _ := json.Marshal(d["key"])
			fmt.Fprintf(&b, "\n- rows[%d] wasn't added: it has the %s of the row %s there", d["row"], d["column"], k)
		case d["key"] == nil:
			fmt.Fprintf(&b, "\n- rows[%d] and rows[%d] differ in %s; both were added", d["row"], d["other_row"], d["column"])
		default:
			k, _ := json.Marshal(d["key"])
			ex, _ := json.Marshal(d["existing"])
			fmt.Fprintf(&b, "\n- rows[%d] and the row %s there differ in %s: %s", d["row"], k, d["column"], ex)
		}
	}
	return b.String()
}

// stamp is the pipeline columns a write fills when its table has them
// (SPEC 6.6): they always win over the step's own values.
func stamp(in *Input) store.Row {
	return store.Row{store.RunIDColumn: string(in.Run), store.FetchedAtColumn: in.Now().UTC().Format(time.RFC3339)}
}

func runDBUpdate(ctx context.Context, in *Input) (Output, error) {
	table, err := text(in, "table")
	if err != nil {
		return Output{}, err
	}
	where, err := text(in, "where")
	if err != nil {
		return Output{}, err
	}
	if strings.TrimSpace(where) == "" {
		return Output{}, Permanent(errors.New("where is empty; db.update needs a condition"))
	}
	set, err := toRow(in.With["set"], "set")
	if err != nil {
		return Output{}, err
	}
	// The condition passed validation when the run started (P4-02); the
	// guard's text check runs again on what goes to SQLite.
	q := `SELECT 1 FROM "` + strings.ReplaceAll(table, `"`, `""`) + `" WHERE (` + where + "\n)"
	if err := sqlguard.Check(q); err != nil {
		return Output{}, Permanent(fmt.Errorf("where: %w", err))
	}
	ps, err := params(in)
	if err != nil {
		return Output{}, err
	}
	args, err := sqlArgs(q, ps)
	if err != nil {
		return Output{}, err
	}
	res, err := in.DB.UpdateWhere(writeCtx(ctx, in), in.Priority, in.Source, store.UpdateWhereReq{Table: table, Set: set, Where: where, Args: args, Stamp: stamp(in)})
	if err != nil {
		if res.Updated > 0 {
			err = fmt.Errorf("after %d rows were updated: %w", res.Updated, err)
		}
		if errors.Is(err, store.ErrSchemaMoved) {
			return Output{}, err
		}
		return Output{}, sqlErr(err)
	}
	return Output{Values: map[string]any{"updated": int64(res.Updated)}}, nil
}

// ---- bucket ----

func runBucketPut(ctx context.Context, in *Input) (Output, error) {
	key, err := text(in, "key")
	if err != nil {
		return Output{}, err
	}
	if err := bucket.CheckKey(key); err != nil {
		return Output{}, Permanent(fmt.Errorf("key: %w", err))
	}
	mt, err := text(in, "mime")
	if err != nil {
		return Output{}, err
	}
	var body []byte
	switch v := in.With["content"].(type) {
	case nil:
		return Output{}, Permanent(errors.New("content is null; give text, or a list or an object to store as JSON"))
	case string:
		body = []byte(v)
	default:
		// JSON content is stored as JSON text.
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return Output{}, Permanent(fmt.Errorf("content: %w", err))
		}
		body = bytes.TrimSuffix(b.Bytes(), []byte("\n"))
		if mt == "" {
			mt = "application/json"
		}
	}
	// The same content and type as the object's current version adds no
	// version: a retry, or a run that found nothing new, leaves it as it
	// is.
	sum := sha256.Sum256(body)
	if cur, err := in.DB.HeadObject(ctx, key); err == nil && cur.SHA256 == hex.EncodeToString(sum[:]) &&
		cur.MIME == putMIME(body, key, mt) {
		return Output{Values: map[string]any{"key": cur.Key, "size": cur.Size}, Preview: fmt.Sprintf("%s is as it was (%d bytes); no new version", cur.Key, cur.Size)}, nil
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return Output{}, err
	}
	obj, err := in.DB.PutObject(writeCtx(ctx, in), in.Priority, in.Source, key, bytes.NewReader(body), store.PutOptions{Source: "pipeline", TextMIME: mt})
	if err != nil {
		if errors.Is(err, bucket.ErrTooLarge) {
			return Output{}, Permanent(err)
		}
		return Output{}, err
	}
	return Output{Values: map[string]any{"key": obj.Key, "size": obj.Size}}, nil
}

// putMIME is the type PutObject stores body under key as, with the text
// type mt.
func putMIME(body []byte, key, mt string) string {
	head := body[:min(len(body), bucket.HeadSize)]
	t := bucket.DetectMIME(head, key)
	if mt != "" {
		t = bucket.RefineText(t, mt)
	}
	return t
}

// BucketListMax is the most objects bucket.list gives.
const BucketListMax = 10_000

var bucketListMax = BucketListMax // tests lower it

// runBucketList lists every object under the prefix, at any depth, in key
// order.
func runBucketList(ctx context.Context, in *Input) (Output, error) {
	prefix, err := text(in, "prefix")
	if err != nil {
		return Output{}, err
	}
	if err := bucket.CheckPrefix(prefix); err != nil {
		return Output{}, Permanent(fmt.Errorf("prefix: %w", err))
	}
	var objs []store.Object
	tooMany := Permanent(fmt.Errorf("there are more than %d objects under %q; list a longer prefix", bucketListMax, prefix))
	queue := []string{prefix}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for after := ""; ; {
			if err := ctx.Err(); err != nil {
				return Output{}, err
			}
			page, err := in.DB.ListObjects(ctx, p, after, 1000)
			if err != nil {
				return Output{}, err
			}
			// Each folder holds an object, so more folders than room for
			// objects is too many too.
			if len(objs)+len(page.Objects) > bucketListMax || len(objs)+len(queue)+len(page.Folders) > bucketListMax {
				return Output{}, tooMany
			}
			objs = append(objs, page.Objects...)
			queue = append(queue, page.Folders...)
			if page.Next == "" {
				break
			}
			after = page.Next
		}
	}
	sort.Slice(objs, func(i, j int) bool { return objs[i].Key < objs[j].Key })
	out := make([]any, len(objs))
	for i, o := range objs {
		out[i] = map[string]any{"key": o.Key, "size": o.Size, "mime": o.MIME, "updated_at": o.UpdatedAt.UTC().Format(time.RFC3339)}
	}
	return Output{Values: map[string]any{"objects": out}}, nil
}

// ---- app ----

// runNotify stores an app.notify entry in _jenab_notifications, then has
// the desktop show it (P4-11). Its texts are redacted (6.7) and cut to
// their limits.
func (d DataSteps) runNotify(ctx context.Context, in *Input) (Output, error) {
	title, err := text(in, "title")
	if err != nil {
		return Output{}, err
	}
	msg, err := text(in, "message")
	if err != nil {
		return Output{}, err
	}
	level, err := text(in, "level")
	if err != nil {
		return Output{}, err
	}
	switch level {
	case "":
		level = store.NotifyInfo
	case store.NotifyInfo, store.NotifyWarning:
	default:
		return Output{}, Permanent(fmt.Errorf("level is info or warning, not %s", level))
	}
	if in.Redact != nil {
		title, msg = in.Redact(title), in.Redact(msg)
	}
	title, msg = strings.TrimSpace(title), strings.TrimSpace(msg)
	if title == "" || msg == "" {
		return Output{}, Permanent(errors.New("app.notify needs a title and a message that aren't empty"))
	}
	title, msg = cut(title, store.MaxNotifyTitle), cut(msg, store.MaxNotifyMessage)
	// One entry per run, step, for_each item (by its place) and text: a
	// retry of the step finds it stored and notifies once. A run started
	// again after a crash is a new run, so it notifies again.
	h := sha256.New()
	_ = json.NewEncoder(h).Encode([]any{string(in.Run), in.Step, in.HasItem, in.ItemIndex, level, title, msg})
	n, err := in.DB.AddNotification(writeCtx(ctx, in), store.Notification{Source: in.Source, Pipeline: in.Pipeline, Run: in.Run, Level: level,
		Title: title, Message: msg, At: in.Now(), Dedupe: "step:" + hex.EncodeToString(h.Sum(nil))})
	if err != nil {
		return Output{}, err
	}
	shown := fmt.Sprintf("%s: %s — %s", level, n.Title, n.Message)
	if in.Dry {
		return Output{Values: map[string]any{}, Preview: "not sent, as this is a dry run: " + shown}, nil
	}
	if d.Notify != nil && !n.Repeated {
		d.Notify(in.Project, n)
	}
	return Output{Values: map[string]any{}, Preview: shown}, nil
}
