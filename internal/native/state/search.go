package state

import (
	"context"

	"github.com/amir-saatchi/jenab/internal/app"
)

// SearchProviderAPI is Settings › Search (SPEC 6.5): the optional search
// provider; *app.SettingsService has it.
type SearchProviderAPI interface {
	SearchProvider(ctx context.Context) (app.SearchSetup, error)
	TestSearchProvider(ctx context.Context, f app.SearchForm) (app.SearchTest, error)
	SetSearchProvider(ctx context.Context, f app.SearchForm) (app.SearchSetup, error)
	RemoveSearchProvider(ctx context.Context) (app.SearchSetup, error)
}

// searchAPI is the Pages' API as a SearchProviderAPI, nil without one.
func (p *Pages) searchAPI() SearchProviderAPI {
	s, _ := p.api.(SearchProviderAPI)
	return s
}

// HasSearch reports whether Settings › Search can be shown.
func (p *Pages) HasSearch() bool { return p.searchAPI() != nil }

// LoadSearch reads the search provider set up.
func (p *Pages) LoadSearch() {
	api := p.searchAPI()
	if api == nil {
		return
	}
	pageCall(p.post, func() (app.SearchSetup, error) { return api.SearchProvider(background) }, func(s app.SearchSetup, err error) {
		if err != nil {
			p.onError(err)
			return
		}
		p.Search = &s
	})
}

// TestSearch runs one search with the form's provider, without saving it.
func (p *Pages) TestSearch(f app.SearchForm, then func(app.SearchTest, error)) {
	api := p.searchAPI()
	pageCall(p.post, func() (app.SearchTest, error) {
		if api == nil {
			return app.SearchTest{}, errNoService
		}
		return api.TestSearchProvider(background, f)
	}, then)
}

// SetSearch tests the form's provider and saves it.
func (p *Pages) SetSearch(f app.SearchForm, then func(error)) {
	p.searchChange(func(api SearchProviderAPI) (app.SearchSetup, error) { return api.SetSearchProvider(background, f) }, then)
}

// RemoveSearch removes the provider and its key.
func (p *Pages) RemoveSearch(then func(error)) {
	p.searchChange(func(api SearchProviderAPI) (app.SearchSetup, error) { return api.RemoveSearchProvider(background) }, then)
}

func (p *Pages) searchChange(fn func(SearchProviderAPI) (app.SearchSetup, error), then func(error)) {
	api := p.searchAPI()
	pageCall(p.post, func() (app.SearchSetup, error) {
		if api == nil {
			return app.SearchSetup{}, errNoService
		}
		return fn(api)
	}, func(s app.SearchSetup, err error) {
		if err != nil {
			p.LoadSearch() // a part may have changed, such as a key left behind
		} else {
			p.Search = &s
		}
		then(err)
	})
}
