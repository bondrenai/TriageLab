package coderepo

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func cacheDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "bundles")
}

// bundleMembers lists a bundle's files with their content.
func bundleMembers(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	archive := tar.NewReader(gz)
	for {
		h, err := archive.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			t.Fatalf("bundle holds a %d entry", h.Typeflag)
		}
		data, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = string(data)
	}
}

// downloads counts the archive requests a fake has answered.
func downloads(fake *githubFake) int {
	n := 0
	for _, request := range fake.requests {
		if strings.Contains(request, "/tarball/") {
			n++
		}
	}
	return n
}

func cacheFiles(t *testing.T, cache, repository string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(cache, strings.ToLower(strings.ReplaceAll(repository, "/", "="))))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestFetchStagesAWholeRepositoryAsACachedBundle(t *testing.T) {
	files := many(300, 10, "src/file%03d.go")
	files = append(files,
		file("src/logo.png", "not really an image"),       // binary by path
		file("src/key.go", "-----BEGIN PRIVATE KEY-----"), // screened by content
		file("docs/readme.md", "# Readme"))
	fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repository(t, files...)}}
	entry := Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}
	cache := cacheDir(t)
	s, err := fetchCached(t, fake, cache, []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || len(s) != 1 {
		t.Fatalf("fetch: %v", err)
	}
	m, bundle := s[0].Metadata, s[0].Bundle
	if m.Mode != ModeWhole || m.FileCount != 301 || m.Eligible != 302 || m.Skipped != 2 || len(m.TreeSHA256) != 64 ||
		m.BundleBytes <= 0 || s[0].Files != nil || bundle == nil {
		t.Fatalf("whole repository snapshot: %+v %+v", m, bundle)
	}
	// The bundle on disk is what the snapshot says it is, and holds exactly
	// the files that passed every check.
	data, err := os.ReadFile(bundle.Path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != bundle.Bytes || hex.EncodeToString(sum[:]) != bundle.SHA256 {
		t.Fatal("bundle on disk differs from the snapshot")
	}
	if members := bundleMembers(t, bundle.Path); len(members) != 301 || members["src/file000.go"] != strings.Repeat("a", 10) ||
		members["docs/readme.md"] != "# Readme" || members["src/key.go"] != "" || members["src/logo.png"] != "" {
		t.Fatalf("bundle holds %d unexpected members", len(members))
	}
	// The cache is private and records what the bundle is beside it.
	info, err := os.Stat(cache)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("cache permissions: %v %v", info, err)
	}
	names := cacheFiles(t, cache, "Acme/sdk")
	if len(names) != 2 {
		t.Fatalf("cache holds %v", names)
	}
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(cache, "acme=sdk", name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s is not a private file", name)
		}
	}
	record, err := os.ReadFile(strings.TrimSuffix(bundle.Path, ".tar.gz") + ".json")
	if err != nil || !strings.HasPrefix(filepath.Base(bundle.Path), testCommit) {
		t.Fatalf("bundle record: %v", err)
	}
	var saved bundleRecord
	if json.Unmarshal(record, &saved) != nil || saved.Commit != testCommit || saved.Files != 301 || saved.TreeSHA256 != m.TreeSHA256 || saved.SHA256 != bundle.SHA256 {
		t.Fatalf("bundle record: %s", record)
	}
	// A later run of the same commit reuses the bundle and downloads nothing.
	fake.requests = nil
	again, err := fetchCached(t, fake, cache, []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || downloads(fake) != 0 || again[0].Metadata.TreeSHA256 != m.TreeSHA256 || again[0].Bundle.SHA256 != bundle.SHA256 ||
		again[0].Metadata != m {
		t.Fatalf("cached run: %v %+v", err, again)
	}
}

func TestFetchSamplesWithoutACacheAndPastTheWholeRepositoryBounds(t *testing.T) {
	entry := Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}
	// More files than the sample holds, so only whole mode could stage them all.
	s, err := fetch(t, &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repository(t, many(300, 10, "src/file%03d.go")...)}}, []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || len(s) != 1 || s[0].Metadata.Mode != ModeSample || s[0].Metadata.FileCount != MaxFiles ||
		s[0].Bundle != nil || len(s[0].Files) != MaxFiles {
		t.Fatalf("sample without a cache: %v %+v", err, s)
	}
	// A large file count alone never forces the sample: grafana/grafana has
	// more than 25,000 eligible files.
	crowded := many(26000, 10, "src/file%05d.go")
	repo := &githubRepo{branch: "main", commit: testCommit, tree: treeListing(testCommit, crowded...), archive: archive(t, crowded...)}
	s, err = fetchCached(t, &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repo}}, cacheDir(t), []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || len(s) != 1 || s[0].Metadata.Mode != ModeWhole || s[0].Metadata.FileCount != 26000 || s[0].Bundle == nil {
		t.Fatalf("whole repository with many files: %v %+v", err, s)
	}
	// Past the text bound, the listing alone selects the sample.
	large := make([]treeEntry, MaxRepositoryBytes/MaxFileBytes+1)
	for i := range large {
		large[i] = treeEntry{Path: fmt.Sprintf("src/file%05d.go", i), Mode: "100644", Type: "blob", SHA: strings.Repeat("a", 40), Size: MaxFileBytes}
	}
	client := NewClient()
	client.http.Transport = (&githubFake{repos: map[string]*githubRepo{"Acme/sdk": {branch: "main", commit: testCommit, tree: rawListing(testCommit, false, large...)}}}).transport(t)
	plan, err := client.plan(t.Context(), entry, Selection{ID: entry.ID}, true)
	if err != nil || plan.mode != ModeSample || len(plan.eligible) != len(large) {
		t.Fatalf("plan past the text bound: %v", err)
	}
}

