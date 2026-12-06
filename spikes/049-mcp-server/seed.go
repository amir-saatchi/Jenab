package mcpserver

import (
	"context"
	"database/sql"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// seedConfigs are the scratch project's views and page.
var seedConfigs = []store.ConfigSave{
	{Kind: store.KindView, ID: "prices", Type: "table", Title: "Prices", YAML: `version: 1
id: prices
title: Prices
type: table
query: SELECT day, coin, price FROM prices WHERE (:coin IS NULL OR coin = :coin)
filters:
  - { param: coin, control: select, options: [BTC, ETH] }
default_sort: { field: day, direction: asc }
columns:
  - { field: day, format: date }
  - { field: coin }
  - { field: price, format: currency, format_options: { currency: USD } }
`},
	{Kind: store.KindView, ID: "trend", Type: "chart", Title: "Trend", YAML: `version: 1
id: trend
title: Trend
type: chart
chart_type: line
query: SELECT day, price FROM prices WHERE coin = coalesce(:coin, 'BTC') ORDER BY day
x: { field: day, format: date }
y:
  - { field: price }
`},
	{Kind: store.KindPage, ID: "coins", Title: "Coins", YAML: `version: 1
id: coins
title: Coins
filters:
  - { param: coin, control: select, options: [BTC, ETH] }
rows:
  - [ { view: prices }, { view: trend } ]
`},
}

// SeedProject fills a scratch project: a prices table (made with SQL, as
// the app's own tests do, not through a migration), memory, two views
// and a page.
func SeedProject(ctx context.Context, pm *project.Manager, pid id.Project) error {
	p, err := pm.Open(ctx, pid)
	if err != nil {
		return err
	}
	defer p.Release()
	_, err = store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, s := range []string{
			`CREATE TABLE prices(day TEXT NOT NULL, coin TEXT NOT NULL, price REAL, PRIMARY KEY (day, coin)) WITHOUT ROWID`,
			`INSERT INTO prices VALUES ('2026-11-18', 'BTC', 90000), ('2026-11-19', 'BTC', 91000), ('2026-11-18', 'ETH', 3000), ('2026-11-19', 'ETH', 3100)`,
		} {
			if _, err := tx.Exec(s); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		return err
	}
	for _, c := range seedConfigs {
		c.Source = id.SourceUser
		if _, err := p.DB.SaveConfig(ctx, c); err != nil {
			return err
		}
	}
	_, err = p.DB.UpdateMemory(ctx, store.MemoryEdit{Section: "goals", Content: "Track BTC and ETH prices every day.", Source: id.SourceUser})
	return err
}
