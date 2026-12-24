package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/corpus"
)

// fakeReader serves one commit's files from memory, like a warmed cache.
type fakeReader struct {
	files map[string][]byte
	calls int
}

func (f *fakeReader) show(_ context.Context, _, commit, path string) ([]byte, error) {
	f.calls++
	if commit != strings.Repeat("a", 40) {
		return nil, errors.New("unknown commit")
	}
	data, ok := f.files[path]
	if !ok {
		return nil, errors.New("no such path")
	}
	return data, nil
}

func (f *fakeReader) list(_ context.Context, _, _, path string) ([]string, error) {
	found := []string{}
	for name := range f.files {
		if name == path || strings.HasPrefix(name, path+"/") {
			found = append(found, name)
		}
	}
	if len(found) == 0 {
		return nil, errors.New("no such path")
	}
	slices.Sort(found)
	return found, nil
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// pinCase writes a minimal upstream manifest with one case and returns it.
func pinCase(t *testing.T, root string, licenseHash string) (corpus.Case, string) {
	t.Helper()
	entry := corpus.Case{
		Name: "sample-1", Purpose: "p", Rationale: "r", Outcomes: []string{"reproduced"},
		Experiments: []corpus.Matcher{{Label: "defect", Exit: "nonzero", OutputContains: []string{"FAIL"}}},
		Oracle:      []corpus.Step{{Matcher: corpus.Matcher{Label: "defect", Exit: "nonzero", OutputContains: []string{"FAIL"}}, Command: []string{"python3", "repro.py"}}},
		Source: &corpus.Source{
			Repository: "owner/project", Issue: "https://github.com/owner/project/issues/1", Point: "parent of the fix",
			Commit: strings.Repeat("a", 40), FixedBy: strings.Repeat("b", 40), FixFiles: []string{"pkg/core.py"}, License: "MIT",
			Files: []corpus.SourceFile{{Path: "LICENSE", SHA256: licenseHash}, {Path: "pkg/core.py", SHA256: digestOf("broken\n")}},
		},
	}
	manifestPath := filepath.Join(root, "manifest.json")
	encoded, err := json.Marshal(corpus.Manifest{Version: 1, Cases: []corpus.Case{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	entry.Dir = filepath.Join(root, entry.Name)
	return entry, manifestPath
}

func TestMaterializeVerifiesEveryFileBeforeWriting(t *testing.T) {
	root := t.TempDir()
	entry, _ := pinCase(t, root, digestOf("MIT"))
	if err := os.MkdirAll(filepath.Join(entry.Dir, "stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"issue.md", "repro.py", "stale/old.py"} {
		if err := os.WriteFile(filepath.Join(entry.Dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := &fakeReader{files: map[string][]byte{"LICENSE": []byte("MIT"), "pkg/core.py": []byte("broken\n")}}
	var log bytes.Buffer
	if err := materialize(context.Background(), entry, read, &log); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"issue.md": "issue.md", "repro.py": "repro.py", "LICENSE": "MIT", "pkg/core.py": "broken\n"} {
		data, err := os.ReadFile(filepath.Join(entry.Dir, name))
		if err != nil || string(data) != want {
			t.Errorf("%s: %q %v", name, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(entry.Dir, "stale")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a stale directory survived: %v", err)
	}
	if ready, problems, _ := entry.CheckedOut(); !ready {
		t.Errorf("checkout left the case unreadable: %q", problems)
	}
	if !strings.Contains(log.String(), "sample-1: 2 files from owner/project@aaaaaaaaaaaa") {
		t.Errorf("log line: %q", log.String())
	}
}

// A pin that no longer matches what GitHub serves must change nothing.
func TestMaterializeRefusesAMismatchAndKeepsTheDirectory(t *testing.T) {
	root := t.TempDir()
	entry, _ := pinCase(t, root, digestOf("MIT"))
	if err := os.MkdirAll(entry.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry.Dir, "issue.md"), []byte("# issue"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry.Dir, "old.py"), []byte("previous"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := &fakeReader{files: map[string][]byte{"LICENSE": []byte("Apache-2.0"), "pkg/core.py": []byte("broken\n")}}
	err := materialize(context.Background(), entry, read, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "LICENSE differs from its pin") {
		t.Fatalf("a mismatched file was accepted: %v", err)
	}
	for name, want := range map[string]string{"issue.md": "# issue", "old.py": "previous"} {
		data, err := os.ReadFile(filepath.Join(entry.Dir, name))
		if err != nil || string(data) != want {
			t.Errorf("%s was changed by a failed checkout: %q %v", name, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(entry.Dir, "pkg")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a failed checkout wrote a pinned file")
	}
	read.files["LICENSE"] = []byte("MIT")
	read.calls = 0
	if err := materialize(context.Background(), entry, read, &bytes.Buffer{}); err != nil {
		t.Fatalf("corrected pin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(entry.Dir, "old.py")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a file of a previous pin survived a successful checkout")
	}
}

func TestExecuteChecksOutOnlySelectedUpstreamCases(t *testing.T) {
	root := t.TempDir()
	entry, manifestPath := pinCase(t, root, digestOf("MIT"))
	if err := os.MkdirAll(entry.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"issue.md", "repro.py"} {
		if err := os.WriteFile(filepath.Join(entry.Dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := &fakeReader{files: map[string][]byte{"LICENSE": []byte("MIT"), "pkg/core.py": []byte("broken\n")}}
	var out, errout bytes.Buffer
	if code := execute(context.Background(), manifestPath, "", "", nil, read, &out, &errout); code != 0 || read.calls != 2 || errout.Len() != 0 {
		t.Fatalf("checkout: exit %d, %d reads, %q", code, read.calls, errout.String())
	}
	if code := execute(context.Background(), manifestPath, "sample-1", "", nil, read, &out, &errout); code != 0 {
		t.Fatalf("selected case: exit %d %q", code, errout.String())
	}
	// A case name without -cases must not check out everything instead.
	read.calls = 0
	if code := execute(context.Background(), manifestPath, "", "", []string{"sample-1"}, read, &out, &errout); code != 2 || read.calls != 0 {
		t.Fatalf("positional argument without -pin: exit %d, %d reads", code, read.calls)
	}
	if code := execute(context.Background(), manifestPath, "config-bug", "", nil, read, &out, &errout); code != 2 || !strings.Contains(errout.String(), "unknown corpus case") {
		t.Fatalf("unknown case: exit %d %q", code, errout.String())
	}
	if code := execute(context.Background(), filepath.Join(root, "missing.json"), "", "", nil, read, &out, &errout); code != 2 {
		t.Fatalf("missing manifest: exit %d", code)
	}
	read.files["LICENSE"] = []byte("changed")
	var failed bytes.Buffer
	if code := execute(context.Background(), manifestPath, "", "", nil, read, &bytes.Buffer{}, &failed); code != 1 || !strings.Contains(failed.String(), "differs from its pin") {
		t.Fatalf("a drifted pin passed: exit %d %q", code, failed.String())
	}
}

func TestPrintPinHashesTheGivenPaths(t *testing.T) {
	read := &fakeReader{files: map[string][]byte{"LICENSE": []byte("MIT"), "pkg/core.py": []byte("broken\n")}}
	var out bytes.Buffer
	if err := printPin(context.Background(), read, "owner/project", []string{strings.Repeat("a", 40), "LICENSE", "pkg/core.py"}, &out); err != nil {
		t.Fatal(err)
	}
	var source corpus.Source
	if err := json.Unmarshal(out.Bytes(), &source); err != nil || len(source.Files) != 2 || source.Files[1].Path != "pkg/core.py" ||
		source.Files[1].SHA256 != digestOf("broken\n") || source.Repository != "owner/project" {
		t.Fatalf("pin block: %v %+v", err, source)
	}
	if err := printPin(context.Background(), read, "owner/project", []string{strings.Repeat("a", 40)}, &bytes.Buffer{}); err == nil {
		t.Fatal("a pin without paths was accepted")
	}
	if err := printPin(context.Background(), read, "owner/project", []string{strings.Repeat("a", 40), "nope"}, &bytes.Buffer{}); err == nil {
		t.Fatal("a missing path was accepted")
	}
	// The manifest accepts full commits only, so a tag or a short one is refused.
	for _, commit := range []string{"abc1234", "v1.0", strings.Repeat("A", 40)} {
		if err := printPin(context.Background(), read, "owner/project", []string{commit, "LICENSE"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "full 40-character commit") {
			t.Errorf("commit %q: %v", commit, err)
		}
	}
	// A directory stands for the files below it, each pinned once.
	read.files["pkg/sub/util.py"] = []byte("x = 1\n")
	out.Reset()
	if err := printPin(context.Background(), read, "owner/project", []string{strings.Repeat("a", 40), "pkg", "LICENSE", "pkg/core.py"}, &out); err != nil {
		t.Fatal(err)
	}
	source = corpus.Source{}
	if err := json.Unmarshal(out.Bytes(), &source); err != nil {
		t.Fatal(err)
	}
	pinned := []string{}
	for _, file := range source.Files {
		pinned = append(pinned, file.Path)
	}
	if !slices.Equal(pinned, []string{"pkg/core.py", "pkg/sub/util.py", "LICENSE"}) {
		t.Fatalf("directory pins: %q", pinned)
	}
}

func TestExecuteStopsWhenInterrupted(t *testing.T) {
	entry, manifestPath := pinCase(t, t.TempDir(), digestOf("MIT"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	read := &fakeReader{}
	var errout bytes.Buffer
	if code := execute(ctx, manifestPath, "", "", nil, read, &bytes.Buffer{}, &errout); code != 1 || read.calls != 0 || !strings.Contains(errout.String(), "interrupted") {
		t.Fatalf("exit %d after %d reads: %q", code, read.calls, errout.String())
	}
	if _, err := os.Stat(entry.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an interrupted checkout wrote a case")
	}
}

// The real reader, against a local repository in place of the GitHub cache.
func TestGitReaderListsAndReadsOneCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git on PATH")
	}
	work, cache := t.TempDir(), t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	if err := os.MkdirAll(filepath.Join(work, "pkg", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"LICENSE": "MIT", "pkg/core.py": "broken\n", "pkg/sub/util.py": "x = 1\n"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("LICENSE", filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	git("init", "--quiet")
	git("add", ".")
	git("commit", "--quiet", "-m", "one")
	commit := git("rev-parse", "HEAD")
	read, ctx := gitReader{cache: cache}, context.Background()
	git("clone", "--quiet", "--bare", work, read.directory("owner/project"))
	if read.directory("foo-bar/baz") == read.directory("foo/bar-baz") {
		t.Error("two repositories share one cache directory")
	}
	if files, err := read.list(ctx, "owner/project", commit, "pkg"); err != nil || !slices.Equal(files, []string{"pkg/core.py", "pkg/sub/util.py"}) {
		t.Fatalf("list: %q %v", files, err)
	}
	if data, err := read.show(ctx, "owner/project", commit, "pkg/core.py"); err != nil || string(data) != "broken\n" {
		t.Fatalf("show: %q %v", data, err)
	}
	if _, err := read.show(ctx, "owner/project", commit, "pkg"); err == nil {
		t.Error("a directory was read as a file")
	}
	for _, path := range []string{"link", "missing"} {
		if files, err := read.list(ctx, "owner/project", commit, path); err == nil {
			t.Errorf("%s was listed as %q", path, files)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := read.show(stopped, "owner/project", commit, "LICENSE"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled read returned %v", err)
	}
}
