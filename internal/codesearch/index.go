// Package codesearch provides a pure-Go BM25, exact, and file-search index
// plus a Streamable HTTP MCP server for pinned GitHub repository commits.
package codesearch

import (
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"unicode"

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
)

type indexedFile struct {
	path   string
	sha256 string
	lines  []string
}

type chunk struct {
	fileIdx   int
	startLine int // 1-based inclusive
	endLine   int // 1-based inclusive
	length    int
}

type posting struct {
	chunkID int
	tf      int
}

// RepoIndex is an immutable in-memory search index for one pinned repository commit.
type RepoIndex struct {
	Repository string
	Commit     string
	Mode       string
	Eligible   int
	Skipped    int
	TreeSHA256 string

	files     []indexedFile
	byPath    map[string]int
	chunks    []chunk
	postings  map[string][]posting
	avgDocLen float64
}

// BuildIndex constructs a BM25 and exact-search index from screened repository files.
func BuildIndex(repo, commit, mode, treeSHA string, eligible, skipped int, files []coderepo.File) *RepoIndex {
	sorted := slices.Clone(files)
	slices.SortFunc(sorted, func(a, b coderepo.File) int { return strings.Compare(a.Path, b.Path) })

	idx := &RepoIndex{
		Repository: repo,
		Commit:     commit,
		Mode:       mode,
		Eligible:   eligible,
		Skipped:    skipped,
		TreeSHA256: treeSHA,
		files:      make([]indexedFile, 0, len(sorted)),
		byPath:     make(map[string]int, len(sorted)),
		postings:   make(map[string][]posting),
	}

	totalLen := 0
	for _, f := range sorted {
		lines := splitLines(string(f.Content))
		fileIdx := len(idx.files)
		idx.files = append(idx.files, indexedFile{
			path:   f.Path,
			sha256: f.SHA256,
			lines:  lines,
		})
		idx.byPath[f.Path] = fileIdx

		pathTokens := tokenize(f.Path)
		if len(lines) == 0 {
			continue
		}
		for start := 0; start < len(lines); start += chunkStride {
			end := min(start+chunkLines, len(lines))
			chunkID := len(idx.chunks)
			tf := make(map[string]int)
			docLen := 0
			for _, tok := range pathTokens {
				tf[tok] += 2
				docLen += 2
			}
			for _, line := range lines[start:end] {
				for _, tok := range tokenize(line) {
					tf[tok]++
					docLen++
				}
			}
			idx.chunks = append(idx.chunks, chunk{
				fileIdx:   fileIdx,
				startLine: start + 1,
				endLine:   end,
				length:    max(docLen, 1),
			})
			totalLen += max(docLen, 1)
			for tok, count := range tf {
				idx.postings[tok] = append(idx.postings[tok], posting{chunkID: chunkID, tf: count})
			}
			if end == len(lines) {
				break
			}
		}
	}
	if len(idx.chunks) > 0 {
		idx.avgDocLen = float64(totalLen) / float64(len(idx.chunks))
	}
	return idx
}

func (idx *RepoIndex) FileCount() int { return len(idx.files) }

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
func (idx *RepoIndex) SearchKeyword(query, pathPrefix string, limit int) []SearchHit {
	tokens := uniqueTokens(query)
	if len(tokens) == 0 || len(idx.chunks) == 0 {
		return nil
	}
	nDocs := float64(len(idx.chunks))
	scores := make(map[int]float64)
	for _, tok := range tokens {
		list := idx.postings[tok]
		if len(list) == 0 {
			continue
		}
		df := float64(len(list))
		idf := math.Log(1.0 + (nDocs-df+0.5)/(df+0.5))
		for _, p := range list {
			c := idx.chunks[p.chunkID]
			if pathPrefix != "" && !matchesPrefix(idx.files[c.fileIdx].path, pathPrefix) {
				continue
			}
			tf := float64(p.tf)
			dl := float64(c.length)
			score := idf * (tf * (bm25K1 + 1.0)) / (tf + bm25K1*(1.0-bm25B+bm25B*dl/idx.avgDocLen))
			scores[p.chunkID] += score
		}
	}
	if len(scores) == 0 {
		return nil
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
			return ca.fileIdx - cb.fileIdx
		}
		return ca.startLine - cb.startLine
	})

	// Deduplicate overlapping windows from the same file so results stay diverse.
	hits := make([]SearchHit, 0, min(limit, len(candidates)))
	perFile := map[int]int{}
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
		hits = append(hits, SearchHit{
			Repository: idx.Repository,
			Commit:     idx.Commit,
			Path:       f.path,
			StartLine:  c.startLine,
			EndLine:    c.endLine,
			Matched:    "keyword",
			Score:      math.Round(cand.score*1000) / 1000,
			Text:       formatLines(f.lines, c.startLine, c.endLine),
		})
	}
	return hits
}

