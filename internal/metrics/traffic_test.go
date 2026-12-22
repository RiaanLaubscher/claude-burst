package metrics

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTrafficIsKeptApartAndStillShownWhereEverythingIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.jsonl")
	now := time.Now()
	at := func(minutesAgo int) time.Time { return now.Add(-time.Duration(minutesAgo) * time.Minute) }
	write := func(p string, events ...Event) {
		t.Helper()
		for _, e := range events {
			if err := New(p).Write(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	messages, beat := "https://api.anthropic.com/v1/messages", "https://api.anthropic.com/v1/code/sessions/x/worker/heartbeat"
	write(path,
		Event{Time: at(9), RequestID: "m1", SessionID: "s", Slot: "primary", Model: "claude-opus-5-6", Destination: messages, HTTPStatus: 200, CacheReadTokens: 50_000},
		Event{Time: at(5), RequestID: "m2", SessionID: "s", Slot: "primary", Model: "claude-opus-5-6", Destination: messages, HTTPStatus: 200, CacheReadTokens: 60_000})
	write(TrafficPath(path),
		Event{Time: at(7), RequestID: "t1", Slot: "primary", Destination: beat, HTTPStatus: 200},
		Event{Time: at(1), RequestID: "t2", Slot: "primary", Destination: beat, HTTPStatus: 500})

	since := now.Add(-time.Hour)
	if s, err := Summarize(path, since); err != nil || s.Requests != 4 {
		t.Errorf("Summarize counted %d requests (%v), want 4", s.Requests, err)
	}
	if h, err := Daily(path, 2); err != nil || h.Days[len(h.Days)-1].Requests+h.Days[len(h.Days)-2].Requests != 4 {
		t.Errorf("Daily counted %+v (%v), want 4 requests", h.Days, err)
	}
	events, err := Recent(path, 3)
	if err != nil || len(events) != 3 || events[0].RequestID != "t2" || events[1].RequestID != "m2" || events[2].RequestID != "t1" {
		t.Errorf("Recent = %+v (%v), want t2 m2 t1", events, err)
	}
	for name, tc := range map[string]struct {
		all    bool
		newest []string
	}{
		"model requests": {false, []string{"m2", "m1"}},
		"all traffic":    {true, []string{"t2", "m2", "t1", "m1"}},
	} {
		r, err := Usage(path, UsageFilter{From: since, To: now, Bucket: time.Hour, AllTraffic: tc.all}, nil)
		if err != nil || r.Totals.Requests != len(tc.newest) || len(r.Recent) != len(tc.newest) {
			t.Errorf("%s: %d requests, %d rows (%v), want %d", name, r.Totals.Requests, len(r.Recent), err, len(tc.newest))
			continue
		}
		for i, id := range tc.newest {
			if r.Recent[i].RequestID != id {
				t.Errorf("%s: row %d is %s, want %s", name, i, r.Recent[i].RequestID, id)
			}
		}
	}
}
