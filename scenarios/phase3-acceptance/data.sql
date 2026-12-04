-- P3-13: a Phase 2-style Bitcoin project (SPEC 9.1): the three tables the
-- schema agent makes, with two weeks of synthetic closes, five news items
-- and three watch keywords, and no views or pages yet. Run on each run's
-- project database. The dates count back from today (UTC), so the page's
-- relative date filter (today-30d) and "today's price" see the data on
-- any day the set runs; the prices and the order of the days are fixed.
-- The filter's date is a local one: near midnight, when the UTC day and
-- the local day differ, a week back (today-7d) can take 7 days of prices
-- or 8, so checks on the rows a filter leaves give a range.
CREATE TABLE btc_prices (
  date TEXT PRIMARY KEY NOT NULL,
  price REAL,
  _run_id TEXT,
  _fetched_at TEXT
);
CREATE TABLE btc_news (
  url TEXT PRIMARY KEY NOT NULL,
  date TEXT,
  title TEXT,
  reason TEXT,
  _run_id TEXT,
  _fetched_at TEXT
);
CREATE TABLE watch_keywords (
  id INTEGER PRIMARY KEY,
  keyword TEXT NOT NULL UNIQUE
);
INSERT INTO btc_prices (date, price, _run_id, _fetched_at)
SELECT date('now', '-' || column1 || ' days'), column2, 'run-' || (14 - column1), date('now', '-' || column1 || ' days') || 'T08:00:00Z'
FROM (VALUES
  (13, 88410), (12, 89120), (11, 88760), (10, 90350), (9, 91480), (8, 90920), (7, 92105),
  (6, 93240), (5, 92870), (4, 94015), (3, 95260), (2, 94730), (1, 96180), (0, 97045)
);
INSERT INTO btc_news (url, date, title, reason, _run_id, _fetched_at)
SELECT column1, date('now', '-' || column2 || ' days'), column3, column4, 'run-' || (14 - column2), date('now', '-' || column2 || ' days') || 'T08:00:00Z'
FROM (VALUES
  ('https://news.example.test/etf-inflows', 11, 'ETF inflows reach a monthly high', 'ETF'),
  ('https://news.example.test/miner-sales', 8, 'Miners sell part of their reserves', 'mining'),
  ('https://news.example.test/rate-cut', 5, 'Central bank hints at a rate cut', 'rates'),
  ('https://news.example.test/exchange-rules', 3, 'New exchange rules proposed', 'regulation'),
  ('https://news.example.test/hashrate', 1, 'Network hashrate sets a record', 'mining')
);
INSERT INTO watch_keywords (id, keyword) VALUES (1, 'ETF'), (2, 'mining'), (3, 'regulation');
