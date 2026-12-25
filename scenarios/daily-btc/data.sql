CREATE TABLE btc_prices (date TEXT PRIMARY KEY, price REAL NOT NULL, _run_id TEXT, _fetched_at TEXT);
CREATE TABLE btc_news (url TEXT PRIMARY KEY, date TEXT, title TEXT, reason TEXT, _run_id TEXT, _fetched_at TEXT);
CREATE TABLE watch_keywords (id INTEGER PRIMARY KEY, keyword TEXT NOT NULL UNIQUE);
INSERT INTO watch_keywords (keyword) VALUES ('bitcoin'), ('ETF');
