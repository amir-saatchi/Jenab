package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The project card (SPEC 3.2), block 4 of the context: built by the app
// from the project's state, never written by the agent. Phase 2 has the
// tables and the bucket; views, pages, pipelines, connections, MCP servers
// and the workspace join in their phases, each as its own section.

// CardTokens is the card's size limit. A larger card lists table names
// only, and the agent reads columns with describe_table.
const CardTokens = 2000

// cardScanRows is the largest table whose date columns the card reads
// without an index: min and max of other columns scan the table.
const cardScanRows = 100_000

// cardScanCols is how many date columns one scan reads.
const cardScanCols = 500

// cardFolders is how many of the bucket's top-level prefixes the card
// names, and cardBucketBytes about the most its bucket line takes, so the
// line fits in the card even with long prefixes.
const (
	cardFolders     = 20
	cardBucketBytes = 1200
)

// ConfigRefs are what a saved config uses, as the card shows it (3.2): a
// page's views, and a view's or a pipeline's tables. Broken are a view's
// or a pipeline's issues when it no longer passes validation (P3-04); the
// card marks it with the first. Trigger is a pipeline's, in a few words,
// such as `schedule "0 8 * * *" (UTC), and manual`.
type ConfigRefs struct {
	Views   []string
	Tables  []string
	Broken  []string
	Trigger string
}

// RefsFunc reads what a saved config uses, given the project's tables.
// The store doesn't parse configs, so the caller gives it (view.CardRefs).
type RefsFunc func(c Config, tables []string) ConfigRefs

// Card builds the project card as of at, without what configs use: views
// and pages are listed with their titles and types only.
func (p *ProjectDB) Card(ctx context.Context, at time.Time) (string, error) {
	return p.CardWith(ctx, at, nil)
}

// CardWith builds the project card as of at, with refs for what each
// saved view and page uses (P3-03): the views each page shows, and the
// views and forms that use each table. Counts, date ranges and configs are
// read in one transaction, so they agree with each other.
func (p *ProjectDB) CardWith(ctx context.Context, at time.Time, refs RefsFunc) (string, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (string, error) {
		var name string
		err := tx.QueryRowContext(ctx, `SELECT value FROM _jenab_meta WHERE key = 'name'`).Scan(&name)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		names, err := listAgentTables(ctx, tx)
		if err != nil {
			return "", err
		}
		slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
		cfg, err := readCardConfigs(tx, names, refs)
		if err != nil {
			return "", err
		}
		if len(cfg.pipelines) > 0 {
			if cfg.streaks, err = failureStreaks(ctx, tx); err != nil {
				return "", err
			}
		}
		lines := make([]string, 0, len(names))
		for _, n := range names {
			t, err := describe(ctx, tx, n, true)
			if err != nil {
				return "", err
			}
			ranges, err := dateRanges(ctx, tx, &t)
			if err != nil {
				return "", err
			}
			lines = append(lines, cardTable(t, ranges)+cfg.tableUsers(n))
		}
		bucket, err := cardBucket(ctx, tx)
		if err != nil {
			return "", err
		}
		head := "Project card"
		if name != "" {
			head += " of " + quoteName(name)
		}
		head += ", as of " + at.Format("2006-01-02 15:04") + " (UTC" + at.Format("-07:00") + "). " +
			"Row counts and date ranges are from then; query for numbers now."
		full := head + "\n" + cardTables(lines) + cfg.full() + "\n" + bucket
		if len(full)/4 < CardTokens {
			return full, nil
		}
		short := cfg.short()
		return head + "\n" + cardNames(names, max(CardTokens*4-len(head)-len(bucket)-len(short)-2, 0)) + short + "\n" + bucket, nil
	})
}

// cardConfigs are the card's views, pages and pipelines, and the views,
// forms and pipelines that use each table.
type cardConfigs struct {
	views, pages, pipelines []Config
	pageViews               map[string][]string // page ID → the views it shows
	tableViews              map[string][]string // lower-case table → views that use it, forms aside
	tableForms              map[string][]string // lower-case table → forms that use it
	tablePipelines          map[string][]string // lower-case table → pipelines that use it
	broken                  map[string][]string // view ID → its issues, when it fails validation
	brokenPipelines         map[string][]string // pipeline ID → its issues
	triggers                map[string]string   // pipeline ID → its trigger
	streaks                 map[string]int      // pipeline ID → its scheduled runs' failures in a row (6.2)
}

