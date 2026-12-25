package engine

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
)

// Events carry how the reports changed, so that a report is what you get by making all of
// the changes in turn. An edit is one such change, to a value as encoding/json decodes it.
type edit struct {
	At     []any   `json:"at,omitempty"` // names of fields and places in lists that lead to it
	To     any     `json:"to,omitempty"` // what is there now, unless one of the others is set
	Gone   bool    `json:"gone,omitempty"`
	Splice *splice `json:"splice,omitempty"`
}

// splice replaces part of a list.
type splice struct {
	From int   `json:"from"`
	Cut  int   `json:"cut,omitempty"`
	Add  []any `json:"add,omitempty"`
}

// edits returns what makes one value into another.
func edits(was, now any) (found []edit) {
	var compare func(was, now any, at []any)
	compare = func(was, now any, at []any) {
		if reflect.DeepEqual(was, now) {
			return
		}
		inside := func(key any) []any { return append(slices.Clone(at), key) }
		switch now := now.(type) {
		case map[string]any:
			was, ok := was.(map[string]any)
			if !ok {
				break
			}
			for _, key := range slices.Sorted(maps.Keys(was)) {
				if _, ok := now[key]; !ok {
					found = append(found, edit{At: inside(key), Gone: true})
				}
			}
			for _, key := range slices.Sorted(maps.Keys(now)) {
				if old, ok := was[key]; ok {
					compare(old, now[key], inside(key))
				} else {
					found = append(found, edit{At: inside(key), To: now[key]})
				}
			}
			return
		case []any:
			was, ok := was.([]any)
			if !ok {
				break
			}
			if len(was) == len(now) {
				for i := range now {
					compare(was[i], now[i], inside(i))
				}
				return
			}
			short := min(len(was), len(now))
			start, end := 0, 0
			for start < short && reflect.DeepEqual(was[start], now[start]) {
				start++
			}
			for end < short-start && reflect.DeepEqual(was[len(was)-1-end], now[len(now)-1-end]) {
				end++
			}
			found = append(found, edit{At: at, Splice: &splice{start, len(was) - end - start, now[start : len(now)-end]}})
			return
		}
		found = append(found, edit{At: at, To: now})
	}
	compare(was, now, nil)
	return found
}

// make changes a value, which it may do in place, and returns the result.
func (e edit) make(value any) (any, error) {
	if len(e.At) == 0 {
		if e.Splice == nil {
			return e.To, nil
		}
		list, ok := value.([]any)
		s := e.Splice
		if !ok || s.From < 0 || s.Cut < 0 || s.From > len(list)-s.Cut {
			return nil, fmt.Errorf("an event changes a list that isn't there")
		}
		return append([]any{}, slices.Concat(list[:s.From], s.Add, list[s.From+s.Cut:])...), nil
	}
	rest := e
	rest.At = e.At[1:]
	switch in := value.(type) {
	case map[string]any:
		key, ok := e.At[0].(string)
		if !ok {
			break
		}
		if e.Gone && len(rest.At) == 0 {
			delete(in, key)
			return in, nil
		}
		changed, err := rest.make(in[key])
		in[key] = changed
		return in, err
	case []any:
		i, ok := e.At[0].(float64) // as it is once it was written down
		if !ok || i < 0 || i >= float64(len(in)) || i != float64(int(i)) {
			break
		}
		changed, err := rest.make(in[int(i)])
		in[int(i)] = changed
		return in, err
	}
	return nil, fmt.Errorf("an event changes %v, which isn't there", e.At[0])
}
