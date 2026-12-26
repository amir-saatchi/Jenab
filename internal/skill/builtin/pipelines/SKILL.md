---
name: pipelines
description: "Pipelines: steps, expressions, for_each, schedules, dry runs. Load for anything that runs on a schedule, and before save_pipeline, dry_run or run_pipeline."
load_with: [save_pipeline, dry_run]
---
## Pipelines

A pipeline is a list of steps that fetch, change and store data, on a schedule or when asked. It is written in YAML.

### The order of work

1. **The table first.** A pipeline can't create or change tables. If it saves to a table that doesn't exist, call `request_schema_change`.
2. **Write** the whole pipeline.
3. **`dry_run`** it, always, before the first save and after a change to its steps. Web requests and model calls are real; nothing is saved. Look at each step's output, not only at the status: a step can succeed with the wrong data or no rows.
4. **Fix and dry-run again** until the rows are right.
5. **`save_pipeline`** with its `schedule`, and `manual: true`. The schedule is on from then.
6. **`run_pipeline`** once. It returns at once, and a message arrives in this chat when the run has ended. End your turn and say that the first run goes on; don't call `run_status` again and again.
7. **When the message comes,** tell the user what the run saved, when the next run is, and any field, unit, currency or address you used that isn't the one they described. If the run failed: fix it, dry-run, save and run again, and tell the user that the schedule is already on.

Leave the schedule out when the user wants to start the pipeline by hand, and step 6 when the user wants no run now. Say that a run worked only after you were told how it ended.

### Format

```yaml
version: 1
id: daily_price
description: Saves the closing price once a day
trigger:
  schedule: "0 7 * * *"
  timezone: Europe/Berlin
  manual: true
inputs:
  coin: { type: string, default: BTC }
steps:
  - id: get
    use: http.get
    with:
      url: https://api.example.com/v1/close
      query: { symbol: "${{ inputs.coin }}" }
    retry: { max: 3, backoff: 10s }
  - id: save
    use: db.insert
    with:
      table: prices
      on_conflict: update
      row:
        date: "${{ today() }}"
        coin: "${{ inputs.coin }}"
        price: "${{ steps.get.json.price }}"
```

