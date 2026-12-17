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

// On repository-enabled runs, summarize direct source-file read tool responses
// so private source bodies are not copied verbatim into saved JSON reports.
func summarizeCodeReads(calls []kagent.ToolCall) {
	for index, call := range calls {
		if (call.Name != "read_code" && call.Name != "read_sandbox_file") || call.Pending || call.Response == nil {
			continue
		}
		body, err := json.Marshal(call.Response)
		if err != nil {
			calls[index].Response = map[string]any{"omitted": true}
			continue
		}
		hash := sha256.Sum256(body)
		calls[index].Response = map[string]any{"omitted": true, "response_bytes": len(body), "response_sha256": hex.EncodeToString(hash[:])}
	}
}
