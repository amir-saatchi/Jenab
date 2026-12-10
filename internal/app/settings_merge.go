package app

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/amir-saatchi/jenab/internal/config"
)

// SaveChanges saves what the UI changed from base, the settings it last
// read, to next, on top of the settings now. A change made meanwhile by
// something else, such as a project another app created over MCP turning
// its writes switch on, stays: only the values the UI changed are
// written. Save, by contrast, replaces every setting.
func (s *SettingsService) SaveChanges(ctx context.Context, base, next config.Settings) (v SettingsView, err error) {
	defer s.guard("settings.save", &err)
	if dir := next.DataFolder; dir != "" && dir != base.DataFolder && dir != s.settings.Get().DataFolder {
		// A folder the projects can't move to is refused, not reset to the
		// default (TASK-068).
		if err := s.dataFolderError(ctx, dir); err != nil {
			return s.withKeys(s.settings.view()), err
		}
	}
	loaded, problems, err := s.settings.update(func(cur *config.Settings) error {
		merged, err := MergeSettings(base, next, *cur)
		if err != nil {
			return err
		}
		*cur = merged
		return nil
	})
	return s.withKeys(settingsView(loaded, problems)), err
}

// MergeSettings makes the changes from base to next on cur: a value next
// changed takes next's value, and every other value keeps cur's. A map
// merges key by key, a key next removed goes, and a list of strings
// (such as mcp_writes) gains what next added and loses what it removed.
// Any other list is one value.
func MergeSettings(base, next, cur config.Settings) (config.Settings, error) {
	var b, n, c any
	for _, x := range []struct {
		from config.Settings
		to   *any
	}{{base, &b}, {next, &n}, {cur, &c}} {
		raw, err := json.Marshal(x.from)
		if err != nil {
			return cur, fmt.Errorf("app: settings: %w", err)
		}
		if err := json.Unmarshal(raw, x.to); err != nil {
			return cur, fmt.Errorf("app: settings: %w", err)
		}
	}
	raw, err := json.Marshal(merge3(b, n, c))
	if err != nil {
		return cur, fmt.Errorf("app: settings: %w", err)
	}
	var out config.Settings
	if err := json.Unmarshal(raw, &out); err != nil {
		return cur, fmt.Errorf("app: settings: %w", err)
	}
	return out, nil
}

// merge3 merges one JSON value; see MergeSettings.
func merge3(base, next, cur any) any {
	if reflect.DeepEqual(base, next) {
		return cur
	}
	bm, bok := base.(map[string]any)
	nm, nok := next.(map[string]any)
	if bok && nok {
		cm, _ := cur.(map[string]any)
		out := make(map[string]any, len(cm)+len(nm))
		for k, v := range cm {
			out[k] = v
		}
		for k, bv := range bm {
			nv, inNext := nm[k]
			cv, inCur := cm[k]
			switch {
			case !inNext:
				delete(out, k)
			case !inCur && reflect.DeepEqual(bv, nv):
				// Removed meanwhile, and next left it as it was: it stays
				// removed, not a null entry.
			default:
				out[k] = merge3(bv, nv, cv)
			}
		}
		for k, nv := range nm {
			if _, ok := bm[k]; !ok {
				out[k] = nv
			}
		}
		return out
	}
	bs, bok := stringList(base)
	ns, nok := stringList(next)
	cs, cok := stringList(cur)
	if bok && nok && cok {
		out := []any{}
		for _, v := range cs {
			if !slices.Contains(bs, v) || slices.Contains(ns, v) {
				out = append(out, v)
			}
		}
		for _, v := range ns {
			if !slices.Contains(bs, v) && !slices.ContainsFunc(out, func(o any) bool { return o == v }) {
				out = append(out, v)
			}
		}
		return out
	}
	return next
}

// stringList returns v as strings if it is a list of strings, or null.
func stringList(v any) ([]any, bool) {
	if v == nil {
		return nil, true
	}
	l, ok := v.([]any)
	if !ok {
		return nil, false
	}
	for _, x := range l {
		if _, ok := x.(string); !ok {
			return nil, false
		}
	}
	return l, true
}