func TestFetchRefusesAnArchiveTooLargeToFetchBeforeDownloading(t *testing.T) {
	object := strings.Repeat("a", 40)
	tree := rawListing(testCommit, false,
		treeEntry{Path: "src/a.go", Mode: "100644", Type: "blob", SHA: object, Size: 12},
		treeEntry{Path: "assets/video.mp4", Mode: "100644", Type: "blob", SHA: object, Size: maxExpanded + 1})
	fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": {branch: "main", commit: testCommit, tree: tree}}}
	s, err := fetchCached(t, fake, cacheDir(t), []Entry{{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}}, []Selection{{ID: "a1b2c3d4"}})
	if err == nil || s != nil || !strings.Contains(err.Error(), "too large to fetch") || downloads(fake) != 0 {
		t.Fatalf("oversized archive: %v %v", s, err)
	}
}

func TestBundleCacheKeepsRecentCommitsAndRebuildsChangedBundles(t *testing.T) {
	files := []fixtureEntry{file("src/a.go", "package a"), file("src/b.go", "package b")}
	entry := Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}
	cache := cacheDir(t)
	repo := &githubRepo{branch: "main"}
	fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repo}}
	var digests []string
	for n := range 4 {
		repo.commit = fmt.Sprintf("%040x", n+1)
		repo.tree, repo.archive = treeListing(repo.commit, files...), archive(t, files...)
		s, err := fetchCached(t, fake, cache, []Entry{entry}, []Selection{{ID: entry.ID}})
		if err != nil || s[0].Metadata.Mode != ModeWhole {
			t.Fatalf("commit %d: %v %+v", n, err, s)
		}
		digests = append(digests, s[0].Bundle.SHA256)
	}
	// Three bundles per repository at most: the oldest commit is gone.
	names := cacheFiles(t, cache, "Acme/sdk")
	if len(names) != 6 || slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(name, fmt.Sprintf("%040x", 1)) }) {
		t.Fatalf("cache after four commits: %v", names)
	}
	// A bundle that changed on disk is built again, not uploaded.
	newest := filepath.Join(cache, "acme=sdk", fmt.Sprintf("%040x", 4))
	matches, err := filepath.Glob(newest + ".*.tar.gz")
	if err != nil || len(matches) != 1 {
		t.Fatalf("newest bundle: %v %v", matches, err)
	}
	if err := os.WriteFile(matches[0], []byte("changed on disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake.requests = nil
	repaired, err := fetchCached(t, fake, cache, []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || downloads(fake) != 1 || repaired[0].Bundle.SHA256 != digests[3] {
		t.Fatalf("changed bundle: %v %+v", err, repaired)
	}
	if names := cacheFiles(t, cache, "Acme/sdk"); len(names) != 6 {
		t.Fatalf("rebuild left files behind: %v", names)
	}
}

func TestBundleCacheRequiresAPrivateDirectory(t *testing.T) {
	entry := Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}
	fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repository(t, file("src/a.go", "package a"))}}
	cache := filepath.Join(t.TempDir(), "bundles")
	if err := os.Mkdir(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	if s, err := fetchCached(t, fake, cache, []Entry{entry}, []Selection{{ID: entry.ID}}); err == nil || s != nil ||
		!strings.Contains(err.Error(), "private directory") || len(fake.requests) != 0 {
		t.Fatalf("open cache: %v %v", s, err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(cache, "acme=sdk")); err != nil {
		t.Fatal(err)
	}
	os.Chmod(cache, 0o700)
	if s, err := fetchCached(t, fake, cache, []Entry{entry}, []Selection{{ID: entry.ID}}); err == nil || s != nil ||
		!strings.Contains(err.Error(), "private directory") {
		t.Fatalf("symlinked repository directory: %v %v", s, err)
	}
}
