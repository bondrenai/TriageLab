package codesearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type stubFetcher struct {
	calls  atomic.Int32
	files  map[string][]coderepo.File
	branch atomic.Pointer[string] // what any unpinned ref resolves to
	hold   chan struct{}          // when set, Fetch waits for it to close
	err    error
	mode   string // whole when empty
}

func (f *stubFetcher) Resolve(_ context.Context, entries []coderepo.Entry, selections []coderepo.Selection) ([]casefile.Repository, error) {
	if f.err != nil {
		return nil, f.err
	}
	commit := strings.Repeat("a", 40)
	if branch := f.branch.Load(); branch != nil {
		commit = *branch
	}
	return []casefile.Repository{{Repository: entries[0].Repository.Repository, Ref: selections[0].Ref, Commit: commit}}, nil
}

func (f *stubFetcher) Fetch(_ context.Context, _ string, entries []coderepo.Entry, selections []coderepo.Selection) ([]coderepo.Snapshot, error) {
	f.calls.Add(1)
	if f.hold != nil {
		<-f.hold
	}
	if f.err != nil {
		return nil, f.err
	}
	entry := entries[0]
	commit := selections[0].Ref
	files := f.files[strings.ToLower(entry.Repository.Repository)]
	mode := f.mode
	if mode == "" {
		mode = coderepo.ModeWhole
	}
	return []coderepo.Snapshot{{
		Metadata: casefile.Repository{
			Repository: entry.Repository.Repository,
			Ref:        commit,
			Commit:     commit,
			Mode:       mode,
			FileCount:  len(files),
			Eligible:   len(files),
		},
		Files: files,
	}}, nil
}

func writeAllowlist(t *testing.T, dir string, repos []coderepo.Repository) string {
	t.Helper()
	path := filepath.Join(dir, "repositories.json")
	data, err := json.Marshal(allowlistFile{Repositories: repos})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCodeSearchMCPToolsEndToEnd(t *testing.T) {
	dir := t.TempDir()
	cfgPath := writeAllowlist(t, dir, []coderepo.Repository{
		{ID: "11111111", Repository: "acme/checkout"},
	})
	fetcher := &stubFetcher{
		files: map[string][]coderepo.File{
			"acme/checkout": {
				{
					Path:   "internal/billing/charge_retry.go",
					SHA256: strings.Repeat("1", 64),
					Content: []byte(`package billing

// RetryDuplicateCharge retries failed idempotent checkout charges.
func RetryDuplicateCharge(idempotencyKey string) error {
	if idempotencyKey == "" {
		return ErrMissingIdempotencyKey
	}
	return submitCharge(idempotencyKey)
}
`),
				},
				{
					Path:    "internal/ui/banner.go",
					SHA256:  strings.Repeat("2", 64),
					Content: []byte("package ui\n\nconst Banner = \"Welcome to checkout\"\n"),
				},
			},
		},
	}

	srv, err := NewServer(cfgPath, filepath.Join(dir, "cache"), fetcher)
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := httptest.NewServer(srv.Handler("/mcp"))
	defer httpSrv.Close()

	// Health check works.
	resp, err := httpSrv.Client().Get(httpSrv.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz failed: %v %v", resp, err)
	}
	resp.Body.Close()

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpSrv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(tools.Tools))
	}

	// 1. Keyword search finds the billing retry function first.
	commit := strings.Repeat("b", 40)
	searchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_code",
		Arguments: map[string]any{
			"repository": "acme/checkout",
			"commit":     commit,
			"mode":       "keyword",
			"queries":    []string{"duplicate charge idempotency key"},
		},
	})
	if err != nil || searchRes.IsError {
		t.Fatalf("search_code keyword failed: %v %+v", err, searchRes)
	}
	var searchOut SearchCodeOutput
	if err := json.Unmarshal([]byte(searchRes.Content[0].(*mcp.TextContent).Text), &searchOut); err != nil {
		t.Fatal(err)
	}
	if searchOut.Commit != commit || len(searchOut.Results) != 1 || len(searchOut.Results[0].Hits) == 0 ||
		searchOut.Results[0].Hits[0].Path != "internal/billing/charge_retry.go" {
		t.Fatalf("unexpected keyword search result: %+v", searchOut)
	}

	// 2. Exact search reuses the cached index (fetcher.calls remains 1).
	exactRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_code",
		Arguments: map[string]any{
			"repository": "acme/checkout",
			"commit":     commit,
			"mode":       "exact",
			"queries":    []string{"ErrMissingIdempotencyKey"},
		},
	})
	if err != nil || exactRes.IsError {
		t.Fatalf("search_code exact failed: %v %+v", err, exactRes)
	}
	if fetcher.calls.Load() != 1 {
		t.Fatalf("expected index cache hit, got %d fetches", fetcher.calls.Load())
	}

	// 3. find_files filters by glob.
	findRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "find_files",
		Arguments: map[string]any{
			"repository": "acme/checkout",
			"commit":     commit,
			"pattern":    "internal/billing/**/*.go",
		},
	})
	if err != nil || findRes.IsError {
		t.Fatalf("find_files failed: %v %+v", err, findRes)
	}
	var findOut FindFilesOutput
	if err := json.Unmarshal([]byte(findRes.Content[0].(*mcp.TextContent).Text), &findOut); err != nil {
		t.Fatal(err)
	}
	if len(findOut.Files) != 1 || findOut.Files[0] != "internal/billing/charge_retry.go" {
		t.Fatalf("unexpected find_files output: %+v", findOut)
	}

	// 4. read_code returns numbered lines and sha256.
	readRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "read_code",
		Arguments: map[string]any{
			"repository": "acme/checkout",
			"commit":     commit,
			"path":       "internal/billing/charge_retry.go",
			"start_line": 4,
			"limit":      3,
		},
	})
	if err != nil || readRes.IsError {
		t.Fatalf("read_code failed: %v %+v", err, readRes)
	}
	var readOut ReadResult
	if err := json.Unmarshal([]byte(readRes.Content[0].(*mcp.TextContent).Text), &readOut); err != nil {
		t.Fatal(err)
	}
	if readOut.StartLine != 4 || readOut.EndLine != 6 || !strings.Contains(readOut.Text, "4: func RetryDuplicateCharge") || readOut.SHA256 != strings.Repeat("1", 64) {
		t.Fatalf("unexpected read_code output: %+v", readOut)
	}

	// 5. Security: unknown repository is refused.
	deniedRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_code",
		Arguments: map[string]any{
			"repository": "other/secret-repo",
			"queries":    []string{"password"},
		},
	})
	if err == nil && !deniedRes.IsError {
		t.Fatalf("expected non-allowlisted repository to be refused")
	}

	// 6. Security: credential-like query is refused.
	credRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_code",
		Arguments: map[string]any{
			"repository": "acme/checkout",
			"queries":    []string{"ghp_123456789012345678901234567890123456"},
		},
	})
	if err == nil && !credRes.IsError {
		t.Fatalf("expected credential-like query to be refused")
	}
}

