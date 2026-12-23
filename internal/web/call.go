package web

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// response is an API answer or a feed, read whole up to MaxBody.
type response struct {
	URL         string // after redirects
	ContentType string
	Body        []byte
	Truncated   bool
}

// call makes one request under the rules r (6.7) and reads its answer. A
// status that isn't a success is a *StatusError. body, if set, is sent as
// JSON with a POST.
func (c *Client) call(ctx context.Context, rawURL string, header http.Header, body []byte, r Rules) (response, error) {
	resp, done, err := c.send(ctx, rawURL, header, body, r)
	if err != nil {
		return response{}, err
	}
	defer done()
	final := resp.Request.URL.String()
	if !success(resp.StatusCode) {
		return response{}, &StatusError{URL: final, Status: resp.StatusCode}
	}
	b, truncated, err := readBody(resp)
	if err != nil {
		return response{}, err
	}
	return response{URL: final, ContentType: resp.Header.Get("Content-Type"), Body: b, Truncated: truncated}, nil
}

func success(status int) bool { return status >= 200 && status <= 299 }

// readBody reads resp's body, at most MaxBody of it.
func readBody(resp *http.Response) (b []byte, truncated bool, err error) {
	if b, err = io.ReadAll(io.LimitReader(resp.Body, MaxBody+1)); err != nil {
		return nil, false, err
	}
	if len(b) > MaxBody {
		return b[:MaxBody], true, nil
	}
	return b, false, nil
}

