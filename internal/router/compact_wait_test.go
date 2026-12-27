package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewbakercloudscale/claude-burst/internal/config"
)

const unansweredFor = 200 * time.Millisecond

func (f *fakeAnthropic) summaryWithin(d time.Duration) bool {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if f.summaryCount() > 0 {
			return true
		}
	}
	return f.summaryCount() > 0
}

func sendTurn(t *testing.T, ctx context.Context, s *Server, history []json.RawMessage) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"model": "claude-opus-5-6", "stream": true, "max_tokens": 100,
		"system": "sys", "tools": []any{}, "messages": history})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/messages", bytes.NewReader(b)).WithContext(ctx)
	req.Header.Set("x-claude-code-session-id", "S")
	req.Header.Set("authorization", "Bearer oauth")
	s.ServeHTTP(httptest.NewRecorder(), req)
}

func TestASummaryWaitsForItsTurnToBeAnswered(t *testing.T) {
	cases := map[string]struct {
		answer    func(f *fakeAnthropic, w http.ResponseWriter, leave func(), early, streaming *atomic.Bool)
		streaming bool
	}{
		"the reply starts": {
			answer: func(f *fakeAnthropic, w http.ResponseWriter, _ func(), early, streaming *atomic.Bool) {
				early.Store(f.summaryWithin(unansweredFor))
				w.Header().Set("content-type", "text/event-stream")
				fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5,\"cache_creation_input_tokens\":450000,\"output_tokens\":1}}}\n\n")
				w.(http.Flusher).Flush()
				streaming.Store(f.summaryWithin(5 * time.Second))
				fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			},
			streaming: true,
		},
		"the turn is refused": {
			answer: func(f *fakeAnthropic, w http.ResponseWriter, _ func(), early, _ *atomic.Bool) {
				early.Store(f.summaryWithin(unansweredFor))
				w.Header().Set("content-type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"no"}}`)
			},
		},
		"the client leaves": {
			answer: func(f *fakeAnthropic, _ http.ResponseWriter, leave func(), early, _ *atomic.Bool) {
				early.Store(f.summaryWithin(unansweredFor))
				leave()
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeAnthropic{context: 450_000}
			s := compactServer(t, f, config.CompactionConfig{Enabled: true, CompactAtTokens: 400_000, WarnAtPercent: 75, WindowMinutes: 30})
			all := msgs(t, session)
			sendTurn(t, t.Context(), s, all[:5])

			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			var early, streaming atomic.Bool
			f.mu.Lock()
			f.onTurn = func(w http.ResponseWriter, _ *http.Request) bool {
				c.answer(f, w, leave, &early, &streaming)
				return true
			}
			f.mu.Unlock()
			sendTurn(t, ctx, s, all[:7])
			s.compaction.running.Wait()

			if early.Load() {
				t.Error("the summary was sent before its turn was answered, so both wrote the history to the cache")
			}
			if streaming.Load() != c.streaming {
				t.Errorf("summary sent while the reply was streaming = %v, want %v", streaming.Load(), c.streaming)
			}
			if got := f.summaryCount(); got != 1 {
				t.Errorf("summaries = %d, want 1", got)
			}
			if !s.compactionReady("S") {
				t.Error("no summary is ready")
			}
		})
	}
}

func TestClearStopsASummaryStillWaitingForItsTurn(t *testing.T) {
	f := &fakeAnthropic{context: 450_000}
	s := compactServer(t, f, config.CompactionConfig{Enabled: true, CompactAtTokens: 400_000, WarnAtPercent: 75, WindowMinutes: 30})
	all := msgs(t, session)
	sendTurn(t, t.Context(), s, all[:5])

	var stopped atomic.Int64
	f.mu.Lock()
	f.onTurn = func(http.ResponseWriter, *http.Request) bool {
		stopped.Store(int64(s.ClearSession("S")))
		s.compaction.running.Wait()
		return false
	}
	f.mu.Unlock()
	sendTurn(t, t.Context(), s, all[:7])
	s.compaction.running.Wait()

	if got := stopped.Load(); got != 1 {
		t.Errorf("/clear stopped %d summaries, want 1", got)
	}
	if got := f.summaryCount(); got != 0 {
		t.Errorf("summaries = %d after /clear, want 0", got)
	}
	if s.compactionReady("S") {
		t.Error("a cleared session has a summary waiting")
	}
}
