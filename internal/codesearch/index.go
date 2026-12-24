// Package codesearch provides a pure-Go BM25, exact, and file-search index
// plus a Streamable HTTP MCP server for pinned GitHub repository commits.
package codesearch

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
)

const (
	chunkLines     = 60
	chunkStride    = 45
	bm25K1         = 1.2
	bm25B          = 0.75
	maxReadLines   = 200
	defaultReadLim = 80
	maxReadBytes   = 32 << 10
	maxSearchBytes = 48 << 10
	maxFindLimit   = 200

	// Heap bytes per element, for the memory estimate. A map slot is counted
	// at the lowest load a growing map has.
	termSlotBytes    = 64
	postingListBytes = 40
	chunkBytes       = 16
	fileBytes        = 48 + 64 // and its slot in byPath
)

var (
	errIndexText     = errors.New("could not read the indexed source text")
	errIndexTooLarge = errors.New("the repository's text is too varied to index within the memory limit; an admin can narrow it with include or exclude globs")
)

// indexedFile locates one file's text inside the index's text file.
type indexedFile struct {
	path   string
	sha256 string
	offset int64
	size   int64
}

type chunk struct {
	fileIdx   int32
	startLine int32 // 1-based inclusive
	endLine   int32 // 1-based inclusive
	length    int32
}

// postingList holds (chunk delta, term frequency) varint pairs in chunk order.
// A large repository has tens of millions of postings, so their encoding, not
// the source text, decides the server's memory.
type postingList struct {
	data []byte
	last uint64
	docs int
}

// RepoIndex is an immutable search index for one pinned repository commit. Its
// postings are in memory; the source text stays in an unlinked file that is
// reclaimed with the index.
type RepoIndex struct {
	Repository string
	Commit     string
	Mode       string
	Eligible   int
	Skipped    int
	TreeSHA256 string

	files     []indexedFile // in path order
	byPath    map[string]int
	text      *os.File
	textBytes int64
	chunks    []chunk
	terms     map[string]int32
	postings  []postingList
	avgDocLen float64
	heapBytes int64 // running part of memory(): strings and posting data
}

