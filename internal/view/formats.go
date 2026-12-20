package view

import (
	"errors"
	"time"
	_ "time/tzdata" // IANA zones on a machine without Go's zone files (SPEC 6.2)

	"github.com/amir-saatchi/jenab/internal/cron"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The custom formats of SPEC 10: cron, iana-tz and go-duration. A value
// that isn't text passes them; its type is the schema's to check.

var customFormats = []*jsonschema.Format{
	{Name: "cron", Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return CronCheck(s)
	}},
	{Name: "iana-tz", Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return checkZone(s)
	}},
	{Name: "go-duration", Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return checkDuration(s)
	}},
}

// checkZone accepts an IANA zone name, such as Europe/Berlin or UTC.
// Local is the machine's zone, not a name: a pipeline leaves timezone out
// for that.
func checkZone(s string) error {
	switch {
	case s == "":
		return errors.New("leave timezone out for the user's local time zone")
	case s == "Local":
		return errors.New("Local is not an IANA name; leave timezone out for the user's local time zone")
	}
	if _, err := time.LoadLocation(s); err != nil {
		return errors.New("not an IANA time zone name, such as Europe/Berlin, Asia/Tehran or UTC")
	}
	return nil
}

// checkDuration accepts a positive Go duration, such as 30s, 5m or 1h30m.
func checkDuration(s string) error {
	d, err := time.ParseDuration(s)
	switch {
	case err != nil:
		return errors.New("write it as a number and a unit: 30s, 5m or 1h30m")
	case d <= 0:
		return errors.New("must be more than 0")
	}
	return nil
}

// CronCheck checks a schedule (SPEC 6.2): cron.Check, the strict 5-field
// check with the 9-year lookahead. It is a variable so tests can swap it;
// it must be safe for concurrent use.
var CronCheck = cron.Check

// checkCron is CronCheck as it is built.
func checkCron(s string) error { return cron.Check(s) }
