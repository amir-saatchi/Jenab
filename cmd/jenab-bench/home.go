package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// homeMarker is the file a user folder the bench made holds, so -home
// starts the app again only on such a folder (P3-13 review).
const homeMarker = ".jenab-bench"

// markHome marks dir as a user folder the bench made.
func markHome(dir string) error {
	return os.WriteFile(filepath.Join(dir, homeMarker), []byte("a user folder jenab-bench made; -home takes it\n"), 0o644)
}

// realDirs are the user's own folders, which a -home folder must stay
// out of: the app writes its settings into the folder it is given.
func realDirs() []string {
	var out []string
	for _, k := range []string{"LOCALAPPDATA", "APPDATA", "USERPROFILE"} {
		if v := os.Getenv(k); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// checkHome refuses a -home folder the app must not start on: one without
// the bench's marker, and one that is, holds or sits inside one of real,
// unless it is inside temp. A folder of the bench lies in temp by default.
func checkHome(dir string, real []string, temp string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("-home: %w", err)
	}
	inTemp := temp != "" && inside(abs, temp)
	if !inTemp {
		for _, check := range []struct {
			hit  func(r string) bool
			what string
		}{
			{func(r string) bool { return same(abs, r) }, "is your own folder"},
			{func(r string) bool { return inside(abs, r) }, "is inside your own folder"},
			{func(r string) bool { return inside(r, abs) }, "holds your own folder"},
		} {
			for _, r := range real {
				if check.hit(r) {
					return fmt.Errorf("-home: %s %s %s; give a folder jenab-bench made, in the temp folder", abs, check.what, r)
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(abs, homeMarker)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("-home: %s isn't a folder jenab-bench made: it has no %s (-hold -keep makes one)", abs, homeMarker)
		}
		return fmt.Errorf("-home: %w", err)
	}
	return nil
}

// same reports whether a and b are one folder, as Windows compares names.
func same(a, b string) bool {
	rel, ok := relative(a, b)
	return ok && rel == "."
}

// inside reports whether a lies below b.
func inside(a, b string) bool {
	rel, ok := relative(a, b)
	return ok && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// relative is a as a path from b, both made absolute; filepath.Rel
// compares names without case on Windows.
func relative(a, b string) (string, bool) {
	a, err := filepath.Abs(a)
	if err != nil {
		return "", false
	}
	b, err = filepath.Abs(b)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(b, a)
	return rel, err == nil
}
