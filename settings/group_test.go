package settings_test

import (
	"slices"
	"testing"

	"go.naywee.com/mankit/v5/settings"
)

// A key's group comes from its name only: no dot is General, one dot its first part, two dots its first part and its second as a subgroup.
func TestAKeysGroupIsMadeFromItsName(t *testing.T) {
	for name, want := range map[string]string{
		"theme":                    "General",
		"queue.wait":               "Queue",
		"retention.events.days":    "Retention › Events",
		"retention.events.size-mb": "Retention › Events",
		"listen-on.addr":           "Listen on",
	} {
		if got := settings.Group(name); got != want {
			t.Errorf("Group(%q) = %q, want %q", name, got, want)
		}
	}
}

// Grouped puts General first, then each group where its first key is, each key keeping its order within its group; with no General key there is no General group.
func TestGroupedKeepsTheOrderGeneralFirst(t *testing.T) {
	groups, members := settings.Grouped([]string{"queue.wait", "theme", "retention.logs.days", "queue.limit", "background"})
	if !slices.Equal(groups, []string{"General", "Queue", "Retention › Logs"}) || !slices.EqualFunc(members, [][]int{{1, 4}, {0, 3}, {2}}, slices.Equal[[]int]) {
		t.Fatalf("Grouped = %q %v", groups, members)
	}
	if groups, _ := settings.Grouped([]string{"queue.wait"}); !slices.Equal(groups, []string{"Queue"}) {
		t.Fatalf("Grouped with no General key = %q", groups)
	}
}

// Groups that share a first part sit together: the top group where its first key is, then its subgroups, even when another group's key comes between them.
func TestGroupedKeepsSubgroupsWithTheirTopGroup(t *testing.T) {
	groups, members := settings.Grouped([]string{"retention.events.days", "queue.wait", "retention.mode", "retention.logs.days", "theme"})
	if !slices.Equal(groups, []string{"General", "Retention", "Retention › Events", "Retention › Logs", "Queue"}) || !slices.EqualFunc(members, [][]int{{4}, {2}, {0}, {3}, {1}}, slices.Equal[[]int]) {
		t.Fatalf("Grouped = %q %v", groups, members)
	}
}
