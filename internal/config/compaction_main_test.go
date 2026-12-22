package config

import "testing"

func TestMainConversationsHaveASizeOfTheirOwn(t *testing.T) {
	c := CompactionConfig{Mode: CompactionIntelligent, CompactAtTokens: 300_000, MainCompactAtTokens: 400_000,
		Learned: map[string]int64{"/src/learned": 225_000},
		RepoOverrides: []RepoCompaction{
			{Repo: "/src/big", CompactAtTokens: 500_000},
			{Repo: "/src/never", Off: true},
		}}
	unset := c
	unset.MainCompactAtTokens = 0
	fixed := c
	fixed.Mode, fixed.Learned = CompactionFixed, nil
	for name, tc := range map[string]struct {
		c              CompactionConfig
		root           string
		main, subagent int64
	}{
		"a learned size is for subagents":    {c, "/src/learned", 400_000, 225_000},
		"nothing learned":                    {c, "/src/new", 400_000, 300_000},
		"no repository":                      {c, "", 400_000, 300_000},
		"the user's own size wins":           {c, "/src/big", 500_000, 500_000},
		"never still means never":            {c, "/src/never", NeverTokens, NeverTokens},
		"the static mode":                    {fixed, "/src/new", 400_000, 300_000},
		"not set: the repository's for both": {unset, "/src/learned", 225_000, 225_000},
	} {
		if got, _ := tc.c.ForConversation(tc.root, true); got.CompactAtTokens != tc.main {
			t.Errorf("%s: main conversation at %d, want %d", name, got.CompactAtTokens, tc.main)
		}
		if got, _ := tc.c.ForConversation(tc.root, false); got.CompactAtTokens != tc.subagent {
			t.Errorf("%s: subagent at %d, want %d", name, got.CompactAtTokens, tc.subagent)
		}
	}
	if got, _ := fixed.ForConversation("/src/new", true); got.WarnAtTokens != 320_000 {
		t.Errorf("the warning is at %d, want 80%% of the main size", got.WarnAtTokens)
	}
}
