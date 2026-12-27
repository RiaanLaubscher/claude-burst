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

func sendWithOutputConfig(t *testing.T, s *Server, outputConfig string, history []json.RawMessage) {
	t.Helper()
	turn := map[string]any{"model": "claude-opus-5-6", "stream": true, "max_tokens": 128000,
		"system":   []any{map[string]any{"type": "text", "text": "sys", "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}}},
		"tools":    []any{},
		"thinking": map[string]any{"type": "adaptive"},
		"messages": history}
	if outputConfig != "" {
		turn["output_config"] = json.RawMessage(outputConfig)
	}
	b, err := json.Marshal(turn)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/messages", bytes.NewReader(b))
	req.Header.Set("x-claude-code-session-id", "S")
	req.Header.Set("authorization", "Bearer oauth")
	s.ServeHTTP(httptest.NewRecorder(), req)
}

func lastSummaryRequest(t *testing.T, f *fakeAnthropic) map[string]json.RawMessage {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.bodies) - 1; i >= 0; i-- {
		if !strings.Contains(f.bodies[i], "Summarize the transcript inside") {
			continue
		}
		var req map[string]json.RawMessage
		if err := json.Unmarshal([]byte(f.bodies[i]), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}
	t.Fatal("no summary was asked for")
	return nil
}

func TestASummaryCallCarriesTheEffortOfTheTurn(t *testing.T) {
	const jsonFormat = `"format":{"type":"json_schema","schema":{"type":"object"}}`
	cases := map[string]struct {
		outputConfig string
		idle         bool
		repeat       bool
		want         string
	}{
		"first summary, over the limit":  {outputConfig: `{"effort":"xhigh"}`, want: `{"effort":"xhigh"}`},
		"repeat summary, over the limit": {outputConfig: `{"effort":"xhigh"}`, repeat: true, want: `{"effort":"xhigh"}`},
		"first summary, left idle":       {outputConfig: `{"effort":"xhigh"}`, idle: true, want: `{"effort":"xhigh"}`},
		"repeat summary, left idle":      {outputConfig: `{"effort":"xhigh"}`, idle: true, repeat: true, want: `{"effort":"xhigh"}`},
		"a turn that asked for JSON":     {outputConfig: `{"effort":"xhigh",` + jsonFormat + `}`, want: `{"effort":"xhigh"}`},
		"a turn with only a JSON format": {outputConfig: `{` + jsonFormat + `}`},
		"a turn that set nothing":        {},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeAnthropic{context: 450_000}
			if c.idle {
				f.context = 150_000
			}
			s := compactServer(t, f, config.CompactionConfig{Enabled: true, CompactAtTokens: 400_000, WarnAtPercent: 75, WindowMinutes: 30, FloorTokens: 100_000})
			base := msgs(t, session)
			note := json.RawMessage(`{"role":"system","content":[],"output_config":{"effort":"xhigh"}}`)
			all := append([]json.RawMessage{base[0], note}, base[1:]...)
			all = append(all,
				json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"done with third"}]}`),
				json.RawMessage(`{"role":"user","content":[{"type":"text","text":"fourth task"}]}`))

			summarise := func(turn, next int, want int) {
				t.Helper()
				sendWithOutputConfig(t, s, c.outputConfig, all[:turn])
				if c.idle {
					s.compactIdle(time.Now().Add(52 * time.Minute))
				} else {
					sendWithOutputConfig(t, s, c.outputConfig, all[:next])
				}
				s.compaction.running.Wait()
				if got := f.summaryCount(); got != want {
					t.Fatalf("summaries = %d, want %d", got, want)
				}
			}
			summarise(6, 8, 1)
			if c.repeat {
				summarise(10, 12, 2)
			}

			got := lastSummaryRequest(t, f)
			if carried := strings.Contains(string(got["messages"]), "THE GIST"); carried != c.repeat {
				t.Fatalf("summary written over an earlier summary = %v, want %v", carried, c.repeat)
			}
			if string(got["output_config"]) != c.want {
				t.Errorf("output_config = %s, want %s", got["output_config"], c.want)
			}
			if string(got["thinking"]) != `{"type":"adaptive"}` {
				t.Errorf("thinking = %s, want the turn's own", got["thinking"])
			}
		})
	}
}

func TestALongSummaryIsFinished(t *testing.T) {
	f := &fakeAnthropic{context: 450_000, summaryTokens: 24_000}
	s := compactServer(t, f, config.CompactionConfig{Enabled: true, CompactAtTokens: 400_000, WarnAtPercent: 75, WindowMinutes: 30})
	all := msgs(t, session)
	send(t, s, "S", all[:5])
	send(t, s, "S", all[:7])
	s.compaction.running.Wait()
	if !s.compactionReady("S") {
		t.Fatal("a summary of 24,000 tokens, its thinking included, was cut off and paid for twice")
	}
}

func TestASummaryHasTimeToUseItsWholeAllowance(t *testing.T) {
	const slowestPerToken = 11 * time.Millisecond
	f := &fakeAnthropic{context: 450_000}
	s := compactServer(t, f, config.CompactionConfig{Enabled: true, CompactAtTokens: 400_000, WarnAtPercent: 75, WindowMinutes: 30})
	all := msgs(t, session)
	send(t, s, "S", all[:5])
	send(t, s, "S", all[:7])
	s.compaction.running.Wait()
	var allowed int64
	if err := json.Unmarshal(lastSummaryRequest(t, f)["max_tokens"], &allowed); err != nil {
		t.Fatal(err)
	}
	if need := time.Duration(allowed) * slowestPerToken; need >= summaryTimeout {
		t.Fatalf("%d tokens take up to %s to write, and the call is stopped after %s", allowed, need, summaryTimeout)
	}
}
