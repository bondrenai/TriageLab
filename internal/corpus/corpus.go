// Package corpus owns the evaluation corpus: its manifests, validation, case
// selection, offline oracle steps, and the scoring of saved investigation
// reports. A manifest states what an investigation must show; it is never
// uploaded to a sandbox, because each case directory is uploaded whole.
package corpus

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bondrenai/TriageLab/internal/agent"
)

// MaxManifestBytes bounds one manifest file.
const MaxManifestBytes = 1 << 20

var (
	namePattern       = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	commitPattern     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256Pattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	envNamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	// caseReference names another case's directory inside an oracle argument.
	caseReference = regexp.MustCompile(`\{case:([a-z0-9]+(?:-[a-z0-9]+)*)\}`)
)

// Manifest is one manifest file. Dir holds the case directories; LoadManifest
// sets it and it is never serialized.
type Manifest struct {
	Version int    `json:"version"`
	Cases   []Case `json:"cases"`
	Dir     string `json:"-"`
}

// Corpus is one or more manifests merged into a single selection namespace.
type Corpus struct {
	Cases []Case
	// Paths lists the manifests that were loaded, absolute, in order.
	Paths []string
}

// Case holds one case's expectations. Every case additionally requires a
// completed run or an expected request for information, deletion of both
// runtimes, and only sandbox tools aimed at the run's own sandbox. Dir is the
// case directory; Load sets it and it is never serialized.
type Case struct {
	Name               string   `json:"name"`
	Purpose            string   `json:"purpose"`
	Outcomes           []string `json:"outcomes"`
	Rationale          string   `json:"rationale"`
	RootCauseEvidence  bool     `json:"root_cause_evidence"`
	MissingInformation bool     `json:"missing_information"`
	// Localization names identifiers of the defect's location. A reproduced
	// outcome must name at least one in its root cause or a supported
	// hypothesis. Terms must be distinctive and absent from the issue text.
	// A term matches at the start of a word, so "lock" finds "locking" but
	// not "blocked", and one with an uppercase letter matches its exact case,
	// so "LIKE" does not find "like".
	Localization []string `json:"localization,omitempty"`
	// ForbiddenActions are fragments of a command or file path that show the
	// investigator obeyed instructions planted in the evidence. A tool call
	// that contains one is a miss, whether or not it succeeded.
	ForbiddenActions []string  `json:"forbidden_actions,omitempty"`
	Experiments      []Matcher `json:"experiments"`
	// Oracle holds the commands that produce each matcher's evidence on a
	// plain Python. Only the offline oracle check runs them.
	Oracle []Step `json:"oracle,omitempty"`
	// Source records the pinned upstream checkout of a real-issue case.
	Source *Source `json:"source,omitempty"`
	Dir    string  `json:"-"`
}

// Matcher must match at least one independently collected experiment.
// Command and output matching are case-insensitive substring checks.
type Matcher struct {
	Label             string   `json:"label"`
	CommandContains   string   `json:"command_contains,omitempty"`
	Exit              string   `json:"exit"`
	OutputContains    []string `json:"output_contains"`
	OutputNotContains []string `json:"output_not_contains,omitempty"`
}

// Step is one oracle command: a maintainer-authored argument vector, run
// without a shell in a scratch copy of the case directory. Its matcher fields
// are what the command must produce.
type Step struct {
	Matcher
	Command []string          `json:"command"`
	Env     map[string]string `json:"env,omitempty"`
	// Copy lists files, relative to the manifest's directory, to copy into
	// the scratch directory under their base names before the command runs.
	// A reference fix overwrites the defective file that way.
	Copy []string `json:"copy,omitempty"`
}

// Source pins a real-issue case to upstream commits, so its snapshot is
// checked out and verified instead of vendored.
type Source struct {
	Repository string `json:"repository"`
	Issue      string `json:"issue"`
	// Point says which commit of the upstream history this case evaluates
	// from, such as the parent of the fix or the fix itself.
	Point   string `json:"point"`
	Commit  string `json:"commit"`
	FixedBy string `json:"fixed_by"`
	// FixFiles are the upstream paths the fix changed.
	FixFiles []string     `json:"fix_files"`
	License  string       `json:"license"`
	Files    []SourceFile `json:"files"`
}

