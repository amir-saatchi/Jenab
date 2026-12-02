-- P3-12: the six-block page of the page-speed benchmark and its test. A
-- 10,000-row table of 12 columns, a line chart over the same 10,000 rows,
-- a stat, a bar chart, a form and a text block, with a page filter. The
-- rows are made here, from a counter, so the fixture is small and the same
-- on every run. Synthetic data; the configs are written straight into
-- _jenab_views and _jenab_pages, as the app saves them.
CREATE TABLE regions (
  name TEXT PRIMARY KEY NOT NULL
);
INSERT INTO regions (name) VALUES ('North'), ('South'), ('East'), ('West'), ('Coast'), ('Hills'), ('Plain'), ('Delta');
CREATE TABLE readings (
  id INTEGER PRIMARY KEY,
  at TEXT NOT NULL,
  day TEXT NOT NULL,
  region TEXT NOT NULL REFERENCES regions (name),
  sensor TEXT NOT NULL,
  value REAL,
  low REAL,
  high REAL,
  samples INTEGER,
  status TEXT,
  ok INTEGER,
  note TEXT
);
-- One reading an hour from 2026-01-01 00:00, 10,000 hours: the last at
-- 2027-02-21 15:00. From 2026-03-01 on, 8,584 of them.
WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 9999)
INSERT INTO readings (id, at, day, region, sensor, value, low, high, samples, status, ok, note)
SELECT i + 1,
  strftime('%Y-%m-%dT%H:%M:%SZ', '2026-01-01', '+' || i || ' hours'),
  date('2026-01-01', '+' || (i / 24) || ' days'),
  CASE i % 8 WHEN 0 THEN 'North' WHEN 1 THEN 'South' WHEN 2 THEN 'East' WHEN 3 THEN 'West'
    WHEN 4 THEN 'Coast' WHEN 5 THEN 'Hills' WHEN 6 THEN 'Plain' ELSE 'Delta' END,
  'sensor-' || printf('%03d', i % 120),
  100 + ((i * 7919) % 401) / 10.0 + (i / 100) % 50,
  95 + ((i * 7919) % 401) / 10.0 + (i / 100) % 50,
  105 + ((i * 7919) % 401) / 10.0 + (i / 100) % 50,
  10 + (i * 31) % 90,
  CASE i % 7 WHEN 0 THEN 'late' WHEN 1 THEN 'failed' ELSE 'ok' END,
  i % 7 <> 1,
  CASE i % 5 WHEN 0 THEN 'Checked by hand after the morning round' WHEN 1 THEN 'خوانده شد' ELSE 'Automatic' END
FROM n;
CREATE TABLE notes (
  id INTEGER PRIMARY KEY,
  region TEXT NOT NULL REFERENCES regions (name),
  day TEXT,
  value REAL,
  text TEXT NOT NULL,
  flagged INTEGER NOT NULL DEFAULT 0
);
INSERT INTO _jenab_views (id, type, title, config, revision, updated_at, updated_by) VALUES
('readings_table', 'table', 'Readings', 'version: 1
id: readings_table
title: Readings
type: table
query: |
  SELECT id, at, day, region, sensor, value, low, high, samples, status, ok, note
  FROM readings WHERE day >= :from_date
filters:
  - { param: from_date, control: date, label: "From", default: "2026-01-01", required: true }
default_sort: { field: at, direction: desc }
page_size: 500
rows_from: { table: readings, key: id }
columns:
  - { field: id, label: "ID", format: number }
  - { field: at, label: "Time", format: datetime }
  - { field: day, label: "Day", format: date }
  - { field: region, label: "Region", format: text }
  - { field: sensor, label: "Sensor", format: text }
  - { field: value, label: "Value", format: number, format_options: { decimals: 1 } }
  - { field: low, label: "Low", format: number, format_options: { decimals: 1 } }
  - { field: high, label: "High", format: number, format_options: { decimals: 1 } }
  - { field: samples, label: "Samples", format: number }
  - { field: status, label: "Status", format: badge, format_options: { tones: { ok: green, late: amber, failed: red } } }
  - { field: ok, label: "OK", format: boolean }
  - { field: note, label: "Note", format: text }
', 1, '2026-12-01T09:00:00.000Z', 'app'),
('readings_line', 'chart', 'Value by hour', 'version: 1
id: readings_line
title: Value by hour
type: chart
chart_type: line
query: |
  SELECT at, value FROM readings WHERE day >= :from_date
filters:
  - { param: from_date, control: date, label: "From", default: "2026-01-01", required: true }
x: { field: at, label: "Time", format: datetime }
y:
  - { field: value, label: "Value" }
', 1, '2026-12-01T09:00:00.000Z', 'app'),
('readings_mean', 'stat', 'Mean value', 'version: 1
id: readings_mean
title: Mean value
type: stat
query: |
  SELECT avg(value) AS mean, avg(value) - (SELECT avg(value) FROM readings) AS change
  FROM readings WHERE day >= :from_date
value: { field: mean, format: number, format_options: { decimals: 1 } }
change: { field: change, format: number }
caption: "Against every reading"
', 1, '2026-12-01T09:00:00.000Z', 'app'),
('samples_by_region', 'chart', 'Samples by region', 'version: 1
id: samples_by_region
title: Samples by region
type: chart
chart_type: bar
query: |
  SELECT region, sum(samples) AS samples FROM readings WHERE day >= :from_date GROUP BY region
x: { field: region, label: "Region" }
y:
  - { field: samples, label: "Samples" }
', 1, '2026-12-01T09:00:00.000Z', 'app'),
('add_note', 'form', 'Add a note', 'version: 1
id: add_note
title: Add a note
type: form
fields:
  - { field: region, label: "Region", control: select, required: true, options: { query: "SELECT name FROM regions ORDER BY name" } }
  - { field: day, label: "Day", control: date }
  - { field: value, label: "Value", control: number }
  - { field: text, label: "Note", control: textarea, required: true }
  - { field: flagged, label: "Flag it", control: checkbox }
submit:
  action: insert
  table: notes
', 1, '2026-12-01T09:00:00.000Z', 'app');
INSERT INTO _jenab_pages (id, type, title, config, revision, updated_at, updated_by) VALUES
('speed', 'page', 'Readings', 'version: 1
id: speed
title: Readings
description: Ten thousand hourly readings, for the page-speed benchmark
filters:
  - { param: from_date, control: date, label: "From", default: "2026-01-01", required: true }
rows:
  - [ { view: readings_table } ]
  - [ { view: readings_mean, span: 3 }, { view: readings_line, span: 9 } ]
  - [ { view: samples_by_region, span: 5 }, { view: add_note, span: 4 }, { text: "**How to read it.** Each row is one hourly reading.\n\n- *Value* is the mean of the hour, *Low* and *High* its range.\n- A failed reading is red; change *From* to look at fewer days.\n\nهر ردیف یک خوانش ساعتی است.", span: 3 } ]
', 1, '2026-12-01T09:00:00.000Z', 'app');
