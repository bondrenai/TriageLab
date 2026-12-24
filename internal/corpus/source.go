package corpus

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// SourceState says how much of an upstream case's snapshot is on disk.
type SourceState int

const (
	// SourceAbsent: no snapshot file is present, only committed case files.
	SourceAbsent SourceState = iota
	// SourcePartial: a snapshot file is missing, altered, or unexpected.
	SourcePartial
	// SourceComplete: every pinned file is present with its hash and nothing
	// else is there besides the committed case files.
	SourceComplete
)

func (s SourceState) String() string {
	switch s {
	case SourceAbsent:
		return "not checked out"
	case SourcePartial:
		return "incomplete or altered"
	}
	return "complete"
}

// InspectSource checks an upstream case directory against its pins. Besides
// the pinned files it may hold only the named committed files. The problems
// list names each difference. __pycache__ directories are ignored, as intake
// ignores them.
func InspectSource(dir string, files []SourceFile, committed ...string) (SourceState, []string, error) {
	pinned := map[string]string{}
	for _, file := range files {
		pinned[file.Path] = file.SHA256
	}
	found := map[string]bool{}
	problems := []string{}
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == "__pycache__" && name != dir {
				return fs.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if !entry.Type().IsRegular() {
			problems = append(problems, "not a regular file: "+relative)
			return nil
		}
		if sum, ok := pinned[relative]; ok {
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(data)
			if hex.EncodeToString(digest[:]) != sum {
				problems = append(problems, "differs from its pin: "+relative)
			}
			found[relative] = true
			return nil
		}
		if !slices.Contains(committed, relative) {
			problems = append(problems, "unexpected file: "+relative)
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return SourcePartial, nil, err
	}
	slices.Sort(problems)
	switch {
	case len(problems) > 0:
		return SourcePartial, problems, nil
	case len(found) == 0:
		return SourceAbsent, nil, nil
	case len(found) < len(pinned):
		for path := range pinned {
			if !found[path] {
				problems = append(problems, "missing: "+path)
			}
		}
		return SourcePartial, problems, nil
	}
	return SourceComplete, nil, nil
}

// CheckedOut reports whether a case directory is ready to ingest. An authored
// case always is; an upstream case needs its complete, unaltered snapshot.
func (c Case) CheckedOut() (bool, []string, error) {
	if c.Source == nil {
		return true, nil, nil
	}
	state, problems, err := InspectSource(c.Dir, c.Source.Files, "issue.md", "repro.py")
	if err != nil {
		return false, nil, err
	}
	if state == SourceComplete {
		return true, nil, nil
	}
	return false, append([]string{"upstream snapshot is " + state.String()}, problems...), nil
}