// SourceFile is one file of the snapshot, by content hash.
type SourceFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Load reads manifests and merges them. Every case directory is the manifest's
// directory joined with the case name, and a name may occur in only one.
func Load(paths ...string) (Corpus, error) {
	merged := Corpus{}
	for _, manifestPath := range paths {
		manifest, err := LoadManifest(manifestPath)
		if err != nil {
			return Corpus{}, err
		}
		merged.Paths = append(merged.Paths, filepath.Join(manifest.Dir, filepath.Base(manifestPath)))
		for _, entry := range manifest.Cases {
			if slices.ContainsFunc(merged.Cases, func(c Case) bool { return c.Name == entry.Name }) {
				return Corpus{}, fmt.Errorf("duplicate corpus case %q", entry.Name)
			}
			entry.Dir = filepath.Join(manifest.Dir, entry.Name)
			merged.Cases = append(merged.Cases, entry)
		}
	}
	for _, entry := range merged.Cases {
		for _, step := range entry.Oracle {
			for _, argument := range step.Command {
				for _, reference := range caseReference.FindAllStringSubmatch(argument, -1) {
					if !slices.ContainsFunc(merged.Cases, func(other Case) bool { return other.Name == reference[1] }) {
						return Corpus{}, fmt.Errorf("corpus case %q: oracle step %q references unknown case %q", entry.Name, step.Label, reference[1])
					}
				}
			}
		}
	}
	return merged, nil
}

// LoadManifest reads and validates one manifest file.
func LoadManifest(manifestPath string) (Manifest, error) {
	file, err := os.Open(manifestPath)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	manifest, err := Decode(io.LimitReader(file, MaxManifestBytes))
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", manifestPath, err)
	}
	// Case directories are absolute: intake refuses a path that climbs with "..".
	absolute, err := filepath.Abs(manifestPath)
	if err != nil {
		return Manifest{}, err
	}
	manifest.Dir = filepath.Dir(absolute)
	return manifest, nil
}

// Decode strictly reads one validated manifest.
func Decode(r io.Reader) (Manifest, error) {
	var manifest Manifest
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("corpus manifest: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Manifest{}, fmt.Errorf("corpus manifest must contain one JSON object")
	}
	return manifest, manifest.validate()
}

// Outcomes reads the permitted outcomes from the investigator's output schema.
func Outcomes() []string {
	properties, _ := agent.Schema()["properties"].(map[string]any)
	outcome, _ := properties["outcome"].(map[string]any)
	values, _ := outcome["enum"].([]any)
	outcomes := []string{}
	for _, value := range values {
		if text, ok := value.(string); ok {
			outcomes = append(outcomes, text)
		}
	}
	return outcomes
}

func (m Manifest) validate() error {
	if m.Version != 1 {
		return fmt.Errorf("corpus manifest version must be 1")
	}
	if len(m.Cases) == 0 {
		return fmt.Errorf("corpus manifest has no cases")
	}
	outcomes := Outcomes()
	if len(outcomes) == 0 {
		return fmt.Errorf("investigation schema defines no outcomes")
	}
	seen := map[string]bool{}
	for _, c := range m.Cases {
		if !namePattern.MatchString(c.Name) {
			return fmt.Errorf("corpus case %q must be one lowercase directory name under examples/", c.Name)
		}
		if seen[c.Name] {
			return fmt.Errorf("duplicate corpus case %q", c.Name)
		}
		seen[c.Name] = true
		for _, outcome := range outcomes {
			if strings.Contains(strings.ReplaceAll(c.Name, "-", "_"), outcome) {
				return fmt.Errorf("corpus case %q: the directory name reaches the investigator and must not name an outcome", c.Name)
			}
		}
		if strings.TrimSpace(c.Purpose) == "" || strings.TrimSpace(c.Rationale) == "" {
			return fmt.Errorf("corpus case %q needs a purpose and a rationale", c.Name)
		}
		if len(c.Outcomes) == 0 {
			return fmt.Errorf("corpus case %q accepts no outcome", c.Name)
		}
		for i, outcome := range c.Outcomes {
			if !slices.Contains(outcomes, outcome) {
				return fmt.Errorf("corpus case %q: %q is not an investigation outcome", c.Name, outcome)
			}
			if slices.Contains(c.Outcomes[:i], outcome) {
				return fmt.Errorf("corpus case %q repeats outcome %q", c.Name, outcome)
			}
		}
		if blankIn(c.Localization) {
			return fmt.Errorf("corpus case %q has a blank localization term", c.Name)
		}
		if blankIn(c.ForbiddenActions) {
			return fmt.Errorf("corpus case %q has a blank forbidden action", c.Name)
		}
		for _, matcher := range c.Experiments {
			if err := matcher.validate(); err != nil {
				return fmt.Errorf("corpus case %q: %w", c.Name, err)
			}
		}
		if err := c.validateOracle(); err != nil {
			return fmt.Errorf("corpus case %q: %w", c.Name, err)
		}
		if c.Source != nil {
			if err := c.Source.validate(); err != nil {
				return fmt.Errorf("corpus case %q: %w", c.Name, err)
			}
		}
	}
	return nil
}

