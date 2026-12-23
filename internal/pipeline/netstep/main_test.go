package netstep

import (
	"os"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// TestMain lets the test binary be its own query worker, for db.query and
// the checks of a pipeline's SQL, and its own page worker, for
// html.extract.
func TestMain(m *testing.M) {
	sqlworker.IfWorker()
	pageworker.IfWorker()
	os.Exit(m.Run())
}
