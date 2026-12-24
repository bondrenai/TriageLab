package coderepo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"slices"
	"testing"
)

type fixtureEntry struct {
	path, content string
	kind          byte
}

// file is a regular-file fixture.
func file(path, content string) fixtureEntry { return fixtureEntry{path, content, 0} }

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
		if kind == tar.TypeXGlobalHeader {
			h = &tar.Header{Typeflag: kind, PAXRecords: map[string]string{"comment": testCommit}}
		}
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

// archive builds one commit's tarball from repository-relative paths.
func archive(t *testing.T, files ...fixtureEntry) []byte {
	t.Helper()
	entries := make([]fixtureEntry, 0, len(files))
	for _, f := range files {
		entries = append(entries, fixtureEntry{"root/" + f.path, f.content, f.kind})
	}
	return tarball(t, entries...)
}

// planned is a plan that wants files, as the listing and allocation would:
// each with the size and the git blob id of the content GitHub listed.
func planned(files ...fixtureEntry) *repositoryPlan {
	p := &repositoryPlan{byPath: map[string]candidate{}}
	for _, f := range files {
		c := candidate{path: f.path, size: int64(len(f.content)), blob: blobID([]byte(f.content))}
		p.wanted, p.byPath[f.path] = append(p.wanted, c), c
	}
	return p
}

func paths(files []File) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		out = append(out, file.Path)
	}
	return out
}

// keep returns a collector for extract.
func keep(files *[]File) func(File) error {
	return func(f File) error { *files = append(*files, f); return nil }
}

func TestExtractKeepsOnlyPlannedFilesThatMatchTheirListedBlob(t *testing.T) {
	// What the archive serves. The listing planned every file except the
	// one filtered by path, and also expected src/missing.go.
	served := []fixtureEntry{
		{"src/b.go", "package b", 0}, {"src/a.go", "package a", 0},
		{"src/unplanned.go", "filtered by path", 0}, {"src/resized.go", "longer than listed", 0},
		{"src/altered.go", "package aqq", 0}, {"src/binary", "a\x00b", 0},
		{"src/link", "", tar.TypeSymlink}, {"src/hardlink", "", tar.TypeLink},
		{"src/token.go", "example api key: secret-fixture-code", 0},
		{"src/credential.go", "-----BEGIN PRIVATE KEY-----", 0},
	}
	plan := planned(
		file("src/a.go", "package a"), file("src/b.go", "package b"),
		file("src/resized.go", "short"), file("src/altered.go", "package app"),
		file("src/missing.go", "package gone"), file("src/binary", "a\x00b"),
		file("src/token.go", "example api key: secret-fixture-code"),
		file("src/credential.go", "-----BEGIN PRIVATE KEY-----"),
	)
	var staged []File
	if err := extract(t.Context(), bytes.NewReader(archive(t, served...)), plan, "secret-fixture-code", &archiveBudget{}, keep(&staged)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(slices.Values(paths(staged))), []string{"src/a.go", "src/b.go"}) || len(staged[0].SHA256) != 64 || len(treeDigest(staged)) != 64 {
		t.Fatalf("unexpected staged files: %+v", staged)
	}
	var reversed []File
	if err := extract(t.Context(), bytes.NewReader(archive(t, served[1], served[0])), plan, "", &archiveBudget{}, keep(&reversed)); err != nil ||
		treeDigest(staged) != treeDigest(reversed) {
		t.Fatalf("unstable tree digest: %v", err)
	}
	if err := extract(t.Context(), bytes.NewReader(archive(t, served...)), plan, "", &archiveBudget{}, func(File) error {
		return errors.New("sink failed")
	}); err == nil || err.Error() != "sink failed" {
		t.Fatalf("a failing sink must stop the stream: %v", err)
	}
}

func TestExtractCountsOnlyListedEntriesAgainstTheLimit(t *testing.T) {
	// git archive adds a global header and the root directory to the listing.
	data := tarball(t, fixtureEntry{kind: tar.TypeXGlobalHeader}, fixtureEntry{"root/", "", tar.TypeDir}, fixtureEntry{"root/src/", "", tar.TypeDir}, file("root/src/app", "a"))
	for used, ok := range map[int]bool{maxEntries - 2: true, maxEntries - 1: false} {
		var staged []File
		err := extract(t.Context(), bytes.NewReader(data), planned(file("src/app", "a")), "", &archiveBudget{entries: used}, keep(&staged))
		if (err == nil) != ok || ok && len(staged) != 1 {
			t.Errorf("%d entries used: %v, staged %d", used, err, len(staged))
		}
	}
}

func TestExtractRejectsMalformedArchivesAndBoundsAllBytes(t *testing.T) {
	good := fixtureEntry{"root/src/app", "a", 0}
	valid := tarball(t, good)
	badCRC := bytes.Clone(valid)
	badCRC[len(badCRC)-1] ^= 1
	discard := func(File) error { return nil }
	for name, data := range map[string][]byte{
		"traversal":                  tarball(t, fixtureEntry{"root/../outside", "x", 0}),
		"abs":                        tarball(t, fixtureEntry{"/root/outside", "x", 0}),
		"backslash":                  tarball(t, fixtureEntry{`root/a\b`, "x", 0}),
		"duplicate":                  tarball(t, good, good),
		"mixed roots":                tarball(t, good, fixtureEntry{"other/x", "x", 0}),
		"nested under non-directory": tarball(t, good, fixtureEntry{"root/src", "", tar.TypeSymlink}),
		"checksum":                   badCRC, "truncated": valid[:len(valid)-5],
	} {
		if err := extract(t.Context(), bytes.NewReader(data), planned(file("src/app", "a")), "", &archiveBudget{}, discard); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for name, budget := range map[string]archiveBudget{
		"entries": {entries: maxEntries}, "expanded": {expanded: maxExpanded - 32}, "compressed": {compressed: maxCompressed - int64(len(valid)) + 1},
	} {
		if err := extract(t.Context(), bytes.NewReader(valid), &repositoryPlan{}, "", &budget, discard); err == nil {
			t.Errorf("exceeded %s budget", name)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := extract(ctx, bytes.NewReader(valid), &repositoryPlan{}, "", &archiveBudget{}, discard); err == nil {
		t.Fatal("ignored cancellation")
	}
}
