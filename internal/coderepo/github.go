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
	"strings"
	"time"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

const githubAPIVersion = "2026-03-10"

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

type Refs struct {
	DefaultBranch string   `json:"default_branch"`
	Tags          []string `json:"tags"`
}

type File struct {
	Path    string
	SHA256  string
	Content []byte `json:"-"`
}

type Snapshot struct {
	Metadata casefile.Repository
	Files    []File `json:"-"`
}

type Client struct {
	http *http.Client
}

func NewClient() *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableCompression = true
	return &Client{http: &http.Client{
		Transport: transport, Timeout: 30 * time.Second,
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

func (c *Client) read(ctx context.Context, target, token, accept string, max int64) ([]byte, error) {
	res, err := c.get(ctx, target, token, accept)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub repository request returned HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("GitHub repository response was incomplete or oversized")
	}
	return data, nil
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

// Fetch resolves every chosen ref to a commit before requesting that archive.
// With no selection it touches neither the registry credentials nor GitHub.
func (c *Client) Fetch(ctx context.Context, entries []Entry, selections []Selection) ([]Snapshot, error) {
	if len(selections) == 0 {
		return nil, nil
	}
	if err := ValidateSelections(entries, selections); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	byID := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	budget := archiveBudget{}
	out := make([]Snapshot, 0, len(selections))
	for _, selection := range selections {
		entry := byID[selection.ID]
		s, err := c.snapshot(ctx, entry, selection, &budget)
		if err != nil {
			return nil, fmt.Errorf("repository %s: %w", entry.Repository.Repository, err)
		}
		out = append(out, s)
	}
	return out, nil
}

func (c *Client) snapshot(ctx context.Context, entry Entry, selection Selection, budget *archiveBudget) (Snapshot, error) {
	token, err := entry.Credential()
	if err != nil {
		return Snapshot{}, err
	}
	repo, ref := entry.Repository.Repository, selection.Ref
	lookup := ref
	if ref == "" {
		ref, err = c.defaultBranch(ctx, repo, token)
		if err != nil {
			return Snapshot{}, err
		}
		lookup = "refs/heads/" + ref
	} else if strings.HasPrefix(ref, "tags/") || strings.HasPrefix(ref, "heads/") {
		// GitHub's commits API requires the full refs/ prefix for lightweight
		// or annotated tags and branches when qualified.
		lookup = "refs/" + ref
	}
	base := "https://api.github.com/repos/" + repo
	data, err := c.read(ctx, base+"/commits/"+url.PathEscape(lookup), token, "application/vnd.github.sha", 64)
	if err != nil {
		return Snapshot{}, err
	}
	commit := strings.TrimSpace(string(data))
	if !commitPattern.MatchString(commit) || (commitPattern.MatchString(strings.ToLower(ref)) && !strings.EqualFold(ref, commit)) {
		return Snapshot{}, errors.New("GitHub returned an invalid commit")
	}
	redirect, err := c.get(ctx, base+"/tarball/"+commit, token, "application/vnd.github+json")
	if err != nil {
		return Snapshot{}, err
	}
	redirect.Body.Close()
	if redirect.StatusCode != http.StatusFound {
		return Snapshot{}, fmt.Errorf("GitHub archive request returned HTTP %d", redirect.StatusCode)
	}
	target, err := url.Parse(redirect.Header.Get("Location"))
	if err != nil || target.Scheme != "https" || target.Host != "codeload.github.com" || target.User != nil || target.Fragment != "" ||
		!strings.EqualFold(target.EscapedPath(), "/"+repo+"/legacy.tar.gz/"+commit) {
		return Snapshot{}, errors.New("unsupported GitHub archive redirect")
	}
	archive, err := c.get(ctx, target.String(), "", "")
	if err != nil {
		return Snapshot{}, err
	}
	defer archive.Body.Close()
	if archive.StatusCode != http.StatusOK {
		return Snapshot{}, fmt.Errorf("GitHub archive download returned HTTP %d", archive.StatusCode)
	}
	if archive.ContentLength > maxCompressed-budget.compressed {
		return Snapshot{}, errors.New("GitHub archives exceed the compressed byte limit")
	}
	filter, err := casefile.NewRepositoryFilter(casefile.IngestOptions{Include: entry.Include, Exclude: entry.Exclude})
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Metadata: casefile.Repository{
		Repository: repo, Ref: ref, Commit: commit, Role: selection.Role, WorkspacePath: "/data/workspace/repos/" + repo,
	}}
	if err := extract(ctx, archive.Body, filter, token, budget, &s); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}
