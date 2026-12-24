// Command corpus checks out the pinned upstream snapshots of the evaluation
// corpus. Each real-issue case names its files by commit and SHA-256; this
// tool fetches that commit from GitHub into a local cache, verifies every file
// before writing anything, and leaves the committed issue.md and repro.py
// alone. With -pin it prints the source block for a new case instead.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bondrenai/TriageLab/internal/corpus"
)

// maxFileBytes is the intake limit for one case file.
const maxFileBytes = 1 << 20

// fullCommit is the only commit form a manifest accepts.
var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// committed are the case files this tool never writes or removes.
var committed = []string{"issue.md", "repro.py"}

// sourceReader reads one commit of an upstream repository: list expands a file
// or directory to the files it holds, and show returns one file.
type sourceReader interface {
	list(ctx context.Context, repository, commit, path string) ([]string, error)
	show(ctx context.Context, repository, commit, path string) ([]byte, error)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, out, errout io.Writer) int {
	flags := flag.NewFlagSet("corpus", flag.ContinueOnError)
	flags.SetOutput(errout)
	var options struct{ manifest, cases, pin string }
	flags.StringVar(&options.manifest, "manifest", "", "upstream corpus manifest (default: examples/oss/manifest.json in this repository)")
	flags.StringVar(&options.cases, "cases", "", "comma-separated upstream cases to check out (default: all)")
	flags.StringVar(&options.pin, "pin", "", "print a source block for OWNER/REPO COMMIT [PATH...] instead of checking out")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	root, err := repositoryRoot()
	if err != nil {
		fmt.Fprintln(errout, err)
		return 2
	}
	if options.manifest == "" {
		options.manifest = filepath.Join(root, "examples", "oss", "manifest.json")
	}
	return execute(ctx, options.manifest, options.cases, options.pin, flags.Args(), gitReader{cache: filepath.Join(root, ".cache", "corpus")}, out, errout)
}

// repositoryRoot is the nearest directory, from the working directory upward,
// that holds this module.
func repositoryRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run this command inside the TriageLab repository")
		}
		dir = parent
	}
}

func execute(ctx context.Context, manifestPath, cases, pin string, pinArgs []string, read sourceReader, out, errout io.Writer) int {
	if pin != "" {
		if err := printPin(ctx, read, pin, pinArgs, out); err != nil {
			fmt.Fprintln(errout, err)
			return 2
		}
		return 0
	}
	if len(pinArgs) != 0 {
		fmt.Fprintln(errout, "Unexpected positional arguments; name cases with -cases NAME,NAME")
		return 2
	}
	loaded, err := corpus.Load(manifestPath)
	if err != nil {
		fmt.Fprintln(errout, err)
		return 2
	}
	selected := loaded.Cases
	if strings.TrimSpace(cases) != "" {
		if selected, err = loaded.Select(cases); err != nil {
			fmt.Fprintln(errout, err)
			return 2
		}
	}
	failed := 0
	for _, entry := range selected {
		if entry.Source == nil {
			continue
		}
		if ctx.Err() != nil {
			fmt.Fprintln(errout, "interrupted; the remaining cases were not checked out")
			return 1
		}
		if err := materialize(ctx, entry, read, out); err != nil {
			fmt.Fprintln(errout, entry.Name+": "+err.Error())
			failed++
		}
	}
	if failed > 0 {
		fmt.Fprintf(errout, "%d case(s) failed; a case whose files did not match its pins was left unchanged\n", failed)
		return 1
	}
	return 0
}

// materialize writes the case's pinned files into its directory once every one
// of them matched its hash. On any mismatch it changes nothing.
func materialize(ctx context.Context, entry corpus.Case, read sourceReader, log io.Writer) error {
	source := entry.Source
	type staged struct {
		path string
		data []byte
	}
	files := make([]staged, 0, len(source.Files))
	for _, file := range source.Files {
		data, err := read.show(ctx, source.Repository, source.Commit, file.Path)
		if err != nil {
			return fmt.Errorf("%s: %w", file.Path, err)
		}
		if len(data) > maxFileBytes {
			return fmt.Errorf("%s exceeds %d bytes", file.Path, maxFileBytes)
		}
		sum := sha256.Sum256(data)
		if digest := hex.EncodeToString(sum[:]); digest != file.SHA256 {
			return fmt.Errorf("%s differs from its pin (checked out %s, manifest %s)", file.Path, digest[:12], file.SHA256[:12])
		}
		files = append(files, staged{file.Path, data})
	}
	if err := removeSnapshot(entry.Dir); err != nil {
		return err
	}
	for _, file := range files {
		name := filepath.Join(entry.Dir, filepath.FromSlash(file.path))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(name, file.data, 0o644); err != nil {
			return err
		}
	}
	if ready, problems, err := entry.CheckedOut(); err != nil {
		return err
	} else if !ready {
		return fmt.Errorf("after checkout the snapshot is %s", strings.Join(problems, ", "))
	}
	fmt.Fprintf(log, "%s: %d files from %s@%s (%s)\n", entry.Name, len(files), source.Repository, source.Commit[:12], source.Point)
	return nil
}

// removeSnapshot deletes everything in the case directory except the
// committed case files, so a changed pin leaves nothing stale behind.
func removeSnapshot(dir string) error {
	var directories []string
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			directories = append(directories, name)
			return nil
		}
		relative, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		if slices.Contains(committed, filepath.ToSlash(relative)) {
			return nil
		}
		return os.RemoveAll(name)
	})
	for _, directory := range slices.Backward(directories) {
		// An empty directory of a previous pin goes; a used one makes this fail quietly.
		_ = os.Remove(directory)
	}
	return err
}

