package admin

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewbakercloudscale/claude-burst/internal/autocompact"
	"github.com/andrewbakercloudscale/claude-burst/internal/config"
	"github.com/andrewbakercloudscale/claude-burst/internal/metrics"
	"github.com/andrewbakercloudscale/claude-burst/internal/repo"
)

func repoWithSession(t *testing.T, s *Server, session string) (root string) {
	t.Helper()
	home := t.TempDir()
	root = filepath.Join(home, "src", "shop")
	project := filepath.Join(home, "projects", "-shop")
	for _, dir := range []string{filepath.Join(root, ".git"), project} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	line := fmt.Sprintf(`{"type":"user","cwd":%q}`+"\n", root)
	if err := os.WriteFile(filepath.Join(project, session+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	s.repos = &repoResolver{repo.NewWith(filepath.Join(home, "projects"), nil)}
	return root
}

func record(t *testing.T, s *Server, events ...metrics.Event) {
	t.Helper()
	w := metrics.New(s.metricsPath)
	for _, e := range events {
		if err := w.Write(e); err != nil {
			t.Fatal(err)
		}
	}
}

func intelligent() config.Config {
	cfg := config.Default()
	cfg.PrimaryCompaction = config.CompactionConfig{Enabled: true, Mode: config.CompactionIntelligent, CompactAtTokens: 300_000}
	return cfg
}

func TestUnusedSummariesFromBeforeTheHistoryAreNotCounted(t *testing.T) {
	s := newTestServer(t)
	root := repoWithSession(t, s, "s1")
	now := time.Now()
	record(t, s, metrics.Event{Time: now.Add(-3 * time.Hour), SessionID: "s1", Slot: "primary", Route: "anthropic", Model: "claude-opus-5-6", HTTPStatus: 200, CacheReadTokens: 90_000})
	for _, ago := range []time.Duration{72 * time.Hour, 48 * time.Hour, 24 * time.Hour, time.Hour} {
		if err := autocompact.AppendOutcome(s.gateway.CompactionOutcomesPath(), autocompact.Outcome{Time: now.Add(-ago), Session: "s1", Kind: autocompact.OutcomeUnused}); err != nil {
			t.Fatal(err)
		}
	}
	r := s.learnCompaction(intelligent(), now).Repos[root]
	if r == nil {
		t.Fatal("the repository was not looked at")
	}
	if r.Failures.Unused != 1 {
		t.Errorf("%d unused summaries counted over a history of 3 hours, want the 1 from the last hour", r.Failures.Unused)
	}
}

func TestWithAMainSizeSetOnlySubagentsAreLearnedFrom(t *testing.T) {
	s := newTestServer(t)
	root := repoWithSession(t, s, "s1")
	now := time.Now()
	var events []metrics.Event
	for i := range 40 {
		at := now.Add(-3 * time.Hour).Add(time.Duration(i) * time.Minute)
		event := metrics.Event{Time: at, SessionID: "s1", Slot: "primary", Route: "anthropic", Model: "claude-opus-5-6", HTTPStatus: 200, CacheReadTokens: 90_000}
		events = append(events, event)
		if i%4 == 0 {
			event.AgentID = "a1"
			events = append(events, event)
		}
	}
	record(t, s, events...)
	for _, o := range []autocompact.Outcome{
		{Time: now.Add(-time.Hour), Session: "s1", Kind: autocompact.OutcomeUnused},
		{Time: now.Add(-time.Hour), Session: "s1", Kind: autocompact.OutcomeUnused},
		{Time: now.Add(-time.Hour), Session: "s1", Kind: autocompact.OutcomeUnused, Agent: true},
	} {
		if err := autocompact.AppendOutcome(s.gateway.CompactionOutcomesPath(), o); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		main   int64
		unused int
		size   int64
	}{
		"one size for both":    {0, 3, 300_000},
		"main has its own one": {400_000, 1, 400_000},
	} {
		cfg := intelligent()
		cfg.PrimaryCompaction.MainCompactAtTokens = tc.main
		in, ok := s.learnerInputs(cfg.PrimaryCompaction.Resolved(), now)
		if !ok {
			t.Fatalf("%s: nothing to learn from", name)
		}
		if len(in.Outcomes) != tc.unused {
			t.Errorf("%s: %d outcomes, want %d", name, len(in.Outcomes), tc.unused)
		}
		requests := 50
		if tc.main > 0 {
			requests = 10
		}
		if got := in.Measured[root].Requests; got != requests {
			t.Errorf("%s: replayed %d requests, want %d", name, got, requests)
		}
		s.learnCompaction(cfg, now)
		if at, ok := s.sizesOnRecord().MainAt(root, now); !ok || at != tc.size {
			t.Errorf("%s: %d on record for main conversations (%v), want %d", name, at, ok, tc.size)
		}
	}
}
