package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewbakercloudscale/claude-burst/internal/autocompact"
	"github.com/andrewbakercloudscale/claude-burst/internal/config"
)

func sendAs(t *testing.T, s *Server, sid, agent string, history []json.RawMessage) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"model": "claude-opus-5-5", "stream": true, "max_tokens": 100,
		"system": "sys", "tools": []any{}, "messages": history})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/messages", bytes.NewReader(b))
	req.Header.Set("x-claude-code-session-id", sid)
	req.Header.Set("authorization", "Bearer oauth")
	if agent != "" {
		req.Header.Set("x-claude-code-agent-id", agent)
	}
	s.ServeHTTP(httptest.NewRecorder(), req)
}

func ownMainSize() config.CompactionConfig {
	return config.CompactionConfig{Enabled: true, Mode: config.CompactionIntelligent, CompactAtTokens: 300_000, MainCompactAtTokens: 400_000}
}

func TestAMainConversationRunsPastTheSizeItsSubagentsCompactAt(t *testing.T) {
	for name, tc := range map[string]struct {
		agent     string
		context   int64
		summaries int
		limit     int64
	}{
		"main conversation under its own size": {"", 350_000, 0, 400_000},
		"main conversation over it":            {"", 450_000, 1, 400_000},
		"subagent at the same context":         {"a1", 350_000, 1, 300_000},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeAnthropic{context: tc.context}
			s := compactServer(t, f, ownMainSize())
			all := msgs(t, session)
			sendAs(t, s, "S", tc.agent, all[:5])
			sendAs(t, s, "S", tc.agent, all[:7])
			s.compaction.running.Wait()
			if got := f.summaryCount(); got != tc.summaries {
				t.Errorf("%d summaries, want %d", got, tc.summaries)
			}
			rows := s.CompactionSessions()
			if len(rows) != 1 || rows[0].CompactAt != tc.limit {
				t.Errorf("rows %+v, want one with a limit of %d", rows, tc.limit)
			}
		})
	}
}

func TestAConversationIsStillASubagentsAfterARestart(t *testing.T) {
	s := compactServer(t, &fakeAnthropic{context: 350_000}, ownMainSize())
	all := msgs(t, session)
	sendAs(t, s, "S", "a1", all[:5])
	sendAs(t, s, "S", "a1", all[:7])
	waitFor(t, func() bool { return s.compactionReady("S") })
	unwritten(s.compaction.path).Wait()
	again := &compactor{path: s.compaction.path, logger: s.logger, sessions: map[string]*compactState{}, threads: map[string]threadResponse{}}
	again.load()
	if len(again.sessions) != 1 {
		t.Fatalf("%d conversations read back, want 1", len(again.sessions))
	}
	for key, st := range again.sessions {
		if !st.agent {
			t.Errorf("%s was read back as a main conversation", key)
		}
	}

	sendAs(t, s, "S", "a1", all[:1])
	out := autocompact.ReadOutcomes(s.CompactionOutcomesPath(), time.Time{})
	if len(out) != 1 || !out[0].Agent {
		t.Errorf("outcomes %+v, want one, marked a subagent's", out)
	}
}

func TestAMainConversationUnderItsOwnSizeIsNotReportedAsOver(t *testing.T) {
	defer func(g time.Duration) { sentOverGrace = g }(sentOverGrace)
	sentOverGrace = -time.Minute
	s, logs := watchServer(t)
	cfg := s.compaction.cfg
	cfg.MainCompactAtTokens = 400_000
	s.SetCompaction(cfg)
	agent := turnFrom("sess-agent")
	agent.Header.Set("x-claude-code-agent-id", "a1")
	for range 8 {
		s.watchSent(turnFrom("sess-main"), tokenUsage{input: 10, cacheRead: 360_000})
		s.watchSent(agent, tokenUsage{input: 10, cacheRead: 360_000})
	}
	if strings.Contains(logs.String(), "session=sess-main") || !strings.Contains(logs.String(), "session=sess-agent") {
		t.Errorf("want the subagent reported and not the main conversation:\n%s", logs)
	}
}