// printPin reads the given files and directories of one commit and prints the
// source block a new upstream case starts from.
func printPin(ctx context.Context, read sourceReader, repository string, args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("use -pin OWNER/REPO COMMIT PATH...")
	}
	source := corpus.Source{Repository: repository, Commit: args[0]}
	if !fullCommit.MatchString(source.Commit) {
		return fmt.Errorf("%q is not a full 40-character commit; the manifest pins full commits only", source.Commit)
	}
	paths := []string{}
	for _, argument := range args[1:] {
		found, err := read.list(ctx, repository, source.Commit, argument)
		if err != nil {
			return err
		}
		for _, path := range found {
			if !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	for _, path := range paths {
		data, err := read.show(ctx, repository, source.Commit, path)
		if err != nil {
			return err
		}
		if len(data) > maxFileBytes {
			return fmt.Errorf("%s exceeds %d bytes", path, maxFileBytes)
		}
		sum := sha256.Sum256(data)
		source.Files = append(source.Files, corpus.SourceFile{Path: path, SHA256: hex.EncodeToString(sum[:])})
	}
	// The block is a skeleton: the issue, point, fix, and license are the
	// maintainer's to fill in, so only the paths and hashes are checked here.
	source.Issue, source.Point, source.FixedBy, source.FixFiles, source.License =
		"https://github.com/"+repository+"/issues/", "parent of the fix", source.Commit, []string{}, ""
	encoded, err := json.MarshalIndent(source, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(encoded))
	return err
}

// gitReader reads commits through a cache of bare repositories, one per
// upstream project. Only the named commit is fetched, one level deep.
type gitReader struct{ cache string }

// directory is the cached bare repository of one OWNER/REPO. The owner is its
// own level, so foo-bar/baz and foo/bar-baz stay apart.
func (g gitReader) directory(repository string) string {
	return filepath.Join(g.cache, filepath.FromSlash(repository)+".git")
}

// ensure returns the cache directory once it holds the commit.
func (g gitReader) ensure(ctx context.Context, repository, commit string) (string, error) {
	dir := g.directory(repository)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return "", err
		}
		if _, err := g.git(ctx, dir, 30*time.Second, "init", "--bare", "--quiet", dir); err != nil {
			return "", err
		}
		if _, err := g.git(ctx, dir, 30*time.Second, "remote", "add", "origin", "https://github.com/"+repository+".git"); err != nil {
			return "", err
		}
	}
	if _, err := g.git(ctx, dir, 30*time.Second, "cat-file", "-e", commit+"^{commit}"); err != nil {
		if _, err := g.git(ctx, dir, 5*time.Minute, "fetch", "--quiet", "--depth", "1", "origin", commit); err != nil {
			return "", fmt.Errorf("fetch %s from %s: %w", commit, repository, err)
		}
	}
	return dir, nil
}

func (g gitReader) list(ctx context.Context, repository, commit, path string) ([]string, error) {
	dir, err := g.ensure(ctx, repository, commit)
	if err != nil {
		return nil, err
	}
	listing, err := g.git(ctx, dir, 30*time.Second, "ls-tree", "-r", "-z", "--full-tree", commit, "--", path)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", path, err)
	}
	return treeFiles(path, string(listing))
}

// treeFiles reads "git ls-tree -r -z" output. A symbolic link or submodule is
// refused, because a snapshot holds regular files only.
func treeFiles(path, listing string) ([]string, error) {
	files := []string{}
	for _, record := range strings.Split(strings.TrimSuffix(listing, "\x00"), "\x00") {
		if record == "" {
			continue
		}
		description, name, ok := strings.Cut(record, "\t")
		if !ok || !strings.HasPrefix(description, "100") {
			return nil, fmt.Errorf("%s holds %q, which is not a regular file", path, record)
		}
		files = append(files, name)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s does not exist in that commit", path)
	}
	return files, nil
}

func (g gitReader) show(ctx context.Context, repository, commit, path string) ([]byte, error) {
	dir, err := g.ensure(ctx, repository, commit)
	if err != nil {
		return nil, err
	}
	data, err := g.git(ctx, dir, 30*time.Second, "cat-file", "blob", commit+":"+path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

// git runs git against a bare repository and returns its standard output.
// Nothing goes through a shell, and stderr is kept short in the error.
func (g gitReader) git(parent context.Context, dir string, limit time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	command := exec.CommandContext(ctx, "git", append([]string{"--git-dir", dir}, args...)...)
	var stderr limitedBuffer
	command.Stderr = &stderr
	stdout, err := command.Output()
	if err != nil {
		if parent.Err() != nil {
			return nil, fmt.Errorf("git %s: %w", args[0], parent.Err())
		}
		text := strings.TrimSpace(stderr.String())
		if text != "" {
			return nil, fmt.Errorf("git %s: %s", args[0], text)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("git %s exceeded %s", args[0], limit)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout, nil
}

// limitedBuffer keeps the first bytes of a stream for an error message.
type limitedBuffer struct {
	data []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := 2048 - len(b.data); room > 0 {
		b.data = append(b.data, p[:min(len(p), room)]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return string(b.data) }
