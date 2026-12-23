package netstep

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// orNull is s, or null for "", so a row without a value gets NULL.
func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// when is a time as now() gives it, or null for none.
func when(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// search is web.search. It asks no approval for the hosts of the sources,
// which a pipeline can't choose (6.7); a SearXNG on this computer or the
// local network must be a private-network exception.
func (s *steps) search(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	q := web.SearchReq{}
	var err error
	if q.Query, err = needText(in, "query"); err != nil {
		return pipeline.Output{}, err
	}
	if q.Freshness, err = text(in, "freshness"); err != nil {
		return pipeline.Output{}, err
	}
	if q.Source, err = text(in, "source"); err != nil {
		return pipeline.Output{}, err
	}
	if q.Source == "" {
		q.Source = web.SourceWeb
	}
	if q.Limit, err = count(in, "limit", web.MaxSearchLimit); err != nil {
		return pipeline.Output{}, err
	}
	r, err := s.rules(ctx, in, "", false)
	if err != nil {
		return pipeline.Output{}, err
	}
	got, err := s.d.Search.Run(ctx, s.d.Web, q, r)
	if err != nil {
		if ctx.Err() != nil {
			return pipeline.Output{}, err
		}
		return pipeline.Output{}, again(err, err)
	}
	results := make([]any, len(got.Results))
	for i, x := range got.Results {
		results[i] = map[string]any{"title": x.Title, "url": orNull(x.URL), "snippet": x.Snippet, "published": when(x.Published)}
	}
	out := map[string]any{"results": results}
	return pipeline.Output{Values: out, Preview: preview(got.Warnings, out)}, nil
}

// feedsAtOnce is how many feeds of a step are read at the same time.
const feedsAtOnce = 4

// feeds is feed.read. Every feed must answer: a run has no one to tell
// that a feed is missing from its items.
func (s *steps) feeds(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	urls, err := texts(in, "urls")
	if err != nil {
		return pipeline.Output{}, err
	}
	switch {
	case len(urls) == 0:
		return pipeline.Output{}, pipeline.Permanent(errors.New("urls is empty; give at least one feed"))
	case len(urls) > view.MaxFeeds:
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("urls has %d feeds; one step reads at most %d", len(urls), view.MaxFeeds))
	}
	f := web.FeedFilter{}
	if f.Match, err = texts(in, "match"); err != nil {
		return pipeline.Output{}, err
	}
	if f.Limit, err = count(in, "limit", web.MaxFeedLimit); err != nil {
		return pipeline.Output{}, err
	}
	since, err := text(in, "since")
	if err != nil {
		return pipeline.Output{}, err
	}
	if f.Since, err = web.ParseSpan(since, in.Now()); err != nil {
		return pipeline.Output{}, pipeline.Permanent(err)
	}
	// Every host is checked before the first request.
	written, _ := in.Written["urls"].([]any)
	targets := make([]target, len(urls))
	for i, u := range urls {
		var w any
		if len(written) == len(urls) {
			w = written[i]
		}
		if targets[i], err = s.target(ctx, in, u, w, false); err != nil {
			return pipeline.Output{}, err
		}
	}

	items := make([][]web.FeedItem, len(urls))
	cut := make([]bool, len(urls))
	errs := make([]error, len(urls))
	var wg sync.WaitGroup
	slots := make(chan struct{}, feedsAtOnce)
	for i, t := range targets {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			raw, err := web.WithQuery(t.url, nil)
			if err != nil {
				errs[i] = pipeline.Permanent(errors.New("the URL can't be used"))
				return
			}
			got, err := s.d.Web.Feed(ctx, raw, t.rules)
			if err != nil {
				errs[i] = failed(ctx, t, err)
				return
			}
			// Each feed's own newest are all the merged list can need.
			items[i], cut[i] = web.FilterItems(got.Items, web.FeedFilter{Match: f.Match, Since: f.Since, Limit: web.MaxFeedLimit}), got.Truncated
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return pipeline.Output{}, ctx.Err()
	}
	if err := feedErrors(errs); err != nil {
		return pipeline.Output{}, err
	}
	var all []web.FeedItem
	var notes []string
	for i := range items {
		all = append(all, items[i]...)
		if cut[i] {
			notes = append(notes, targets[i].shown+" has more items than are read; newer ones may be missing")
		}
	}
	all = web.FilterItems(all, web.FeedFilter{Limit: f.Limit})
	list := make([]any, len(all))
	for i, it := range all {
		list[i] = map[string]any{"title": it.Title, "url": orNull(it.URL), "summary": it.Summary, "published": when(it.Published), "feed": it.Feed}
	}
	out := map[string]any{"items": list}
	return pipeline.Output{Values: out, Preview: preview(notes, out)}, nil
}

