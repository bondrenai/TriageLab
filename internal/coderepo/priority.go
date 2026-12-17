package coderepo

import (
	"maps"
	"math/bits"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

// candidate is an eligible file of a listed commit: a safe path that passes
// the repository's filters, with a size that fits one file's limit.
type candidate struct {
	path string
	size int64
	blob string
}

// prioritize orders eligible, path-sorted files for a bounded snapshot. Only
// this local ranking sees the hint, which TriageLab derives from the case
// description and the repository role and never sends to GitHub. A mention
// cannot add an otherwise excluded file.
func prioritize(entries []candidate, hint string) {
	if len(entries) < 2 {
		return
	}
	names := map[string]bool{}
	for _, name := range strings.FieldsFunc(strings.ToLower(hint), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("/._-", r)
	}) {
		name = strings.TrimPrefix(strings.TrimPrefix(name, "./"), "/")
		names[strings.TrimRight(name, "./")] = true
	}
	terms := map[string]bool{}
	pathWords(hint, func(word string) { terms[word] = true })

	// Keep exact matches above every possible combination of loose terms
	// and file type. Within a named folder those signals still break ties.
	const maxTerms = 8
	const directoryBonus = 3 * (maxTerms + 1)
	byRank := map[int][]int{}
	for i, entry := range entries {
		name := strings.ToLower(entry.path)
		rank := fallbackRank(name)
		if len(terms) > 0 {
			seen := map[string]bool{}
			pathWords(strings.TrimSuffix(entry.path, path.Ext(entry.path)), func(word string) {
				if terms[word] {
					seen[word] = true
				}
			})
			rank += 3 * min(len(seen), maxTerms)
		}
		switch {
		case names[name] && strings.Contains(name, "/"):
			// A qualified path disambiguates a filename also named on its own.
			rank = 2*directoryBonus + 1
		case names[path.Base(name)]:
			rank = 2 * directoryBonus
		default:
			for j, r := range name {
				if r == '/' && names[name[:j]] {
					rank += directoryBonus
					break
				}
			}
		}
		byRank[rank] = append(byRank[rank], i)
	}

	ordered := make([]candidate, 0, len(entries))
	for _, rank := range slices.Backward(slices.Sorted(maps.Keys(byRank))) {
		for _, i := range spreadPaths(entries, byRank[rank], 0) {
			ordered = append(ordered, entries[i])
		}
	}
	copy(entries, ordered)
}

// pathWords splits snake_case, CamelCase and acronym prefixes such as HTTPClient.
func pathWords(text string, emit func(string)) {
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		start := 0
		for i := 1; i < len(part); i++ {
			if part[i] < 'A' || part[i] > 'Z' {
				continue
			}
			prevUpper := part[i-1] >= 'A' && part[i-1] <= 'Z'
			nextLower := i+1 < len(part) && part[i+1] >= 'a' && part[i+1] <= 'z'
			if !prevUpper || nextLower {
				emitPathWord(part[start:i], emit)
				start = i
			}
		}
		emitPathWord(part[start:], emit)
	}
}

func emitPathWord(s string, emit func(string)) {
	if len(s) < 3 {
		return
	}
	word := strings.ToLower(s)
	switch word {
	case "and", "are", "for", "from", "src", "that", "the", "this", "with":
		return
	}
	emit(word)
}

// fallbackRank prefers implementation files over documentation and generated
// output without requiring a list of supported programming languages.
func fallbackRank(name string) int {
	qualified := "/" + name
	if strings.Contains(qualified, "/generated/") || strings.Contains(qualified, "/vendor/") ||
		strings.Contains(name, ".min.") || strings.HasSuffix(name, ".pb.go") || strings.Contains(name, ".gen.") {
		return 0
	}
	switch path.Ext(name) {
	case ".md", ".mdx", ".txt", ".rst", ".lock", ".csv", ".log", ".json", ".yaml", ".yml":
		return 1
	default:
		return 2
	}
}

// spreadPaths takes one file per subtree in turn, repeating at each level so
// a large namespace cannot crowd out its siblings. Direct files get a turn
// too. Input indexes refer to the original, lexically ordered tree.
func spreadPaths(entries []candidate, indexes []int, offset int) []int {
	if len(indexes) < 2 {
		return indexes
	}
	children := map[string][]int{}
	var keys []string
	var direct []int
	for _, i := range indexes {
		dir, _, nested := strings.Cut(entries[i].path[offset:], "/")
		if !nested {
			direct = append(direct, i)
			continue
		}
		if len(children[dir]) == 0 {
			keys = append(keys, dir)
		}
		children[dir] = append(children[dir], i)
	}

	active := make([][]int, 0, len(keys)+1)
	if len(direct) > 0 {
		active = append(active, spread(direct))
	}
	for _, dir := range spread(keys) {
		active = append(active, spreadPaths(entries, children[dir], offset+len(dir)+1))
	}
	out := indexes[:0]
	for len(active) > 0 {
		next := active[:0]
		for _, group := range active {
			out = append(out, group[0])
			if len(group) > 1 {
				next = append(next, group[1:])
			}
		}
		active = next
	}
	return out
}

// spread visits a directory's names in bit-reversed index order: both halves,
// then all quarters, and so on. Even a single huge directory gets a
// repeatable spread across its names.
func spread[T any](items []T) []T {
	if len(items) < 3 {
		return items
	}
	shift := bits.UintSize - bits.Len(uint(len(items)-1))
	out := make([]T, 0, len(items))
	for i := range 1 << (bits.UintSize - shift) {
		if j := bits.Reverse(uint(i)) >> shift; j < uint(len(items)) {
			out = append(out, items[j])
		}
	}
	return out
}

// binaryExtensions are skipped by path, so obviously binary files never spend
// a request or snapshot space. Anything else is judged by its content.
var binaryExtensions = map[string]bool{
	// images
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".bmp": true, ".ico": true, ".webp": true, ".tif": true, ".tiff": true, ".psd": true,
	// audio and video
	".mp3": true, ".wav": true, ".ogg": true, ".flac": true, ".mp4": true, ".mov": true, ".avi": true, ".mkv": true, ".webm": true,
	// archives
	".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".zst": true, ".7z": true, ".rar": true, ".tar": true, ".jar": true, ".war": true,
	// fonts
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".eot": true,
	// compiled objects and executables
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".o": true, ".a": true, ".lib": true, ".class": true, ".pyc": true, ".pyo": true, ".wasm": true, ".bin": true,
	// documents and databases
	".pdf": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true, ".sqlite": true, ".db": true,
}

// eligiblePath applies the repository's path policy before any content is
// read: the archive intake rules, plus obviously binary types. File discovery
// can expose a path without ever reading its contents.
func eligiblePath(name string, filter casefile.RepositoryFilter, token string) bool {
	return filter.AcceptFile(name) && !binaryExtensions[strings.ToLower(path.Ext(name))] &&
		!casefile.PotentialCredential([]byte(name)) && (token == "" || !strings.Contains(name, token))
}
