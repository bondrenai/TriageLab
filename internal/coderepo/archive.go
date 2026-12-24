package coderepo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1" // git blob ids are SHA-1; this checks content identity, not a secret.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

// These hard limits cover every archive TriageLab streams, including skipped
// entries. A whole repository is streamed rather than held in memory, so they
// bound download time and disk, not memory. The entry limit is GitHub's own:
// its recursive tree listing stops at 100,000 entries, and a tree TriageLab
// cannot list completely is refused rather than staged partially.
const (
	maxCompressed = 512 << 20
	maxExpanded   = 2 << 30
	maxEntries    = 100000
	// maxBundleBytes bounds one cached bundle. The eligible text of the
	// largest whole repository compresses to well under it.
	maxBundleBytes = 384 << 20
)

type archiveBudget struct {
	compressed, expanded int64
	entries              int
}

func validPath(s string) bool {
	if s == "." || !fs.ValidPath(s) || len(s) > 1024 || strings.Contains(s, `\`) || strings.Count(s, "/") >= 32 ||
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return false
	}
	for component := range strings.SplitSeq(s, "/") {
		if len(component) > 255 {
			return false
		}
	}
	return true
}

func textFile(b []byte) bool {
	return utf8.Valid(b) && bytes.IndexFunc(b, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' && r != '\f'
	}) == -1
}

// blobID is git's object id for a blob with this content. It checks content
// identity against the listing, not a secret.
func blobID(content []byte) string {
	sum := sha1.New()
	sum.Write([]byte("blob " + strconv.Itoa(len(content)) + "\x00"))
	sum.Write(content)
	return hex.EncodeToString(sum.Sum(nil))
}

// extract streams one commit's archive and hands keep every planned file whose
// bytes are the blob GitHub listed. The listing stays the source of truth: an
// archive can leave a file out or alter its content (export rules). Only a
// planned file's bytes are read into memory, one file at a time, and nothing
// is unpacked onto the host. The gzip trailer is verified even after tar EOF.
func extract(ctx context.Context, body io.Reader, plan *repositoryPlan, token string, budget *archiveBudget, keep func(File) error) error {
	raw := &io.LimitedReader{R: body, N: maxCompressed - budget.compressed + 1}
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return errors.New("invalid GitHub gzip archive")
	}
	defer gz.Close()
	expanded := &io.LimitedReader{R: gz, N: maxExpanded - budget.expanded + 1}
	archive := tar.NewReader(expanded)
	root := ""
	seen := map[string]bool{}
	// Directories that lead to a kept file. A later entry that claims one of
	// them as a file or link means the archive is inconsistent.
	ancestors := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("GitHub tar archive is invalid or exceeds its limits")
		}
		if h.Typeflag == tar.TypeXGlobalHeader { // git archive can add a global PAX commit comment.
			continue
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		top, relative, nested := strings.Cut(name, "/")
		if !validPath(top) || (root != "" && top != root) || (!nested && h.Typeflag != tar.TypeDir) || (nested && !validPath(relative)) {
			return errors.New("GitHub archive contains an unsafe path or inconsistent root")
		}
		root = top
		if !nested {
			continue
		}
		// The listing has neither the root nor the global header.
		budget.entries++
		if budget.entries > maxEntries {
			return errors.New("GitHub archives exceed the entry limit")
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if seen[relative] {
			return errors.New("GitHub archive contains a duplicate path")
		}
		seen[relative] = true
		if ancestors[relative] {
			return errors.New("GitHub archive has a file under a non-directory entry")
		}
		// Everything unplanned, and any planned file the archive does not offer
		// at its listed size, is skipped unread.
		wanted, planned := plan.byPath[relative]
		if h.Typeflag != tar.TypeReg || !planned || h.Size != wanted.size {
			continue
		}
		data, err := io.ReadAll(archive)
		if err != nil || int64(len(data)) != h.Size {
			return errors.New("incomplete GitHub archive entry")
		}
		if blobID(data) != wanted.blob || !textFile(data) || casefile.PotentialCredential(data) || (token != "" && bytes.Contains(data, []byte(token))) {
			continue
		}
		for dir := path.Dir(relative); dir != "."; dir = path.Dir(dir) {
			ancestors[dir] = true
		}
		sum := sha256.Sum256(data)
		if err := keep(File{Path: relative, Content: data, SHA256: hex.EncodeToString(sum[:])}); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, expanded); err != nil || raw.N == 0 || expanded.N == 0 {
		return errors.New("GitHub archive is incomplete or exceeds the archive byte limit")
	}
	if root == "" {
		return errors.New("GitHub archive has no root")
	}
	budget.compressed = maxCompressed + 1 - raw.N
	budget.expanded = maxExpanded + 1 - expanded.N
	return nil
}

// treeDigest identifies exactly a set of files in any order: the SHA-256 over
// "<path>\0<file sha256>\0" in path order. Paths cannot contain NUL, so
// records are unambiguous. The input is left as it was.
func treeDigest(files []File) string {
	ordered := slices.Clone(files)
	slices.SortFunc(ordered, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	tree := sha256.New()
	for _, file := range ordered {
		fmt.Fprintf(tree, "%s\x00%s\x00", file.Path, file.SHA256)
	}
	return hex.EncodeToString(tree.Sum(nil))
}