// BuildIndex indexes the files each yields, one at a time, keeping their text
// in a temporary file in dir (the system default when empty). It fails with
// errIndexTooLarge once the index needs more than maxMemory bytes.
func BuildIndex(dir string, maxMemory int64, meta casefile.Repository, each func(func(coderepo.File) error) error) (_ *RepoIndex, err error) {
	text, err := os.CreateTemp(dir, ".index-text-")
	if err != nil {
		return nil, errors.New("could not create the index text file")
	}
	defer func() {
		if err != nil {
			text.Close()
		}
	}()
	if err := os.Remove(text.Name()); err != nil {
		return nil, errors.New("could not create the index text file")
	}
	idx := &RepoIndex{
		Repository: meta.Repository, Commit: meta.Commit, Mode: meta.Mode,
		Eligible: meta.Eligible, Skipped: meta.Skipped, TreeSHA256: meta.TreeSHA256,
		byPath: map[string]int{}, terms: map[string]int32{}, text: text,
	}
	out := bufio.NewWriterSize(text, 1<<20)
	totalLen := 0
	if err := each(func(f coderepo.File) error {
		if _, err := out.Write(f.Content); err != nil {
			return errors.New("could not write the index text file")
		}
		totalLen += idx.add(f)
		if idx.memory() > maxMemory {
			return errIndexTooLarge
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := out.Flush(); err != nil {
		return nil, errors.New("could not write the index text file")
	}
	if len(idx.chunks) > 0 {
		idx.avgDocLen = float64(totalLen) / float64(len(idx.chunks))
	}
	// Archives are only roughly in path order. Results are listed in it.
	order := make([]int32, len(idx.files))
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortFunc(order, func(a, b int32) int { return strings.Compare(idx.files[a].path, idx.files[b].path) })
	sorted, position := make([]indexedFile, len(order)), make([]int32, len(order))
	for to, from := range order {
		sorted[to], position[from] = idx.files[from], int32(to)
		idx.byPath[sorted[to].path] = to
	}
	idx.files = sorted
	for i := range idx.chunks {
		idx.chunks[i].fileIdx = position[idx.chunks[i].fileIdx]
	}
	return idx, nil
}

// add appends one file's windows to the postings and returns their length.
func (idx *RepoIndex) add(f coderepo.File) int {
	fileIdx := int32(len(idx.files))
	idx.files = append(idx.files, indexedFile{path: f.Path, sha256: f.SHA256, offset: idx.textBytes, size: int64(len(f.Content))})
	idx.textBytes += int64(len(f.Content))
	idx.heapBytes += int64(len(f.Path) + len(f.SHA256))
	lines := splitLines(string(f.Content))
	pathTokens := tokenize(f.Path)
	// Windows overlap, so each line is tokenized once and counted per window.
	tokens := make([][]string, len(lines))
	for i, line := range lines {
		tokens[i] = tokenize(line)
	}
	total := 0
	tf := map[string]int{}
	for start := 0; start < len(lines); start += chunkStride {
		end := min(start+chunkLines, len(lines))
		clear(tf)
		docLen := 2 * len(pathTokens)
		for _, tok := range pathTokens {
			tf[tok] += 2
		}
		for _, line := range tokens[start:end] {
			docLen += len(line)
			for _, tok := range line {
				tf[tok]++
			}
		}
		docLen = max(docLen, 1)
		total += docLen
		id := uint64(len(idx.chunks))
		idx.chunks = append(idx.chunks, chunk{fileIdx: fileIdx, startLine: int32(start + 1), endLine: int32(end), length: int32(docLen)})
		for tok, count := range tf {
			term, ok := idx.terms[tok]
			if !ok {
				term = int32(len(idx.postings))
				// A token is a slice of its file; a clone keeps the file collectable.
				idx.terms[strings.Clone(tok)] = term
				idx.postings = append(idx.postings, postingList{})
				idx.heapBytes += int64(len(tok)) + 8 // rounded up by the allocator
			}
			list := &idx.postings[term]
			held := cap(list.data)
			list.data = binary.AppendUvarint(binary.AppendUvarint(list.data, id-list.last), uint64(count))
			idx.heapBytes += int64(cap(list.data) - held)
			list.last = id
			list.docs++
		}
		if end == len(lines) {
			break
		}
	}
	return total
}

// memory estimates the heap the index holds. The number of distinct tokens
// decides it, so it can be a small part of the text or many times its size.
func (idx *RepoIndex) memory() int64 {
	return idx.heapBytes + int64(len(idx.terms))*termSlotBytes + int64(cap(idx.postings))*postingListBytes +
		int64(cap(idx.chunks))*chunkBytes + int64(cap(idx.files))*fileBytes
}

func (idx *RepoIndex) FileCount() int { return len(idx.files) }

// content reads one file's text into buf, growing it when needed.
func (idx *RepoIndex) content(f indexedFile, buf []byte) ([]byte, error) {
	buf = slices.Grow(buf[:0], int(f.size))[:f.size]
	if _, err := io.ReadFull(io.NewSectionReader(idx.text, f.offset, f.size), buf); err != nil {
		return nil, errIndexText
	}
	return buf, nil
}

func (idx *RepoIndex) lines(f indexedFile) ([]string, error) {
	data, err := idx.content(f, nil)
	if err != nil {
		return nil, err
	}
	return splitLines(string(data)), nil
}

type SearchHit struct {
	Repository  string  `json:"repository"`
	Commit      string  `json:"commit"`
	Path        string  `json:"path"`
	StartLine   int     `json:"start_line"`
	EndLine     int     `json:"end_line"`
	Matched     string  `json:"matched"`
	Score       float64 `json:"score,omitempty"`
	Text        string  `json:"text,omitempty"`
	TextOmitted bool    `json:"text_omitted,omitempty"`
}

// SearchKeyword ranks 60-line windows using BM25.
func (idx *RepoIndex) SearchKeyword(query, pathPrefix string, limit int) ([]SearchHit, error) {
	nDocs := float64(len(idx.chunks))
	scores := map[int]float64{}
	for _, tok := range uniqueTokens(query) {
		term, ok := idx.terms[tok]
		if !ok {
			continue
		}
		list := idx.postings[term]
		df := float64(list.docs)
		idf := math.Log(1.0 + (nDocs-df+0.5)/(df+0.5))
		id := uint64(0)
		for data := list.data; len(data) > 0; {
			delta, n := binary.Uvarint(data)
			count, m := binary.Uvarint(data[n:])
			data = data[n+m:]
			id += delta
			c := idx.chunks[id]
			if pathPrefix != "" && !matchesPrefix(idx.files[c.fileIdx].path, pathPrefix) {
				continue
			}
			tf := float64(count)
			scores[int(id)] += idf * (tf * (bm25K1 + 1.0)) / (tf + bm25K1*(1.0-bm25B+bm25B*float64(c.length)/idx.avgDocLen))
		}
	}
	type ranked struct {
		chunkID int
		score   float64
	}
	candidates := make([]ranked, 0, len(scores))
	for cid, sc := range scores {
		candidates = append(candidates, ranked{chunkID: cid, score: sc})
	}
	slices.SortFunc(candidates, func(a, b ranked) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		ca, cb := idx.chunks[a.chunkID], idx.chunks[b.chunkID]
		if ca.fileIdx != cb.fileIdx {
			return int(ca.fileIdx - cb.fileIdx)
		}
		return int(ca.startLine - cb.startLine)
	})

	// At most two windows per file keep the results diverse.
	hits := make([]SearchHit, 0, min(limit, len(candidates)))
	perFile := map[int32]int{}
	for _, cand := range candidates {
		if len(hits) >= limit {
			break
		}
		c := idx.chunks[cand.chunkID]
		if perFile[c.fileIdx] >= 2 {
			continue
		}
		perFile[c.fileIdx]++
		f := idx.files[c.fileIdx]
		lines, err := idx.lines(f)
		if err != nil {
			return nil, err
		}
		hits = append(hits, SearchHit{
			Repository: idx.Repository,
			Commit:     idx.Commit,
			Path:       f.path,
			StartLine:  int(c.startLine),
			EndLine:    int(c.endLine),
			Matched:    "keyword",
			Score:      math.Round(cand.score*1000) / 1000,
			Text:       formatLines(lines, int(c.startLine), int(c.endLine)),
		})
	}
	return hits, nil
}

// SearchExact performs case-insensitive literal substring search over file paths and lines.
func (idx *RepoIndex) SearchExact(query, pathPrefix string, limit int) (hits []SearchHit, totalMatches int, truncated bool, err error) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil, 0, false, nil
	}
	var buf []byte
	for _, f := range idx.files {
		if pathPrefix != "" && !matchesPrefix(f.path, pathPrefix) {
			continue
		}
		if buf, err = idx.content(f, buf); err != nil {
			return nil, 0, false, err
		}
		pathHit := strings.Contains(strings.ToLower(f.path), needle)
		// Most files hold no match and are never split into lines.
		if !pathHit && !bytes.Contains(bytes.ToLower(buf), []byte(needle)) {
			continue
		}
		lines := splitLines(string(buf))
		hit := func(matched string, start, end int) {
			hits = append(hits, SearchHit{
				Repository: idx.Repository, Commit: idx.Commit, Path: f.path,
				StartLine: start, EndLine: end, Matched: matched, Text: formatLines(lines, start, end),
			})
		}
		if pathHit {
			totalMatches++
			if len(hits) < limit {
				hit("path", 1, max(min(len(lines), 10), 1))
			} else {
				truncated = true
			}
		}
		lastIncludedEnd := 0
		for i, line := range lines {
			if !strings.Contains(strings.ToLower(line), needle) {
				continue
			}
			totalMatches++
			lineNo := i + 1
			if lineNo <= lastIncludedEnd {
				continue
			}
			if len(hits) >= limit {
				truncated = true
				continue
			}
			lastIncludedEnd = min(len(lines), lineNo+2)
			hit("line", max(1, lineNo-2), lastIncludedEnd)
		}
	}
	return hits, totalMatches, truncated, nil
}

