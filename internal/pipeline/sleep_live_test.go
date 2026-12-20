//go:build windows

package pipeline

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/power"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// TestSleepLive is P4-10's live check on a real PC: a schedule every 2
// minutes runs for JENAB_SLEEP_LIVE minutes on the real clock with the
// real power events, in a scratch data folder. Let the PC nap (Modern
// Standby) at least once while it runs. Every wake that missed a time
// must give a run within a minute, and the log (JENAB_SLEEP_LOG, or the
// test's output) has the suspend and resume times. It changes no power
// setting and puts nothing to sleep.
func TestSleepLive(t *testing.T) {
	mins, _ := strconv.Atoi(os.Getenv("JENAB_SLEEP_LIVE"))
	if mins <= 0 {
		t.Skip("set JENAB_SLEEP_LIVE to the minutes to run, and let the PC nap meanwhile")
	}
	ctx := context.Background()
	out := os.Stderr
	if p := os.Getenv("JENAB_SLEEP_LOG"); p != "" {
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		out = f
	}
	log := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	root := t.TempDir()
	reg, err := store.OpenRegistry(ctx, testPaths(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: testPaths(root), Registry: reg, Log: log})
	defer pm.CloseAll(ctx)
	pid, err := pm.Create(ctx, "live")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	cat := testCatalog(&steps{gates: map[string]*gate{}, tries: map[string]int{}, late: make(chan error, 10), first: map[string]string{}})
	(&env{t: t, ctx: ctx, proj: p, cat: cat}).save(scheduled("p", "*/2 * * * *", ""))

	var mu sync.Mutex
	var naps []span // from the power events
	var asleep time.Time
	watch := func(f func(power.Event)) (func(), error) {
		return power.Watch(func(e power.Event) {
			mu.Lock()
			switch {
			case e == power.Suspend:
				asleep = time.Now()
			case e == power.Resume && !asleep.IsZero():
				naps = append(naps, span{from: asleep, to: time.Now()})
				asleep = time.Time{}
			}
			mu.Unlock()
			f(e)
		})
	}
	appCtx, cancel := context.WithCancel(ctx)
	r := New(Deps{Context: appCtx, Projects: pm, Steps: cat, Log: log})
	s := NewScheduler(SchedulerDeps{Context: appCtx, Runs: r, Projects: pm, Power: watch, Log: log})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Duration(mins) * time.Minute)
	s.Stop()
	r.Refuse()
	cancel()
	r.Wait(ctx)

	runs, err := p.DB.Runs(ctx, "p", 0)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("%d runs, %d naps", len(runs), len(naps))
	for _, rn := range runs {
		t.Logf("run %s %s %s", rn.QueuedAt.Local().Format(time.TimeOnly), rn.Trigger, rn.Status)
	}
	missed := 0
	for _, n := range naps {
		t.Logf("nap %s to %s", n.from.Local().Format(time.TimeOnly), n.to.Local().Format(time.TimeOnly))
		// A nap over an even minute missed a time: a run must follow the
		// wake within a minute.
		even := n.from.Truncate(2 * time.Minute).Add(2 * time.Minute)
		if even.After(n.to) {
			continue
		}
		missed++
		ok := false
		for _, rn := range runs {
			if d := rn.QueuedAt.Sub(n.to); d >= -time.Second && d <= time.Minute {
				ok = true
			}
		}
		if !ok {
			t.Errorf("no run within a minute of the wake at %s", n.to.Local().Format(time.TimeOnly))
		}
	}
	if missed == 0 {
		t.Fatal("no nap over a scheduled time during the test")
	}
}
