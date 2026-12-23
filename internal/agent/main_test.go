package agent

import (
	"os"
	"os/exec"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// workersEnv says this process may start query workers.
const workersEnv = "JENAB_TEST_QUERY_WORKERS"

// TestMain runs this program as a query worker when it is started as one.
// Only a process withWorkers started can start them: a project opened in a
// synctest bubble would start one there, and the bubble's clock never
// moves while it waits for another process. Page workers need no such care:
// only a fetch starts one, and no test fetches in a bubble.
func TestMain(m *testing.M) {
	pageworker.IfWorker()
	if os.Getenv(workersEnv) != "" || len(os.Args) > 1 && os.Args[1] == sqlworker.Flag {
		sqlworker.IfWorker()
	}
	os.Exit(m.Run())
}

// withWorkers reports whether this process can start query workers, as
// save_pipeline needs. If it can't, it runs the test t in one that can,
// and t returns.
func withWorkers(t *testing.T) bool {
	t.Helper()
	if os.Getenv(workersEnv) != "" {
		return true
	}
	c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.timeout=2m")
	c.Env = append(os.Environ(), workersEnv+"=1")
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	return false
}
