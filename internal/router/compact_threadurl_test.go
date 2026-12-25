package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewbakercloudscale/claude-burst/internal/config"
)

const threadURL = "http://127.0.0.1/v1/messages/threads/thrd_01AbC-d_9/messages?beta=true"

const oneTask = `[
 {"role":"user","content":[{"type":"text","text":"<system-reminder>CLAUDE.md: never push without asking</system-reminder>"},{"type":"text","text":"the only task"}]},
 {"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"s1"},{"type":"tool_use","id":"t1","name":"Read","input":{}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"old file"}]},
 {"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"s2"},{"type":"tool_use","id":"t2","name":"Bash","input":{}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"output"}]},
 {"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"s3"},{"type":"tool_use","id":"t3","name":"Bash","input":{}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t3","content":"newest output"}]}
]`

func continueByURL(t *testing.T, s *Server, sid, agent, prev string, message any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(map[string]any{"model": "claude-opus-5-5", "stream": true, "max_tokens": 100, "system": "sys",
		"previous_message_id": prev, "messages": []any{message}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, threadURL, bytes.NewReader(b))
	req.Header.Set("x-claude-code-session-id", sid)
	req.Header.Set("authorization", "Bearer oauth")
	if agent != "" {
		req.Header.Set("x-claude-code-agent-id", agent)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func passAskGap(s *Server) {
	s.compaction.mu.Lock()
	defer s.compaction.mu.Unlock()
	for _, ask := range s.compaction.asks {
		ask.at = time.Now().Add(-askToSwapGap)
	}
}

func overLimit(midTurn bool) config.CompactionConfig {
	return config.CompactionConfig{Enabled: true, CompactAtTokens: 200_000, WarnAtPercent: 75, WindowMinutes: 60, MidTurn: midTurn}
}

func TestARequestOnAThreadsOwnURLIsItsConversation(t *testing.T) {
	for name, agent := range map[string]string{"main conversation": "", "subagent": "a1"} {
		t.Run(name, func(t *testing.T) {
			a := &threadAPI{ctx: 90_000}
			s := threadServer(t, a, overLimit(false))
			sendAs(t, s, "S", agent, msgs(t, session)[:5])
			a.holds(120_000)
			continueByURL(t, s, "S", agent, "msg_01", toolResult("one"))
			a.holds(140_000)
			continueByURL(t, s, "S", agent, "msg_02", toolResult("two"))
			got := rowsOf(s, "S")
			if len(got) != 1 || got[0].Context != 140_005 || !got[0].Thread || got[0].Agent != (agent != "") {
				t.Fatalf("rows %+v, want one conversation, a thread at 140k", got)
			}
			n, last := a.turns()
			if n != 3 || !strings.Contains(last, `"previous_message_id":"msg_02"`) || !strings.Contains(last, "two") {
				t.Errorf("%d turns, want 3 with the last sent as it came:\n%s", n, last)
			}
			if a.summaries() != 0 {
				t.Error("a summary was started from a request that holds no history")
			}
		})
	}
}

func TestARequestOnAThreadsOwnURLWithoutAResponseIDIsOneConversation(t *testing.T) {
	a := &threadAPI{ctx: 90_000}
	s := threadServer(t, a, overLimit(false))
	continueByURL(t, s, "S", "", "", toolResult("one"))
	continueByURL(t, s, "S", "", "", toolResult("two"))
	if got := rowsOf(s, "S"); len(got) != 1 {
		t.Errorf("%d conversations, want 1: %+v", len(got), got)
	}
}

func TestASubagentWithOnlyItsBriefIsCompactedMidTurn(t *testing.T) {
	a := &threadAPI{ctx: 210_000}
	s := threadServer(t, a, overLimit(true))
	all := msgs(t, oneTask)
	sendAs(t, s, "S", "a1", all[:3])
	if rec := continueByURL(t, s, "S", "a1", "msg_01", all[4]); !askedForHistory(rec) {
		t.Fatalf("over its limit, want the history asked for, got %d %s", rec.Code, rec.Body)
	}
	sendAs(t, s, "S", "a1", all[:5])
	waitFor(t, func() bool { return a.summaries() == 1 })
	s.compaction.running.Wait()

	passAskGap(s)
	if rec := continueByURL(t, s, "S", "a1", "msg_02", all[6]); !askedForHistory(rec) {
		t.Fatalf("a summary is ready, want the history asked for, got %d %s", rec.Code, rec.Body)
	}
	a.holds(60_000)
	sendAs(t, s, "S", "a1", all)
	_, last := a.turns()
	for _, want := range []string{"THE GIST OF THE THREAD", "the only task", "never push without asking", "newest output"} {
		if !strings.Contains(last, want) {
			t.Errorf("the compacted request lacks %q:\n%s", want, last)
		}
	}
	if strings.Contains(last, "old file") {
		t.Errorf("the summarised part was sent again:\n%s", last)
	}
	if got := rowsOf(s, "S"); len(got) != 1 || got[0].State != "compacted" || got[0].Context != 60_005 {
		t.Errorf("rows %+v, want one, compacted at 60k", got)
	}
	if rec := continueByURL(t, s, "S", "a1", "msg_03", toolResult("after")); rec.Code != http.StatusOK {
		t.Errorf("a compacted thread goes to the API, got %d %s", rec.Code, rec.Body)
	}
	if a.summaries() != 1 {
		t.Errorf("%d summaries, want 1", a.summaries())
	}
}

func TestASubagentsSummaryIsNotTheSessionsHandoff(t *testing.T) {
	for name, tc := range map[string]struct {
		agent    string
		label    string
		handoffs int
	}{
		"main conversation": {agent: "", label: "Burst compaction: ", handoffs: 1},
		"subagent":          {agent: "a1", label: "Burst compaction (subagent): ", handoffs: 0},
	} {
		t.Run(name, func(t *testing.T) {
			a := &threadAPI{ctx: 210_000}
			s := threadServer(t, a, overLimit(false))
			all := msgs(t, session)
			sendAs(t, s, "S", tc.agent, all[:5])
			sendAs(t, s, "S", tc.agent, all[:7])
			waitFor(t, func() bool { return a.summaries() == 1 })
			s.compaction.running.Wait()
			sendAs(t, s, "S", tc.agent, all)
			if _, last := a.turns(); !strings.Contains(last, "THE GIST OF THE THREAD") {
				t.Fatalf("the summary was not swapped in:\n%s", last)
			}
			s.compaction.mu.Lock()
			_, files := s.compaction.handoffFiles()
			s.compaction.mu.Unlock()
			if len(files) != tc.handoffs {
				t.Errorf("%d hand-offs on offer for the session, want %d", len(files), tc.handoffs)
			}
			lines := s.PromptNotices("S", false)
			if len(lines) == 0 {
				t.Error("no notice of the compaction")
			}
			for _, line := range lines {
				if !strings.Contains(line, tc.label) {
					t.Errorf("notice %q, want it to say %q", line, tc.label)
				}
			}
		})
	}
}

func TestOneAgentsAskHoldsNoOtherBack(t *testing.T) {
	a := &threadAPI{ctx: 250_000}
	s := threadServer(t, a, overLimit(true))
	who := []string{"", "a1", "a2"}
	for i, agent := range who {
		history := msgs(t, session)[:5]
		history[0] = json.RawMessage(`{"role":"user","content":"task of ` + string(rune('A'+i)) + `"}`)
		sendAs(t, s, "S", agent, history)
	}
	prev := map[string]string{"": "msg_01", "a1": "msg_02", "a2": "msg_03"}
	if rec := continueByURL(t, s, "S", "a1", prev["a1"], toolResult("a1")); !askedForHistory(rec) {
		t.Fatalf("a1 is over its limit, got %d %s", rec.Code, rec.Body)
	}
	if rec := continueByURL(t, s, "S", "a1", prev["a1"], toolResult("a1")); rec.Code != http.StatusOK {
		t.Fatalf("a1 sent the refused request again and must be let through, got %d %s", rec.Code, rec.Body)
	}
	for _, agent := range []string{"", "a2"} {
		if rec := continueByURL(t, s, "S", agent, prev[agent], toolResult("more")); !askedForHistory(rec) {
			t.Errorf("agent %q is over its limit and was not asked: a1's ask held it back, got %d", agent, rec.Code)
		}
	}
	deaf := 0
	for _, row := range rowsOf(s, "S") {
		if strings.Contains(row.State, "next sends its whole history") {
			deaf++
			if !row.Agent {
				t.Errorf("the main conversation is shown as one that does not replay: %+v", row)
			}
		}
	}
	if deaf != 1 {
		t.Errorf("%d conversations shown as not replaying, want a1 alone", deaf)
	}
}

func TestOnlyTheMainConversationIsAskedForTheInspector(t *testing.T) {
	a := &threadAPI{ctx: 50_000}
	s := threadServer(t, a, overLimit(true))
	sendAs(t, s, "S", "", msgs(t, session)[:5])
	sendAs(t, s, "S", "a1", msgs(t, oneTask)[:3])
	s.inspect.mu.Lock()
	s.inspect.want = map[string]string{"S": "/burst-dump asked"}
	s.inspect.mu.Unlock()
	if rec := continueByURL(t, s, "S", "a1", "msg_02", toolResult("a1")); rec.Code != http.StatusOK {
		t.Errorf("a subagent was asked for the history the inspector wants, got %d", rec.Code)
	}
	if rec := continueByURL(t, s, "S", "", "msg_01", toolResult("main")); !askedForHistory(rec) {
		t.Errorf("the main conversation was not asked, got %d %s", rec.Code, rec.Body)
	}
}

func TestTheInspectorKeepsTheWholeRequestOverAThreadsTurns(t *testing.T) {
	for name, enabled := range map[string]bool{"compaction on": true, "compaction off": false} {
		t.Run(name, func(t *testing.T) {
			cfg := overLimit(false)
			cfg.Enabled = enabled
			s := threadServer(t, &threadAPI{ctx: 50_000}, cfg)
			sendAs(t, s, "S", "", msgs(t, session)[:5])
			continueByURL(t, s, "S", "", "msg_01", toolResult("one"))
			s.inspect.mu.Lock()
			defer s.inspect.mu.Unlock()
			whole := 0
			for _, c := range s.inspect.reqs {
				if len(c.body) > 0 {
					whole++
					if c.msgs != 5 {
						t.Errorf("a request of %d messages is held as a whole conversation, want 5", c.msgs)
					}
				}
			}
			if whole != 1 {
				t.Errorf("%d whole requests held, want 1", whole)
			}
		})
	}
}

func TestASubagentDoesNotStandForTheSession(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		rows []CompactionSession
		want int64
	}{
		"a larger subagent on a thread": {[]CompactionSession{
			{Session: "s", Context: 250_000, Thread: true, Agent: true, Seen: now},
			{Session: "s", Context: 100_000, Thread: true, Seen: now},
		}, 100_000},
		"a main conversation waiting on its subagents": {[]CompactionSession{
			{Session: "s", Context: 250_000, Thread: true, Agent: true, Seen: now},
			{Session: "s", Context: 100_000, Thread: true, Seen: now.Add(-3 * time.Hour)},
		}, 100_000},
		"only subagents on record": {[]CompactionSession{
			{Session: "s", Context: 250_000, Thread: true, Agent: true, Seen: now},
		}, 250_000},
	} {
		t.Run(name, func(t *testing.T) {
			got := MainConversation(tc.rows, "s")
			if got == nil || got.Context != tc.want {
				t.Errorf("got %+v, want the one at %d", got, tc.want)
			}
		})
	}
}

func TestIsMessages(t *testing.T) {
	for path, want := range map[string]bool{
		"/v1/messages": true,
		"/v1/messages/threads/thrd_01A-b/messages": true,
		"/v1/messages/threads/thrd_01A-b":          false,
		"/v1/messages/threads//messages":           false,
		"/v1/messages/count_tokens":                false,
		"/v1/messages/batches":                     false,
		"/v1/models":                               false,
	} {
		if got := isMessages(path); got != want {
			t.Errorf("isMessages(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestAnOverLimitThreadOnItsOwnURLIsReported(t *testing.T) {
	defer func(g time.Duration) { sentOverGrace = g }(sentOverGrace)
	sentOverGrace = -time.Minute
	s, logs := watchServer(t)
	for range 8 {
		req := httptest.NewRequest(http.MethodPost, threadURL, nil)
		req.Header.Set("x-claude-code-session-id", "sess-url")
		s.watchSent(req, tokenUsage{input: 10, cacheRead: 360_000})
	}
	if n := strings.Count(logs.String(), "compaction not holding session=sess-url"); n != 1 {
		t.Errorf("reported %d times, want once:\n%s", n, logs)
	}
}

func TestAnUnreadableTurnOnAThreadsOwnURLIsReported(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer primary.Close()
	s, logs := newTestServer(t, primary.URL, "")
	req := httptest.NewRequest(http.MethodPost, threadURL, strings.NewReader("zstd bytes"))
	req.Header.Set("Content-Encoding", "zstd")
	req.Header.Set("x-claude-code-session-id", "sess-url")
	s.ServeHTTP(httptest.NewRecorder(), req)
	if n := strings.Count(logs.String(), "reason=unreadable session=sess-url"); n != 1 {
		t.Errorf("reported %d times, want once:\n%s", n, logs)
	}
}
