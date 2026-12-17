package coderepo

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestPrioritizeMentions(t *testing.T) {
	for _, tc := range []struct {
		name, hint, want string
		files            []string
	}{
		{
			name:  "stack trace disambiguates repeated names",
			hint:  "Panic in ./src/worker/export.go:42. See export.go.",
			want:  "src/worker/export.go",
			files: []string{"export.go", "src/api/export.go", "src/worker/export.go"},
		},
		{
			name:  "a named file outranks the fallback",
			hint:  "The HTTP request fails with the example in `example.json`.",
			want:  "docs/example.json",
			files: []string{"docs/example.json", "src/http/request.go", "src/example.json.bak"},
		},
		{
			name:  "named folder beats loose terms even when components are short",
			hint:  "Export fails on retry. Start in ./ui/v2/.",
			want:  "ui/v2/forms/orders.tsx",
			files: []string{"api/retry_export.go", "ui/v20/orders.tsx", "ui/v2/forms/orders.tsx"},
		},
		{
			name:  "identifier crosses directory and word boundaries",
			hint:  "Look at retryHTTPUpload when the export times out.",
			want:  "src/http/retry_upload.go",
			files: []string{"src/http/client.go", "src/http/http_http.go", "src/http/retry_upload.go", "src/uploadRetry.go"},
		},
		{
			name:  "uppercase error code matches camel case",
			hint:  "The logs have EXPORT_TIMEOUT",
			want:  "worker/exportTimeout.ts",
			files: []string{"client/timeouts.ts", "worker/export.ts", "worker/exportTimeout.ts"},
		},
		{
			name:  "source before unrelated generated output or prose",
			want:  "src/worker.rb",
			files: []string{"README.md", "generated/schema.go", "public/bundle.min.js", "src/worker.rb"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := make([]candidate, len(tc.files))
			slices.Sort(tc.files)
			for i, name := range tc.files {
				files[i] = candidate{path: name}
			}
			prioritize(files, tc.hint)
			if files[0].path != tc.want {
				t.Fatalf("first = %s, want %s", files[0].path, tc.want)
			}
		})
	}
}

func TestPrioritizeSharesAcrossSubtrees(t *testing.T) {
	// A single oversized module split over many nested directories must
	// not win a turn for every directory before its sibling gets one.
	var entries []candidate
	for i := range 500 {
		entries = append(entries, candidate{path: fmt.Sprintf("src/api/module%03d/main.go", i)})
	}
	entries = append(entries, candidate{path: "src/api/router.go"}, candidate{path: "src/worker/start.go"})
	prioritize(entries, "")
	if entries[0].path != "src/api/router.go" || entries[1].path != "src/worker/start.go" || !strings.HasPrefix(entries[2].path, "src/api/module") {
		t.Fatalf("first three paths = %v", entries[:3])
	}
}

func TestPrioritizeWideDirectory(t *testing.T) {
	original := make([]candidate, 1024)
	for i := range original {
		original[i] = candidate{path: fmt.Sprintf("lib/file%04d.py", i), size: int64(i), blob: fmt.Sprintf("id-%d", i)}
	}
	entries := slices.Clone(original)
	prioritize(entries, "")
	quarters := map[int64]bool{}
	for _, e := range entries[:4] {
		quarters[e.size/256] = true
	}
	if len(quarters) != 4 {
		t.Fatalf("first four files are clustered: %v", entries[:4])
	}
	again := slices.Clone(original)
	prioritize(again, "")
	if !slices.Equal(again, entries) {
		t.Fatal("same inventory and hint produced a different order")
	}
	slices.SortFunc(entries, func(a, b candidate) int { return strings.Compare(a.path, b.path) })
	if !slices.Equal(entries, original) {
		t.Fatal("ranking changed the set of eligible files or their identities")
	}
}