// send makes one request under the rules r (6.7), the one path every
// request takes: http and https only, the User-Agent with the app's name,
// version and home page (6.5), the address checks of every fetch, and
// r.Redirect before a redirect to another host. header doesn't go along
// on a redirect that leaves the first URL's origin, save for Accept
// (keepsHeaders). The caller reads the response's body, then calls done,
// which closes it.
func (c *Client) send(ctx context.Context, rawURL string, header http.Header, body []byte, r Rules) (resp *http.Response, done func(), err error) {
	u, err := CheckURL(rawURL)
	if err != nil {
		return nil, nil, err
	}
	method := http.MethodGet
	var rd io.Reader
	if body != nil {
		method, rd = http.MethodPost, bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, nil, err
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	req.Header.Set("User-Agent", c.agent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc, end := c.client(ctx, r)
	resp, err = hc.Do(req)
	if err != nil {
		end()
		var b *BlockedError
		if errors.As(err, &b) {
			return nil, nil, b
		}
		var re *RedirectError
		if errors.As(err, &re) {
			return nil, nil, re
		}
		return nil, nil, err
	}
	return resp, func() {
		resp.Body.Close()
		end()
	}, nil
}

// Headers a redirect to another origin keeps: they say nothing about the
// caller. The others may hold a key, or words from the project.
var plainHeaders = map[string]bool{"Accept": true, "User-Agent": true, "Content-Type": true}

// dropHeaders takes the caller's headers and the Referer off req, a
// redirect after the requests via, once any of them left the first one's
// origin. The HTTP client copies the first request's headers to every
// redirect, so a redirect back to the first origin gets none either: the
// other host chose where it goes.
func dropHeaders(req *http.Request, via []*http.Request) {
	left := !keepsHeaders(via[0].URL, req.URL)
	for _, v := range via[1:] {
		left = left || !keepsHeaders(via[0].URL, v.URL)
	}
	if !left {
		return
	}
	for k := range req.Header {
		if !plainHeaders[http.CanonicalHeaderKey(k)] {
			delete(req.Header, k)
		}
	}
}

// keepsHeaders reports whether a redirect from one URL to another stays on
// its origin: the same host and port, and never from https to http. An
// upgrade from http to https on the usual ports stays too.
func keepsHeaders(from, to *url.URL) bool {
	if Host(from) != Host(to) {
		return false
	}
	switch {
	case from.Scheme == to.Scheme:
		return port(from) == port(to)
	case from.Scheme == "http" && to.Scheme == "https":
		return port(from) == "80" && port(to) == "443"
	}
	return false
}

// port is u's port, its scheme's own when it names none.
func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// Request is a GET of a pipeline step (SPEC 6.5).
type Request struct {
	URL string
	// Header are the step's own headers, each checked with CheckHeader.
	// They don't follow a redirect to another host. A request without an
	// Accept asks for anything.
	Header http.Header
	// AnyStatus gives an answer whatever its status; else one that isn't
	// a success is a *StatusError.
	AnyStatus bool
}

// Response is the answer to a Request, its body read whole.
type Response struct {
	URL    string // after redirects
	Status int
	Header http.Header
	Body   []byte
}

// TooLargeError is a body over a limit.
type TooLargeError struct {
	Max  int64
	What string // whose body it is; "" is the response
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("web: %s is larger than %d MB", cmp.Or(e.What, "the response"), e.Max>>20)
}

// Get makes the request q under the rules r (6.7). A body over MaxBody is
// a *TooLargeError: cut JSON is no use to a later step.
func (c *Client) Get(ctx context.Context, q Request, r Rules) (Response, error) {
	s, err := c.Open(ctx, q, r)
	if err != nil {
		return Response{}, err
	}
	defer s.Close()
	if s.Length > MaxBody {
		return Response{}, &TooLargeError{Max: MaxBody}
	}
	b, err := io.ReadAll(io.LimitReader(s, MaxBody+1))
	if err != nil {
		return Response{}, err
	}
	if len(b) > MaxBody {
		return Response{}, &TooLargeError{Max: MaxBody}
	}
	return Response{URL: s.URL, Status: s.Status, Header: s.Header, Body: b}, nil
}

// Stream is an answer whose body the caller reads as it comes, for a
// download too large for memory. The caller limits what it reads, and
// closes it.
type Stream struct {
	URL    string // after redirects
	Status int
	Header http.Header
	Length int64 // what the server says the body has; -1 when unknown
	body   io.Reader
	done   func()
}

func (s *Stream) Read(p []byte) (int, error) { return s.body.Read(p) }

// Close ends the request.
func (s *Stream) Close() error {
	s.done()
	return nil
}

// Open makes the request q under the rules r (6.7) and gives its answer
// before the body is read.
func (c *Client) Open(ctx context.Context, q Request, r Rules) (*Stream, error) {
	h := http.Header{}
	for k, vs := range q.Header {
		for _, v := range vs {
			if err := CheckHeader(k, v); err != nil {
				return nil, err
			}
			h.Add(k, v)
		}
	}
	if h.Get("Accept") == "" {
		h.Set("Accept", "*/*")
	}
	resp, done, err := c.send(ctx, q.URL, h, nil, r)
	if err != nil {
		return nil, err
	}
	final := resp.Request.URL.String()
	if !q.AnyStatus && !success(resp.StatusCode) {
		done()
		return nil, &StatusError{URL: final, Status: resp.StatusCode}
	}
	return &Stream{URL: final, Status: resp.StatusCode, Header: resp.Header, Length: resp.ContentLength, body: resp.Body, done: done}, nil
}

// Text is the body as text: in the known charset its Content-Type names, else
// UTF-8 when it is that, else as browsers guess. Bytes that aren't valid
// become U+FFFD. ok is false for a body that isn't text, such as an image
// or a PDF, whatever its Content-Type says.
func (r Response) Text() (s string, ok bool) {
	if !strings.HasPrefix(http.DetectContentType(r.Body), "text/") {
		return "", false
	}
	ct := r.Header.Get("Content-Type")
	_, params, _ := mime.ParseMediaType(ct)
	if enc, _ := charset.Lookup(params["charset"]); enc == nil && utf8.Valid(r.Body) {
		return strings.TrimPrefix(string(r.Body), "\ufeff"), true
	}
	b, err := decode(r.Body, ct)
	if err != nil {
		b = bytes.ToValidUTF8(r.Body, []byte(string(utf8.RuneError)))
	}
	return strings.TrimPrefix(string(b), "\ufeff"), true
}

// WithQuery is the URL raw with the parameters q added after the ones it
// has. What a query can't hold as it is, such as a space an expression
// brought, is percent-encoded. raw must pass CheckURL.
func WithQuery(raw string, q url.Values) (string, error) {
	u, err := CheckURL(raw)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for i := 0; i < len(u.RawQuery); i++ {
		if c := u.RawQuery[i]; c <= ' ' || c >= 0x7f || strings.IndexByte("\"<>`", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	u.RawQuery = b.String()
	if len(q) > 0 {
		if u.RawQuery != "" && !strings.HasSuffix(u.RawQuery, "&") {
			u.RawQuery += "&"
		}
		u.RawQuery += q.Encode()
	}
	return u.String(), nil
}
