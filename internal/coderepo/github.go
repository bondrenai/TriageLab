package coderepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

const (
	githubAPIVersion = "2026-03-10"
	// maxTreeBytes bounds a recursive tree listing. GitHub stops a listing at
	// 100,000 entries. Its documented 7 MiB limit is not the response size:
	// kubernetes/kubernetes lists 38,310 entries completely in 12.1 MiB.
	maxTreeBytes = 64 << 20
	// requestTimeout bounds one small GitHub API read.
	requestTimeout = 30 * time.Second
	// fetchTimeout bounds resolving, listing and downloading every selected
	// repository of one run.
	fetchTimeout = 5 * time.Minute
)

// Staging modes, recorded in the report.
const (
	// ModeWhole stages and indexes every eligible file of the commit.
	ModeWhole = "whole"
	// ModeSample stages a ranked subset within the sample limits.
	ModeSample = "sample"
)

var (
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	errNoFiles    = errors.New("no text files passed the path filters and file checks within the run limits")
	errTooLarge   = errors.New("GitHub repository is too large to fetch as an archive")
)

type Refs struct {
	DefaultBranch string   `json:"default_branch"`
	Tags          []string `json:"tags"`
}

type File struct {
	Path    string
	SHA256  string
	Content []byte `json:"-"`
}

// Bundle is a whole repository's eligible files as one gzip-compressed tar on
// the host.
type Bundle struct {
	Path   string
	SHA256 string
	Bytes  int64
}

type Snapshot struct {
	Metadata casefile.Repository
	// Files holds the staged files of a sampled repository.
	Files []File `json:"-"`
	// Bundle holds a whole repository's staged files on the host.
	Bundle *Bundle `json:"-"`
}

type Client struct {
	http *http.Client
}

func NewClient() *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableCompression = true
	// Requests are bounded by their context instead: a small API read by
	// requestTimeout, an archive download by the fetch's deadline.
	return &Client{http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *Client) get(ctx context.Context, target, token, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("invalid GitHub repository request")
	}
	req.Header.Set("User-Agent", "TriageLab")
	if req.URL.Host == "api.github.com" {
		req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
		req.Header.Set("Accept", accept)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// The original error can contain a private GitHub archive URL.
		return nil, errors.New("GitHub repository request failed")
	}
	return res, nil
}

// read performs one small GitHub API read, bounded by requestTimeout.
func (c *Client) read(ctx context.Context, target, token, accept string, max int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	res, err := c.get(ctx, target, token, accept)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub repository request returned HTTP %d%s", res.StatusCode, rateLimitHint(res))
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("GitHub repository response was incomplete or oversized")
	}
	return data, nil
}

// rateLimitHint explains a refusal that GitHub marks as a rate limit.
func rateLimitHint(res *http.Response) string {
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusForbidden &&
		(res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != "") {
		return ": GitHub's rate limit was reached; try again later, or configure a token for this repository to raise the limit"
	}
	return ""
}

func (c *Client) defaultBranch(ctx context.Context, repo, token string) (string, error) {
	data, err := c.read(ctx, "https://api.github.com/repos/"+repo, token, "application/vnd.github+json", 64<<10)
	if err != nil {
		return "", err
	}
	var meta struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	}
	if json.Unmarshal(data, &meta) != nil || !strings.EqualFold(meta.FullName, repo) || !validRef(meta.DefaultBranch) {
		return "", errors.New("GitHub returned invalid repository metadata")
	}
	return meta.DefaultBranch, nil
}

func (c *Client) Refs(ctx context.Context, e Entry) (Refs, error) {
	if err := ValidateEntries([]Entry{e}); err != nil {
		return Refs{}, err
	}
	token, err := e.Credential()
	if err != nil {
		return Refs{}, err
	}
	repo := e.Repository.Repository
	branch, err := c.defaultBranch(ctx, repo, token)
	if err != nil {
		return Refs{}, err
	}
	const tagLimit = 50
	data, err := c.read(ctx, "https://api.github.com/repos/"+repo+"/tags?per_page=50", token, "application/vnd.github+json", 128<<10)
	if err != nil {
		return Refs{}, err
	}
	var tags []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(data, &tags) != nil || tags == nil || len(tags) > tagLimit {
		return Refs{}, errors.New("GitHub returned an invalid tag list")
	}
	out := Refs{DefaultBranch: branch, Tags: []string{}}
	for _, tag := range tags {
		if validRef(tag.Name) {
			out.Tags = append(out.Tags, tag.Name)
		}
	}
	return out, nil
}

