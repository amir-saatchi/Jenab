package netstep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/web"
)

// text is with's text field k; "" when it is missing.
func text(in *pipeline.Input, k string) (string, error) {
	switch v := in.With[k].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	default:
		return "", pipeline.Permanent(fmt.Errorf("%s is %s, not text", k, kindOf(v)))
	}
}

// needText is text for a field the step can't do without.
func needText(in *pipeline.Input, k string) (string, error) {
	s, err := text(in, k)
	if err == nil && s == "" {
		err = pipeline.Permanent(fmt.Errorf("%s is empty", k))
	}
	return s, err
}

// count is with's number field k, from 1; 0 when it is missing. More than
// most gives most.
func count(in *pipeline.Input, k string, most int) (int, error) {
	n := int64(0)
	switch v := in.With[k].(type) {
	case nil:
		return 0, nil
	case int:
		n = int64(v)
	case int64:
		n = v
	default:
		return 0, pipeline.Permanent(fmt.Errorf("%s is %s, not a whole number", k, kindOf(v)))
	}
	if n < 1 {
		return 0, pipeline.Permanent(fmt.Errorf("%s is %d; it must be at least 1", k, n))
	}
	return int(min(n, int64(most))), nil
}

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case string:
		return "text"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return "a number"
}

// scalar writes a text, number or boolean as a query or a header has it.
func scalar(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	}
	return "", false
}

// query is with's query: a null value leaves its parameter out, a list
// gives it once for each value.
func query(in *pipeline.Input) (url.Values, error) {
	q := url.Values{}
	if in.With["query"] == nil {
		return q, nil
	}
	m, ok := in.With["query"].(map[string]any)
	if !ok {
		return nil, pipeline.Permanent(fmt.Errorf("query is %s, not an object of names and values", kindOf(in.With["query"])))
	}
	for k, v := range m {
		vs, isList := v.([]any)
		if !isList {
			vs = []any{v}
		}
		for _, x := range vs {
			if x == nil {
				continue
			}
			s, ok := scalar(x)
			if !ok {
				return nil, pipeline.Permanent(fmt.Errorf("query's %s is %s; give text, a number, true or false, or a list of them", k, kindOf(x)))
			}
			q.Add(k, s)
		}
	}
	return q, nil
}

// headers are with's headers. Its errors name a header, never its value.
func headers(in *pipeline.Input) (http.Header, error) {
	if in.With["headers"] == nil {
		return nil, nil
	}
	m, ok := in.With["headers"].(map[string]any)
	if !ok {
		return nil, pipeline.Permanent(fmt.Errorf("headers is %s, not an object of names and values", kindOf(in.With["headers"])))
	}
	h := http.Header{}
	for k, v := range m {
		s, ok := scalar(v)
		if !ok {
			return nil, pipeline.Permanent(fmt.Errorf("the header %s is %s, not text", k, kindOf(v)))
		}
		if err := web.CheckHeader(k, s); err != nil {
			return nil, pipeline.Permanent(errors.New(strings.TrimPrefix(err.Error(), "web: ")))
		}
		h.Set(k, strings.TrimSpace(s))
	}
	return h, nil
}

// get is http.get.
func (s *steps) get(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	raw, err := needText(in, "url")
	if err != nil {
		return pipeline.Output{}, err
	}
	q, err := query(in)
	if err != nil {
		return pipeline.Output{}, err
	}
	h, err := headers(in)
	if err != nil {
		return pipeline.Output{}, err
	}
	fail := true
	switch v := in.With["fail_on_status"].(type) {
	case nil:
	case bool:
		fail = v
	default:
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("fail_on_status is %s, not true or false", kindOf(v)))
	}
	t, err := s.target(ctx, in, raw, in.Written["url"], len(h) > 0)
	if err != nil {
		return pipeline.Output{}, err
	}
	full, err := web.WithQuery(t.url, q)
	if err != nil {
		return pipeline.Output{}, pipeline.Permanent(errors.New("the URL can't be used"))
	}
	resp, err := s.d.Web.Get(ctx, web.Request{URL: full, Header: h, AnyStatus: !fail}, t.rules)
	if err != nil {
		return pipeline.Output{}, failed(ctx, t, err)
	}
	out := map[string]any{"status": int64(resp.Status), "headers": headerValues(resp.Header), "body": nil, "json": nil}
	var notes []string
	if body, ok := resp.Text(); ok {
		out["body"] = body
		out["json"], _ = parseJSON(body)
	} else {
		notes = append(notes, fmt.Sprintf("the body isn't text (%s, %d bytes), so body and json are null; http.download saves a file", http.DetectContentType(resp.Body), len(resp.Body)))
	}
	return pipeline.Output{Values: out, Preview: preview(notes, out)}, nil
}

// headerValues are an answer's headers, by their lower-case names, with
// the values of a repeated one joined. Set-Cookie is left out: a cookie is
// a credential, and the run log keeps outputs.
func headerValues(h http.Header) map[string]any {
	out := make(map[string]any, len(h))
	for k, vs := range h {
		if k = strings.ToLower(k); k != "set-cookie" {
			out[k] = strings.ToValidUTF8(strings.Join(vs, ", "), "\ufffd")
		}
	}
	return out
}

// parseJSON reads s as one JSON value, its whole numbers exact; false when
// it isn't one.
func parseJSON(s string) (any, bool) {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false
	}
	return numbers(v)
}

// numbers turns each json.Number in v into an int64 or a float64, in
// place.
func numbers(v any) (any, bool) {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n, true
		}
		f, err := v.Float64()
		if err != nil {
			return nil, false
		}
		return f, true
	case []any:
		for i := range v {
			x, ok := numbers(v[i])
			if !ok {
				return nil, false
			}
			v[i] = x
		}
	case map[string]any:
		for k := range v {
			x, ok := numbers(v[k])
			if !ok {
				return nil, false
			}
			v[k] = x
		}
	}
	return v, true
}

// preview is the run log's text for an output with notes: the notes, then
// the values. Without notes it is "", and the runner writes the values.
func preview(notes []string, values map[string]any) string {
	if len(notes) == 0 {
		return ""
	}
	s := "Note: " + strings.Join(notes, "\nNote: ")
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if len(s) > pipeline.PreviewMax {
			break
		}
		b, err := json.Marshal(values[k])
		if err != nil {
			continue
		}
		s += "\n" + k + ": " + string(b[:min(len(b), pipeline.PreviewMax)])
	}
	return strings.ToValidUTF8(s, "")
}
