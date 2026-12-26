package engine

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// looseMarkers answers the marker listing for ordinary commits made by
// publishRequest. Keep the batch together: if any commit needs Git, let
// for-each-ref read and sort the whole set.
func (r Repo) looseMarkers(under ...string) (string, bool) {
	refs, ok := r.refList(append(slices.Clone(under), "refs/replace/")...)
	if !ok || refs == "" {
		return "", ok
	}
	for _, name := range []string{"shallow", "info/grafts"} {
		if data, ok := r.shared(name); !ok || data != "" {
			return "", false
		}
	}
	// Leave large queues to Git instead of opening each object separately.
	if strings.Count(refs, "\n") > 64 || strings.Contains(refs, " refs/replace/") {
		return "", false
	}
	type entry struct {
		when time.Time
		text string
	}
	var found []entry
	for line := range strings.Lines(refs) {
		id, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		kind, data, ok := r.object(id)
		if !ok || kind != "commit" {
			return "", false
		}
		parent, when, title, body, ok := markerFields(string(data))
		if !ok {
			return "", false
		}
		text := strings.Join([]string{ref, id, parent, when.Format(time.RFC3339), title, body}, "\x00") + "\x01"
		found = append(found, entry{when, text})
	}
	// Git breaks ties by ref name, the order refList already supplied.
	slices.SortStableFunc(found, func(a, b entry) int { return b.when.Compare(a.when) })
	var lines []string
	for _, e := range found {
		lines = append(lines, e.text)
	}
	return strings.Join(lines, "\n"), true
}

func markerFields(commit string) (parent string, when time.Time, title, body string, ok bool) {
	headers, message, _ := strings.Cut(commit, "\n\n")
	fields := strings.Split(headers, "\n")
	if len(fields) != 4 || !strings.HasPrefix(fields[0], "tree ") ||
		!strings.HasPrefix(fields[2], "author ") || !strings.HasPrefix(fields[3], "committer ") {
		return
	}
	parent, single := strings.CutPrefix(fields[1], "parent ")
	if !single || !isID(parent) {
		return
	}
	_, date, found := strings.Cut(fields[3], "> ")
	if !found {
		return
	}
	seconds, zone, _ := strings.Cut(date, " ")
	unix, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil || unix < 0 {
		return
	}
	offset, err := time.Parse("-0700", zone)
	if err != nil {
		return
	}
	_, secondsEast := offset.Zone()
	when = time.Unix(unix, 0).In(time.FixedZone("", secondsEast))
	title, body, ok = strings.Cut(message, "\n\n")
	ok = ok && title != "" && strings.TrimSpace(title) == title && !strings.Contains(title, "\n") &&
		strings.HasPrefix(body, "Submitted: ") && !strings.ContainsAny(message, "\r\x00\x01") &&
		!strings.Contains(body, "-----BEGIN ")
	return
}
