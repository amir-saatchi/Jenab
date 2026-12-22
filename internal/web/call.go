package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
)

// response is an API answer or a feed, read whole up to MaxBody.
type response struct {
	URL         string // after redirects
	ContentType string
	Body        []byte
	Truncated   bool
}

// call makes one request under the rules r (6.7): http and https only,
// the User-Agent with the app's name, version and home page (6.5), the
// address checks of every fetch, and r.Redirect before a redirect to
// another host. A status that isn't a success is a *StatusError. body,
// if set, is sent as JSON with a POST.
func (c *Client) call(ctx context.Context, rawURL string, header http.Header, body []byte, r Rules) (response, error) {
	u, err := CheckURL(rawURL)
	if err != nil {
		return response{}, err
	}
	method := http.MethodGet
	var rd io.Reader
	if body != nil {
		method, rd = http.MethodPost, bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return response{}, err
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	req.Header.Set("User-Agent", c.agent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc, done := c.client(ctx, r)
	defer done()
	resp, err := hc.Do(req)
	if err != nil {
		var b *BlockedError
		if errors.As(err, &b) {
			return response{}, b
		}
		var re *RedirectError
		if errors.As(err, &re) {
			return response{}, re
		}
		return response{}, err
	}
	defer resp.Body.Close()
	final := resp.Request.URL.String()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return response{}, &StatusError{URL: final, Status: resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return response{}, err
	}
	out := response{URL: final, ContentType: resp.Header.Get("Content-Type"), Body: b}
	if len(b) > MaxBody {
		out.Body, out.Truncated = b[:MaxBody], true
	}
	return out, nil
}
