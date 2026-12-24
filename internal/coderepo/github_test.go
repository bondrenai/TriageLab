package coderepo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func response(status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}

// githubRepo is one repository's answers to the reads a snapshot needs.
type githubRepo struct {
	// branch answers the repository metadata read that resolves an empty ref.
	branch string
	commit string
	tree   []byte
	// archive is what the codeload host serves.
	archive []byte
	// failing makes a request path with this suffix answer 404.
	failing string
}

// githubFake answers the commit, listing and archive reads of each repository
// the way GitHub does, and records every request with its Accept header, so a
// test can prove what reached the host and what did not.
type githubFake struct {
	repos    map[string]*githubRepo
	token    string
	requests []string
}

func (f *githubFake) transport(t *testing.T) transportFunc {
	t.Helper()
	return func(req *http.Request) (*http.Response, error) {
		f.requests = append(f.requests, req.Method+" "+req.URL.Host+req.URL.RequestURI()+" "+req.Header.Get("Accept"))
		if req.Method != http.MethodGet || req.URL.Host != "api.github.com" && req.URL.Host != "codeload.github.com" {
			t.Fatalf("unexpected request %s %q", req.Method, req.URL.Redacted())
		}
		// The credential and API headers go to the API host only.
		want := ""
		if req.URL.Host == "api.github.com" && f.token != "" {
			want = "Bearer " + f.token
		}
		if req.Header.Get("Authorization") != want || req.URL.Host != "api.github.com" &&
			(req.Header.Get("Cookie") != "" || req.Header.Get("X-GitHub-Api-Version") != "") {
			t.Fatal("credential or API headers reached the wrong host")
		}
		for name, repo := range f.repos {
			base := "/repos/" + name
			if req.URL.Host == "codeload.github.com" {
				if req.URL.Path == "/"+name+"/legacy.tar.gz/"+repo.commit {
					return response(http.StatusOK, repo.archive), nil
				}
				continue
			}
			if req.URL.Path != base && !strings.HasPrefix(req.URL.Path, base+"/") {
				continue
			}
			if repo.failing != "" && strings.HasSuffix(req.URL.Path, repo.failing) {
				return response(404, []byte("private error")), nil
			}
			rest := strings.TrimPrefix(req.URL.Path, base+"/")
			switch {
			case req.URL.Path == base && repo.branch != "":
				return response(200, []byte(`{"full_name":"`+strings.ToLower(name)+`","default_branch":"`+repo.branch+`"}`)), nil
			case strings.HasPrefix(rest, "commits/"):
				return response(200, []byte(repo.commit+"\n")), nil
			case rest == "git/trees/"+repo.commit && req.URL.RawQuery == "recursive=1":
				return response(200, repo.tree), nil
			case rest == "tarball/"+repo.commit:
				res := response(http.StatusFound, nil)
				res.Header.Set("Location", "https://codeload.github.com/"+name+"/legacy.tar.gz/"+repo.commit)
				return res, nil
			}
		}
		t.Fatalf("unexpected request %q", req.URL.Redacted())
		return nil, nil
	}
}

// treeListing is the recursive Git Trees answer for regular files: each with
// the size and the git blob id of its content.
func treeListing(commit string, files ...fixtureEntry) []byte {
	entries := make([]treeEntry, 0, len(files))
	for _, f := range files {
		entries = append(entries, treeEntry{Path: f.path, Mode: "100644", Type: "blob", SHA: blobID([]byte(f.content)), Size: int64(len(f.content))})
	}
	return rawListing(commit, false, entries...)
}

// rawListing renders a listing, so a test can offer one GitHub should never send.
func rawListing(commit string, truncated bool, entries ...treeEntry) []byte {
	body, err := json.Marshal(struct {
		SHA       string      `json:"sha"`
		Truncated bool        `json:"truncated"`
		Tree      []treeEntry `json:"tree"`
	}{commit, truncated, entries})
	if err != nil {
		panic(err)
	}
	return body
}

// repository is a repository whose listing and archive agree, on branch main.
func repository(t *testing.T, files ...fixtureEntry) *githubRepo {
	t.Helper()
	return &githubRepo{branch: "main", commit: testCommit, tree: treeListing(testCommit, files...), archive: archive(t, files...)}
}

