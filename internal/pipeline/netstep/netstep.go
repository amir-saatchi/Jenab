// Package netstep is the runtime of the network pipeline steps (SPEC 6.5,
// 6.7, P4-06): http.get, http.download, web.search, feed.read and
// html.extract.
//
// Every request goes through web.Client, under the rules of a run, which
// can't ask anyone:
//   - A host the pipeline writes out must be approved for the project.
//     Saving the pipeline asks for it; a run checks it again, since an
//     approval can be taken back.
//   - A host that comes from an expression is allowed, unless it is one
//     the pipeline writes out elsewhere and that isn't approved. Such a
//     request carries no custom headers.
//   - A redirect of a request to a host the pipeline writes out, or to a
//     search service, goes only to the same host or an approved one. A
//     request whose host only comes from data may be redirected to any
//     public host, but to one the pipeline writes out only while that is
//     approved. How the request started counts for all its redirects.
//   - A private address is reached only for the project's private-network
//     exceptions, read at each request.
//
// Errors name a URL without its query, fragment and user info, since the
// run log keeps them.
package netstep

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// Deps are what the steps need of the app.
type Deps struct {
	Web *web.Client
	// Search is the search provider set up now, as web_search's.
	Search tool.Search
	// Allows reports whether http.download keeps files of a type
	// (config.yaml's downloads.allowed_mime), read at each download.
	Allows func(mime string) bool
}

// Register puts the network steps' runtimes in cat.
func Register(cat *view.Catalog, d Deps) error {
	if d.Web == nil || d.Allows == nil {
		return errors.New("netstep: no web client or no allowed types")
	}
	s := &steps{d}
	for name, run := range map[string]func(context.Context, *pipeline.Input) (pipeline.Output, error){
		"http.get":      s.get,
		"http.download": s.download,
		"web.search":    s.search,
		"feed.read":     s.feeds,
		"html.extract":  s.extract,
	} {
		if err := pipeline.Register(cat, name, pipeline.Step{Run: run}); err != nil {
			return err
		}
	}
	return nil
}

type steps struct{ d Deps }

// target is a request a step may make: its URL and the rules it follows.
type target struct {
	url   string
	shown string // for errors: without its query
	rules web.Rules
}

// target checks the URL raw, which the pipeline writes as written, and
// gives the rules of a request for it. headers says the request carries
// custom headers.
func (s *steps) target(ctx context.Context, in *pipeline.Input, raw string, written any, headers bool) (target, error) {
	u, err := web.CheckURL(raw)
	if err != nil {
		var be *web.BlockedError
		if errors.As(err, &be) {
			return target{}, pipeline.Permanent(fmt.Errorf("%s is blocked: %s", shown(be.URL), be.Reason))
		}
		return target{}, pipeline.Permanent(errors.New("the URL can't be used: it needs http:// or https:// and a host, without spaces or line breaks"))
	}
	w, _ := written.(string)
	if written == nil {
		w = "${{ }}" // the whole field is one expression
	}
	host, err := view.HostOf(w)
	if err != nil {
		return target{}, pipeline.Permanent(err)
	}
	h := web.Host(u)
	fromData := false // the pipeline writes the host nowhere
	switch {
	case host == "" && headers:
		return target{}, pipeline.Permanent(fmt.Errorf("the host %s comes from an expression, so the request can't carry headers", h))
	case host == "" && !slices.Contains(in.Hosts, h) && !slices.Contains(in.Names, h):
		fromData = true
	case host != "" && host != h:
		return target{}, pipeline.Permanent(fmt.Errorf("the URL goes to %s, not to the host %s the pipeline names", h, host))
	default:
		ok, err := in.DB.Approved(ctx, "host", h)
		if err != nil {
			return target{}, err
		}
		if !ok && host == "" && !slices.Contains(in.Hosts, h) {
			return target{}, pipeline.Permanent(fmt.Errorf("the pipeline writes the host %s without its URL, and it is not approved for this project; write the whole URL, as https://%s/, and save the pipeline again in a chat to ask", h, h))
		}
		if !ok {
			return target{}, pipeline.Permanent(fmt.Errorf("the host %s is not approved for this project; a run can't ask for it: save the pipeline again in a chat to ask", h))
		}
	}
	r, err := s.rules(ctx, in, raw, fromData)
	return target{url: raw, shown: shown(raw), rules: r}, err
}

