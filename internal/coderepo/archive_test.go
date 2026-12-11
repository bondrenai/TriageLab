package coderepo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

type fixtureEntry struct {
	path, content string
	kind          byte
}

func tarball(t *testing.T, entries ...fixtureEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		h := &tar.Header{Name: e.path, Mode: 0o644, Typeflag: kind, Size: int64(len(e.content))}
		if kind == tar.TypeSymlink || kind == tar.TypeLink {
			h.Linkname = "/outside"
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestExtractScreensAndHashesOnlyStagedFiles(t *testing.T) {
	filter, err := casefile.NewRepositoryFilter(casefile.IngestOptions{Include: []string{"src/**"}, Exclude: []string{"src/old"}})
	if err != nil {
		t.Fatal(err)
	}
	entries := []fixtureEntry{
		{"root/src/b.go", "package b", 0}, {"root/src/a.go", "package a", 0},
		{"root/assets/img", "binary", 0}, {"root/src/old/file.go", "excluded", 0},
		{"root/src/.aws/config", "private", 0}, {"root/src/api.key", "private", 0},
		{"root/src/node_modules/dep.js", "ignored", 0}, {"root/src/binary", "a\x00b", 0},
		{"root/src/link", "", tar.TypeSymlink}, {"root/src/hardlink", "", tar.TypeLink},
		{"root/src/large", strings.Repeat("a", MaxFileBytes+1), 0},
		{"root/src/token.go", "example api key: secret-fixture-code", 0},
		{"root/src/credential.go", "-----BEGIN PRIVATE KEY-----", 0},
	}
	var s Snapshot
	if err := extract(t.Context(), bytes.NewReader(tarball(t, entries...)), filter, "secret-fixture-code", &archiveBudget{}, &s); err != nil {
		t.Fatal(err)
	}
	if s.Metadata.FileCount != 2 || s.Metadata.Skipped != len(entries)-2 || s.Files[0].Path != "src/a.go" ||
		s.Files[1].Path != "src/b.go" || len(s.Files[0].SHA256) != 64 || len(s.Metadata.TreeSHA256) != 64 {
		t.Fatalf("unexpected snapshot: %+v", s)
	}
	var reversed Snapshot
	if err := extract(t.Context(), bytes.NewReader(tarball(t, entries[1], entries[0])), filter, "", &archiveBudget{}, &reversed); err != nil ||
		s.Metadata.TreeSHA256 != reversed.Metadata.TreeSHA256 {
		t.Fatalf("unstable tree digest: %v", err)
	}
}

func TestExtractRejectsMalformedArchivesAndBoundsAllBytes(t *testing.T) {
	good := fixtureEntry{"root/src/app", "a", 0}
	valid := tarball(t, good)
	badCRC := bytes.Clone(valid)
	badCRC[len(badCRC)-1] ^= 1
	for name, data := range map[string][]byte{
		"traversal":                  tarball(t, fixtureEntry{"root/../outside", "x", 0}),
		"abs":                        tarball(t, fixtureEntry{"/root/outside", "x", 0}),
		"backslash":                  tarball(t, fixtureEntry{`root/a\b`, "x", 0}),
		"duplicate":                  tarball(t, good, good),
		"mixed roots":                tarball(t, good, fixtureEntry{"other/x", "x", 0}),
		"nested under non-directory": tarball(t, good, fixtureEntry{"root/src", "", tar.TypeSymlink}),
		"checksum":                   badCRC, "truncated": valid[:len(valid)-5],
	} {
		if err := extract(t.Context(), bytes.NewReader(data), casefile.RepositoryFilter{}, "", &archiveBudget{}, &Snapshot{}); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for name, budget := range map[string]archiveBudget{
		"entries": {entries: maxEntries}, "expanded": {expanded: maxExpanded - 32}, "compressed": {compressed: maxCompressed - int64(len(valid)) + 1},
	} {
		if err := extract(t.Context(), bytes.NewReader(valid), casefile.RepositoryFilter{}, "", &budget, &Snapshot{}); err == nil {
			t.Errorf("exceeded %s budget", name)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := extract(ctx, bytes.NewReader(valid), casefile.RepositoryFilter{}, "", &archiveBudget{}, &Snapshot{}); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestExtractSharesSelectedFileBudgetAcrossRepositories(t *testing.T) {
	first := tarball(t, fixtureEntry{"a/x", "xx", 0})
	second := tarball(t, fixtureEntry{"b/y", "y", 0})
	for _, budget := range []archiveBudget{{files: MaxFiles - 1}, {size: MaxBytes - 2}} {
		var one, two Snapshot
		if err := extract(t.Context(), bytes.NewReader(first), casefile.RepositoryFilter{}, "", &budget, &one); err != nil {
			t.Fatal(err)
		}
		if err := extract(t.Context(), bytes.NewReader(second), casefile.RepositoryFilter{}, "", &budget, &two); err != nil {
			t.Fatal(err)
		}
		if one.Metadata.FileCount != 1 || two.Metadata.FileCount != 0 || two.Metadata.Skipped != 1 {
			t.Fatalf("shared limit was ignored: %v %v", one.Metadata, two.Metadata)
		}
	}
}