// many builds n text files of size bytes each.
func many(n, size int, format string) []fixtureEntry {
	files := make([]fixtureEntry, n)
	for i := range files {
		files[i] = file(fmt.Sprintf(format, i), strings.Repeat("a", size))
	}
	return files
}

// fetch stages without a bundle cache, so every repository is sampled.
func fetch(t *testing.T, fake *githubFake, entries []Entry, selections []Selection) ([]Snapshot, error) {
	t.Helper()
	return fetchCached(t, fake, "", entries, selections)
}

// fetchCached stages with a bundle cache at cache, which enables whole
// repositories.
func fetchCached(t *testing.T, fake *githubFake, cache string, entries []Entry, selections []Selection) ([]Snapshot, error) {
	t.Helper()
	c := NewClient()
	c.http.Transport = fake.transport(t)
	return c.Fetch(t.Context(), cache, entries, selections)
}

func TestFetchPinsResolvedGitHubRefAndDropsRedirectCredential(t *testing.T) {
	entry := configuredEntry()
	entry.Token = "mock-private-value"
	fake := &githubFake{token: entry.Token, repos: map[string]*githubRepo{"Acme/sdk": {
		branch: "release/current", commit: testCommit,
		tree: treeListing(testCommit, file("src/sdk.go", "package sdk")), archive: archive(t, file("src/sdk.go", "package sdk")),
	}}}
	s, err := fetch(t, fake, []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || len(s) != 1 {
		t.Fatalf("fetch failed: %v", err)
	}
	if m := s[0].Metadata; m.Ref != "release/current" || m.Commit != testCommit || m.Role != "" ||
		m.FileCount != 1 || m.Eligible != 1 || m.Skipped != 0 ||
		len(s[0].Files) != 1 || string(s[0].Files[0].Content) != "package sdk" {
		t.Fatalf("invalid snapshot: %+v", s[0])
	}
	api := "GET api.github.com/repos/Acme/sdk"
	if want := []string{
		api + " application/vnd.github+json",
		api + "/commits/refs%2Fheads%2Frelease%2Fcurrent application/vnd.github.sha",
		api + "/git/trees/" + testCommit + "?recursive=1 application/vnd.github+json",
		api + "/tarball/" + testCommit + " application/vnd.github+json",
		"GET codeload.github.com/Acme/sdk/legacy.tar.gz/" + testCommit + " ",
	}; !slices.Equal(fake.requests, want) {
		t.Fatalf("requests = %q, want %q", fake.requests, want)
	}
}

func TestFetchQualifiesTagAndHeadRefs(t *testing.T) {
	for _, tc := range []struct{ ref, commitPath string }{
		{"tags/v0.1.0", "/commits/refs%2Ftags%2Fv0.1.0"},
		{"heads/release/v1", "/commits/refs%2Fheads%2Frelease%2Fv1"},
	} {
		repo := repository(t, file("src/sdk.go", "package sdk"))
		repo.branch = "main" // An explicit ref must not read the default branch.
		fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repo}}
		entry := configuredEntry()
		s, err := fetch(t, fake, []Entry{entry}, []Selection{{ID: entry.ID, Ref: tc.ref}})
		if err != nil || len(s) != 1 || s[0].Metadata.Ref != tc.ref || s[0].Metadata.Commit != testCommit ||
			fake.requests[0] != "GET api.github.com/repos/Acme/sdk"+tc.commitPath+" application/vnd.github.sha" {
			t.Fatalf("ref %q: requests=%q snap=%+v err=%v", tc.ref, fake.requests, s, err)
		}
		for _, request := range fake.requests {
			if strings.Contains(request, "/repos/Acme/sdk ") {
				t.Fatalf("ref %q was resolved through the default branch", tc.ref)
			}
		}
	}
}

func TestGitHubRefsReturnsDefaultAndBoundedTagList(t *testing.T) {
	c := NewClient()
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "" {
			t.Fatal("anonymous repository read sent unexpected credentials")
		}
		switch req.URL.RequestURI() {
		case "/repos/Acme/sdk":
			return response(200, []byte(`{"full_name":"acme/sdk","default_branch":"dev"}`)), nil
		case "/repos/Acme/sdk/tags?per_page=50":
			return response(200, []byte(`[{"name":"v2.3"},{"name":"release/v2"},{"name":"../invalid"}]`)), nil
		default:
			return nil, errors.New("unexpected refs request")
		}
	})
	refs, err := c.Refs(t.Context(), configuredEntry())
	if err != nil || refs.DefaultBranch != "dev" || !reflect.DeepEqual(refs.Tags, []string{"v2.3", "release/v2"}) {
		t.Fatalf("refs %v, err %v", refs, err)
	}
}

