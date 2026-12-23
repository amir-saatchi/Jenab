package netstep

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/store"
)

const pdf = "%PDF-1.7\n1 0 obj\n"

// partials are the unfinished files left in the project's tmp folder.
func (e *env) partials() []string {
	fs, _ := filepath.Glob(filepath.Join(e.proj.Dir, "tmp", "*.partial"))
	return fs
}

// stream answers with head and then zeros up to n bytes, and counts what
// it could send.
func stream(head string, n int64, length bool, sent *atomic.Int64) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if length {
			w.Header().Set("Content-Length", fmt.Sprint(n))
		}
		b := make([]byte, 256<<10)
		copy(b, head)
		for left := n; left > 0; {
			k, err := w.Write(b[:min(left, int64(len(b)))])
			sent.Add(int64(k))
			if err != nil {
				return
			}
			left -= int64(k)
			clear(b[:len(head)])
		}
	}
}

func TestDownload(t *testing.T) {
	e := newEnv(t)
	body := pdf + "one"
	e.mux.HandleFunc("/r", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html") // the bytes decide
		io.WriteString(w, body)
	})
	with := `{url: "` + e.at("site.test", "/r?key=query-secret") + `", key: "reports/${{ today() }}.pdf"}`
	good(t, e.step("http.download", with), `"mime":"application/pdf"`, fmt.Sprintf(`"size":%d`, len(body)), `"key":"reports/`)
	list, err := e.proj.DB.ListObjects(e.ctx, "reports/", "", 10)
	objs := list.Objects
	if err != nil || len(objs) != 1 {
		t.Fatalf("objects %+v, %v", objs, err)
	}
	if o := objs[0]; strings.Contains(o.SourceURL, "secret") || o.Version != 1 || !strings.HasPrefix(o.SourceURL, "http://site.test:") {
		t.Errorf("object %+v", o)
	}

	// The same file again adds no version; a changed one does.
	good(t, e.step("http.download", with), "no new version")
	body = pdf + "two"
	good(t, e.step("http.download", with), `"key":"reports/`)
	if o, err := e.proj.DB.HeadObject(e.ctx, objs[0].Key); err != nil || o.Version != 2 {
		t.Errorf("object %+v, %v", o, err)
	}
	if fs := e.partials(); len(fs) != 0 {
		t.Errorf("left %q", fs)
	}
}

// A file over max_size is not kept: a 60 MB one with the default of
// 50 MB, with and without a length from the server.
func TestDownloadLimit(t *testing.T) {
	e := newEnv(t)
	var known, chunked, small atomic.Int64
	e.mux.HandleFunc("/60", stream(pdf, 60<<20, true, &known))
	e.mux.HandleFunc("/60chunked", stream(pdf, 60<<20, false, &chunked))
	e.mux.HandleFunc("/2", stream(pdf, 2<<20, false, &small))
	bad(t, e.step("http.download", `{url: "`+e.at("site.test", "/60")+`", key: a.pdf}`), "larger than max_size, 50 MB")
	if n := known.Load(); n > 20<<20 {
		t.Errorf("sent %d bytes of a file known to be too large", n)
	}
	bad(t, e.step("http.download", `{url: "`+e.at("site.test", "/60chunked")+`", key: a.pdf}`), "larger than max_size, 50 MB")
	bad(t, e.step("http.download", `{url: "`+e.at("site.test", "/2")+`", key: a.pdf, max_size: 1MB}`), "larger than max_size, 1 MB")
	good(t, e.step("http.download", `{url: "`+e.at("site.test", "/2")+`", key: a.pdf, max_size: 2MB}`), `"size":2097152`)
	e.nothingLeft()
}

