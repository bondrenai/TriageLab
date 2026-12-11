package coderepo

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

// These hard limits cover all selected archives, including skipped entries.
const (
	maxCompressed = 32 << 20
	maxExpanded   = 96 << 20
	maxEntries    = 16000
)

type archiveBudget struct {
	compressed, expanded int64
	entries, files, size int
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

// extract reads regular file bytes into bounded memory, never unpacking into
// the host filesystem. It verifies the gzip trailer even after tar EOF.
func extract(ctx context.Context, body io.Reader, filter casefile.RepositoryFilter, token string, budget *archiveBudget, snapshot *Snapshot) error {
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
		budget.entries++
		if budget.entries > maxEntries {
			return errors.New("GitHub archives exceed the entry limit")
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
		if !nested || h.Typeflag == tar.TypeDir {
			continue
		}
		if seen[relative] {
			return errors.New("GitHub archive contains a duplicate path")
		}
		seen[relative] = true
		if h.Typeflag != tar.TypeReg || h.Size > MaxFileBytes || budget.files >= MaxFiles || int64(MaxBytes-budget.size) < h.Size ||
			!filter.AcceptFile(relative) || casefile.PotentialCredential([]byte(relative)) || (token != "" && strings.Contains(relative, token)) {
			snapshot.Metadata.Skipped++
			continue
		}
		data, err := io.ReadAll(archive)
		if err != nil || int64(len(data)) != h.Size {
			return errors.New("incomplete GitHub archive entry")
		}
		if !textFile(data) || casefile.PotentialCredential(data) || (token != "" && bytes.Contains(data, []byte(token))) {
			snapshot.Metadata.Skipped++
			continue
		}
		sum := sha256.Sum256(data)
		snapshot.Files = append(snapshot.Files, File{Path: relative, Content: data, SHA256: hex.EncodeToString(sum[:])})
		budget.files++
		budget.size += len(data)
	}
	if _, err := io.Copy(io.Discard, expanded); err != nil || raw.N == 0 || expanded.N == 0 {
		return errors.New("GitHub archive is incomplete or exceeds the archive byte limit")
	}
	if root == "" {
		return errors.New("GitHub archive has no root")
	}
	budget.compressed = maxCompressed + 1 - raw.N
	budget.expanded = maxExpanded + 1 - expanded.N
	slices.SortFunc(snapshot.Files, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
	tree := sha256.New()
	for _, file := range snapshot.Files {
		for dir := path.Dir(file.Path); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return errors.New("GitHub archive has a file under a non-directory entry")
			}
		}
		// Paths cannot contain NUL, so records are unambiguous.
		fmt.Fprintf(tree, "%s\x00%s\x00", file.Path, file.SHA256)
	}
	snapshot.Metadata.TreeSHA256 = hex.EncodeToString(tree.Sum(nil))
	snapshot.Metadata.FileCount = len(snapshot.Files)
	return nil
}