func TestNoNetworkForEmptyOrUnregisteredSelection(t *testing.T) {
	c := NewClient()
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatal("unexpected repository access")
		return nil, nil
	})
	entry := configuredEntry()
	entry.TokenEnv = "TRIAGELAB_TEST_MISSING_TOKEN"
	t.Setenv(entry.TokenEnv, "")
	if got, err := c.Fetch(t.Context(), "", []Entry{entry}, nil); err != nil || len(got) != 0 {
		t.Fatalf("opt out tried to resolve repository: %v", err)
	}
	if _, err := c.Fetch(t.Context(), "", []Entry{entry}, []Selection{{ID: entry.ID}, {ID: "ffffffff"}}); err == nil {
		t.Fatal("accepted unregistered repository")
	}
}

func TestRejectRedirectOutsidePinnedArchiveAndHideSignedURL(t *testing.T) {
	entry := configuredEntry()
	const sha = testCommit
	const path = "/Acme/sdk/legacy.tar.gz/" + sha
	for _, target := range []string{
		"https://api.github.com" + path + "?token=secret", "http://codeload.github.com" + path,
		"https://codeload.github.com:443" + path, "https://user@codeload.github.com" + path,
		"https://codeload.github.com/other/sdk/legacy.tar.gz/" + sha, "https://codeload.github.com/Acme/sdk/legacy.tar.gz/main",
		"https://codeload.github.com" + path + "?token=secret", // valid first hop, subsequent redirect must be refused
	} {
		c := NewClient()
		downloads := 0
		c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/Acme/sdk/commits/v1":
				return response(200, []byte(sha)), nil
			case "/repos/Acme/sdk/git/trees/" + sha:
				return response(200, treeListing(sha, file("src/app.go", "package app"))), nil
			case "/repos/Acme/sdk/tarball/" + sha:
				res := response(302, nil)
				res.Header.Set("Location", target)
				return res, nil
			default:
				downloads++
				res := response(302, nil)
				res.Header.Set("Location", "https://unexpected.invalid/bad")
				return res, nil
			}
		})
		_, err := c.Fetch(t.Context(), "", []Entry{entry}, []Selection{{ID: entry.ID, Ref: "v1"}})
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("missing safe redirect rejection: %v", err)
		}
		if target == "https://codeload.github.com"+path+"?token=secret" {
			if downloads != 1 {
				t.Fatal("unexpected number of archive redirects")
			}
		} else if downloads != 0 {
			u, _ := url.Parse(target)
			t.Fatalf("request escaped to %v", u.Host)
		}
	}
}

func TestMultiRepoSelectionKeepsScopesAndDiscardsPartialResultOnFailure(t *testing.T) {
	first, second := configuredEntry(), configuredEntry()
	second.ID, second.Repository.Repository = "10002000", "Acme/app"
	entries := []Entry{first, second}
	selected := []Selection{{ID: second.ID, Ref: "v2", Role: "checkout"}, {ID: first.ID, Ref: "v1", Role: "payment SDK"}}
	fake := &githubFake{repos: map[string]*githubRepo{
		"Acme/sdk": repository(t, file("src/payment.go", "package payment")),
		"Acme/app": repository(t, file("src/checkout.go", "package checkout")),
	}}
	result, err := fetch(t, fake, entries, selected)
	if err != nil || len(result) != 2 {
		t.Fatalf("fetch: %v", err)
	}
	for i, want := range []Entry{second, first} {
		if m := result[i].Metadata; m.Repository != want.Repository.Repository || m.Role != selected[i].Role ||
			m.Ref != selected[i].Ref || m.FileCount != 1 {
			t.Fatalf("repository metadata is not bound to its selection: %+v", result[i].Metadata)
		}
	}
	fake.repos["Acme/sdk"].failing = "/commits/v1"
	result, err = fetch(t, fake, entries, selected)
	if err == nil || result != nil || strings.Contains(err.Error(), "private error") {
		t.Fatalf("partial result or provider body returned: %v %v", result, err)
	}
}

