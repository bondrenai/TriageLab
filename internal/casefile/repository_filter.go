package casefile

import (
	"io/fs"
	"path"
	"slices"
	"strings"
)

// RepositoryFilter applies the local repository intake policy to a validated
// slash-separated archive path. Archive entries never touch the host disk. A
// commit can track source in a directory such as build, which local intake
// always skips, so an include pattern that names the directory selects it.
type RepositoryFilter struct {
	include []string
	exclude []string
}

func NewRepositoryFilter(opts IngestOptions) (RepositoryFilter, error) {
	include, err := validateGlobPatterns("include", opts.Include)
	if err != nil {
		return RepositoryFilter{}, err
	}
	exclude, err := validateGlobPatterns("exclude", opts.Exclude)
	return RepositoryFilter{include, exclude}, err
}

func (f RepositoryFilter) AcceptFile(name string) bool {
	if name == "." || !fs.ValidPath(name) || credentialName(path.Base(name)) || matchesAnyGlob(f.exclude, name) {
		return false
	}
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		base := path.Base(dir)
		if excludedDirectories[base] && (base == ".git" || !f.includesDirectory(base, name)) || credentialDirectories[strings.ToLower(base)] || matchesAnyGlob(f.exclude, dir) {
			return false
		}
	}
	return len(f.include) == 0 || matchesAnyGlob(f.include, name)
}

// includesDirectory reports whether an include pattern that matches name spells
// out the directory base. A wildcard alone does not select an excluded one.
func (f RepositoryFilter) includesDirectory(base, name string) bool {
	return slices.ContainsFunc(f.include, func(pattern string) bool {
		return slices.Contains(strings.Split(pattern, "/"), base) && matchGlob(pattern, name)
	})
}

// PotentialCredential uses the same credential shapes as local input screening.
func PotentialCredential(data []byte) bool { return secretContent(data) }

// Glob compiles one repository-relative pattern with the same syntax as the
// include and exclude filters.
func Glob(pattern string) (func(name string) bool, error) {
	patterns, err := validateGlobPatterns("path", []string{pattern})
	if err != nil {
		return nil, err
	}
	return func(name string) bool { return matchesAnyGlob(patterns, name) }, nil
}