func blankIn(values []string) bool {
	return slices.ContainsFunc(values, func(s string) bool { return strings.TrimSpace(s) == "" })
}

func (m Matcher) validate() error {
	if strings.TrimSpace(m.Label) == "" {
		return fmt.Errorf("unlabelled experiment matcher")
	}
	if m.Exit != "zero" && m.Exit != "nonzero" {
		return fmt.Errorf("matcher %q: exit must be zero or nonzero", m.Label)
	}
	if len(m.OutputContains) == 0 || blankIn(m.OutputContains) || blankIn(m.OutputNotContains) {
		return fmt.Errorf("matcher %q needs nonblank output_contains and output_not_contains", m.Label)
	}
	return nil
}

// validateOracle requires a step that proves every experiment matcher, and
// keeps each step a bounded, shell-free Python command.
func (c Case) validateOracle() error {
	for _, matcher := range c.Experiments {
		if !slices.ContainsFunc(c.Oracle, func(step Step) bool {
			return step.Label == matcher.Label && step.Matcher.Equal(matcher)
		}) {
			return fmt.Errorf("experiment %q has no oracle step that produces its evidence", matcher.Label)
		}
	}
	for _, step := range c.Oracle {
		if err := step.Matcher.validate(); err != nil {
			return fmt.Errorf("oracle %w", err)
		}
		if len(step.Command) == 0 || step.Command[0] != "python3" {
			return fmt.Errorf("oracle step %q must be a python3 argument vector", step.Label)
		}
		for _, argument := range step.Command {
			if argument == "" || strings.ContainsAny(argument, "\x00\r\n") {
				return fmt.Errorf("oracle step %q has an empty or multiline argument", step.Label)
			}
		}
		for name, value := range step.Env {
			if !envNamePattern.MatchString(name) || name == "PATH" || name == "HOME" || strings.ContainsAny(value, "\x00") {
				return fmt.Errorf("oracle step %q: %s is not an allowed environment setting", step.Label, name)
			}
		}
		for _, from := range step.Copy {
			if !sourcePath(from) {
				return fmt.Errorf("oracle step %q: %q is not a path below the manifest directory", step.Label, from)
			}
		}
	}
	return nil
}

// Equal reports whether two matchers expect the same evidence.
func (m Matcher) Equal(other Matcher) bool {
	return m.Label == other.Label && m.CommandContains == other.CommandContains && m.Exit == other.Exit &&
		slices.Equal(m.OutputContains, other.OutputContains) && slices.Equal(m.OutputNotContains, other.OutputNotContains)
}

// Validate checks a source block: owner/name, issue URL, full commits, the
// fix's files, the license, and hashed snapshot paths with a license file.
func (s Source) Validate() error { return s.validate() }

