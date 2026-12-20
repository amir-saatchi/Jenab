package pipeline

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// A crash mid-run (2.7 step 2): a worker process (this test binary) starts
// a run whose first step writes and whose second waits, and is killed
// there (TerminateProcess on Windows, SIGKILL elsewhere). Opening the
// project again finds the lock, recovers, and the run reads interrupted;
// its first step's write stays, for Revert run.

const crashEnv = "JENAB_PIPELINE_CRASH_WORKER"

const crashPipeline = `version: 1
id: crash
trigger: {manual: true}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: x}}
  - {id: w, use: test.wait, timeout: 10m, with: {gate: crash}}
`

// TestCrashWorker is the worker side; it only runs inside the crash test.
func TestCrashWorker(t *testing.T) {
	spec := os.Getenv(crashEnv)
	if spec == "" {
		t.Skip("runs only as a crash test worker")
	}
	root, pid, _ := strings.Cut(spec, "|")
	e := newEnv(t, opts{root: root, pid: id.Project(pid)})
	rid := e.start("crash", TriggerManual, nil)
	e.entered("crash")
	fmt.Println("READY " + string(rid))
	select {} // until killed
}

func TestCrashMidRun(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, opts{root: root})
	e.save(crashPipeline)
	pid := e.pid
	e.stop()

	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashWorker$", "-test.v")
	cmd.Env = append(os.Environ(), crashEnv+"="+root+"|"+string(pid))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if r, ok := strings.CutPrefix(sc.Text(), "READY "); ok {
				ready <- r
			}
		}
		close(ready)
	}()
	var rid id.Run
	select {
	case r, ok := <-ready:
		if !ok {
			cmd.Wait()
			t.Fatal("the worker ended before READY")
		}
		rid = id.Run(r)
	case <-time.After(60 * time.Second):
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal("the worker never got READY")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	e2 := newEnv(t, opts{root: root, pid: pid})
	if _, err := os.Stat(filepath.Join(e2.proj.Dir, "jenab.lock")); err != nil {
		t.Fatalf("no lock after the reopen: %v", err)
	}
	row, steps := e2.wait(rid)
	if row.Status != store.RunInterrupted || row.Error != "the app stopped during the run" || stepStatuses(steps) != "put:success" ||
		!row.FinishedAt.Equal(steps[0].FinishedAt) {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if n := queryOne[int](e2, `SELECT count(*) FROM t WHERE k = 'a'`); n != 1 {
		t.Errorf("the committed write is gone: %d rows", n)
	}
	if !strings.Contains(e2.logs.String(), "did not end cleanly") || !strings.Contains(e2.logs.String(), "runs=1") {
		t.Errorf("no recovery in the log:\n%s", e2.logs.String())
	}
}