// SearchExact performs case-insensitive literal substring search over file paths and lines.
func (idx *RepoIndex) SearchExact(query, pathPrefix string, limit int) (hits []SearchHit, totalMatches int, truncated bool) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil, 0, false
	}
	for _, f := range idx.files {
		if pathPrefix != "" && !matchesPrefix(f.path, pathPrefix) {
			continue
		}
		pathHit := strings.Contains(strings.ToLower(f.path), needle)
		if pathHit {
			totalMatches++
			if len(hits) < limit {
				end := min(len(f.lines), 10)
				hits = append(hits, SearchHit{
					Repository: idx.Repository,
					Commit:     idx.Commit,
					Path:       f.path,
					StartLine:  1,
					EndLine:    max(end, 1),
					Matched:    "path",
					Text:       formatLines(f.lines, 1, end),
				})
			} else {
				truncated = true
			}
		}
		lastIncludedEnd := 0
		for i, line := range f.lines {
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
			start := max(1, lineNo-2)
			end := min(len(f.lines), lineNo+2)
			lastIncludedEnd = end
			hits = append(hits, SearchHit{
				Repository: idx.Repository,
				Commit:     idx.Commit,
				Path:       f.path,
				StartLine:  start,
				EndLine:    end,
				Matched:    "line",
				Text:       formatLines(f.lines, start, end),
			})
		}
	}
	return hits, totalMatches, truncated
}

// FindFiles returns indexed file paths matching an optional glob or substring pattern.
func (idx *RepoIndex) FindFiles(pattern string, limit int) (paths []string, total int, truncated bool) {
	pattern = strings.TrimSpace(pattern)
	lower := strings.ToLower(pattern)
	isGlob := strings.ContainsAny(pattern, "*?[")
	for _, f := range idx.files {
		if pattern != "" && !matchFilePattern(f.path, pattern, lower, isGlob) {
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
func (idx *RepoIndex) ReadCode(filePath string, startLine, limit int) (ReadResult, bool) {
	i, ok := idx.byPath[filePath]
	if !ok {
		return ReadResult{}, false
	}
	f := idx.files[i]
	if startLine < 1 {
		startLine = 1
	}
	if limit <= 0 {
		limit = defaultReadLim
	}
	if limit > maxReadLines {
		limit = maxReadLines
	}
	if len(f.lines) == 0 || startLine > len(f.lines) {
		return ReadResult{
			Repository: idx.Repository,
			Commit:     idx.Commit,
			Path:       f.path,
			SHA256:     f.sha256,
			StartLine:  startLine,
			EndLine:    startLine - 1,
			TotalLines: len(f.lines),
		}, true
	}
	end := min(startLine+limit-1, len(f.lines))
	var b strings.Builder
	actualEnd := startLine - 1
	truncated := end < len(f.lines)
	for ln := startLine; ln <= end; ln++ {
		formatted := fmt.Sprintf("%d: %s\n", ln, f.lines[ln-1])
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
		TotalLines: len(f.lines),
		Truncated:  truncated,
		Text:       strings.TrimSuffix(b.String(), "\n"),
	}, true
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

func matchFilePattern(filePath, pattern, lower string, isGlob bool) bool {
	if !isGlob {
		return strings.Contains(strings.ToLower(filePath), lower)
	}
	if ok, err := path.Match(pattern, filePath); err == nil && ok {
		return true
	}
	if ok, err := path.Match(pattern, path.Base(filePath)); err == nil && ok {
		return true
	}
	// Support simple prefix/**/suffix globs.
	if before, after, ok := strings.Cut(pattern, "**"); ok {
		before = strings.TrimSuffix(before, "/")
		after = strings.TrimPrefix(after, "/")
		if before != "" && !matchesPrefix(filePath, before) {
			return false
		}
		if after == "" {
			return true
		}
		if ok, err := path.Match(after, path.Base(filePath)); err == nil && ok {
			return true
		}
		return strings.HasSuffix(filePath, after)
	}
	return false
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