func TestPlanRanksNamedPathsFirstAndKeepsTheHintOffGitHub(t *testing.T) {
	files := []fixtureEntry{file("src/worker/export.go", "package worker"), file("export.go", "package root"), file("src/api/export.go", "package api")}
	for i := range 30 {
		files = append(files, file(fmt.Sprintf("src/api/handler%02d.go", i), "package api"))
	}
	// A qualified path outranks the same file name elsewhere, and a named
	// file outranks every unnamed implementation file.
	const hint = "Panic in ./src/worker/export.go:42. See export.go."
	fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": {branch: "main", commit: testCommit, tree: treeListing(testCommit, files...)}}}
	c := NewClient()
	c.http.Transport = fake.transport(t)
	// An entry without path filters, so the root-level file is eligible too.
	entry := Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}
	plan, err := c.plan(t.Context(), entry, Selection{ID: entry.ID, Hint: hint}, false)
	if err != nil || len(plan.candidates) != len(files) || len(plan.eligible) != len(files) || plan.regular != len(files) ||
		plan.candidates[0].path != "src/worker/export.go" || plan.candidates[1].path != "export.go" || plan.candidates[2].path != "src/api/export.go" {
		t.Fatalf("ranking: %v %+v", err, plan)
	}
	if !slices.IsSortedFunc(plan.eligible, func(a, b candidate) int { return strings.Compare(a.path, b.path) }) {
		t.Fatal("eligible files are not in path order")
	}
	if !slices.Equal(fake.requests, []string{
		"GET api.github.com/repos/Acme/sdk application/vnd.github+json",
		"GET api.github.com/repos/Acme/sdk/commits/refs%2Fheads%2Fmain application/vnd.github.sha",
		"GET api.github.com/repos/Acme/sdk/git/trees/" + testCommit + "?recursive=1 application/vnd.github+json",
	}) {
		t.Fatalf("requests = %q", fake.requests)
	}
	for _, request := range fake.requests {
		if lower := strings.ToLower(request); strings.Contains(lower, "export") || strings.Contains(lower, "panic") {
			t.Fatalf("hint reached GitHub: %q", request)
		}
	}
}

func TestFetchSharesRunLimitsAcrossRepositories(t *testing.T) {
	tiny := func(n int) *githubRepo { return repository(t, many(n, 10, "src/file%03d.go")...) }
	large := func(n int) *githubRepo { return repository(t, many(n, MaxFileBytes, "src/file%03d.go")...) }
	for _, tc := range []struct {
		name                                 string
		sdk, app                             *githubRepo
		wantSDK, wantApp, totalSDK, totalApp int
	}{
		{"equal turns", tiny(250), tiny(250), 100, 100, 250, 250},
		{"unused file slots", tiny(250), tiny(1), 199, 1, 250, 1},
		{"byte limit", large(40), large(40), 16, 16, 40, 40},
		{"unused bytes", large(40), large(1), 31, 1, 40, 1},
		{"mixed file sizes", large(40), tiny(250), 28, 172, 40, 250},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := []Entry{{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk"}}, {Repository: Repository{ID: "10002000", Repository: "Acme/app"}}}
			names := map[string]string{"a1b2c3d4": "Acme/sdk", "10002000": "Acme/app"}
			want := map[string]int{"Acme/sdk": tc.wantSDK, "Acme/app": tc.wantApp}
			total := map[string]int{"Acme/sdk": tc.totalSDK, "Acme/app": tc.totalApp}
			digests := map[string]string{}
			for _, order := range [][]Selection{{{ID: "a1b2c3d4"}, {ID: "10002000"}}, {{ID: "10002000"}, {ID: "a1b2c3d4"}}} {
				fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": tc.sdk, "Acme/app": tc.app}}
				result, err := fetch(t, fake, entries, order)
				if err != nil || len(result) != 2 {
					t.Fatalf("fetch: %v", err)
				}
				var files, size int
				for i, selection := range order {
					name, m := names[selection.ID], result[i].Metadata
					if m.Repository != name || m.FileCount != want[name] || m.Eligible != total[name] || m.Skipped != total[name]-want[name] || m.FileCount != len(result[i].Files) {
						t.Fatalf("%s: %+v with %d files", name, m, len(result[i].Files))
					}
					if d := digests[name]; d != "" && d != m.TreeSHA256 {
						t.Fatalf("%s: selection changed with launch order", name)
					}
					digests[name] = m.TreeSHA256
					files += m.FileCount
					for _, f := range result[i].Files {
						size += len(f.Content)
					}
				}
				if files > MaxFiles || size > MaxBytes {
					t.Fatalf("plan exceeded the run limits: %d files, %d bytes", files, size)
				}
			}
		})
	}
}

