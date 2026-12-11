package coderepo

import (
	"os"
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
	files, err := c.Fetch(t.Context(), entries, []Selection{{ID: entry.ID}})
	if err != nil || len(files) != 1 {
		t.Fatalf("fetch public default branch: %v", err)
	}
	s := files[0]
	if s.Metadata.Repository != entry.Repository.Repository || s.Metadata.Ref != refs.DefaultBranch ||
		!commitPattern.MatchString(s.Metadata.Commit) || s.Metadata.FileCount != len(s.Files) {
		t.Fatalf("public fixture identity mismatch: %+v", s.Metadata)
	}
	hasReadme := false
	for _, f := range s.Files {
		if (strings.EqualFold(f.Path, "README") || strings.EqualFold(f.Path, "README.md")) && len(f.Content) > 0 {
			hasReadme = true
		}
	}
	if !hasReadme {
		t.Fatal("public fixture did not contain a staged README")
	}
	pinned, err := c.Fetch(t.Context(), entries, []Selection{{ID: entry.ID, Ref: s.Metadata.Commit}})
	if err != nil || len(pinned) != 1 || pinned[0].Metadata.Commit != s.Metadata.Commit ||
		pinned[0].Metadata.TreeSHA256 != s.Metadata.TreeSHA256 {
		t.Fatalf("could not reproduce the public fixture inventory by commit: %v", err)
	}
}