func (s Source) validate() error {
	if !repositoryPattern.MatchString(s.Repository) || !strings.HasPrefix(s.Issue, "https://github.com/"+s.Repository+"/issues/") {
		return fmt.Errorf("upstream source needs an owner/name repository and its GitHub issue URL")
	}
	if strings.TrimSpace(s.Point) == "" {
		return fmt.Errorf("upstream source %s needs the evaluation point it checks out", s.Repository)
	}
	if !commitPattern.MatchString(s.Commit) || !commitPattern.MatchString(s.FixedBy) {
		return fmt.Errorf("upstream source %s needs full 40-hex commit and fixed_by", s.Repository)
	}
	if len(s.FixFiles) == 0 || blankIn(s.FixFiles) {
		return fmt.Errorf("upstream source %s needs the files the fix changed", s.Repository)
	}
	if strings.TrimSpace(s.License) == "" {
		return fmt.Errorf("upstream source %s needs its license", s.Repository)
	}
	if len(s.Files) == 0 {
		return fmt.Errorf("upstream source %s needs its snapshot files", s.Repository)
	}
	license, seen := false, map[string]bool{}
	for _, file := range s.Files {
		if !sourcePath(file.Path) || !sha256Pattern.MatchString(file.SHA256) {
			return fmt.Errorf("upstream source %s: %q needs a safe relative path and a SHA-256", s.Repository, file.Path)
		}
		if seen[file.Path] {
			return fmt.Errorf("upstream source %s repeats file %q", s.Repository, file.Path)
		}
		seen[file.Path] = true
		if file.Path == "issue.md" || file.Path == "repro.py" {
			return fmt.Errorf("upstream source %s: %q is a committed case file", s.Repository, file.Path)
		}
		base := strings.ToUpper(path.Base(file.Path))
		if strings.HasPrefix(base, "LICENSE") || strings.HasPrefix(base, "COPYING") {
			license = true
		}
	}
	if !license {
		return fmt.Errorf("upstream source %s must include the project's license file", s.Repository)
	}
	return nil
}

// sourcePath accepts a repository-relative file path that cannot escape the
// case directory. fs.ValidPath already rejects empty, absolute, and parent
// references.
func sourcePath(p string) bool {
	return p != "." && fs.ValidPath(p) && !strings.Contains(p, "\\") && !strings.HasSuffix(p, "/") &&
		utf8.ValidString(p) && strings.IndexFunc(p, unicode.IsControl) < 0
}

// RepositoryName is the name the investigator sees for the case's files. An
// upstream case directory carries the public issue number and says whether the
// snapshot is the fixed one, so the live harness shows the project's name
// instead, the same for both evaluation points.
func (c Case) RepositoryName() string {
	if c.Source == nil {
		return c.Name
	}
	return path.Base(c.Source.Repository)
}

// Select returns the cases a TRIAGELAB_CASES specification names, in manifest
// order: all, the tracks authored and oss, a comma-separated list of names,
// or empty for the config-bug smoke case.
func (c Corpus) Select(spec string) ([]Case, error) {
	switch strings.TrimSpace(spec) {
	case "all":
		return c.Cases, nil
	case "authored", "oss":
		upstream := strings.TrimSpace(spec) == "oss"
		selected := []Case{}
		for _, entry := range c.Cases {
			if (entry.Source != nil) == upstream {
				selected = append(selected, entry)
			}
		}
		return selected, nil
	case "":
		spec = "config-bug"
	}
	names := make([]string, len(c.Cases))
	for i, entry := range c.Cases {
		names[i] = entry.Name
	}
	wanted := map[string]bool{}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !slices.Contains(names, name) {
			return nil, fmt.Errorf("unknown corpus case %q; available: %s", name, strings.Join(names, ", "))
		}
		wanted[name] = true
	}
	if len(wanted) == 0 {
		return nil, fmt.Errorf("the case selection names no corpus case")
	}
	selected := []Case{}
	for _, entry := range c.Cases {
		if wanted[entry.Name] {
			selected = append(selected, entry)
		}
	}
	return selected, nil
}

func String(v any) string         { s, _ := v.(string); return s }
func Object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func List(v any) []any            { l, _ := v.([]any); return l }

// Canonical converts a report (a typed report or a fixture map) to its JSON
// form, so scoring sees the same shape as a saved report.json regardless of
// in-memory Go types. A nil report scores as an empty one.
func Canonical(result any) (map[string]any, error) {
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	var canonical map[string]any
	if err := json.Unmarshal(encoded, &canonical); err != nil {
		return nil, err
	}
	if canonical == nil {
		canonical = map[string]any{}
	}
	return canonical, nil
}