func TestFetchStagesOnlyBytesThatMatchTheirListedBlob(t *testing.T) {
	listed := []fixtureEntry{file("src/app.go", "package app"), file("src/ok.go", "package ok"), file("src/gone.go", "package gone")}
	for name, tc := range map[string]struct {
		served []fixtureEntry
		want   []string
		refuse bool
	}{
		// An archive can omit a file or alter its content (export rules).
		"altered and missing files": {[]fixtureEntry{file("src/app.go", "package aqq"), file("src/ok.go", "package ok")}, []string{"src/ok.go"}, false},
		"nothing verifiable":        {[]fixtureEntry{file("src/app.go", "package aqq"), file("src/ok.go", "package oq"), file("src/gone.go", "gone.")}, nil, true},
	} {
		repo := &githubRepo{branch: "main", commit: testCommit, tree: treeListing(testCommit, listed...), archive: archive(t, tc.served...)}
		fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repo}}
		s, err := fetch(t, fake, []Entry{configuredEntry()}, []Selection{{ID: "a1b2c3d4"}})
		if tc.refuse {
			if err == nil || s != nil || !errors.Is(err, errNoFiles) || !strings.HasPrefix(err.Error(), "repository Acme/sdk: ") {
				t.Fatalf("%s: %v %v", name, s, err)
			}
			continue
		}
		if err != nil || len(s) != 1 || !slices.Equal(paths(s[0].Files), tc.want) {
			t.Fatalf("%s: %v %+v", name, err, s)
		}
		if m := s[0].Metadata; m.FileCount != 1 || m.Eligible != 3 || m.Skipped != 2 {
			t.Fatalf("%s: %+v", name, m)
		}
	}
}

func TestFetchRefusesRepositoryWithNothingToStageBeforeDownloading(t *testing.T) {
	id := strings.Repeat("a", 40)
	tree := rawListing(testCommit, false,
		treeEntry{Path: "src/node_modules/dep/index.js", Mode: "100644", Type: "blob", SHA: id, Size: 1},
		treeEntry{Path: "src/logo.PNG", Mode: "100644", Type: "blob", SHA: id, Size: 19},
		treeEntry{Path: "src/vendor.zip", Mode: "100644", Type: "blob", SHA: id, Size: 1},
		treeEntry{Path: "src/.aws/config", Mode: "100644", Type: "blob", SHA: id, Size: 1},
		treeEntry{Path: "src/.env", Mode: "100644", Type: "blob", SHA: id, Size: 9},
		treeEntry{Path: "src/keys/server.pem", Mode: "100644", Type: "blob", SHA: id, Size: 1},
		treeEntry{Path: "src/service-account.json", Mode: "100644", Type: "blob", SHA: id, Size: 2},
		treeEntry{Path: "src/huge.go", Mode: "100644", Type: "blob", SHA: id, Size: MaxFileBytes + 1},
		treeEntry{Path: "src/link", Mode: "120000", Type: "blob", SHA: id, Size: 5},
		treeEntry{Path: "src/sub", Mode: "160000", Type: "commit", SHA: id},
		treeEntry{Path: "docs/readme.md", Mode: "100644", Type: "blob", SHA: id, Size: 2},
		treeEntry{Path: "src", Mode: "040000", Type: "tree", SHA: id},
	)
	fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": {branch: "main", commit: testCommit, tree: tree}}}
	s, err := fetch(t, fake, []Entry{configuredEntry()}, []Selection{{ID: "a1b2c3d4"}})
	if err == nil || s != nil || !errors.Is(err, errNoFiles) || err.Error() != "repository Acme/sdk: "+errNoFiles.Error() {
		t.Fatalf("empty repository was not refused: %v %v", s, err)
	}
	if len(fake.requests) != 3 || slices.ContainsFunc(fake.requests, func(request string) bool { return strings.Contains(request, "tarball") }) {
		t.Fatalf("an unusable repository reached the archive: %q", fake.requests)
	}
}