// readCardConfigs reads the live views, pages and pipelines in tx, and
// with refs what each uses.
func readCardConfigs(tx *sql.Tx, tables []string, refs RefsFunc) (*cardConfigs, error) {
	vs, err := ConfigsTx(tx, KindView)
	if err != nil {
		return nil, err
	}
	ps, err := ConfigsTx(tx, KindPage)
	if err != nil {
		return nil, err
	}
	pls, err := ConfigsTx(tx, KindPipeline)
	if err != nil {
		return nil, err
	}
	c := &cardConfigs{views: vs, pages: ps, pipelines: pls, pageViews: map[string][]string{},
		tableViews: map[string][]string{}, tableForms: map[string][]string{}, tablePipelines: map[string][]string{},
		broken: map[string][]string{}, brokenPipelines: map[string][]string{}, triggers: map[string]string{}}
	if refs == nil {
		return c, nil
	}
	for _, p := range pls {
		r := refs(p, tables)
		c.triggers[p.ID] = r.Trigger
		if len(r.Broken) > 0 {
			c.brokenPipelines[p.ID] = r.Broken
		}
		for _, t := range r.Tables {
			k := strings.ToLower(t)
			c.tablePipelines[k] = append(c.tablePipelines[k], p.ID)
		}
	}
	for _, p := range ps {
		c.pageViews[p.ID] = refs(p, tables).Views
	}
	for _, v := range vs {
		r := refs(v, tables)
		if len(r.Broken) > 0 {
			c.broken[v.ID] = r.Broken
		}
		for _, t := range r.Tables {
			k := strings.ToLower(t)
			if v.Type == "form" {
				c.tableForms[k] = append(c.tableForms[k], v.ID)
			} else {
				c.tableViews[k] = append(c.tableViews[k], v.ID)
			}
		}
	}
	return c, nil
}

// tableUsers ends table's line: the views, forms and pipelines that use
// it.
func (c *cardConfigs) tableUsers(table string) string {
	k := strings.ToLower(table)
	s := ""
	if vs := c.tableViews[k]; len(vs) > 0 {
		s += "; views " + strings.Join(vs, ", ")
	}
	if fs := c.tableForms[k]; len(fs) > 0 {
		s += "; forms " + strings.Join(fs, ", ")
	}
	if ps := c.tablePipelines[k]; len(ps) > 0 {
		s += "; pipelines " + strings.Join(ps, ", ")
	}
	return s
}

// full is the views, pages and pipelines, each on a line with its title,
// a view's type, a page's views and a pipeline's trigger and description;
// "" when the project has none.
func (c *cardConfigs) full() string {
	var b strings.Builder
	if len(c.views) > 0 {
		b.WriteString("\nViews:")
		for _, v := range c.views {
			fmt.Fprintf(&b, "\n- %s (%s): %s", v.ID, v.Type, quoteName(v.Title))
			if is := c.broken[v.ID]; len(is) > 0 {
				b.WriteString(" — broken: " + brokenIssue(is) + "; read_config shows it, save_view fixes it")
			}
		}
	}
	if len(c.pages) > 0 {
		b.WriteString("\nPages:")
		for _, p := range c.pages {
			fmt.Fprintf(&b, "\n- %s: %s", p.ID, quoteName(p.Title))
			if vs := c.pageViews[p.ID]; len(vs) > 0 {
				b.WriteString("; views " + strings.Join(vs, ", "))
			}
		}
	}
	if len(c.pipelines) > 0 {
		b.WriteString("\nPipelines:")
		for _, p := range c.pipelines {
			fmt.Fprintf(&b, "\n- %s", p.ID)
			var about []string
			if t := c.triggers[p.ID]; t != "" {
				about = append(about, t)
			}
			if p.Paused {
				about = append(about, "schedule paused by the user")
			}
			if n := c.streaks[p.ID]; n >= FlagAfter {
				about = append(about, flagNote(n))
			}
			if p.Title != "" {
				about = append(about, quoteName(p.Title))
			}
			if len(about) > 0 {
				b.WriteString(": " + strings.Join(about, "; "))
			}
			if is := c.brokenPipelines[p.ID]; len(is) > 0 {
				if note := settingsNote(is); note != "" {
					b.WriteString(" — " + note)
				} else {
					b.WriteString(" — broken: " + brokenIssue(is) + "; read_config shows it, save_pipeline fixes it")
				}
			}
		}
	}
	return b.String()
}

