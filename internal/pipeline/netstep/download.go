package netstep

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/amir-saatchi/jenab/internal/bucket"
	"github.com/amir-saatchi/jenab/internal/docx"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// download is http.download. The file goes to the project's tmp folder
// first and is stored once it is whole: storing holds a lock that the
// bucket's clean-up waits for, which a slow server must not hold.
func (s *steps) download(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	if in.With["connection"] != nil {
		// P4-07 brings connections.
		return pipeline.Output{}, pipeline.Permanent(errors.New("a download through a connection isn't in this version yet; use url"))
	}
	raw, err := needText(in, "url")
	if err != nil {
		return pipeline.Output{}, err
	}
	key, err := needText(in, "key")
	if err != nil {
		return pipeline.Output{}, err
	}
	if err := bucket.CheckKey(key); err != nil {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("key: %w", err))
	}
	h, err := headers(in)
	if err != nil {
		return pipeline.Output{}, err
	}
	limit, err := view.DownloadSize(in.With["max_size"])
	if err != nil {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("max_size %w", err))
	}
	t, err := s.target(ctx, in, raw, in.Written["url"], len(h) > 0)
	if err != nil {
		return pipeline.Output{}, err
	}
	full, err := web.WithQuery(t.url, nil)
	if err != nil {
		return pipeline.Output{}, pipeline.Permanent(errors.New("the URL can't be used"))
	}
	resp, err := s.d.Web.Open(ctx, web.Request{URL: full, Header: h}, t.rules)
	if err != nil {
		return pipeline.Output{}, failed(ctx, t, err)
	}
	defer resp.Close()
	tooLarge := pipeline.Permanent(fmt.Errorf("the file at %s is larger than max_size, %s", t.shown, sizeText(limit)))
	if resp.Length > limit {
		return pipeline.Output{}, tooLarge
	}
	// The type comes from the bytes, never from what the server says, and
	// a file that isn't kept isn't downloaded either.
	head, err := io.ReadAll(io.LimitReader(resp, bucket.HeadSize))
	if err != nil {
		return pipeline.Output{}, failed(ctx, t, err)
	}
	if len(head) == 0 {
		return pipeline.Output{}, fmt.Errorf("%s gave an empty file", t.shown)
	}
	// The server's type only picks among the text types, for plain text.
	declared, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	mt := bucket.RefineText(bucket.DetectMIME(head, key), declared)
	text := isText(mt)
	if text {
		more, err := io.ReadAll(io.LimitReader(resp, markupHead-int64(len(head))))
		if err != nil {
			return pipeline.Output{}, failed(ctx, t, err)
		}
		head = append(head, more...)
		if m := markupType(head, len(head) < markupHead); m != "" {
			mt = m
		}
	}
	if !s.allows(mt) && !(mt == zipMIME && s.allows(docx.MIME)) {
		return pipeline.Output{}, notAllowed(t, mt)
	}

	dir := filepath.Join(in.Project.Dir, "tmp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return pipeline.Output{}, err
	}
	f, err := os.CreateTemp(dir, "download-*.partial")
	if err != nil {
		return pipeline.Output{}, err
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()
	sum := sha256.New()
	to := io.MultiWriter(f, sum)
	if text && !isUTF16(head) {
		to = io.MultiWriter(textOnly{}, f, sum)
	}
	size, err := io.Copy(to, io.LimitReader(io.MultiReader(bytes.NewReader(head), resp), limit+1))
	switch {
	case err != nil && ctx.Err() != nil:
		return pipeline.Output{}, err
	case errors.Is(err, errBinary):
		return pipeline.Output{}, notAllowed(t, unknownMIME)
	case err != nil:
		var pe *os.PathError
		if errors.As(err, &pe) {
			return pipeline.Output{}, fmt.Errorf("saving the file: %w", pe.Err)
		}
		return pipeline.Output{}, failed(ctx, t, err)
	case size > limit:
		return pipeline.Output{}, tooLarge
	}
	resp.Close()
	// A Word document is known by its parts; every other zip is stored as
	// a zip, whatever the server or the key calls it.
	if mt == zipMIME {
		if w := docx.Detect(f, size); w != "" {
			mt = w
		}
		if !s.allows(mt) {
			return pipeline.Output{}, notAllowed(t, mt)
		}
	}

	// The same file as the object's current version adds no version: a
	// retry, or a run that found nothing new, leaves it as it is.
	cur, err := in.DB.HeadObject(ctx, key)
	switch {
	case err == nil && cur.SHA256 == hex.EncodeToString(sum.Sum(nil)) && cur.MIME == mt:
		return pipeline.Output{Values: map[string]any{"key": cur.Key, "size": cur.Size, "mime": cur.MIME},
			Preview: fmt.Sprintf("%s is as it was (%d bytes, %s); no new version", cur.Key, cur.Size, cur.MIME)}, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return pipeline.Output{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return pipeline.Output{}, err
	}
	obj, err := in.DB.PutObject(store.WithQueueHold(ctx, in.Hold), in.Priority, in.Source, key, f,
		store.PutOptions{Source: "http", SourceURL: shown(resp.URL), MaxSize: limit, TextMIME: declared})
	if err != nil {
		return pipeline.Output{}, err
	}
	return pipeline.Output{Values: map[string]any{"key": obj.Key, "size": obj.Size, "mime": obj.MIME}}, nil
}

const zipMIME = "application/zip"

// allows reports whether files of the type mt, with or without
// parameters, are kept.
func (s *steps) allows(mt string) bool {
	base, _, _ := strings.Cut(mt, ";")
	return s.d.Allows(strings.TrimSpace(base))
}

func notAllowed(t target, mt string) error {
	base, _, _ := strings.Cut(mt, ";")
	msg := fmt.Sprintf("the file at %s is %s, a type downloads.allowed_mime in config.yaml doesn't allow", t.shown, base)
	switch base {
	case "text/html":
		msg = fmt.Sprintf("%s gave a web page (text/html), which http.download doesn't keep; read a page with html.extract", t.shown)
	case unknownMIME:
		msg = fmt.Sprintf("the file at %s is of a type Jenab doesn't know (application/octet-stream), which downloads.allowed_mime in config.yaml doesn't allow", t.shown)
	}
	return pipeline.Permanent(errors.New(msg))
}

func sizeText(n int64) string {
	switch {
	case n%(1<<20) == 0:
		return fmt.Sprintf("%d MB", n>>20)
	case n%(1<<10) == 0:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}
