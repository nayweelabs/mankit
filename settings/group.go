package settings

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// General is the group of a key whose name has no dot, such as theme.
const General = "General"

// Group is the heading a key named name is shown under, worked out from the name only, so no list of groups is kept anywhere:
// its first dotted part, and its second as a subgroup when a third follows, such as "Retention › Events" for retention.events.days and "Queue" for queue.wait; General for a name with no dot.
// config list and the root help's Environment group by it.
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

// Grouped is the indexes of names in groups, General first, then each top group where its first name is, its subgroups right after it, each where its first name is;
// so Retention › Events sits with Retention even when another group's name comes between. Within a group the names keep their order.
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
	// top is where each top group, the part before " › ", is first, so a subgroup goes with it.
	top := map[string]int{}
	for j, g := range groups {
		t, _, _ := strings.Cut(g, " › ")
		if _, ok := top[t]; !ok {
			top[t] = j
		}
	}
	order := make([]int, len(groups))
	for j := range order {
		order[j] = j
	}
	sort.SliceStable(order, func(a, b int) bool {
		ta, _, subA := strings.Cut(groups[order[a]], " › ")
		tb, _, subB := strings.Cut(groups[order[b]], " › ")
		if top[ta] != top[tb] {
			return top[ta] < top[tb]
		}
		return !subA && subB
	})
	sorted, sortedMembers := make([]string, 0, len(groups)), make([][]int, 0, len(groups))
	for _, j := range order {
		if len(members[j]) > 0 {
			sorted, sortedMembers = append(sorted, groups[j]), append(sortedMembers, members[j])
		}
	}
	return sorted, sortedMembers
}
