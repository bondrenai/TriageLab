// Package coderepo obtains bounded source snapshots from an explicit allowlist.
package coderepo

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

const (
	MaxSelections = 8
	// A sampled repository keeps a ranked subset in memory.
	MaxFiles     = 200
	MaxBytes     = 8 << 20
	MaxFileBytes = 256 << 10
	// A whole repository streams every eligible file into a bundle on disk.
	// Past these bounds it falls back to the sample.
	MaxRepositoryFiles = 24000
	MaxRepositoryBytes = 320 << 20
	registryBytes      = 128 << 10
	// BundlePart is the most one sandbox file write accepts. A whole
	// repository travels in parts of this size.
	BundlePart = 1 << 20
)

var (
	idPattern    = regexp.MustCompile(`^[a-f0-9]{8}$`)
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	repoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	envPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	// DefaultConfigMapName is the Kubernetes ConfigMap synced by TriageLab for
	// the deployed code-search MCPServer allowlist.
	DefaultConfigMapName = "triagelab-code-search-repos"
	// DefaultConfigMapKey is the key inside DefaultConfigMapName.
	DefaultConfigMapKey = "repositories.json"
)

// Repository is the server-side configuration without a stored credential.
type Repository struct {
	ID             string   `json:"id"`
	Repository     string   `json:"repository"`
	DefaultRole    string   `json:"default_role,omitempty"`
	DefaultEnabled bool     `json:"default_enabled,omitempty"`
	Include        []string `json:"include,omitempty"`
	Exclude        []string `json:"exclude,omitempty"`
	TokenEnv       string   `json:"token_env,omitempty"`
	// SecretName optionally names a Kubernetes Secret containing TokenEnv for
	// the in-cluster code-search MCPServer. Never serialized with raw secrets.
	SecretName string `json:"secret_name,omitempty"`
}

// Entry is the private registry representation. Never use it as an API response.
type Entry struct {
	Repository
	Token string `json:"token,omitempty"`
}

type Selection struct {
	ID   string `json:"id"`
	Ref  string `json:"ref,omitempty"`
	Role string `json:"role,omitempty"`
	// Hint ranks paths locally. TriageLab derives it from the case description
	// and the role; it is never read from input nor sent to GitHub.
	Hint string `json:"-"`
}

func NewID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func plain(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

func validRole(s string) bool {
	return plain(s, 1024) && !casefile.PotentialCredential([]byte(s))
}

func validRepository(s string) bool {
	owner, repo, ok := strings.Cut(s, "/")
	return ok && ownerPattern.MatchString(owner) && repoPattern.MatchString(repo) && repo != "." && repo != ".."
}

func validToken(s string) bool {
	return len(s) <= 4096 && strings.IndexFunc(s, func(r rune) bool { return r < '!' || r > '~' }) == -1
}

var kubeLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func validKubeName(name string) bool {
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) > 63 || !kubeLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// AllowlistJSON encodes the non-secret repository allowlist for the
// triagelab-code-search MCP server ConfigMap.
func AllowlistJSON(entries []Entry) ([]byte, error) {
	if err := ValidateEntries(entries); err != nil {
		return nil, err
	}
	repos := make([]Repository, 0, len(entries))
	for _, entry := range entries {
		repos = append(repos, entry.Repository)
	}
	return json.MarshalIndent(struct {
		Repositories []Repository `json:"repositories"`
	}{Repositories: repos}, "", "  ")
}

// Credential resolves only the credential explicitly configured for this entry.
func (e Entry) Credential() (string, error) {
	if e.TokenEnv != "" {
		if e.Token != "" || !envPattern.MatchString(e.TokenEnv) {
			return "", errors.New("invalid repository credential configuration")
		}
		token := os.Getenv(e.TokenEnv)
		if token == "" || !validToken(token) {
			return "", errors.New("repository credential environment variable is empty or invalid")
		}
		return token, nil
	}
	if !validToken(e.Token) {
		return "", errors.New("invalid repository credential")
	}
	return e.Token, nil
}

func ValidateEntries(entries []Entry) error {
	if len(entries) > MaxSelections {
		return fmt.Errorf("workspace allows up to %d code repositories", MaxSelections)
	}
	ids, repos := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		name := strings.ToLower(e.Repository.Repository)
		if !idPattern.MatchString(e.ID) || !validRepository(e.Repository.Repository) || ids[e.ID] || repos[name] {
			return errors.New("repository must have a unique id and GitHub owner/name")
		}
		ids[e.ID], repos[name] = true, true
		if !validRole(e.DefaultRole) || !validToken(e.Token) || (e.TokenEnv != "" && (e.Token != "" || !envPattern.MatchString(e.TokenEnv))) {
			return errors.New("invalid repository role or credential configuration")
		}
		if e.SecretName != "" && (!validKubeName(e.SecretName) || e.TokenEnv == "") {
			return errors.New("secret_name requires a valid Kubernetes Secret name and token_env")
		}
		for _, rules := range [][]string{e.Include, e.Exclude} {
			if len(rules) > 16 {
				return errors.New("at most 16 repository patterns per include or exclude list")
			}
			for _, rule := range rules {
				if !plain(rule, 256) {
					return errors.New("invalid repository path pattern")
				}
			}
		}
		if _, err := casefile.NewRepositoryFilter(casefile.IngestOptions{Include: e.Include, Exclude: e.Exclude}); err != nil {
			return errors.New("invalid repository include or exclude pattern")
		}
	}
	return nil
}