// Only the types of downloads.allowed_mime are kept, by the file's bytes
// and before the rest of it is downloaded.
func TestDownloadType(t *testing.T) {
	e := newEnv(t)
	var sent atomic.Int64
	e.mux.HandleFunc("/exe", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		stream("MZ\x90\x00\x03\x00\x00\x00", 40<<20, false, &sent)(w, r)
	})
	e.serve("/page", "application/pdf", "<!doctype html><html><body>Sign in</body></html>")
	e.serve("/csv", "text/csv", "a,b\n1,2\n")
	e.serve("/empty", "application/pdf", "")
	get := func(p, key string) store.RunStep {
		return e.step("http.download", `{url: "`+e.at("site.test", p)+`", key: `+key+`}`)
	}
	bad(t, get("/exe", "a.pdf"), "downloads.allowed_mime in config.yaml")
	if n := sent.Load(); n > 20<<20 {
		t.Errorf("sent %d bytes of a refused file", n)
	}
	bad(t, get("/page", "b.pdf"), "web page", "html.extract")
	bad(t, get("/empty", "c.pdf"), "empty file")
	good(t, get("/csv", "d.csv"), "text/csv")
	e.mime.AllowedMIME = []string{"image/*"}
	bad(t, get("/csv", "e.csv"), "text/csv", "downloads.allowed_mime")
	e.serve("/gif", "", "GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	good(t, get("/gif", "f.gif"), "image/gif")
	if l, err := e.proj.DB.ListObjects(e.ctx, "", "", 10); err != nil || len(l.Objects) != 2 {
		t.Errorf("kept %+v, %v", l, err)
	}
}

// A connection cut before the end keeps nothing, and a canceled run ends
// soon and leaves no file.
func TestDownloadCutAndCanceled(t *testing.T) {
	e := newEnv(t)
	e.mux.HandleFunc("/cut", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		io.WriteString(w, pdf+strings.Repeat("x", 100000))
	})
	bad(t, e.step("http.download", `{url: "`+e.at("site.test", "/cut")+`", key: a.pdf}`), "failed")
	hung := make(chan struct{})
	e.mux.HandleFunc("/hang", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, pdf+strings.Repeat("x", 100000))
		w.(http.Flusher).Flush()
		close(hung)
		<-r.Context().Done()
	})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: http.download, with: {url: \"" + e.at("site.test", "/hang") + "\", key: a.pdf}}\n")
	rid := e.start()
	<-hung
	at := time.Now()
	if !e.r.Stop(e.pid, rid) {
		t.Fatal("the run isn't going")
	}
	if _, err := e.r.WaitRun(e.ctx, e.pid, rid); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > 10*time.Second {
		t.Errorf("the canceled run took %s", d)
	}
	e.nothingLeft()
	if l, err := e.proj.DB.ListObjects(e.ctx, "", "", 10); err != nil || len(l.Objects) != 0 {
		t.Errorf("kept %+v, %v", l, err)
	}
}

func zipOf(t *testing.T, files map[string]string) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(f, body)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func utf16le(s string) string {
	b := []byte("\xff\xfe")
	for _, r := range s {
		b = append(b, byte(r), byte(r>>8))
	}
	return string(b)
}

