package historypage

import (
	"net/url"
	"testing"
	"time"
)

func TestTheGateLetsInReadsPagesAtOnce(t *testing.T) {
	var g Gate
	for i := range Reads {
		if !g.Enter() {
			t.Fatalf("page %d refused", i+1)
		}
	}
	if g.Enter() {
		t.Fatal("one page past Reads let in")
	}
	g.Leave()
	if !g.Enter() {
		t.Fatal("a page after one left refused")
	}
}

func TestQueryTakesALimitAndTimes(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	limit, since, until, err := Query(url.Values{"limit": {"5"}, "since": {"1h"}, "until": {"2026-12-25T11:30:00Z"}}, now)
	if err != nil || limit != 5 || !since.Equal(now.Add(-time.Hour)) || !until.Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("got %d %s %s %v", limit, since, until, err)
	}
	if limit, _, _, err := Query(url.Values{}, now); err != nil || limit != Limit {
		t.Fatalf("no limit: %d %v", limit, err)
	}
	for _, q := range []url.Values{{"limit": {"0"}}, {"limit": {"1001"}}, {"since": {"yesterday"}}, {"until": {"tomorrow"}}} {
		if _, _, _, err := Query(q, now); err == nil {
			t.Errorf("%v taken", q)
		}
	}
}