func TestIncludeGlobNamesADefaultExcludedDirectory(t *testing.T) {
	files := []fixtureEntry{
		file("src/go/build/build.go", "package build"), file("src/go/build/node_modules/dep.js", "dep"),
		file("src/go/build/.git/config", "[core]"), file("src/go/build/.aws/config", "[default]"), file("src/go/build/.env", "A=b"),
		file("src/cmd/dist/main.go", "package main"), file("src/go/ast/ast.go", "package ast"),
	}
	for _, tc := range []struct{ include, exclude, want []string }{
		{nil, nil, []string{"src/go/ast/ast.go"}},
		{[]string{"src/**"}, nil, []string{"src/go/ast/ast.go"}},
		{[]string{"src/go/build/**", "src/go/ast/**"}, nil, []string{"src/go/ast/ast.go", "src/go/build/build.go"}},
		{[]string{"**/dist/*.go", "src/go/build/**"}, []string{"src/go/build/**"}, []string{"src/cmd/dist/main.go"}},
		{[]string{"src/go/build/.git/**", "src/go/build/.aws/**", "src/go/ast/**"}, nil, []string{"src/go/ast/ast.go"}},
	} {
		entry := Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk", Include: tc.include, Exclude: tc.exclude}}
		s, err := fetch(t, &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repository(t, files...)}}, []Entry{entry}, []Selection{{ID: entry.ID}})
		if err != nil || !slices.Equal(paths(s[0].Files), tc.want) {
			t.Errorf("include %q exclude %q: %v err=%v", tc.include, tc.exclude, s, err)
		}
	}
}

func TestRateLimitedRequestSaysSo(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		header  string
		value   string
		limited bool
	}{
		"exhausted quota":   {403, "X-RateLimit-Remaining", "0", true},
		"secondary limit":   {403, "Retry-After", "60", true},
		"too many requests": {429, "", "", true},
		"forbidden":         {403, "X-RateLimit-Remaining", "12", false},
		"not found":         {404, "X-RateLimit-Remaining", "0", false},
	} {
		c := NewClient()
		c.http.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
			res := response(tc.status, []byte("private error"))
			res.Header.Set(tc.header, tc.value)
			return res, nil
		})
		entry := configuredEntry()
		_, err := c.Resolve(t.Context(), []Entry{entry}, []Selection{{ID: entry.ID, Ref: "main"}})
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", tc.status)) || strings.Contains(err.Error(), "rate limit") != tc.limited {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFetchRejectsIncompleteOrInvalidListings(t *testing.T) {
	object := strings.Repeat("a", 40)
	one := treeEntry{Path: "src/app.go", Mode: "100644", Type: "blob", SHA: object, Size: 12}
	// GitHub truncates a listing at its own entry limit, which is now the
	// same as ours, so an oversized listing arrives truncated or over the
	// read bound rather than with too many entries.
	for name, tc := range map[string]struct {
		tree []byte
		want string
	}{
		"truncated":      {rawListing(testCommit, true, one), "too large to list"},
		"another commit": {rawListing(strings.Repeat("f", 40), false, one), "invalid file listing"},
		"missing tree":   {[]byte(`{"sha":"` + testCommit + `","truncated":false,"tree":null}`), "invalid file listing"},
		"not JSON":       {[]byte("<html>"), "invalid file listing"},
		"oversized":      {bytes.Repeat([]byte(" "), maxTreeBytes+1), "incomplete or oversized"},
		"unsafe path":    {rawListing(testCommit, false, treeEntry{Path: "../etc/passwd", Mode: "100644", Type: "blob", SHA: object}), "invalid file listing"},
		"unknown object": {rawListing(testCommit, false, treeEntry{Path: "src/x.go", Mode: "100644", Type: "blob", SHA: "abc"}), "invalid file listing"},
		"duplicate path": {rawListing(testCommit, false, one, one), "invalid file listing"},
		"negative size":  {rawListing(testCommit, false, treeEntry{Path: "src/x.go", Mode: "100644", Type: "blob", SHA: object, Size: -1}), "invalid file listing"},
	} {
		repo := &githubRepo{branch: "main", commit: testCommit, tree: tc.tree}
		fake := &githubFake{repos: map[string]*githubRepo{"Acme/sdk": repo}}
		s, err := fetch(t, fake, []Entry{configuredEntry()}, []Selection{{ID: "a1b2c3d4"}})
		if err == nil || s != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if slices.ContainsFunc(fake.requests, func(request string) bool { return strings.Contains(request, "tarball") }) {
			t.Errorf("%s: downloaded an archive for an unusable listing", name)
		}
	}
}