// The server's type picks among the text types and nothing else: it never
// turns binary into text or text into binary, nor a zip into another file,
// and web pages and SVGs don't pass as text or XML.
func TestDownloadClaims(t *testing.T) {
	e := newEnv(t)
	word := zipOf(t, map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body/></w:document>`})
	other := zipOf(t, map[string]string{"META-INF/MANIFEST.MF": "Manifest-Version: 1.0\n", "a.class": "x"})
	const docxType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	long := "<!-- " + strings.Repeat("x", 3000) + " -->"
	for i, c := range []struct{ claim, body, want string }{ // want "" is refused
		{"text/csv", "a,b\n1,2\n", "text/csv"},
		{"text/tab-separated-values", "a\tb\n", "text/tab-separated-values"},
		{"application/json; charset=utf-8", `{"a": 1}`, "application/json"},
		{"text/markdown", "# Title\n", "text/markdown"},
		{"", "just text", "text/plain"},
		{"application/pdf", "just text", "text/plain"},
		{"image/png", "just text", "text/plain"},
		{"text/html", "just text", "text/plain"},
		{"text/csv", pdf, "application/pdf"},
		{"text/plain", "GIF89a\x01\x00\x01\x00\x00\x00\x00;", "image/gif"},
		{"text/plain", "MZ\x90\x00\x03\x00\x00\x00", ""},
		{"text/csv", strings.Repeat("a,b\n", 50000) + "\x00\x01\x02", ""},
		{"text/plain", utf16le("plain text"), "text/plain"},

		{"text/xml", `<?xml version="1.0"?><rss><channel/></rss>`, "text/xml"},
		{"text/xml", `<?xml version="1.0"?>` + long + `<data><svg/></data>`, "text/xml"},
		{"text/xml", `<?xml version="1.0"?>` + long + `<svg xmlns="http://www.w3.org/2000/svg"/>`, ""},
		{"text/xml", `<?xml version="1.0"?><s:svg xmlns:s="http://www.w3.org/2000/svg"/>`, ""},
		{"text/plain", "\ufeff \n<svg><script/></svg>", ""},
		{"text/plain", utf16le("<svg><script/></svg>"), ""},
		{"text/plain", "\ufeff\n<!-- c --><HTML><script></script>", ""},
		{"application/json", "\ufeff<script>1</script>", ""},
		{"text/xml", `<?xml version="1.0"?><!DOCTYPE html PUBLIC "x" "y"><html/>`, ""},
		{"text/xml", `<?xml version="1.0"?><h:html xmlns:h="http://www.w3.org/1999/xhtml"/>`, ""},
		{"text/xml", `<?xml version="1.0"?><!DOCTYPE x [<!ENTITY a "<b>">]><svg/>`, ""},
		{"text/xml", `<?xml version="1.0"?><!--` + strings.Repeat("x", 100<<10) + `--><svg/>`, ""},
		{"text/plain", "a < b and <svg> later", "text/plain"},
		{"text/plain", strings.Repeat(" ", 70<<10) + "<html><script></script></html>", ""},
		{"text/plain", strings.Repeat("\n", 70<<10) + "<svg><script/></svg>", ""},
		{"text/plain", "\ufeff" + strings.Repeat("\r\n", 40<<10) + "<svg/>", ""},
		{"text/plain", utf16le(strings.Repeat(" ", 40<<10) + "<svg/>"), ""},
		{"text/plain", strings.Repeat(" ", 60<<10) + "<svg/>", ""},
		{"text/plain", strings.Repeat(" ", 60<<10) + "words", "text/plain"},
		{"text/plain", strings.Repeat(" ", 3000), "text/plain"},

		{"application/zip", word, docxType},
		{"application/octet-stream", word, docxType},
		{docxType, other, "application/zip"},
		{"application/java-archive", other, "application/zip"},
		{"text/csv", other, "application/zip"},
	} {
		key := fmt.Sprintf("f%d.bin", i)
		e.serve("/"+key, c.claim, c.body)
		s := e.step("http.download", `{url: "`+e.at("site.test", "/"+key)+`", key: `+key+`}`)
		o, err := e.proj.DB.HeadObject(e.ctx, key)
		switch {
		case c.want == "":
			bad(t, s, "/"+key)
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%d: %.60q was kept as %s", i, c.body, o.MIME)
			}
		case s.Status != store.RunSuccess || err != nil:
			t.Errorf("%d: %s claimed for %.60q: %s, %v", i, c.claim, c.body, s.Error, err)
		default:
			if got, _, _ := strings.Cut(o.MIME, ";"); got != c.want {
				t.Errorf("%d: %s claimed for %.60q: kept as %s, want %s", i, c.claim, c.body, got, c.want)
			}
		}
	}
	// The list decides about a Word document and a zip on their own.
	e.mime.AllowedMIME = []string{docxType}
	e.serve("/w", "", word)
	e.serve("/z", "", other)
	good(t, e.step("http.download", `{url: "`+e.at("site.test", "/w")+`", key: w.docx}`), docxType)
	bad(t, e.step("http.download", `{url: "`+e.at("site.test", "/z")+`", key: z.docx}`), "application/zip")
	e.nothingLeft()
}

// nothingLeft fails the test if a file is left in the project's tmp
// folder, or in its objects without a file at the top of the bucket.
func (e *env) nothingLeft() {
	e.t.Helper()
	if fs := e.partials(); len(fs) != 0 {
		e.t.Errorf("left %q", fs)
	}
	l, err := e.proj.DB.ListObjects(e.ctx, "", "", 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	known := map[string]bool{}
	for _, o := range l.Objects {
		known[o.SHA256] = true
	}
	err = filepath.WalkDir(filepath.Join(e.proj.Dir, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !known[d.Name()] {
			e.t.Errorf("left %s in objects", d.Name())
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.t.Error(err)
	}
}