// treeEntry is one line of a recursive Git Trees listing. A file is a blob
// with mode 100644 or 100755; a symlink is a blob with mode 120000, and a
// submodule has type commit.
type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// repositoryPlan is one selected repository between its resolved commit and
// its snapshot. Every commit is listed before any archive is read, so the
// plans together decide which files the run stages.
type repositoryPlan struct {
	entry        Entry
	selection    Selection
	name         string
	token        string
	ref          string
	commit       string
	mode         string
	regular      int
	regularBytes int64
	eligible     []candidate
	candidates   []candidate
	wanted       []candidate
	byPath       map[string]candidate
	bytes        int64
}

// Resolve pins each selected repository's ref (branch, tag, commit, or default
// branch) to a 40-char commit SHA without downloading archive bytes.
func (c *Client) Resolve(ctx context.Context, entries []Entry, selections []Selection) ([]casefile.Repository, error) {
	if len(selections) == 0 {
		return nil, nil
	}
	if err := ValidateSelections(entries, selections); err != nil {
		return nil, err
	}
	byID := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	resolved := make([]casefile.Repository, 0, len(selections))
	for _, selection := range selections {
		entry := byID[selection.ID]
		token, err := entry.Credential()
		if err != nil {
			return nil, fmt.Errorf("repository %s: %w", entry.Repository.Repository, err)
		}
		ref, commit, err := c.resolve(ctx, entry.Repository.Repository, token, selection.Ref)
		if err != nil {
			return nil, fmt.Errorf("repository %s: %w", entry.Repository.Repository, err)
		}
		resolved = append(resolved, casefile.Repository{
			Repository: entry.Repository.Repository,
			Ref:        ref,
			Commit:     commit,
			Role:       selection.Role,
		})
	}
	return resolved, nil
}

