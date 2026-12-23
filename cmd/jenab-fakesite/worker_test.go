package main

import (
	"os"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pageworker"
)

// TestMain lets the test binary be the page worker of the page reader.
func TestMain(m *testing.M) {
	pageworker.IfWorker()
	os.Exit(m.Run())
}