- **Top level:** `version`, `id`, `description`, `trigger`, `inputs`, `steps`, `on_error` (`stop` or `continue`), `timeout` (default `5m`).
- **`trigger`:** `schedule` (five cron fields: minute, hour, day, month, weekday), `timezone` (such as `UTC`; write it whenever the user names a zone, UTC too; without it the schedule is in the computer's own zone), `catch_up` (`once` or `skip`, for times the app was closed), `manual: true`. At least a schedule or `manual: true`.
- **`inputs`:** types `string`, `number`, `boolean`, `date`. Give each a default if the pipeline has a schedule.
- **A step:** `id`, `use`, `with`, `if`, `for_each`, `retry`, `timeout` (default `60s`), `continue_on_error`. The step's own fields go under `with`.

### Expressions

An expression is `${{ … }}`, with the `$`. Put quotes around it: `price: "${{ steps.get.json.price }}"`. Alone in a value it keeps its type (number, list); inside other text it becomes text.

- **Names:** `steps.<id>.<output>` (earlier steps only), `inputs.<name>`, `item`, `today()`, `now()`.
- **Functions:** `date(s)`, `format_date(d, "YYYY-MM-DD")`, `add_days(d, n)`, `map(list, .field)`, `filter(list, .x > 1)`, `all`, `any`, `len`, `flatten`, `lower`, `upper`, `trim`, `split`, `join`, `round`, `int`, `float`, `string`. No others, and no methods: `lower(x)`, not `x.lower()`.
- **Lists and fields:** `steps.get.json.data[0].close`, `[-1]` for the last one, `["a-b"]` for a name with a dash.
- **A missing field is an error** that names the fields there are. Use the right one; don't chain guesses with `??`. `??` is for a field some items lack: `"${{ item.note ?? '' }}"`.

### Steps

- `http.get`: `url`, `query`, `headers` (a map; no keys), `fail_on_status` → `status`, `headers` (lower-case names), `body`, `json` (null when the body isn't JSON). A status such as 404 fails the step; with `fail_on_status: false` it goes on, and `status` tells.
- `feed.read`: `urls` (a list), `match` (a list of words), `since` (`7d`), `limit` → `items` of `title`, `url`, `summary`, `published`, `feed`
- `web.search`: `query`, `source` (`wikipedia`, `hn`, `web`), `limit`, `freshness` (`day`, `week`, `month`, `any`) → `results` of `title`, `url`, `snippet`, `published`
- `html.extract`: `url` or `html`, `mode` (`readable`, `selector`), `selector` → `title`, `text`, `links`, `status`: `ok`, `no_match` (the selector found nothing) or `needs_javascript` (the page has no text without a browser; look for an API or a feed). The step succeeds with all three, so check it.
- `http.download`: `url`, `key` (its name in the bucket, such as `reports/may.pdf`), `headers`, `max_size` (`50MB`) → `key`, `size`, `mime`. For files; read web pages with `html.extract`.
- `api.get`: `connection`, `path`, `query` → as `http.get`; for an API that needs a key
- `json.extract`: `input`, `path` → `value`
- `transform.map`: `items`, `fields` (name: expression with `item`) → `items`
- `transform.filter`: `items`, `condition` (expression with `item`) → `items`
- `db.query`: `sql` (one SELECT, with `:name`), `params` → `rows`, `count`
- `db.insert`: `table`, `row`, `on_conflict`, `conflict_key` → `inserted`, `updated`, `skipped`, `id`
- `db.insert_many`: `table`, `rows`, `on_conflict`, `conflict_key` → `inserted`, `updated`, `skipped`, `duplicates` (rows it added that look like another one, each with `row` and `column`)
- `db.update`: `table`, `set`, `where`, `params` → `updated`
- `llm.select`: `items`, `instruction`, `count`, `add` (new fields, such as `{ reason: string }`), `model` → `items` (best first), `indexes` (their places in the list you gave, from 0)
- `llm.extract`: `input`, `instruction`, `output` (fields, such as `{ price: number }`), `model` → `data`
- `bucket.put`: `key`, `content` → `key`, `size`; `bucket.list`: `prefix` → `objects`
- `app.notify`: `title`, `message`, `level` (`info`, `warning`)

`model` is a model alias from the settings; leave it out for `fast`.

**Never write a key or password** in a pipeline; use a connection.

### Saving rows that may be there already

A scheduled pipeline meets the same rows again, so say what to do with them: `on_conflict: skip` keeps the old row, `on_conflict: update` writes the new values, and `error`, the default, fails.

The project card shows a table's match columns, when it has them. `skip` and `update` use them; don't give `conflict_key` then. Without match columns, a row is matched by the unique columns or the primary key; `conflict_key: [date, coin]` picks others that are unique.

Leave `_run_id` and `_fetched_at` out; they are filled in.

### News and trackers: feeds first

To follow a topic, read feeds with `feed.read`, not `web.search`: their items are new and dated. Ask the user which sites, or offer some you know have a feed, and try them with `read_feed`. `web.search` needs `source: wikipedia` or `source: hn`; `web`, the default, works only when a search provider is set up.

```yaml
version: 1
id: gold_news
trigger: { schedule: "0 */6 * * *", manual: true }
steps:
  - id: read
    use: feed.read
    with:
      urls: ["https://news.example.com/markets.xml"]
      match: [gold]
      since: 2d
  - id: rows
    use: transform.map
    with:
      items: "${{ steps.read.items }}"
      fields:
        url: "${{ item.url }}"
        title: "${{ item.title }}"
        published: "${{ item.published }}"
  - id: save
    use: db.insert_many
    with: { table: news, rows: "${{ steps.rows.items }}", on_conflict: skip }
```

### `for_each`: one run of a step for each item

Use it only when a step must run once per item, such as one request per coin. Steps that take a list don't need it: `transform.map`, `transform.filter`, `db.insert_many`, `llm.select`.

- `item` works only in that step's `with` and `if`, and in the `fields` and `condition` of the transform steps.
- The step's output is then `each`, a list with one entry per item: the item as `item`, next to the step's outputs. `steps.<id>.json` doesn't exist; it is `steps.<id>.each[0].json`.
- To make rows, use `transform.map` over `each`. There `item` is the entry, so the coin is `item.item.symbol` and the answer `item.json`.

```yaml
version: 1
id: all_prices
trigger: { schedule: "30 7 * * *" }
steps:
  - id: coins
    use: db.query
    with: { sql: "SELECT symbol FROM coins" }
  - id: get
    use: http.get
    for_each: "${{ steps.coins.rows }}"
    with:
      url: https://api.example.com/v1/close
      query: { symbol: "${{ item.symbol }}" }
  - id: rows
    use: transform.map
    with:
      items: "${{ steps.get.each }}"
      fields:
        date: "${{ today() }}"
        coin: "${{ item.item.symbol }}"
        price: "${{ item.json.price }}"
  - id: save
    use: db.insert_many
    with: { table: prices, rows: "${{ steps.rows.items }}", on_conflict: update }
```

### Changing a pipeline

`read_config(id)`, change it, `dry_run` the whole new YAML, then save it under the same id. A run that is going on keeps the old version.
