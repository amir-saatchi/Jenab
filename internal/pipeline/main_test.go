package pipeline

import (
	"os"
	"testing"

	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// TestMain lets the test binary be its own query worker, for db.query and
// the checks of a pipeline's SQL.
func TestMain(m *testing.M) {
	sqlworker.IfWorker()
	os.Exit(m.Run())
}
