package codesearch

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type stubFetcher struct {
	calls atomic.Int32
	files map[string][]coderepo.File
}

func (f *stubFetcher) Fetch(_ context.Context, _ string, entries []coderepo.Entry, selections []coderepo.Selection) ([]coderepo.Snapshot, error) {
	f.calls.Add(1)
	entry := entries[0]
	commit := selections[0].Ref
	if commit == "" {
		commit = strings.Repeat("a", 40)
	}
	files := f.files[strings.ToLower(entry.Repository.Repository)]
	return []coderepo.Snapshot{{
		Metadata: casefile.Repository{
			Repository: entry.Repository.Repository,
			Ref:        commit,
			Commit:     commit,
			Mode:       coderepo.ModeWhole,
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
