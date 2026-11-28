package diag

import (
	"context"
	"testing"
)

// The query runs against the real System log: wevtutil rejects a query it
// cannot parse, so this checks its syntax. A runner may have no records.
func TestReadSystemEventsOnWindows(t *testing.T) {
	evs, err := ReadSystemEvents(context.Background(), eventDays)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d crash records", len(evs))
	for _, e := range evs {
		if e.Time.IsZero() || e.Provider == "" {
			t.Errorf("incomplete record %+v", e)
		}
	}
}
