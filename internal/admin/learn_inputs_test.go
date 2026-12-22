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
