package netstep

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
)

// A dry run's download is real, but the file leaves nothing in the
// project: no object, no version, no file (6.8).
func TestDryRunDownload(t *testing.T) {
	e := newEnv(t)
	got := 0
	e.mux.HandleFunc("/r", func(w http.ResponseWriter, _ *http.Request) {
		got++
		io.WriteString(w, pdf+"one")
	})
	e.approve("site.test")
	res, err := e.r.DryRun(e.ctx, pipeline.DryRequest{Project: e.proj.ID, YAML: `version: 1
id: get
trigger: {manual: true}
steps:
  - {id: d, use: http.download, with: {url: "` + e.at("site.test", "/r") + `", key: reports/a.pdf}}
  - {id: l, use: bucket.list, with: {prefix: reports/}}
`})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != string(store.RunSuccess) || len(res.Steps) != 2 || !strings.Contains(res.Steps[1].Preview, "reports/a.pdf") || !res.Outside {
		t.Errorf("%+v", res)
	}
	if got != 1 {
		t.Errorf("%d requests", got)
	}
	if _, err := e.proj.DB.HeadObject(e.ctx, "reports/a.pdf"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the object is in the project: %v", err)
	}
	for _, d := range []string{"objects", "tmp"} {
		if ents, err := os.ReadDir(filepath.Join(e.proj.Dir, d)); err != nil || len(ents) != 0 {
			t.Errorf("%s/ holds %v, %v", d, ents, err)
		}
	}
}

// A dry run calls no host that isn't approved: the caller asks first, and
// the run itself can't.
func TestDryRunHostNotApproved(t *testing.T) {
	e := newEnv(t)
	e.mux.HandleFunc("/r", func(http.ResponseWriter, *http.Request) { t.Error("the host was called") })
	res, err := e.r.DryRun(e.ctx, pipeline.DryRequest{Project: e.proj.ID, YAML: `version: 1
id: get
trigger: {manual: true}
steps:
  - {id: g, use: http.get, with: {url: "` + e.at("other.test", "/r") + `"}}
`})
	if err != nil || res.State != string(store.RunFailed) || !strings.Contains(res.Error, "not approved") || len(res.Steps) != 0 {
		t.Errorf("%+v, %v", res, err)
	}
}
