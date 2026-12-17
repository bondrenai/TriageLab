package coderepo

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// The bundle cache keeps each repository's most recent commits on the host so
// a repeat run skips the GitHub download. It lives under the private registry
// directory and, like the snapshots themselves, holds only screened source.
const maxBundlesPerRepository = 3

type bundleCache struct{ root string }

// bundleRecord sits beside a bundle and lets a later run check that the file
// is still the one that was built.
type bundleRecord struct {
	Commit     string   `json:"commit"`
	Include    []string `json:"include"`
	Exclude    []string `json:"exclude"`
	SHA256     string   `json:"sha256"`
	Bytes      int64    `json:"bytes"`
	Files      int      `json:"files"`
	TextBytes  int64    `json:"text_bytes"`
	TreeSHA256 string   `json:"tree_sha256"`
	Regular    int      `json:"regular"`
	Eligible   int      `json:"eligible"`
}

// openCache prepares the cache directory. An empty root disables the cache,
// and with it whole-repository staging.
func openCache(root string) (*bundleCache, error) {
	if root == "" {
		return nil, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, errors.New("could not create the repository bundle cache")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return nil, errors.New("repository bundle cache requires a private directory")
	}
	return &bundleCache{root: root}, nil
}

func (s *bundleCache) directory(p *repositoryPlan) string {
	return filepath.Join(s.root, strings.ReplaceAll(p.name, "/", "="))
}

// identity names a bundle by commit and path filters, so a changed filter or
// file limit can never reuse an older bundle.
func identity(p *repositoryPlan) string {
	descriptor := sha256.Sum256([]byte(fmt.Sprintf("v1\x00%s\x00%s\x00%d", strings.Join(p.entry.Include, "\x1f"), strings.Join(p.entry.Exclude, "\x1f"), MaxFileBytes)))
	return p.commit + "." + hex.EncodeToString(descriptor[:8])
}

func snapshotOf(p *repositoryPlan, record *bundleRecord, path string) Snapshot {
	bundle := &Bundle{Path: path, SHA256: record.SHA256, Bytes: record.Bytes, Parts: int((record.Bytes + BundlePart - 1) / BundlePart)}
	metadata := p.metadata(record.Files)
	metadata.TreeSHA256, metadata.BundleBytes = record.TreeSHA256, record.Bytes
	return Snapshot{Metadata: metadata, Bundle: bundle}
}

// load returns the snapshot of a bundle that is already cached. Anything
// missing, unreadable or changed counts as a miss, to be built again.
func (s *bundleCache) load(p *repositoryPlan) (Snapshot, bool, error) {
	dir, name := s.directory(p), identity(p)
	data, err := readPrivate(filepath.Join(dir, name+".json"), 64<<10)
	if err != nil {
		return Snapshot{}, false, nil
	}
	var record bundleRecord
	if json.Unmarshal(data, &record) != nil || record.Commit != p.commit || !slices.Equal(record.Include, p.entry.Include) ||
		!slices.Equal(record.Exclude, p.entry.Exclude) || record.Files <= 0 || record.Bytes <= 0 || record.Bytes > maxBundleBytes {
		return Snapshot{}, false, nil
	}
	path := filepath.Join(dir, name+".tar.gz")
	f, err := openPrivate(path, record.Bytes)
	if err != nil {
		return Snapshot{}, false, nil
	}
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	f.Close()
	if err != nil || n != record.Bytes || hex.EncodeToString(sum.Sum(nil)) != record.SHA256 {
		return Snapshot{}, false, nil
	}
	// A used bundle counts as recent when older ones are evicted.
	os.Chtimes(path, time.Now(), time.Now())
	return snapshotOf(p, &record, path), true, nil
}

// build streams a commit's archive into a new bundle, then publishes it with
// its record and drops the repository's older bundles.
func (s *bundleCache) build(ctx context.Context, p *repositoryPlan, body io.Reader, budget *archiveBudget) (Snapshot, error) {
	dir := s.directory(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Snapshot{}, errors.New("could not create the repository bundle cache")
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return Snapshot{}, errors.New("repository bundle cache requires a private directory")
	}
	f, err := os.CreateTemp(dir, ".bundle-")
	if err != nil {
		return Snapshot{}, errors.New("could not create a repository bundle")
	}
	b := &bundleBuilder{file: f, path: f.Name(), sum: sha256.New(), files: []File{}}
	b.gz = gzip.NewWriter(io.MultiWriter(&b.written, b.sum, f))
	b.tar = tar.NewWriter(b.gz)
	defer b.abort()
	kept := 0
	if err := extract(ctx, body, p, p.token, budget, func(file File) error { kept++; return b.keep(file) }); err != nil {
		return Snapshot{}, err
	}
	if kept == 0 {
		return Snapshot{}, errNoFiles
	}
	return b.publish(dir, p, kept)
}

type countWriter struct{ bytes int64 }

func (c *countWriter) Write(data []byte) (int, error) {
	c.bytes += int64(len(data))
	return len(data), nil
}

