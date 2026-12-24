package investigation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bondrenai/TriageLab/internal/agent"
	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/kagent"
)

type RepositoryResolver interface {
	Resolve(context.Context, []coderepo.Entry, []coderepo.Selection) ([]casefile.Repository, error)
}

// RepositoryPlan binds user selections at intake and rechecks the private
// registry at execution, including after waiting in the workspace queue.
type RepositoryPlan struct {
	root       string
	selections []coderepo.Selection
	resolver   RepositoryResolver
}

// SelectRepositories validates repository selections against the workspace
// registry and annotates the queued case without altering the run's sandbox
// template. The empty selection touches neither the registry nor GitHub.
func SelectRepositories(c *casefile.Case, output string, selections []coderepo.Selection, resolver RepositoryResolver) (*RepositoryPlan, error) {
	if len(selections) == 0 {
		return nil, nil
	}
	root := filepath.Join(output, ".repos")
	entries, err := coderepo.Load(root)
	if err != nil {
		return nil, errors.New("could not read the workspace repository registry")
	}
	if err := coderepo.ValidateSelections(entries, selections); err != nil {
		return nil, err
	}
	for _, selection := range selections {
		for _, entry := range entries {
			if entry.ID == selection.ID {
				c.Repositories = append(c.Repositories, casefile.Repository{
					Repository: entry.Repository.Repository,
					Ref:        selection.Ref,
					Role:       selection.Role,
				})
				break
			}
		}
	}
	return &RepositoryPlan{root: root, selections: selections, resolver: resolver}, nil
}

func (i *Investigator) resolveRepositories(ctx context.Context, planned []casefile.Repository) ([]casefile.Repository, error) {
	p := i.RepositoryPlan
	entries, err := coderepo.Load(p.root)
	if err != nil {
		return nil, errors.New("could not read the workspace repository registry")
	}
	if err := coderepo.ValidateSelections(entries, p.selections); err != nil {
		return nil, err
	}
	for index, selection := range p.selections {
		for _, entry := range entries {
			if entry.ID != selection.ID {
				continue
			}
			if entry.Repository.Repository != planned[index].Repository {
				return nil, errors.New("the selected repository changed before the run started")
			}
			credential, err := entry.Credential()
			if err != nil {
				return nil, err
			}
			if credential != "" {
				i.Secrets = append(i.Secrets, credential)
			}
			break
		}
	}
	return p.resolver.Resolve(ctx, entries, p.selections)
}

func (i *Investigator) uploadFile(ctx context.Context, sandbox, filename string, data []byte, mode int) error {
	uploaded, err := i.call(ctx, "write_sandbox_file", map[string]any{
		"sandbox_id": sandbox, "path": filename, "data_base64": base64.StdEncoding.EncodeToString(data), "mode": mode,
	})
	if err != nil {
		return fmt.Errorf("upload file: %w", err)
	}
	if n, ok := integer(uploaded["bytes_written"]); !ok || n != len(data) {
		return errors.New("incomplete sandbox file upload")
	}
	return nil
}

// checkCodeScope refuses a run that got code from a repository its user did not
// select. The code-search server answers for every registered repository, so
// this is where a run's own selection is enforced. A refused call is harmless.
func checkCodeScope(calls []kagent.ToolCall, selected []casefile.Repository) error {
	for _, call := range calls {
		if call.Pending || !slices.Contains(agent.CodeSearchTools(), call.Name) {
			continue
		}
		if _, failed := call.Response["error"]; failed {
			continue
		}
		var answer struct {
			Repository string `json:"repository"`
		}
		if !decodeOutput(call.Response["output"], &answer) || answer.Repository == "" {
			answer.Repository = strings.TrimSpace(str(call.Args["repository"]))
		}
		if !slices.ContainsFunc(selected, func(r casefile.Repository) bool { return strings.EqualFold(r.Repository, answer.Repository) }) {
			return errors.New("investigator read code from a repository that was not selected for this run")
		}
	}
	return nil
}

// decodeOutput reads a tool's structured output, or its JSON text.
func decodeOutput(output, into any) bool {
	text, ok := output.(string)
	if !ok {
		encoded, err := json.Marshal(output)
		if err != nil {
			return false
		}
		text = string(encoded)
	}
	return json.Unmarshal([]byte(text), into) == nil
}

// summarizeCodeReads replaces code-search responses, so private source bodies
// are not copied verbatim into saved JSON reports. A search keeps where it
// looked and what it found, without the excerpts. Repository-enabled runs
// summarize direct sandbox file reads as well.
func summarizeCodeReads(calls []kagent.ToolCall, repositoryRun bool) {
	for index, call := range calls {
		source := call.Name == "read_code" || call.Name == "search_code" || repositoryRun && call.Name == "read_sandbox_file"
		if call.Pending || call.Response == nil || !source {
			continue
		}
		body, err := json.Marshal(call.Response)
		if err != nil {
			calls[index].Response = map[string]any{"omitted": true}
			continue
		}
		hash := sha256.Sum256(body)
		summary := map[string]any{"omitted": true, "response_bytes": len(body), "response_sha256": hex.EncodeToString(hash[:])}
		if call.Name == "search_code" {
			if found := searchLocations(call.Response["output"]); found != nil {
				summary["output"] = found
			}
		}
		calls[index].Response = summary
	}
}

// searchLocations copies only the known, text-free fields of a search result.
// Any other shape yields nil and is reported by its digest alone.
func searchLocations(output any) any {
	type hit struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		Matched   string `json:"matched"`
	}
	var result struct {
		Repository    string `json:"repository"`
		Commit        string `json:"commit"`
		Mode          string `json:"mode"`
		Coverage      string `json:"coverage"`
		IndexedFiles  int    `json:"indexed_files"`
		EligibleFiles int    `json:"eligible_files"`
		Results       []struct {
			Query        string `json:"query"`
			TotalMatches *int   `json:"total_matches,omitempty"`
			Truncated    bool   `json:"truncated,omitempty"`
			Hits         []hit  `json:"hits"`
		} `json:"results"`
	}
	if !decodeOutput(output, &result) || result.Results == nil {
		return nil
	}
	return result
}
