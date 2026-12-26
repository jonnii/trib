package engine

import (
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"strings"
)

// code is the code base that simulated clients work on: lines, by file. A line defines
// a symbol, uses one, or is a bug. Each ends in a # and who wrote it, so that a lost or
// repeated change shows. Whether code is good follows from the lines alone, so the
// simulator knows the right answer without asking trib.
type code map[string][]string

const baseFile = "src/common/base"

// newCode is what every simulation starts from.
func newCode() code {
	c := code{"docs/notes": {"note 0 #base", "note 1 #base"}}
	for i := range 4 {
		c[baseFile] = append(c[baseFile], fmt.Sprintf("def base%d #base", i), fmt.Sprintf("def spare%d #base", i))
	}
	for _, file := range []string{"src/common/more", "src/a/one", "src/a/two", "src/b/one", "src/b/two"} {
		c[file] = []string{"use base0 #base", "use base1 #base", "use base2 #base"}
	}
	return c
}

func (c code) clone() code {
	d := code{}
	for file, lines := range c {
		d[file] = slices.Clone(lines)
	}
	return d
}

// fails says why a check fails, or returns nothing if the code is good.
func (c code) fails(check string) string {
	if why := c.problems(check); len(why) > 0 {
		return why[0]
	}
	return ""
}

// without leaves out the lines that begin with something.
func (c code) without(start string) code {
	d := code{}
	for file, lines := range c {
		for _, line := range lines {
			if !strings.HasPrefix(line, start) {
				d[file] = append(d[file], line)
			}
		}
	}
	return d
}

// odd says whether this has work that no machine of trib can check for a while.
func (c code) odd(seed uint64) bool {
	for _, lines := range c {
		for _, line := range lines {
			if id, ok := strings.CutPrefix(line, "def "); ok && !strings.HasSuffix(line, " #base") && pick(seed, "odd", id)%5 == 0 {
				return true
			}
		}
	}
	return false
}

// problems lists all that is wrong. The checks a and b look at one part of the code each,
// all looks at both, and deep finds what those miss.
func (c code) problems(check string) (found []string) {
	switch check {
	case "all":
		return append(c.problems("a"), c.problems("b")...)
	case "smoke":
		return nil // it looks at what runs, and all of that answers
	case "deep":
		for _, file := range slices.Sorted(maps.Keys(c)) {
			for _, line := range c[file] {
				if strings.HasPrefix(line, "slowbug ") {
					found = append(found, file+": "+line)
				}
			}
		}
		return found
	}
	defined := map[string]bool{}
	var uses [][2]string
	for _, file := range slices.Sorted(maps.Keys(c)) {
		if !strings.HasPrefix(file, "src/common/") && !strings.HasPrefix(file, "src/"+check+"/") {
			continue
		}
		for _, line := range c[file] {
			word, rest, _ := strings.Cut(line, " ")
			name, _, _ := strings.Cut(rest, " ")
			switch word {
			case "def":
				if defined[name] {
					found = append(found, fmt.Sprintf("%s: %s is defined twice", file, name))
				}
				defined[name] = true
			case "use":
				uses = append(uses, [2]string{file, name})
			case "note", "slowbug":
			default: // a bug, or what is left of a conflict
				found = append(found, file+": "+line)
			}
		}
	}
	if len(defined) == 0 {
		found = append(found, "there is no code")
	}
	for _, use := range uses {
		if !defined[use[1]] {
			found = append(found, fmt.Sprintf("%s: %s isn't defined", use[0], use[1]))
		}
	}
	return found
}

// change is one piece of work: the lines it adds, and perhaps one that it removes.
type change struct {
	id, file string
	uses     string // a symbol
	removes  string // a symbol in baseFile, which nothing used at first
	bug      string // bug, slowbug for one that only deep finds, or localbug for one that some machines miss
	notes    int
}

func (w *change) lines() []string {
	var lines []string
	if strings.HasPrefix(w.file, "src/") {
		lines = append(lines, "def "+w.id, "use "+w.uses)
	}
	for i := range w.notes {
		lines = append(lines, fmt.Sprint("note ", i))
	}
	if w.bug != "" {
		lines = append(lines, w.bug+" "+w.id)
	}
	for i := range lines {
		lines[i] += " #" + w.id
	}
	return lines
}

func (w *change) removed() string { return "def " + w.removes + " #base" }

func (w *change) wrote(line string) bool { return strings.HasSuffix(line, " #"+w.id) }

// apply makes the change, whether or not some of it is there already.
func (w *change) apply(c code) {
	at := -1
	var kept []string
	for i, line := range c[w.file] {
		if !w.wrote(line) {
			kept = append(kept, line)
		} else if at < 0 {
			at = i
		}
	}
	if at < 0 {
		at = int(pick(w.id) % uint64(len(kept)+1))
	}
	c[w.file] = slices.Insert(kept, at, w.lines()...)
	if w.removes != "" {
		c[baseFile] = slices.DeleteFunc(c[baseFile], func(line string) bool { return line == w.removed() })
	}
}

// on says how much of the change some code has: all, none or some.
func (w *change) on(c code) string {
	var found []string
	for _, line := range c[w.file] {
		if w.wrote(line) {
			found = append(found, line)
		}
	}
	gone := w.removes == "" || !c.has(w.removed())
	switch {
	case slices.Equal(found, w.lines()) && gone:
		return "all"
	case len(found) == 0 && (w.removes == "" || !gone):
		return "none"
	}
	return "some"
}

// mend takes out what is wrong with the change, given the code it has to work with. It
// reports whether anything was. What the change removed comes back if something needs it.
func (w *change) mend(c code) bool {
	was := *w
	w.bug = ""
	if !slices.ContainsFunc(c[baseFile], func(line string) bool { return strings.HasPrefix(line, "def "+w.uses+" ") }) {
		w.uses = "base0"
	}
	if w.removes != "" && c.used(w.removes, w) {
		if !c.has(w.removed()) {
			c[baseFile] = append(c[baseFile], w.removed())
		}
		w.removes = ""
	}
	return *w != was
}

// has says whether baseFile has a line.
func (c code) has(line string) bool { return slices.Contains(c[baseFile], line) }

func (c code) used(symbol string, except *change) bool {
	for _, lines := range c {
		if slices.ContainsFunc(lines, func(line string) bool {
			return strings.HasPrefix(line, "use "+symbol+" ") && !except.wrote(line)
		}) {
			return true
		}
	}
	return false
}

// pick turns anything into a number that is always the same for the same input.
func pick(what ...any) uint64 {
	h := fnv.New64a()
	fmt.Fprint(h, what...)
	n := h.Sum64() // which is poor in its lowest bits
	n ^= n >> 33
	n *= 0xff51afd7ed558ccd
	return n ^ n>>33
}