// bundleBuilder streams kept files into a new bundle and digests what it
// writes, so the cache and the sandbox can both check the result.
type bundleBuilder struct {
	file      *os.File
	path      string
	gz        *gzip.Writer
	tar       *tar.Writer
	sum       hash.Hash
	written   countWriter
	files     []File // identities only, for the tree digest
	text      int64
	published bool
}

func (b *bundleBuilder) keep(f File) error {
	if err := b.tar.WriteHeader(&tar.Header{Name: f.Path, Mode: 0o644, Size: int64(len(f.Content)), Typeflag: tar.TypeReg}); err != nil {
		return errors.New("could not write the repository bundle")
	}
	if _, err := b.tar.Write(f.Content); err != nil {
		return errors.New("could not write the repository bundle")
	}
	b.files = append(b.files, File{Path: f.Path, SHA256: f.SHA256})
	b.text += int64(len(f.Content))
	return nil
}

func (b *bundleBuilder) publish(dir string, p *repositoryPlan, kept int) (Snapshot, error) {
	tooLarge := errors.New("GitHub repository bundle exceeds the cache limit")
	if b.written.bytes > maxBundleBytes {
		return Snapshot{}, tooLarge
	}
	if err := b.tar.Close(); err != nil {
		return Snapshot{}, errors.New("could not write the repository bundle")
	}
	if err := b.gz.Close(); err != nil {
		return Snapshot{}, errors.New("could not write the repository bundle")
	}
	if b.written.bytes > maxBundleBytes {
		return Snapshot{}, tooLarge
	}
	if err := b.file.Sync(); err != nil {
		return Snapshot{}, errors.New("could not write the repository bundle")
	}
	if err := b.file.Close(); err != nil {
		return Snapshot{}, errors.New("could not write the repository bundle")
	}
	record := bundleRecord{
		Commit: p.commit, Include: p.entry.Include, Exclude: p.entry.Exclude,
		SHA256: hex.EncodeToString(b.sum.Sum(nil)), Bytes: b.written.bytes, Files: kept, TextBytes: b.text,
		TreeSHA256: treeDigest(b.files), Regular: p.regular, Eligible: len(p.eligible),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return Snapshot{}, err
	}
	name := identity(p)
	if err := os.Rename(b.path, filepath.Join(dir, name+".tar.gz")); err != nil {
		return Snapshot{}, errors.New("could not store the repository bundle")
	}
	b.published = true
	if err := writePrivate(filepath.Join(dir, name+".json"), data); err != nil {
		os.Remove(filepath.Join(dir, name+".tar.gz"))
		b.published = false
		return Snapshot{}, err
	}
	evict(dir, name)
	return snapshotOf(p, &record, filepath.Join(dir, name+".tar.gz")), nil
}

func (b *bundleBuilder) abort() {
	if !b.published {
		b.file.Close()
		os.Remove(b.path)
	}
}

func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".record-")
	if err != nil {
		return errors.New("could not record the repository bundle")
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.New("could not record the repository bundle")
	}
	return os.Rename(f.Name(), path)
}

// evict keeps the repository's most recently used bundles and removes the
// rest, with their records.
func evict(dir, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type bundle struct {
		name     string
		modified time.Time
	}
	var stale []bundle
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || name == keep+".tar.gz" || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		if info, err := entry.Info(); err == nil {
			stale = append(stale, bundle{strings.TrimSuffix(name, ".tar.gz"), info.ModTime()})
		}
	}
	if len(stale) < maxBundlesPerRepository {
		return
	}
	slices.SortFunc(stale, func(a, b bundle) int { return b.modified.Compare(a.modified) })
	for _, old := range stale[maxBundlesPerRepository-1:] {
		os.Remove(filepath.Join(dir, old.name+".tar.gz"))
		os.Remove(filepath.Join(dir, old.name+".json"))
	}
}

// openPrivate opens a cache file without following a final-component link.
func openPrivate(path string, limit int64) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		f.Close()
		return nil, errors.New("repository bundle cache holds an unusable file")
	}
	return f, nil
}

func readPrivate(path string, limit int64) ([]byte, error) {
	f, err := openPrivate(path, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

// ReadBundle verifies a cached bundle's SHA-256 digest before streaming every
// regular file in it to fn.
func ReadBundle(path, expectedSHA256 string, fn func(File) error) error {
	f, err := openPrivate(path, maxBundleBytes)
	if err != nil {
		return err
	}
	defer f.Close()
	if expectedSHA256 != "" {
		sum := sha256.New()
		if _, err := io.Copy(sum, f); err != nil {
			return err
		}
		if hex.EncodeToString(sum.Sum(nil)) != expectedSHA256 {
			return errors.New("repository bundle digest mismatch")
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !validPath(h.Name) || h.Size < 0 || h.Size > MaxFileBytes {
			return errors.New("repository bundle contains an unsafe or oversized entry")
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil || int64(len(data)) != h.Size {
			return errors.New("incomplete repository bundle entry")
		}
		sum := sha256.Sum256(data)
		if err := fn(File{Path: h.Name, Content: data, SHA256: hex.EncodeToString(sum[:])}); err != nil {
			return err
		}
	}
}
