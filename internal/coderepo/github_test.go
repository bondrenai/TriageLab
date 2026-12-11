package coderepo

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func response(status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}

func TestFetchPinsResolvedGitHubRefAndDropsRedirectCredential(t *testing.T) {
	c := NewClient()
	entry := configuredEntry()
	entry.Token = "mock-private-value"
	const sha = "0123456789abcdef0123456789abcdef01234567"
	archive := tarball(t, fixtureEntry{"root/src/sdk.go", "package sdk", 0})
	const redirect = "https://codeload.github.com/Acme/sdk/legacy.tar.gz/" + sha + "?token=signed-fixture"
	const branch = "release/current"
	var trace []string
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		trace = append(trace, req.URL.EscapedPath())
		if req.URL.Host == "api.github.com" {
			if req.Method != "GET" || req.Header.Get("Authorization") != "Bearer "+entry.Token || req.Header.Get("X-GitHub-Api-Version") != githubAPIVersion {
				t.Fatal("unexpected API request")
			}
			switch req.URL.EscapedPath() {
			case "/repos/Acme/sdk":
				return response(200, []byte(`{"full_name":"acme/sdk","default_branch":"release/current"}`)), nil
			case "/repos/Acme/sdk/commits/refs%2Fheads%2Frelease%2Fcurrent":
				if req.Header.Get("Accept") != "application/vnd.github.sha" {
					t.Fatal("commit resolution did not request a SHA")
				}
				return response(200, []byte(sha+"\n")), nil
			case "/repos/Acme/sdk/tarball/" + sha:
				res := response(http.StatusFound, nil)
				res.Header.Set("Location", redirect)
				return res, nil
			}
		}
		if req.URL.String() == redirect {
			if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("X-GitHub-Api-Version") != "" {
				t.Fatal("credential or API headers forwarded to archive host")
			}
			return response(200, archive), nil
		}
		t.Fatalf("unexpected request %q", req.URL.Redacted())
		return nil, nil
	})
	s, err := c.Fetch(t.Context(), []Entry{entry}, []Selection{{ID: entry.ID}})
	if err != nil || len(s) != 1 {
		t.Fatalf("fetch failed: %v", err)
	}
	if s[0].Metadata.Ref != branch || s[0].Metadata.Commit != sha || s[0].Metadata.Role != "" ||
		s[0].Metadata.WorkspacePath != "/data/workspace/repos/Acme/sdk" ||
		s[0].Metadata.FileCount != 1 || string(s[0].Files[0].Content) != "package sdk" {
		t.Fatalf("invalid snapshot: %+v", s)
	}
	if len(trace) != 4 {
		t.Fatal("unexpected additional GitHub request")
	}
}

func TestFetchQualifiesTagAndHeadRefs(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	archive := tarball(t, fixtureEntry{"root/src/sdk.go", "package sdk", 0})
	const redirect = "https://codeload.github.com/Acme/sdk/legacy.tar.gz/" + sha
	for _, tc := range []struct {
		ref  string
		want string
	}{
		{"tags/v0.1.0", "/repos/Acme/sdk/commits/refs%2Ftags%2Fv0.1.0"},
		{"heads/release/v1", "/repos/Acme/sdk/commits/refs%2Fheads%2Frelease%2Fv1"},
	} {
		c := NewClient()
		entry := configuredEntry()
		var commitPath string
		c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.EscapedPath() {
			case tc.want:
				commitPath = req.URL.EscapedPath()
				return response(200, []byte(sha+"\n")), nil
			case "/repos/Acme/sdk/tarball/" + sha:
				res := response(http.StatusFound, nil)
				res.Header.Set("Location", redirect)
				return res, nil
			}
			if req.URL.String() == redirect {
				return response(200, archive), nil
			}
			t.Fatalf("unexpected request %q", req.URL.Redacted())
			return nil, nil
		})
		s, err := c.Fetch(t.Context(), []Entry{entry}, []Selection{{ID: entry.ID, Ref: tc.ref}})
		if err != nil || len(s) != 1 || commitPath != tc.want || s[0].Metadata.Ref != tc.ref || s[0].Metadata.Commit != sha {
			t.Fatalf("ref %q: commitPath=%q snap=%+v err=%v", tc.ref, commitPath, s, err)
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
	if got, err := c.Fetch(t.Context(), []Entry{entry}, nil); err != nil || len(got) != 0 {
		t.Fatalf("opt out tried to resolve repository: %v", err)
	}
	if _, err := c.Fetch(t.Context(), []Entry{entry}, []Selection{{ID: entry.ID}, {ID: "ffffffff"}}); err == nil {
		t.Fatal("accepted unregistered repository")
	}
}

func TestRejectRedirectOutsidePinnedArchiveAndHideSignedURL(t *testing.T) {
	entry := configuredEntry()
	const sha = "0123456789abcdef0123456789abcdef01234567"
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
		_, err := c.Fetch(t.Context(), []Entry{entry}, []Selection{{ID: entry.ID, Ref: "v1"}})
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
	const sha = "0123456789abcdef0123456789abcdef01234567"
	archive := tarball(t, fixtureEntry{"root/src/payment.go", "package payment", 0})
	denySDK := false
	c := NewClient()
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		for _, entry := range entries {
			repo := entry.Repository.Repository
			api := "/repos/" + repo
			switch {
			case req.URL.Host == "api.github.com" && strings.HasPrefix(req.URL.Path, api+"/commits/"):
				if repo == first.Repository.Repository && denySDK {
					return response(404, []byte("private error")), nil
				}
				return response(200, []byte(sha)), nil
			case req.URL.Host == "api.github.com" && req.URL.Path == api+"/tarball/"+sha:
				r := response(302, nil)
				r.Header.Set("Location", "https://codeload.github.com/"+repo+"/legacy.tar.gz/"+sha)
				return r, nil
			case req.URL.Host == "codeload.github.com" && req.URL.Path == "/"+repo+"/legacy.tar.gz/"+sha:
				return response(200, archive), nil
			}
		}
		return nil, errors.New("unexpected request")
	})
	result, err := c.Fetch(t.Context(), entries, selected)
	if err != nil || len(result) != 2 {
		t.Fatalf("fetch: %v", err)
	}
	for i, want := range []Entry{second, first} {
		if result[i].Metadata.Repository != want.Repository.Repository || result[i].Metadata.Role != selected[i].Role ||
			result[i].Metadata.Ref != selected[i].Ref || result[i].Metadata.FileCount != 1 {
			t.Fatalf("repository metadata is not bound to its selection: %+v", result[i].Metadata)
		}
	}
	denySDK = true
	result, err = c.Fetch(t.Context(), entries, selected)
	if err == nil || result != nil || strings.Contains(err.Error(), "private error") {
		t.Fatalf("partial result or provider body returned: %v %v", result, err)
	}
}
