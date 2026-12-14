//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
)

// retry checks a write that no one answers in time, through the real
// bridge and app (TASK-086 review, Q3): after the app's full wait the call
// returns "Not written yet", and the card stays open, marked as no call
// waiting. The user's answer then is recorded but writes nothing until
// the same call comes again; that call writes once. The next same call
// asks again. It takes the app's whole wait (5 minutes), so it isn't in
// "all".
func retry() error {
	if err := setWrites(config.MCPAskEvery); err != nil {
		return err
	}
	a, err := startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	if err := a.waitLoaded(); err != nil {
		return err
	}
	if _, err := a.waitPipe(); err != nil {
		return err
	}
	// Hidden, so no one answers the card by hand while the wait runs out.
	if _, err := a.bench("POST", "/hide"); err != nil {
		return err
	}
	b, err := startBridge(*home)
	if err != nil {
		return err
	}
	defer b.close()
	if _, err := b.initialize(); err != nil {
		return err
	}
	count := func() string {
		txt, _, _ := b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
		return clip(txt, 200)
	}
	waiting := func() []map[string]any {
		body, err := a.bench("GET", "/mcp")
		if err != nil {
			return nil
		}
		var s struct{ Waiting []map[string]any }
		json.Unmarshal(body, &s)
		return s.Waiting
	}
	row := map[string]any{"table": "prices", "rows": []any{map[string]any{"day": "2026-11-22", "coin": "BTC", "price": 93000}}}
	fmt.Printf("rows before: %q\n", count())

	start := time.Now()
	txt, isErr, err := b.call("insert", row)
	fmt.Printf("no answer, after %v: isError=%v %q %v\n", time.Since(start).Round(time.Second), isErr, clip(txt, 400), err)
	if err != nil || !isErr || !strings.Contains(txt, "Not written yet") {
		return errors.New("the call didn't end with \"Not written yet\"")
	}
	ws := waiting()
	fmt.Printf("cards: %v\n", ws)
	if len(ws) != 1 || ws[0]["detached"] != true {
		return errors.New("the card didn't stay, marked as no call waiting")
	}
	time.Sleep(300 * time.Millisecond)
	shot := filepath.Join(*home, "detached.png")
	if _, err := a.bench("POST", "/shot?path="+url.QueryEscape(shot)); err != nil {
		fmt.Printf("no picture of the hidden window: %v\n", err)
	} else {
		fmt.Printf("a picture of the window with the card: %s\n", shot)
	}
	if _, err := a.bench("POST", "/mcp/answer?grant=once"); err != nil {
		return err
	}
	fmt.Printf("rows after Once, with no call waiting: %q\n", count())

	txt, isErr, err = b.call("insert", row)
	fmt.Printf("the same call again: isError=%v %q %v\n", isErr, clip(txt, 300), err)
	if err != nil || isErr || !strings.Contains(txt, "Inserted 1 row") {
		return errors.New("the same call again didn't get the answer")
	}
	if ws := waiting(); len(ws) != 0 {
		return fmt.Errorf("a card shows after the write: %v", ws)
	}
	fmt.Printf("rows after: %q\n", count())

	// Once is used up: the same call yet again asks again.
	type answer struct {
		txt   string
		isErr bool
		err   error
	}
	res := make(chan answer, 1)
	go func() {
		txt, isErr, err := b.call("insert", row)
		res <- answer{txt, isErr, err}
	}()
	for deadline := time.Now().Add(20 * time.Second); len(waiting()) == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			return errors.New("the third call showed no card")
		}
	}
	if _, err := a.bench("POST", "/mcp/answer?grant=deny&note="+url.QueryEscape("once is enough")); err != nil {
		return err
	}
	r := <-res
	fmt.Printf("the third call, denied: isError=%v %q %v\n", r.isErr, clip(r.txt, 300), r.err)
	if r.err != nil || !r.isErr || !strings.Contains(r.txt, "once is enough") {
		return errors.New("the third call wasn't asked and denied")
	}
	fmt.Printf("rows at the end: %q\n", count())
	return nil
}