// ValidateSelections resolves all configured identities before any network call.
func ValidateSelections(entries []Entry, selections []Selection) error {
	if len(selections) > MaxSelections {
		return fmt.Errorf("a run allows at most %d repositories", MaxSelections)
	}
	if err := ValidateEntries(entries); err != nil {
		return err
	}
	allowed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		allowed[entry.ID] = true
	}
	for _, s := range selections {
		if !allowed[s.ID] {
			return errors.New("repository selection is unknown or duplicated")
		}
		delete(allowed, s.ID)
		if (s.Ref != "" && !validRef(s.Ref)) || !validRole(s.Role) {
			return errors.New("invalid repository ref or role")
		}
	}
	return nil
}

func validRef(ref string) bool {
	limit := 255
	if prefix, _, ok := strings.Cut(ref, "/"); ok && (prefix == "tags" || prefix == "heads") {
		limit += len(prefix) + 1
	}
	if ref == "" || !plain(ref, limit) || strings.ContainsAny(ref, " ~^:?*[\\") || strings.Contains(ref, "..") ||
		strings.Contains(ref, "@{") || ref == "@" || strings.HasSuffix(ref, ".") || casefile.PotentialCredential([]byte(ref)) {
		return false
	}
	for _, p := range strings.Split(ref, "/") {
		if p == "" || strings.HasPrefix(p, ".") || strings.HasSuffix(p, ".lock") {
			return false
		}
	}
	return true
}

// Load reads the private registry; a workspace without one has no repositories.
func Load(root string) ([]Entry, error) {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return nil, errors.New("repository registry requires a private directory")
	}
	f, err := os.OpenFile(filepath.Join(root, "registry.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("could not open repository registry")
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > registryBytes {
		return nil, errors.New("repository registry requires a bounded private regular file")
	}
	var data registry
	d := json.NewDecoder(io.LimitReader(f, registryBytes+1))
	d.DisallowUnknownFields()
	if d.Decode(&data) != nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid repository registry")
	}
	return data.Repositories, ValidateEntries(data.Repositories)
}

type registry struct {
	Repositories []Entry `json:"repositories"`
}

// Save validates and atomically replaces a workspace registry. Callers serialize edits.
func Save(root string, entries []Entry) error {
	if err := ValidateEntries(entries); err != nil {
		return err
	}
	data, err := json.Marshal(registry{entries})
	if err != nil || len(data) > registryBytes {
		return errors.New("repository registry exceeds its storage limit")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return errors.New("repository registry requires a private directory")
	}
	f, err := os.CreateTemp(root, ".repos-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(root, "registry.json")); err != nil {
		return err
	}
	dir, err := os.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
