package coderepo

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This smoke test exercises only anonymous reads of this named public fixture.
func TestPublicGitHubRepositoryIntegration(t *testing.T) {
	if os.Getenv("TRIAGELAB_GITHUB_INTEGRATION") != "1" {
		t.Skip("set TRIAGELAB_GITHUB_INTEGRATION=1 for anonymous public GitHub reads")
	}
	entry := Entry{Repository: Repository{ID: "01020304", Repository: "octocat/Hello-World"}}
	c := NewClient()
	refs, err := c.Refs(t.Context(), entry)
	if err != nil || refs.DefaultBranch == "" {
		t.Fatalf("read public refs: %v", err)
	}
	entries := []Entry{entry}
	// The cache directory is the workspace's own, created private, as in a run.
	cache := filepath.Join(t.TempDir(), "bundles")
	files, err := c.Fetch(t.Context(), cache, entries, []Selection{{ID: entry.ID}})
	if err != nil || len(files) != 1 {
		t.Fatalf("fetch public default branch: %v", err)
	}
	s := files[0]
	if s.Metadata.Repository != entry.Repository.Repository || s.Metadata.Ref != refs.DefaultBranch ||
		!commitPattern.MatchString(s.Metadata.Commit) || s.Metadata.FileCount != s.Metadata.Eligible {
		t.Fatalf("public fixture identity mismatch: %+v", s.Metadata)
	}
	// The fixture is small enough to stage whole, as one bundle on disk.
	if s.Metadata.Mode != ModeWhole || s.Bundle == nil || s.Metadata.FileCount < 1 {
		t.Fatalf("public fixture was not staged whole: %+v", s.Metadata)
	}
	f, err := os.Open(s.Bundle.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	hasReadme, staged := false, 0
	archive := tar.NewReader(gz)
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		staged++
		if strings.EqualFold(h.Name, "README") || strings.EqualFold(h.Name, "README.md") {
			if content, err := io.ReadAll(archive); err != nil || len(content) == 0 {
				t.Fatalf("public fixture staged an unreadable README: %v", err)
			}
			hasReadme = true
		}
	}
	if !hasReadme || staged != s.Metadata.FileCount {
		t.Fatalf("public fixture bundle holds %d of %d files, README %v", staged, s.Metadata.FileCount, hasReadme)
	}
	pinned, err := c.Fetch(t.Context(), cache, entries, []Selection{{ID: entry.ID, Ref: s.Metadata.Commit}})
	if err != nil || len(pinned) != 1 || pinned[0].Metadata.Commit != s.Metadata.Commit ||
		pinned[0].Metadata.TreeSHA256 != s.Metadata.TreeSHA256 || pinned[0].Bundle.SHA256 != s.Bundle.SHA256 {
		t.Fatalf("could not reproduce the public fixture inventory by commit: %v", err)
	}
}
