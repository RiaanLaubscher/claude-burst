package router

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/andrewbakercloudscale/claude-burst/internal/config"
)

// 6 Oct 2026: a compacted session sending 95k also had requests on record
// under other first messages, sent whole at 343k. The largest row spoke for
// the session, so the panel said "over threshold" for half an hour.
func TestTheConversationWithTheSummarySpeaksForTheSession(t *testing.T) {
	now := time.Now()
	rows := []CompactionSession{ // largest first, as CompactionSessions gives them
		{Session: "s", Context: 343_000, State: "over threshold, compacts at the next request", Seen: now.Add(-5 * time.Minute)},
		{Session: "other", Context: 200_000, State: "compacted", Seen: now},
		{Session: "s", Context: 95_000, State: "compacted", Seen: now},
		{Session: "s", Context: 5_000, State: "ok", Seen: now},
	}
	if got := MainConversation(rows, "s"); got == nil || got.Context != 95_000 {
		t.Fatalf("want the compacted conversation, got %+v", got)
	}
	// Not compacted: the largest, which is not a subagent.
	rows[2].State = "ok"
	if got := MainConversation(rows, "s"); got == nil || got.Context != 343_000 {
		t.Fatalf("want the largest, got %+v", got)
	}
	// A summary nobody has used for a long time is not the session now.
	rows[2].State, rows[2].Seen = "compacted", now.Add(-2*time.Hour)
	if got := MainConversation(rows, "s"); got == nil || got.Context != 343_000 {
		t.Fatalf("want the largest over a summary long unused, got %+v", got)
	}
	// Nor is a large conversation last heard of long ago: the largest in use.
	rows[0].Seen = now.Add(-2 * time.Hour)
	if got := MainConversation(rows, "s"); got == nil || got.Context != 5_000 {
		t.Fatalf("want the one in use, got %+v", got)
	}
	// A thread is what the session sends turn by turn: before a compacted
	// conversation its side requests keep alive.
	rows[0].Seen, rows[2].Seen = now, now
	rows = append(rows, CompactionSession{Session: "s", Context: 4_000, State: "ok", Seen: now, Thread: true})
	rows[0].Thread = true
	if got := MainConversation(rows, "s"); got == nil || got.Context != 343_000 {
		t.Fatalf("want the largest thread, got %+v", got)
	}
	if MainConversation(rows, "nobody") != nil {
		t.Fatal("a session with no rows has none")
	}
}

func TestASessionsConversationsLeaveOtherSessionsOut(t *testing.T) {
	s := compactServer(t, &fakeAnthropic{context: 50_000}, config.CompactionConfig{Enabled: true, CompactAtTokens: 400_000, WarnAtPercent: 75, WindowMinutes: 60})
	s.compaction.mu.Lock()
	for i := range 5000 {
		st := s.compaction.state(fmt.Sprintf("other-%d|claude-haiku-5-5|h", i))
		st.lastContext, st.seen = 1000, time.Now()
	}
	for key, context := range map[string]int64{"S|claude-opus-5-5|a": 90_000, "S|claude-haiku-5-5|b": 20_000, "S2|claude-opus-5-5|a": 70_000} {
		st := s.compaction.state(key)
		st.lastContext, st.seen = context, time.Now()
	}
	s.compaction.mu.Unlock()

	var want []CompactionSession
	for _, row := range s.CompactionSessions() {
		if row.Session == "S" {
			want = append(want, row)
		}
	}
	got := s.SessionConversations("S")
	if len(got) != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("SessionConversations(S) = %+v, want the same rows as the full list: %+v", got, want)
	}
	if rows := s.SessionConversations("unknown"); len(rows) != 0 {
		t.Errorf("a session never seen has %d rows, want 0", len(rows))
	}
	if n := testing.AllocsPerRun(5, func() { s.SessionConversations("S") }); n > 200 {
		t.Errorf("one session's rows took %.0f allocations with 5000 other sessions on record, want at most 200", n)
	}
}