// short is the views and pages by ID alone, for a card with no room for
// more; read_config shows one.
func (c *cardConfigs) short() string {
	ids := func(cs []Config) string {
		out := make([]string, len(cs))
		for i, x := range cs {
			out[i] = x.ID
		}
		return strings.Join(out, ", ")
	}
	s := ""
	if len(c.views) > 0 {
		s += fmt.Sprintf("\nViews (%d; read_config shows one): %s.", len(c.views), ids(c.views))
	}
	var broken []string
	for _, v := range c.views {
		if len(c.broken[v.ID]) > 0 {
			broken = append(broken, v.ID)
		}
	}
	if len(broken) > 0 {
		s += "\nBroken views (they fail validation; read_config shows one, save_view fixes it): " + strings.Join(broken, ", ") + "."
	}
	if len(c.pages) > 0 {
		s += fmt.Sprintf("\nPages (%d): %s.", len(c.pages), ids(c.pages))
	}
	if len(c.pipelines) > 0 {
		s += fmt.Sprintf("\nPipelines (%d; read_config shows one): %s.", len(c.pipelines), ids(c.pipelines))
		var broken, waiting []string
		for _, p := range c.pipelines {
			switch is := c.brokenPipelines[p.ID]; {
			case len(is) == 0:
			case settingsNote(is) != "":
				waiting = append(waiting, p.ID)
			default:
				broken = append(broken, p.ID)
			}
		}
		if len(broken) > 0 {
			s += "\nBroken pipelines (they fail validation; read_config shows one, save_pipeline fixes it): " + strings.Join(broken, ", ") + "."
		}
		if len(waiting) > 0 {
			s += "\nPipelines waiting for a model the user connects in Settings → Models: " + strings.Join(waiting, ", ") + "."
		}
		var flagged []string
		for _, p := range c.pipelines {
			if c.streaks[p.ID] >= FlagAfter {
				flagged = append(flagged, p.ID)
			}
		}
		if len(flagged) > 0 {
			s += "\nFlagged pipelines (their scheduled runs failed " + fmt.Sprint(FlagAfter) + " or more times in a row; run_status shows a run): " + strings.Join(flagged, ", ") + "."
		}
	}
	return s
}

// flagNote is a flagged pipeline's note on its card line (SPEC 6.2).
func flagNote(n int) string {
	return fmt.Sprintf("flagged: its scheduled runs failed %d times in a row; the schedule keeps running, and the next success clears the flag", n)
}

// SettingsIssue starts the message of an issue the user fixes in
// Settings, not in the config: an llm step's model alias with no model
// connected (P4-08). The card says so, without "save_pipeline fixes it".
const SettingsIssue = "needs Settings → Models: "

// settingsNote is the card's note for a config whose issues are all
// SettingsIssue ones, "" otherwise: the first one's text up to its ";".
func settingsNote(issues []string) string {
	for _, is := range issues {
		if !strings.Contains(is, SettingsIssue) {
			return ""
		}
	}
	s := issues[0][strings.Index(issues[0], SettingsIssue)+len(SettingsIssue):]
	s, _, _ = strings.Cut(s, ";")
	return "waits for Settings → Models: " + s
}

// cardIssueRunes is about the most of a broken config's issue the card
// shows.
const cardIssueRunes = 200

// brokenIssue is a broken view's first issue, cut to fit the card, with
// how many more there are.
func brokenIssue(issues []string) string {
	s := issues[0]
	if r := []rune(s); len(r) > cardIssueRunes {
		s = string(r[:cardIssueRunes]) + "…"
	}
	if n := len(issues) - 1; n > 0 {
		s += fmt.Sprintf(" (and %d more)", n)
	}
	return s
}

// ConfigStamp changes whenever a view, page or pipeline is saved,
// deleted, paused, undone or redone: it is the sum of their revisions,
// deleted ones' too, and every such write raises one. The agent rebuilds the card when it
// changes (P3-03).
func (p *ProjectDB) ConfigStamp(ctx context.Context) (int64, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (int64, error) {
		var n int64
		err := tx.QueryRowContext(ctx, `SELECT (SELECT coalesce(sum(revision), 0) FROM _jenab_views) +
			(SELECT coalesce(sum(revision), 0) FROM _jenab_pages) +
			(SELECT coalesce(sum(revision), 0) FROM _jenab_pipelines)`).Scan(&n)
		return n, err
	})
}

