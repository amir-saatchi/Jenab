package app

import (
	"os"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// TestMain lets the test binary be its own query worker, for the views'
// queries, and page worker.
func TestMain(m *testing.M) {
	sqlworker.IfWorker()
	pageworker.IfWorker()
	os.Exit(m.Run())
}
