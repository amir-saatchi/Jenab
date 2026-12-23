package web

import (
	"net/url"
	"time"

	"github.com/amir-saatchi/jenab/internal/webcheck"
)

// The checks that need no connection are in internal/webcheck, which a
// pipeline's save uses too; these are their names here.

type (
	BlockedError = webcheck.BlockedError
	Selector     = webcheck.Selector
)

const (
	MaxSearchLimit   = webcheck.MaxSearchLimit
	MaxFeedLimit     = webcheck.MaxFeedLimit
	DefaultFeedSince = webcheck.DefaultFeedSince
)

var ErrSelectorTime = webcheck.ErrSelectorTime

func CheckURL(raw string) (*url.URL, error)                 { return webcheck.CheckURL(raw) }
func Host(u *url.URL) string                                { return webcheck.Host(u) }
func ParseHost(s string) (string, error)                    { return webcheck.ParseHost(s) }
func CheckHeader(name, value string) error                  { return webcheck.CheckHeader(name, value) }
func ParseSelector(s string) (*Selector, error)             { return webcheck.ParseSelector(s) }
func ParseSince(s string, now time.Time) (time.Time, error) { return webcheck.ParseSince(s, now) }
func ParseSpan(s string, now time.Time) (time.Time, error)  { return webcheck.ParseSpan(s, now) }