// rules are the rules of a run's request for raw ("" for one that doesn't
// name it, as a search's): no AskPrivate, so a private address that isn't
// an exception is blocked. fromData says that raw's host only comes from
// data, so a redirect may go to any public host. As a redirect's target,
// two kinds need their approval all the same: a host the pipeline writes
// out, as when it is requested itself, and a private-network exception, so
// that a site on the web can't redirect a run to a device at home. A URL
// from data may name an exception directly: this is only about redirects.
func (s *steps) rules(ctx context.Context, in *pipeline.Input, raw string, fromData bool) (web.Rules, error) {
	hosts, err := in.Project.PrivateHosts(ctx)
	if err != nil {
		return web.Rules{}, fmt.Errorf("reading the project's private-network exceptions: %w", err)
	}
	exception := func(h string) bool { return slices.Contains(hosts, h) }
	redirect := tool.ApprovedRedirect(in.DB, raw)
	if fromData {
		redirect = tool.PublicRedirect(in.DB, raw, func(h string) bool {
			return exception(h) || slices.Contains(in.Hosts, h) || slices.Contains(in.Names, h)
		})
	}
	return web.Rules{Private: exception, Redirect: redirect}, nil
}

// shown is the URL raw for an error: its scheme, host and path.
func shown(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return tool.HostOnly(raw)
	}
	s := (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// failed words the error of a request for t. A retry can't fix a request
// that a rule refused, nor an answer that will be the same again.
func failed(ctx context.Context, t target, err error) error {
	if ctx.Err() != nil {
		return err
	}
	var (
		st *web.StatusError
		re *web.RedirectError
		be *web.BlockedError
		tl *web.TooLargeError
	)
	msg := ""
	switch {
	case errors.As(err, &st):
		msg = fmt.Sprintf("%s answered %d %s", t.shown, st.Status, http.StatusText(st.Status))
		msg = strings.TrimSpace(msg)
	case errors.As(err, &re) && errors.Is(err, tool.ErrNotApproved):
		h := tool.HostOnly(re.URL)
		msg = fmt.Sprintf("%s redirects to %s, a host not approved for this project; to allow it, use its URL on %s in the pipeline, which asks when it is saved", t.shown, h, h)
	case errors.As(err, &re):
		msg = fmt.Sprintf("%s redirects to %s, which was refused", t.shown, tool.HostOnly(re.URL))
	case errors.As(err, &be):
		h := tool.HostOnly(be.URL)
		msg = fmt.Sprintf("%s is blocked: %s", h, be.Reason)
		if be.Private {
			msg += tool.PrivateHint(h)
		}
	case errors.As(err, &tl):
		msg = fmt.Sprintf("the answer of %s is larger than %d MB", t.shown, tl.Max>>20)
	case errors.Is(err, web.ErrNotPage):
		msg = t.shown + " isn't a web page"
	case errors.Is(err, web.ErrSelectorTime):
		msg = strings.TrimPrefix(web.ErrSelectorTime.Error(), "web: ")
	case unreadable(err), errors.Is(err, web.ErrPageReader):
		msg = t.shown + ": " + strings.TrimPrefix(err.Error(), "web: ")
	case errors.Is(err, web.ErrNotFeed):
		msg = t.shown + " isn't an RSS or Atom feed; read a web page with html.extract"
	default:
		msg = fmt.Sprintf("the request to %s failed: %s", t.shown, tool.RequestCause(err))
	}
	return again(&stepError{msg, err}, err)
}

// again marks e permanent when its cause is one a retry can't fix.
func again(e, cause error) error {
	var (
		st *web.StatusError
		re *web.RedirectError
		be *web.BlockedError
		tl *web.TooLargeError
		se *web.SourceError
	)
	permanent := false
	switch {
	case errors.As(cause, &st):
		switch st.Status {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		default:
			permanent = st.Status < 500
		}
	case errors.As(cause, &re):
		permanent = errors.Is(cause, tool.ErrNotApproved)
	default:
		permanent = errors.As(cause, &be) || errors.As(cause, &tl) || errors.As(cause, &se) || errors.Is(cause, web.ErrNotPage) ||
			errors.Is(cause, web.ErrNotFeed) || errors.Is(cause, web.ErrBadQuery) || errors.Is(cause, web.ErrSelectorTime) || unreadable(cause)
	}
	if permanent {
		return pipeline.Permanent(e)
	}
	return e
}

// unreadable reports whether err is about a page that arrived but can't be
// read: past a limit of its worker, or HTML the libraries fail on. A retry
// would end the same way. These errors quote nothing of the page.
func unreadable(err error) bool {
	return errors.As(err, new(*web.PageLimitError)) || errors.Is(err, web.ErrPageHTML) || errors.Is(err, web.ErrPageRead) || errors.Is(err, web.ErrPageLarge)
}

// stepError is what the run log shows; the cause is for errors.Is.
type stepError struct {
	msg string
	err error
}

func (e *stepError) Error() string { return e.msg }
func (e *stepError) Unwrap() error { return e.err }