// feedErrors is the first feed's error, with how many others failed. One
// that a retry can't fix makes the whole step's so, and comes first.
func feedErrors(errs []error) error {
	var first error
	n := 0
	for _, err := range errs {
		if err == nil {
			continue
		}
		n++
		if first == nil || pipeline.IsPermanent(err) && !pipeline.IsPermanent(first) {
			first = err
		}
	}
	if n < 2 {
		return first
	}
	more := fmt.Errorf("%w (and %d more of the %d feeds failed)", first, n-1, len(errs))
	if pipeline.IsPermanent(first) {
		return pipeline.Permanent(more)
	}
	return more
}

// texts is with's list of texts k, or one text; nil when it is missing.
func texts(in *pipeline.Input, k string) ([]string, error) {
	switch v := in.With[k].(type) {
	case nil:
		return nil, nil
	case string:
		return []string{v}, nil
	case []any:
		out := make([]string, len(v))
		for i, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, pipeline.Permanent(fmt.Errorf("%s has %s at place %d, not text", k, kindOf(x), i+1))
			}
			out[i] = s
		}
		return out, nil
	default:
		return nil, pipeline.Permanent(fmt.Errorf("%s is %s, not a list of texts", k, kindOf(v)))
	}
}

// extract is html.extract.
func (s *steps) extract(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	mode, err := text(in, "mode")
	if err != nil {
		return pipeline.Output{}, err
	}
	var sel *web.Selector
	if mode == "selector" {
		src, err := needText(in, "selector")
		if err != nil {
			return pipeline.Output{}, err
		}
		if sel, err = web.ParseSelector(src); err != nil {
			return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("selector: %s", strings.TrimPrefix(err.Error(), "web: ")))
		}
	}
	var e web.Extract
	if _, given := in.With["url"]; given {
		raw, err := needText(in, "url")
		if err != nil {
			return pipeline.Output{}, err
		}
		t, err := s.target(ctx, in, raw, in.Written["url"], false)
		if err != nil {
			return pipeline.Output{}, err
		}
		full, err := web.WithQuery(t.url, nil)
		if err != nil {
			return pipeline.Output{}, pipeline.Permanent(errors.New("the URL can't be used"))
		}
		if e, err = s.d.Web.ExtractPage(ctx, full, sel, t.rules); err != nil {
			return pipeline.Output{}, failed(ctx, t, err)
		}
	} else {
		src, ok := in.With["html"].(string)
		if !ok {
			return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("html is %s, not text", kindOf(in.With["html"])))
		}
		if e, err = web.ExtractHTML(ctx, src, sel); err != nil {
			if ctx.Err() != nil {
				return pipeline.Output{}, err
			}
			var tl *web.TooLargeError
			if errors.As(err, &tl) {
				return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("html is larger than %d MB", tl.Max>>20))
			}
			return pipeline.Output{}, again(errors.New(strings.TrimPrefix(err.Error(), "web: ")), err)
		}
	}
	status := "ok"
	switch {
	case sel != nil && e.Matches == 0:
		status = "no_match"
	case sel == nil && e.NeedsJavaScript:
		status = "needs_javascript"
	}
	links := make([]any, len(e.Links))
	for i, l := range e.Links {
		links[i] = map[string]any{"text": l.Text, "url": l.URL}
	}
	return pipeline.Output{Values: map[string]any{"title": e.Title, "text": e.Text, "links": links, "status": status}}, nil
}
