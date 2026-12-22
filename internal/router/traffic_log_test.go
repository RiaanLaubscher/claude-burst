package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewbakercloudscale/claude-burst/internal/metrics"
)

func TestOnlyModelRequestsGoInTheMetricsHistory(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"m","type":"message","model":"claude-opus-5-6","content":[],"usage":{"input_tokens":3,"output_tokens":5}}`))
	}))
	defer primary.Close()
	s, _ := newTestServer(t, primary.URL, "")
	history := filepath.Join(t.TempDir(), "metrics.jsonl")
	s.metrics, s.traffic = metrics.New(history), metrics.New(metrics.TrafficPath(history))

	for path, body := range map[string]string{
		"/v1/messages":                         `{"model":"claude-opus-5-6","messages":[{"role":"user","content":"hi"}]}`,
		"/v1/messages/count_tokens":            `{"model":"claude-opus-5-6","messages":[{"role":"user","content":"hi"}]}`,
		"/api/event_logging/v2/batch":          `{}`,
		"/v1/code/sessions/x/worker/heartbeat": `{}`,
	} {
		s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, strings.NewReader(body)))
	}
	for path, want := range map[string]int{history: 1, metrics.TrafficPath(history): 3} {
		b, err := os.ReadFile(path)
		if got := strings.Count(string(b), "\n"); got != want {
			t.Errorf("%s has %d lines (%v), want %d:\n%s", filepath.Base(path), got, err, want, b)
		}
	}
}
