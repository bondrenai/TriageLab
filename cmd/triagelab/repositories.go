package main

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/investigation"
)

func selectCLIRepositories(opts *runOptions, c *casefile.Case, config *investigation.Config) (*investigation.RepositoryPlan, error) {
	if len(opts.githubRoles) > len(opts.githubRepos) || len(opts.githubRepos) > coderepo.MaxSelections {
		return nil, errors.New("choose up to eight registered repositories and at most one role per repository")
	}
	if len(opts.githubRepos) == 0 {
		return nil, nil
	}
	entries, err := coderepo.Load(filepath.Join(opts.output, ".repos"))
	if err != nil {
		return nil, err
	}
	roles := make(map[string]string)
	for _, value := range opts.githubRoles {
		name, role, ok := strings.Cut(value, "=")
		name = strings.ToLower(name)
		if _, duplicate := roles[name]; !ok || duplicate {
			return nil, errors.New("--github-role must be owner/name=text once per selected repository")
		}
		roles[name] = role
	}
	var selections []coderepo.Selection
	for _, value := range opts.githubRepos {
		name, ref, specified := strings.Cut(value, "@")
		if specified && ref == "" {
			return nil, errors.New("supply a ref after @ or omit @ to use the default branch")
		}
		found := false
		for _, entry := range entries {
			if !strings.EqualFold(entry.Repository.Repository, name) {
				continue
			}
			role, set := roles[strings.ToLower(name)]
			if !set {
				role = entry.DefaultRole
			}
			delete(roles, strings.ToLower(name))
			selections = append(selections, coderepo.Selection{ID: entry.ID, Ref: ref, Role: role})
			found = true
			break
		}
		if !found {
			return nil, errors.New("--github-repo must name a repository registered in this workspace")
		}
	}
	if len(roles) != 0 {
		return nil, errors.New("--github-role names an unselected repository")
	}
	return investigation.SelectRepositories(c, config, opts.output, selections, coderepo.NewClient())
}