// Fetch resolves every chosen ref, lists each pinned commit and stages every
// repository before returning snapshots in launch order; what they hold does
// not depend on that order. A cache directory enables whole repositories and
// keeps their bundles per commit; without one every repository is sampled and
// shares the run's sample limits. With no selection Fetch touches neither the
// registry credentials nor GitHub.
func (c *Client) Fetch(ctx context.Context, cache string, entries []Entry, selections []Selection) ([]Snapshot, error) {
	if len(selections) == 0 {
		return nil, nil
	}
	if err := ValidateSelections(entries, selections); err != nil {
		return nil, err
	}
	store, err := openCache(cache)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	byID := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	plans := make([]*repositoryPlan, 0, len(selections))
	for _, selection := range selections {
		plan, err := c.plan(ctx, byID[selection.ID], selection, store != nil)
		if err != nil {
			return nil, fmt.Errorf("repository %s: %w", byID[selection.ID].Repository.Repository, err)
		}
		plans = append(plans, plan)
	}
	sampled := make([]*repositoryPlan, 0, len(plans))
	for _, plan := range plans {
		if plan.mode == ModeSample {
			sampled = append(sampled, plan)
		}
	}
	allocate(sampled)
	budget := archiveBudget{}
	out := make([]Snapshot, 0, len(plans))
	for _, plan := range plans {
		s, err := c.snapshot(ctx, plan, store, &budget)
		if err != nil {
			return nil, fmt.Errorf("repository %s: %w", plan.entry.Repository.Repository, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// resolve pins a branch, tag or commit to the full commit GitHub serves and
// returns the ref the report should name.
func (c *Client) resolve(ctx context.Context, repo, token, ref string) (string, string, error) {
	lookup := ref
	if ref == "" {
		branch, err := c.defaultBranch(ctx, repo, token)
		if err != nil {
			return "", "", err
		}
		ref, lookup = branch, "refs/heads/"+branch
	} else if strings.HasPrefix(ref, "tags/") || strings.HasPrefix(ref, "heads/") {
		// GitHub's commits API requires the full refs/ prefix for lightweight
		// or annotated tags and branches when qualified.
		lookup = "refs/" + ref
	}
	data, err := c.read(ctx, "https://api.github.com/repos/"+repo+"/commits/"+url.PathEscape(lookup), token, "application/vnd.github.sha", 64)
	if err != nil {
		return "", "", err
	}
	commit := strings.TrimSpace(string(data))
	if !commitPattern.MatchString(commit) || (commitPattern.MatchString(strings.ToLower(ref)) && !strings.EqualFold(ref, commit)) {
		return "", "", errors.New("GitHub returned an invalid commit")
	}
	return ref, commit, nil
}

// plan lists the pinned commit's regular files and decides how much of it to
// stage. With a bundle cache the whole eligible repository is staged unless
// it exceeds the whole-repository bounds; then, or without a cache, the ranked
// sample is. The listing is the source of truth for what the archive may
// stage: each kept file is checked against its listed git blob id. A tree
// GitHub could not list completely, or an archive too large to fetch, is
// refused rather than staged partially, and a repository with nothing eligible
// fails here, before any archive is read.
func (c *Client) plan(ctx context.Context, entry Entry, selection Selection, whole bool) (*repositoryPlan, error) {
	token, err := entry.Credential()
	if err != nil {
		return nil, err
	}
	repo := entry.Repository.Repository
	p := &repositoryPlan{entry: entry, selection: selection, name: strings.ToLower(repo), token: token, mode: ModeSample}
	if p.ref, p.commit, err = c.resolve(ctx, repo, token, selection.Ref); err != nil {
		return nil, err
	}
	data, err := c.read(ctx, "https://api.github.com/repos/"+repo+"/git/trees/"+p.commit+"?recursive=1", token, "application/vnd.github+json", maxTreeBytes)
	if err != nil {
		return nil, err
	}
	var listing struct {
		SHA       string      `json:"sha"`
		Truncated bool        `json:"truncated"`
		Tree      []treeEntry `json:"tree"`
	}
	// Asked for a commit, GitHub answers with the listing of that commit's
	// tree and names the commit in sha.
	if json.Unmarshal(data, &listing) != nil || listing.SHA != p.commit || listing.Tree == nil {
		return nil, errors.New("GitHub returned an invalid file listing")
	}
	if listing.Truncated || len(listing.Tree) > maxEntries {
		return nil, errors.New("GitHub repository is too large to list")
	}
	filter, err := casefile.NewRepositoryFilter(casefile.IngestOptions{Include: entry.Include, Exclude: entry.Exclude})
	if err != nil {
		return nil, err
	}
	for _, e := range listing.Tree {
		if !validPath(e.Path) || !commitPattern.MatchString(e.SHA) {
			return nil, errors.New("GitHub returned an invalid file listing")
		}
		// Regular files only: symlinks could point outside the tree and
		// submodules are other repositories.
		if e.Type != "blob" || e.Mode != "100644" && e.Mode != "100755" {
			continue
		}
		if e.Size < 0 {
			return nil, errors.New("GitHub returned an invalid file listing")
		}
		p.regular++
		p.regularBytes += e.Size
		if e.Size <= MaxFileBytes && eligiblePath(e.Path, filter, token) {
			p.eligible = append(p.eligible, candidate{path: e.Path, size: e.Size, blob: e.SHA})
		}
	}
	if len(p.eligible) == 0 {
		return nil, errNoFiles
	}
	// The archive holds every regular file, whatever the path filters keep.
	if p.regularBytes > maxExpanded {
		return nil, errTooLarge
	}
	slices.SortFunc(p.eligible, func(a, b candidate) int { return strings.Compare(a.path, b.path) })
	var text int64
	for i, e := range p.eligible {
		if i > 0 && p.eligible[i-1].path == e.path {
			return nil, errors.New("GitHub returned an invalid file listing")
		}
		text += e.size
	}
	if whole && text <= MaxRepositoryBytes {
		p.mode = ModeWhole
		p.byPath = make(map[string]candidate, len(p.eligible))
		for _, e := range p.eligible {
			p.byPath[e.path] = e
		}
		return p, nil
	}
	p.candidates = slices.Clone(p.eligible)
	prioritize(p.candidates, selection.Hint)
	return p, nil
}

func (p *repositoryPlan) metadata(staged int) casefile.Repository {
	return casefile.Repository{
		Repository: p.entry.Repository.Repository, Ref: p.ref, Commit: p.commit, Role: p.selection.Role,
		FileCount: staged, Skipped: p.regular - staged, Eligible: len(p.eligible), Mode: p.mode,
	}
}

// share compares the larger of the fractions of the sample's file and byte
// limits this repository would occupy. Cross multiplication avoids rounding.
// A repo with many tiny files and one with a few large files can each use the
// capacity the other does not need.
func (p *repositoryPlan) share() int64 {
	return max(int64(len(p.wanted))*MaxBytes, p.bytes*MaxFiles)
}

// allocate plans the sample's file and byte limits before any archive is
// read. The least-served repository gets the next file in its priority order,
// so each has a turn and the others use what one leaves free. A file that can
// no longer fit is dropped from its plan. The result depends on neither
// launch order nor network timing.
func allocate(plans []*repositoryPlan) {
	remainingFiles, remainingBytes := MaxFiles, int64(MaxBytes)
	for _, p := range plans {
		p.byPath = make(map[string]candidate)
	}
	for remainingFiles > 0 {
		var best *repositoryPlan
		for _, p := range plans {
			for len(p.candidates) > 0 && p.candidates[0].size > remainingBytes {
				p.candidates = p.candidates[1:]
			}
			if len(p.candidates) == 0 {
				continue
			}
			if best == nil || p.share() < best.share() || p.share() == best.share() && p.name < best.name {
				best = p
			}
		}
		if best == nil {
			return
		}
		next := best.candidates[0]
		best.candidates, best.wanted, best.bytes = best.candidates[1:], append(best.wanted, next), best.bytes+next.size
		best.byPath[next.path] = next
		remainingFiles--
		remainingBytes -= next.size
	}
}

// snapshot stages one repository: from the cache when its commit's bundle is
// there, otherwise by streaming its archive.
func (c *Client) snapshot(ctx context.Context, p *repositoryPlan, store *bundleCache, budget *archiveBudget) (Snapshot, error) {
	if p.mode == ModeWhole {
		cached, ok, err := store.load(p)
		if err != nil || ok {
			return cached, err
		}
	}
	body, err := c.archive(ctx, p, budget)
	if err != nil {
		return Snapshot{}, err
	}
	defer body.Close()
	if p.mode == ModeWhole {
		return store.build(ctx, p, body, budget)
	}
	s := Snapshot{Metadata: p.metadata(0), Files: []File{}}
	if err := extract(ctx, body, p, p.token, budget, func(f File) error { s.Files = append(s.Files, f); return nil }); err != nil {
		return Snapshot{}, err
	}
	if len(s.Files) == 0 {
		return Snapshot{}, errNoFiles
	}
	// Files are staged in path order, whatever order the archive offered.
	slices.SortFunc(s.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	s.Metadata = p.metadata(len(s.Files))
	s.Metadata.TreeSHA256 = treeDigest(s.Files)
	return s, nil
}

// archive opens the pinned commit's archive for streaming. GitHub answers
// with a redirect that is never followed blindly: it must lead to the codeload
// host at exactly this commit's path. That target carries a short-lived token
// of its own, so no credential is forwarded to it and nothing about it is
// logged or returned in an error.
func (c *Client) archive(ctx context.Context, p *repositoryPlan, budget *archiveBudget) (io.ReadCloser, error) {
	repo := p.entry.Repository.Repository
	base := "https://api.github.com/repos/" + repo
	redirect, err := c.get(ctx, base+"/tarball/"+p.commit, p.token, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	redirect.Body.Close()
	if redirect.StatusCode != http.StatusFound {
		return nil, fmt.Errorf("GitHub archive request returned HTTP %d%s", redirect.StatusCode, rateLimitHint(redirect))
	}
	target, err := url.Parse(redirect.Header.Get("Location"))
	if err != nil || target.Scheme != "https" || target.Host != "codeload.github.com" || target.User != nil || target.Fragment != "" ||
		!strings.EqualFold(target.EscapedPath(), "/"+repo+"/legacy.tar.gz/"+p.commit) {
		return nil, errors.New("unsupported GitHub archive redirect")
	}
	archive, err := c.get(ctx, target.String(), "", "")
	if err != nil {
		return nil, err
	}
	if archive.StatusCode != http.StatusOK {
		archive.Body.Close()
		return nil, fmt.Errorf("GitHub archive download returned HTTP %d", archive.StatusCode)
	}
	if archive.ContentLength > maxCompressed-budget.compressed {
		archive.Body.Close()
		return nil, errors.New("GitHub archives exceed the compressed byte limit")
	}
	return archive.Body, nil
}
