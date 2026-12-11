package investigation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/kagent"
)

type SnapshotFetcher interface {
	Fetch(context.Context, []coderepo.Entry, []coderepo.Selection) ([]coderepo.Snapshot, error)
}

// RepositoryPlan binds user selections at intake and rechecks the private
// registry at execution, including after waiting in the workspace queue.
type RepositoryPlan struct {
	root       string
	selections []coderepo.Selection
	fetcher    SnapshotFetcher
}

// SelectRepositories annotates the queued case and selects the operator's search
// template. The empty selection does not access the registry or GitHub.
func SelectRepositories(c *casefile.Case, config *Config, output string, selections []coderepo.Selection, fetcher SnapshotFetcher) (*RepositoryPlan, error) {
	if len(selections) == 0 {
		return nil, nil
	}
	if config.RepositoryTemplate == "" {
		return nil, errors.New("configure repository_template to enable built-in code search")
	}
	for _, file := range c.Attachments {
		first, _, _ := strings.Cut(file.Path, "/")
		if first == "repos" || first == ".triagelab" {
			return nil, errors.New("repos and .triagelab are reserved paths for repository-enabled runs")
		}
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
				c.Repositories = append(c.Repositories, casefile.Repository{Repository: entry.Repository.Repository, Ref: selection.Ref, Role: selection.Role})
				break
			}
		}
	}
	config.Template = config.RepositoryTemplate
	return &RepositoryPlan{root: root, selections: selections, fetcher: fetcher}, nil
}

func (i *Investigator) fetchRepositories(ctx context.Context, planned []casefile.Repository) ([]coderepo.Snapshot, error) {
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
	return p.fetcher.Fetch(ctx, entries, p.selections)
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

func (i *Investigator) stageRepositories(ctx context.Context, sandbox string, snapshots []coderepo.Snapshot) error {
	if len(snapshots) == 0 {
		return nil
	}
	type manifestFile struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	type manifestRepo struct {
		Repository string         `json:"repository"`
		Commit     string         `json:"commit"`
		Files      []manifestFile `json:"files"`
	}
	manifest := struct {
		Repositories []manifestRepo `json:"repositories"`
	}{}
	for _, snapshot := range snapshots {
		meta := snapshot.Metadata
		entry := manifestRepo{Repository: meta.Repository, Commit: meta.Commit, Files: []manifestFile{}}
		for _, file := range snapshot.Files {
			if err := i.uploadFile(ctx, sandbox, path.Join(meta.WorkspacePath, file.Path), file.Content, 0444); err != nil {
				return err
			}
			entry.Files = append(entry.Files, manifestFile{file.Path, file.SHA256})
		}
		manifest.Repositories = append(manifest.Repositories, entry)
	}
	// Keep even long HTML-like filenames within the helper's manifest byte limit.
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(manifest); err != nil {
		return err
	}
	return i.uploadFile(ctx, sandbox, "/data/workspace/.triagelab/repositories.json", body.Bytes(), 0444)
}

// A guest can create aliases to source files. On repository-enabled runs,
// summarize every direct file read. Commands, process output and the model's
// own interpretation are still evidence and may independently quote source.
func summarizeFileReads(calls []kagent.ToolCall) {
	for index, call := range calls {
		if call.Name != "read_sandbox_file" || call.Pending || call.Response == nil {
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
