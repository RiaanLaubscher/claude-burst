package repo

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveReadsTheProjectsOnceForManySessions(t *testing.T) {
	const projectDirs, sessions = 5, 300
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	src := filepath.Join(root, "src", "proj")
	if err := os.MkdirAll(filepath.Join(src, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for d := range projectDirs {
		if err := os.MkdirAll(filepath.Join(projects, fmt.Sprintf("-p%d", d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reads := 0
	readDir = func(dir string) ([]os.DirEntry, error) {
		reads++
		return os.ReadDir(dir)
	}
	t.Cleanup(func() { readDir = os.ReadDir })

	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	r := NewWith(projects, nil)
	r.now = func() time.Time { return now }
	for i := range sessions {
		if name, _ := r.Resolve(fmt.Sprintf("gone-%d", i)); name != Unknown {
			t.Fatalf("gone-%d resolved to %q, want %q", i, name, Unknown)
		}
	}
	if want := 1 + projectDirs; reads != want {
		t.Errorf("%d lookups read %d directories, want %d", sessions, reads, want)
	}

	line := []byte(`{"type":"user","cwd":"` + src + `"}` + "\n")
	if err := os.WriteFile(filepath.Join(projects, "-p3", "fresh.jsonl"), line, 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(indexTTL)
	if name, _ := r.Resolve("fresh"); name != "proj" {
		t.Errorf("a session that started after the listing was read resolved to %q, want proj", name)
	}
}