// FindFiles returns indexed file paths matching an optional glob or
// case-insensitive substring. Glob characters can also be literal, as in the
// route file [...slug].tsx, so a pattern always matches as a substring too.
func (idx *RepoIndex) FindFiles(pattern string, limit int) (paths []string, total int, truncated bool) {
	pattern = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(pattern), "./"), "/")
	lower := strings.ToLower(pattern)
	glob := func(string) bool { return false }
	if strings.ContainsAny(pattern, "*?[") {
		if match, err := casefile.Glob(pattern); err == nil {
			glob = match
		}
	}
	for _, f := range idx.files {
		if !strings.Contains(strings.ToLower(f.path), lower) && !glob(f.path) {
			continue
		}
		total++
		if len(paths) < limit {
			paths = append(paths, f.path)
		} else {
			truncated = true
		}
	}
	return paths, total, truncated
}

type ReadResult struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	TotalLines int    `json:"total_lines"`
	Truncated  bool   `json:"truncated,omitempty"`
	Text       string `json:"text"`
}

// ReadCode returns a bounded line slice of one indexed file.
func (idx *RepoIndex) ReadCode(filePath string, startLine, limit int) (ReadResult, bool, error) {
	i, ok := idx.byPath[filePath]
	if !ok {
		return ReadResult{}, false, nil
	}
	f := idx.files[i]
	lines, err := idx.lines(f)
	if err != nil {
		return ReadResult{}, false, err
	}
	if startLine < 1 {
		startLine = 1
	}
	if limit <= 0 {
		limit = defaultReadLim
	}
	if limit > maxReadLines {
		limit = maxReadLines
	}
	if len(lines) == 0 || startLine > len(lines) {
		return ReadResult{
			Repository: idx.Repository,
			Commit:     idx.Commit,
			Path:       f.path,
			SHA256:     f.sha256,
			StartLine:  startLine,
			EndLine:    startLine - 1,
			TotalLines: len(lines),
		}, true, nil
	}
	end := min(startLine+limit-1, len(lines))
	var b strings.Builder
	actualEnd := startLine - 1
	truncated := end < len(lines)
	for ln := startLine; ln <= end; ln++ {
		formatted := fmt.Sprintf("%d: %s\n", ln, lines[ln-1])
		if len(formatted) > maxReadBytes { // One minified line can be the whole file.
			cut := maxReadBytes
			for !utf8.RuneStart(formatted[cut]) {
				cut--
			}
			formatted, truncated = formatted[:cut]+"\n", true
		}
		if b.Len()+len(formatted) > maxReadBytes && actualEnd >= startLine {
			truncated = true
			break
		}
		b.WriteString(formatted)
		actualEnd = ln
	}
	return ReadResult{
		Repository: idx.Repository,
		Commit:     idx.Commit,
		Path:       f.path,
		SHA256:     f.sha256,
		StartLine:  startLine,
		EndLine:    actualEnd,
		TotalLines: len(lines),
		Truncated:  truncated,
		Text:       strings.TrimSuffix(b.String(), "\n"),
	}, true, nil
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

func formatLines(lines []string, start, end int) string {
	if len(lines) == 0 || start < 1 || end < start {
		return ""
	}
	end = min(end, len(lines))
	var b strings.Builder
	for ln := start; ln <= end; ln++ {
		if ln > start {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d: %s", ln, lines[ln-1])
	}
	return b.String()
}

func matchesPrefix(filePath, prefix string) bool {
	prefix = strings.TrimPrefix(strings.TrimSpace(prefix), "./")
	prefix = strings.TrimPrefix(prefix, "/")
	if prefix == "" {
		return true
	}
	if filePath == prefix {
		return true
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return strings.HasPrefix(filePath, prefix)
}

// tokenize splits identifiers on punctuation and CamelCase/acronym boundaries.
func tokenize(text string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(part) < 2 {
			continue
		}
		whole := strings.ToLower(part)
		out = append(out, whole)
		start := 0
		split := false
		for i := 1; i < len(part); i++ {
			if part[i] < 'A' || part[i] > 'Z' {
				continue
			}
			prevUpper := part[i-1] >= 'A' && part[i-1] <= 'Z'
			nextLower := i+1 < len(part) && part[i+1] >= 'a' && part[i+1] <= 'z'
			if !prevUpper || nextLower {
				if sub := strings.ToLower(part[start:i]); len(sub) >= 2 && sub != whole {
					out = append(out, sub)
					split = true
				}
				start = i
			}
		}
		if split {
			if sub := strings.ToLower(part[start:]); len(sub) >= 2 && sub != whole {
				out = append(out, sub)
			}
		}
	}
	return out
}

func uniqueTokens(text string) []string {
	raw := tokenize(text)
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}
