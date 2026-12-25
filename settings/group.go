package settings

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// General is the group of a key whose name has no dot, such as theme.
const General = "General"

// Group is the heading a key named name is shown under, worked out from the name only, so no list of groups is kept anywhere:
// its first dotted part, and its second as a subgroup when a third follows, such as "Retention › Events" for retention.events.days and "Queue" for queue.wait; General for a name with no dot.
// config list, the root help's Environment and the page's Values in use group by it.
func Group(name string) string {
	parts := strings.Split(name, ".")
	switch {
	case len(parts) == 1:
		return General
	case len(parts) == 2:
		return heading(parts[0])
	}
	return heading(parts[0]) + " › " + heading(parts[1])
}

// heading is a name's part as a heading: its first letter in capitals and each '-' a space, such as "Size mb" for size-mb.
func heading(part string) string {
	if part == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(part)
	return strings.ReplaceAll(string(unicode.ToUpper(r))+part[n:], "-", " ")
}

// Grouped is the indexes of names in groups, General first, then each group where its first name is; within a group the names keep their order.
func Grouped(names []string) (groups []string, members [][]int) {
	at := map[string]int{General: 0}
	groups, members = []string{General}, [][]int{nil}
	for i, n := range names {
		g := Group(n)
		j, ok := at[g]
		if !ok {
			j = len(groups)
			at[g] = j
			groups, members = append(groups, g), append(members, nil)
		}
		members[j] = append(members[j], i)
	}
	if len(members[0]) == 0 {
		return groups[1:], members[1:]
	}
	return groups, members
}