func TestServerReloadsUpdatedAllowlist(t *testing.T) {
	dir := t.TempDir()
	cfgPath := writeAllowlist(t, dir, []coderepo.Repository{
		{ID: "11111111", Repository: "acme/one"},
	})
	fetcher := &stubFetcher{
		files: map[string][]coderepo.File{
			"acme/two": {{Path: "main.go", SHA256: strings.Repeat("3", 64), Content: []byte("package main\n")}},
		},
	}
	srv, err := NewServer(cfgPath, filepath.Join(dir, "cache"), fetcher)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.resolveEntry("acme/two"); err == nil {
		t.Fatal("acme/two should not be allowed before reload")
	}
	// Advance mtime explicitly so reloadConfig sees the ConfigMap update.
	time.Sleep(15 * time.Millisecond)
	writeAllowlist(t, dir, []coderepo.Repository{
		{ID: "11111111", Repository: "acme/one"},
		{ID: "22222222", Repository: "acme/two"},
	})
	entry, err := srv.resolveEntry("acme/two")
	if err != nil || entry.Repository.Repository != "acme/two" {
		t.Fatalf("expected acme/two after config reload, got %+v err=%v", entry, err)
	}
}

func newTestServer(t *testing.T, fetcher *stubFetcher, names ...string) *Server {
	t.Helper()
	dir := t.TempDir()
	repos := make([]coderepo.Repository, 0, len(names))
	for i, name := range names {
		repos = append(repos, coderepo.Repository{ID: fmt.Sprintf("%08x", i+1), Repository: name})
	}
	srv, err := NewServer(writeAllowlist(t, dir, repos), filepath.Join(dir, "cache"), fetcher)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func source(path, content string) coderepo.File {
	return coderepo.File{Path: path, SHA256: strings.Repeat("1", 64), Content: []byte(content)}
}

func testIndex(t *testing.T, files ...coderepo.File) *RepoIndex {
	t.Helper()
	idx, err := BuildIndex(t.TempDir(), maxIndexMemory, casefile.Repository{Repository: "acme/app", Commit: strings.Repeat("a", 40)}, func(add func(coderepo.File) error) error {
		for _, file := range files {
			if err := add(file); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

// A large repository takes longer to index than one tool call may last, so the
// build has to outlive the calls that gave up on it.
func TestSlowBuildOutlivesTheCallsThatStoppedWaiting(t *testing.T) {
	fetcher := &stubFetcher{hold: make(chan struct{}), files: map[string][]coderepo.File{"acme/app": {source("main.go", "package main\n")}}}
	srv := newTestServer(t, fetcher, "acme/app")
	srv.wait = time.Millisecond
	commit := strings.Repeat("b", 40)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := srv.handleReadCode(canceled, ReadCodeInput{Commit: commit, Path: "main.go"}); err == nil {
		t.Fatal("expected the canceled call to fail")
	}
	if _, err := srv.handleReadCode(t.Context(), ReadCodeInput{Commit: commit, Path: "main.go"}); !errors.Is(err, errStillLoading) {
		t.Fatalf("expected a request to call again, got %v", err)
	}
	close(fetcher.hold)
	srv.wait = 10 * time.Second
	out, err := srv.handleReadCode(t.Context(), ReadCodeInput{Commit: commit, Path: "main.go"})
	if err != nil || out.(ReadResult).Text != "1: package main" || fetcher.calls.Load() != 1 {
		t.Fatalf("finished build: %+v err=%v fetches=%d", out, err, fetcher.calls.Load())
	}
}

func TestBranchIsResolvedOnEveryCall(t *testing.T) {
	fetcher := &stubFetcher{files: map[string][]coderepo.File{"acme/app": {source("main.go", "package main\n")}}}
	srv := newTestServer(t, fetcher, "acme/app")
	for _, commit := range []string{strings.Repeat("c", 40), strings.Repeat("d", 40)} {
		fetcher.branch.Store(&commit)
		for _, ref := range []string{"main", ""} {
			out, err := srv.handleFindFiles(t.Context(), FindFilesInput{Commit: ref})
			if err != nil || out.(FindFilesOutput).Commit != commit {
				t.Fatalf("ref %q: %+v err=%v", ref, out, err)
			}
		}
	}
	if fetcher.calls.Load() != 2 {
		t.Fatalf("expected one build per commit, got %d", fetcher.calls.Load())
	}
}

func TestLeastRecentlyUsedIndexIsEvicted(t *testing.T) {
	fetcher := &stubFetcher{files: map[string][]coderepo.File{"acme/app": {source("main.go", "package main\n")}}}
	srv := newTestServer(t, fetcher, "acme/app")
	entry, err := srv.resolveEntry("acme/app")
	if err != nil {
		t.Fatal(err)
	}
	load := func(n int) {
		t.Helper()
		if _, err := srv.loadIndex(t.Context(), entry, fmt.Sprintf("%040x", n), ""); err != nil {
			t.Fatal(err)
		}
	}
	for n := range maxCachedIndexes {
		load(n)
	}
	load(0) // The first index is now the most recently used.
	load(maxCachedIndexes)
	fetches := fetcher.calls.Load()
	if load(0); fetcher.calls.Load() != fetches || len(srv.indexes) != maxCachedIndexes {
		t.Fatalf("a recently used index was evicted: %d indexes", len(srv.indexes))
	}
	if load(1); fetcher.calls.Load() != fetches+1 {
		t.Fatal("the least recently used index was kept")
	}
	// Text size evicts too, but never the index just used.
	for _, cached := range srv.indexes {
		cached.index.textBytes = maxCachedText
	}
	srv.evictLocked()
	if len(srv.indexes) != 1 || srv.indexes[cacheKey(entry, fmt.Sprintf("%040x", 1))] == nil {
		t.Fatalf("text bound kept %d indexes", len(srv.indexes))
	}
	// So does the estimated memory.
	load(2)
	load(3)
	for _, cached := range srv.indexes {
		cached.index.textBytes, cached.index.heapBytes = 1, maxCachedMemory/2
	}
	srv.evictLocked()
	if len(srv.indexes) != 1 || srv.indexes[cacheKey(entry, fmt.Sprintf("%040x", 3))] == nil {
		t.Fatalf("memory bound kept %d indexes", len(srv.indexes))
	}
}

// distinctText is n lines of identifiers that never repeat, the text that
// needs the most index memory for its size.
func distinctText(seed, n int) string {
	var b strings.Builder
	for i := range n {
		for j := range 8 {
			fmt.Fprintf(&b, "%07x ", uint32((seed*n+i)*8+j)*2654435761>>4)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestIndexMemoryEstimateMatchesTheHeap(t *testing.T) {
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	for name, content := range map[string]func(int) string{
		"distinct identifiers": func(i int) string { return distinctText(i, 2000) },
		"code": func(i int) string {
			var b strings.Builder
			for n := range 2000 {
				fmt.Fprintf(&b, "func handle%d(request%d Request) error { return process(request%d, %d) }\n", n, n%50, n%50, i)
			}
			return b.String()
		},
	} {
		before := heap()
		idx, err := BuildIndex(t.TempDir(), maxIndexMemory, casefile.Repository{}, func(add func(coderepo.File) error) error {
			for i := range 30 {
				if err := add(source(fmt.Sprintf("data/%d.txt", i), content(i))); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		held, estimate := heap()-before, idx.memory()
		if estimate < held*8/10 || estimate > held*2 {
			t.Errorf("%s: estimated %d bytes for a heap of %d", name, estimate, held)
		}
		runtime.KeepAlive(idx)
	}
}

func TestCommitPastTheIndexMemoryLimitIsRefusedWithoutRebuilding(t *testing.T) {
	fetcher := &stubFetcher{files: map[string][]coderepo.File{
		"acme/data": {source("ids.txt", distinctText(0, 2000))},
		"acme/app":  {source("main.go", "package main\n")},
	}}
	srv := newTestServer(t, fetcher, "acme/data", "acme/app")
	srv.maxMemory = 256 << 10
	for range 3 {
		_, err := srv.handleSearchCode(t.Context(), SearchCodeInput{Repository: "acme/data", Commit: strings.Repeat("b", 40), Queries: []string{"id"}})
		if !errors.Is(err, errIndexTooLarge) {
			t.Fatalf("expected the memory limit, got %v", err)
		}
	}
	if fetcher.calls.Load() != 1 {
		t.Fatalf("a refused commit was built %d times", fetcher.calls.Load())
	}
	if _, err := srv.handleFindFiles(t.Context(), FindFilesInput{Repository: "acme/app"}); err != nil {
		t.Fatalf("another repository became unavailable: %v", err)
	}
	// Nothing else is remembered: a failed download is tried again.
	fetcher.err = errors.New("GitHub repository request failed")
	for range 2 {
		if _, err := srv.handleFindFiles(t.Context(), FindFilesInput{Repository: "acme/app", Commit: strings.Repeat("c", 40)}); err == nil {
			t.Fatal("expected the download to fail")
		}
	}
	if fetcher.calls.Load() != 4 {
		t.Fatalf("a failed download was not retried: %d fetches", fetcher.calls.Load())
	}
}

func TestReadOfAnUnindexedPathSaysWhatThatProves(t *testing.T) {
	for mode, want := range map[string]string{coderepo.ModeSample: "may still exist", coderepo.ModeWhole: "excluded"} {
		fetcher := &stubFetcher{mode: mode, files: map[string][]coderepo.File{"acme/app": {source("main.go", "package main\n")}}}
		_, err := newTestServer(t, fetcher, "acme/app").handleReadCode(t.Context(), ReadCodeInput{Path: "billing/ledger.go"})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "not present in the indexed commit") {
			t.Errorf("%s: %v", mode, err)
		}
	}
}

func TestHiddenRepositoryErrorNamesTheMissingCredential(t *testing.T) {
	srv := newTestServer(t, &stubFetcher{err: errors.New("GitHub returned HTTP 404")}, "acme/private")
	if _, err := srv.handleFindFiles(t.Context(), FindFilesInput{}); err == nil || !strings.Contains(err.Error(), "token_env") {
		t.Fatalf("unhelpful error: %v", err)
	}
}

func TestFindAndReadFilesWithGlobCharactersInTheirNames(t *testing.T) {
	idx := testIndex(t,
		source("web/app/docs/[...slug]/page.tsx", "export default Page\n"),
		source("services/a/foo/main.go", "package foo\n"),
		source("foo/root.go", "package foo\n"),
		source("services/a/foo/deep/no.go", "package deep\n"))
	for pattern, want := range map[string][]string{
		"[...slug]":   {"web/app/docs/[...slug]/page.tsx"},
		"**/foo/*.go": {"foo/root.go", "services/a/foo/main.go"},
		"FOO/ROOT":    {"foo/root.go"},
		"*.rb":        nil,
		"":            {"foo/root.go", "services/a/foo/deep/no.go", "services/a/foo/main.go", "web/app/docs/[...slug]/page.tsx"},
	} {
		if got, total, truncated := idx.FindFiles(pattern, 10); !slices.Equal(got, want) || total != len(want) || truncated {
			t.Errorf("%q: %v total=%d truncated=%v", pattern, got, total, truncated)
		}
	}
	fetcher := &stubFetcher{files: map[string][]coderepo.File{"acme/app": {source("web/app/docs/[...slug]/page.tsx", "export default Page\n")}}}
	out, err := newTestServer(t, fetcher, "acme/app").handleReadCode(t.Context(), ReadCodeInput{Path: "web/app/docs/[...slug]/page.tsx"})
	if err != nil || out.(ReadResult).Text != "1: export default Page" {
		t.Fatalf("read: %+v err=%v", out, err)
	}
}

// Files arrive in archive order and their text is read back from disk, so
// every offset, window and posting must still name the right file.
func TestSearchLocatesTextAcrossWindowsAndUnorderedFiles(t *testing.T) {
	var long strings.Builder
	for i := 1; i <= 200; i++ {
		if i == 130 {
			long.WriteString("func reconcileLedger() {}\n")
			continue
		}
		fmt.Fprintf(&long, "filler line %d\n", i)
	}
	idx := testIndex(t, source("z/last.go", "package last\n"), source("m/long.go", long.String()), source("a/empty.go", ""), source("a/first.go", "package first\n"))
	hits, err := idx.SearchKeyword("reconcile ledger", "", 8)
	if err != nil || len(hits) == 0 {
		t.Fatalf("keyword: %+v err=%v", hits, err)
	}
	for _, hit := range hits {
		if hit.Path != "m/long.go" || hit.StartLine > 130 || hit.EndLine < 130 || !strings.Contains(hit.Text, "130: func reconcileLedger() {}") {
			t.Fatalf("keyword hit: %+v", hit)
		}
	}
	if hits, err := idx.SearchKeyword("reconcile ledger", "z", 8); err != nil || len(hits) != 0 {
		t.Fatalf("path prefix: %+v err=%v", hits, err)
	}
	exact, total, truncated, err := idx.SearchExact("RECONCILELEDGER", "", 8)
	if err != nil || total != 1 || truncated || len(exact) != 1 || exact[0].Path != "m/long.go" || exact[0].StartLine != 128 || exact[0].EndLine != 132 {
		t.Fatalf("exact: %+v total=%d err=%v", exact, total, err)
	}
	for path, want := range map[string]string{"a/first.go": "1: package first", "z/last.go": "1: package last", "a/empty.go": ""} {
		if got, ok, err := idx.ReadCode(path, 1, 1); err != nil || !ok || got.Text != want {
			t.Fatalf("read %s: %+v err=%v", path, got, err)
		}
	}
}

func TestLongLinesAndExcerptsStayWithinTheirBudgets(t *testing.T) {
	idx := testIndex(t, source("dist/app.js", strings.Repeat("é", maxReadBytes)+"\nnext\n"))
	got, ok, err := idx.ReadCode("dist/app.js", 1, 10)
	if err != nil || !ok || !got.Truncated || got.EndLine != 1 || len(got.Text) > maxReadBytes || !utf8.ValidString(got.Text) {
		t.Fatalf("long line: end=%d truncated=%v bytes=%d err=%v", got.EndLine, got.Truncated, len(got.Text), err)
	}

	hit := func(path string, size int) SearchHit {
		return SearchHit{Path: path, StartLine: 1, EndLine: 60, Text: strings.Repeat("x", size)}
	}
	out := SearchCodeOutput{Results: []SearchQueryResult{
		{Hits: []SearchHit{hit("a1", 400), hit("a2", 400)}},
		{Hits: []SearchHit{hit("b1", 400), hit("b2", 100)}},
	}}
	trimSearchOutput(&out, 1000)
	a, b := out.Results[0].Hits, out.Results[1].Hits
	if a[0].TextOmitted || b[0].TextOmitted || !a[1].TextOmitted || a[1].Text != "" || a[1].Path != "a2" || b[1].TextOmitted {
		t.Fatalf("excerpts were not kept in rank order: %+v", out)
	}
}
