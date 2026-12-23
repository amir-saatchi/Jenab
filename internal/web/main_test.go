package web

import (
	"os"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pageworker"
)

// TestMain lets the test binary be its own page worker.
func TestMain(m *testing.M) {
	pageworker.IfWorker()
	os.Exit(m.Run())
}
