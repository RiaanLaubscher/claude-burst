package metrics

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSubagentsCanBeReplayedOnTheirOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.jsonl")
	at := time.Now().Add(-2 * time.Hour)
	w := New(path)
	for i, e := range []Event{
		{CacheReadTokens: 300_000}, {CacheReadTokens: 90_000, AgentID: "a"}, {CacheReadTokens: 70_000, AgentID: "b"},
		{CacheReadTokens: 310_000}, {CacheReadTokens: 100_000, AgentID: "a"}, {CacheReadTokens: 80_000, AgentID: "b"},
	} {
		e.Time, e.SessionID, e.Slot, e.Model, e.HTTPStatus = at.Add(time.Duration(i)*time.Minute), "S", "primary", "claude-opus-5-6", 200
		if err := w.Write(e); err != nil {
			t.Fatal(err)
		}
	}
	runs, _, err := CompactionRunsOf(path, at.Add(-time.Minute), SubagentRequest)
	if err != nil || len(runs) != 2 || runs[0].Start != 90_000 || runs[0].End != 100_000 || runs[1].Start != 70_000 || runs[1].End != 80_000 {
		t.Errorf("subagent runs %+v (%v), want one for each of the two subagents", runs, err)
	}
	if runs, _, err = CompactionRunsSince(path, at.Add(-time.Minute)); err != nil || len(runs) != 1 || runs[0].End != 310_000 {
		t.Errorf("main runs %+v (%v), want the conversation's one", runs, err)
	}
	st, err := CompactionStrategiesTracked(path, at.Add(-time.Minute), 300_000, 0, nil, nil, SubagentRequest)
	if err != nil || st.Requests != 4 {
		t.Errorf("replayed %d requests (%v), want the subagents' 4", st.Requests, err)
	}
	asked := map[bool]int{}
	if _, err = CompactionStrategiesTracked(path, at.Add(-time.Minute), 300_000, 0, nil, func(_ string, main bool, _ time.Time) (int64, bool) {
		asked[main]++
		return 300_000, true
	}, nil); err != nil || asked[true] != 2 || asked[false] != 4 {
		t.Errorf("sizes asked for %v (%v), want 2 main and 4 subagent", asked, err)
	}
}