// ObjectStamp changes when a file is added to the bucket, replaced,
// renamed or deleted: the count of files and of their versions, and the
// newest change. Like ConfigStamp, it keys caches of what depends on the
// bucket, such as which views fail validation.
func (p *ProjectDB) ObjectStamp(ctx context.Context) (string, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (string, error) {
		var n, v int64
		var at string
		err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(max(updated_at), ''),
			(SELECT count(*) FROM _jenab_object_versions) FROM _jenab_objects`).Scan(&n, &at, &v)
		return fmt.Sprintf("%d/%d/%s", n, v, at), err
	})
}

// quoteName is the project's name in double quotes, as it is: only quotes
// and line breaks are escaped, so marks such as ZWNJ in a Persian name
// stay. A name past MaxTitle characters is cut, so the card's size
// doesn't hang on it.
func quoteName(s string) string {
	if t := truncateRunes(s, MaxTitle); t != s {
		s = t + "…"
	}
	return `"` + strings.NewReplacer(`"`, `\"`, "\r", `\r`, "\n", `\n`).Replace(s) + `"`
}

func cardTables(lines []string) string {
	if len(lines) == 0 {
		return "Tables: none yet."
	}
	return "Tables:\n" + strings.Join(lines, "\n")
}

// cardNames is the short form of the tables: their names, as many as fit
// in room bytes.
func cardNames(names []string, room int) string {
	head := fmt.Sprintf("Tables (%d; the card has no room for their columns, so use describe_table for a table's columns, key and rows): ", len(names))
	room -= len(head) + 40 // the "and N more" tail
	var b strings.Builder
	for i, n := range names {
		if b.Len()+len(n)+2 > room {
			if i == 0 {
				b.WriteString("no room to list them")
			} else {
				fmt.Fprintf(&b, ", and %d more", len(names)-i)
			}
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(n)
	}
	return head + b.String() + "."
}

// dateRange is the least and the greatest value of a date column.
type dateRange struct{ col, min, max string }

// cardTable is a table on one line: rows, columns with types, the key,
// unique columns, references, and the range of each date column.
func cardTable(t Table, ranges []dateRange) string {
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		s := c.Name
		if c.Type != "" {
			s += " " + c.Type
		}
		if c.NotNull {
			s += " NOT NULL"
		}
		if c.Kind != "" {
			s += " " + c.Kind
		}
		cols[i] = s
	}
	s := fmt.Sprintf("- %s (%s): %s", t.Name, countText(t.Rows, "row", "rows"), strings.Join(cols, ", "))
	if len(t.Key) > 0 {
		s += "; key (" + strings.Join(t.Key, ", ") + ")"
	}
	for _, ix := range t.Indexes {
		if ix.Unique && !ix.Partial && !slices.Contains(ix.Columns, "") {
			s += "; unique (" + strings.Join(ix.Columns, ", ") + ")"
		}
	}
	if len(t.MatchOn) > 0 {
		s += "; matches items on (" + strings.Join(t.MatchOn, ", ") + ")"
	}
	for _, fk := range t.ForeignKeys {
		s += "; (" + strings.Join(fk.Columns, ", ") + ") references " + fk.Table
		if len(fk.To) > 0 {
			s += " (" + strings.Join(fk.To, ", ") + ")"
		}
	}
	for _, r := range ranges {
		if r.min == r.max {
			s += "; " + r.col + " " + r.min
		} else {
			s += "; " + r.col + " " + r.min + " to " + r.max
		}
	}
	return s
}

// dateRanges finds t's date columns and their ranges. A date column is
// TEXT, has no type or a DATE or TIME type, and its least and greatest
// values are dates. In a table of up to cardScanRows rows one scan reads
// them all; in a larger one only columns that lead an index are read,
// from the index's ends.
func dateRanges(ctx context.Context, tx *sql.Tx, t *Table) ([]dateRange, error) {
	if t.Rows == 0 {
		return nil, nil
	}
	var cands []string
	for _, c := range t.Columns {
		a, d := t.affinityOf(&c), strings.ToUpper(c.Type)
		dated := a == "TEXT" || a == "" && !strings.Contains(d, "BLOB") ||
			a == "NUMERIC" && (strings.Contains(d, "DATE") || strings.Contains(d, "TIME"))
		if dated && (t.Rows <= cardScanRows || t.leads(c.Name)) {
			cands = append(cands, c.Name)
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	vals := make([]sql.NullString, 2*len(cands)) // min and max of each
	if t.Rows <= cardScanRows {
		// One scan reads at most cardScanCols columns: a result has at most 2,000
		// columns (SQLITE_MAX_COLUMN).
		for lo := 0; lo < len(cands); lo += cardScanCols {
			hi := min(lo+cardScanCols, len(cands))
			aggs := make([]string, 0, 2*(hi-lo))
			dest := make([]any, 0, 2*(hi-lo))
			for i := lo; i < hi; i++ {
				aggs = append(aggs, "min("+quote(cands[i])+")", "max("+quote(cands[i])+")")
				dest = append(dest, &vals[2*i], &vals[2*i+1])
			}
			q := fmt.Sprintf("SELECT %s FROM %s", strings.Join(aggs, ", "), quote(t.Name))
			if err := tx.QueryRowContext(ctx, q).Scan(dest...); err != nil {
				return nil, err
			}
		}
	} else {
		// One aggregate per query, so SQLite reads the index's ends
		// instead of the table.
		for i, c := range cands {
			for k, f := range []string{"min", "max"} {
				q := fmt.Sprintf("SELECT %s(%s) FROM %s", f, quote(c), quote(t.Name))
				if err := tx.QueryRowContext(ctx, q).Scan(&vals[2*i+k]); err != nil {
					return nil, err
				}
			}
		}
	}
	var out []dateRange
	for i, c := range cands {
		lo, hi := vals[2*i], vals[2*i+1]
		if lo.Valid && hi.Valid && isDate(lo.String) && isDate(hi.String) {
			out = append(out, dateRange{col: c, min: lo.String, max: hi.String})
		}
	}
	return out, nil
}

// leads reports whether column c comes first in t's key or in an index,
// so min and max of it read the index.
func (t *Table) leads(c string) bool {
	if len(t.Key) > 0 && strings.EqualFold(t.Key[0], c) {
		return true
	}
	return slices.ContainsFunc(t.Indexes, func(ix Index) bool {
		return !ix.Partial && len(ix.Columns) > 0 && strings.EqualFold(ix.Columns[0], c)
	})
}

// isDate reports whether s is a date, or a date and a time, as SQLite
// writes them. A time alone is not a date.
func isDate(s string) bool {
	return len(s) >= len("2006-01-02") && s[4] == '-' && isDateTime(s)
}

// cardBucket is the bucket's line: its top-level prefixes with their
// object counts, the objects at the top, and the saved links once the
// project has them (SPEC 4.6).
func cardBucket(ctx context.Context, tx *sql.Tx) (string, error) {
	type folder struct {
		name string
		n    int
	}
	fs, err := queryTxContext(ctx, tx, `SELECT CASE WHEN instr(key, '/') > 0 THEN substr(key, 1, instr(key, '/')) ELSE '' END AS top, count(*)
		FROM _jenab_objects GROUP BY top ORDER BY top`, nil, func(r *sql.Rows) (folder, error) {
		var f folder
		return f, r.Scan(&f.name, &f.n)
	})
	if err != nil {
		return "", err
	}
	loose := 0
	if len(fs) > 0 && fs[0].name == "" { // '' sorts first
		loose, fs = fs[0].n, fs[1:]
	}
	// Prefixes past cardFolders, or past the line's budget, are counted
	// instead of named.
	var parts []string
	size, left := 0, 0
	for _, f := range fs {
		part := f.name + " " + countText(f.n, "object", "objects")
		if len(parts) == cardFolders || size+len(part)+2 > cardBucketBytes-100 { // 100 for the rest of the line
			left++
			continue
		}
		parts = append(parts, part)
		size += len(part) + 2
	}
	if left > 0 {
		parts = append(parts, "and "+countText(left, "more prefix", "more prefixes"))
	}
	if loose > 0 {
		parts = append(parts, countText(loose, "object", "objects")+" at the top")
	}
	s := "Bucket: empty."
	if len(parts) > 0 {
		s = "Bucket: " + strings.Join(parts, ", ") + "."
	}
	var links int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = '_jenab_links'`).Scan(&links)
	if err != nil || links == 0 {
		return s, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM _jenab_links`).Scan(&links); err != nil || links == 0 {
		return s, err // no line for none (P3-11)
	}
	return s + " Saved links: " + strconv.Itoa(links) + ".", nil
}

// countText is n with its noun, with thousands separators: "1 row",
// "12,345 rows".
func countText(n int, one, many string) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if n == 1 {
		return s + " " + one
	}
	return s + " " + many
}
