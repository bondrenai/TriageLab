package investigation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/kagent"
)

type snapshotFixture struct{ calls int }

func (f *snapshotFixture) Fetch(_ context.Context, entries []coderepo.Entry, selected []coderepo.Selection) ([]coderepo.Snapshot, error) {
	f.calls++
	data := []byte("fixture-private-source")
	name := entries[0].Repository.Repository
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	return []coderepo.Snapshot{{Metadata: casefile.Repository{Repository: name, Ref: selected[0].Ref, Role: selected[0].Role, Commit: strings.Repeat("a", 40), WorkspacePath: "/data/workspace/repos/" + name, FileCount: 1},
		Files: []coderepo.File{{Path: "client.go", SHA256: hash, Content: data}}}}, nil
}

func TestRunStagesPinnedRepositoryAndKeepsSourceOutOfIntakeReport(t *testing.T) {
	c := casefile.Case{ID: "case", Description: "Double charge"}
	config := fixtureConfig()
	config.RepositoryTemplate = "triagelab-code-search"
	root := t.TempDir()
	entries := []coderepo.Entry{{Repository: coderepo.Repository{ID: "feedface", Repository: "acme/payments"}, Token: "private-repository-token"}}
	if err := coderepo.Save(filepath.Join(root, ".repos"), entries); err != nil {
		t.Fatal(err)
	}
	fetcher := &snapshotFixture{}
	selected := []coderepo.Selection{{ID: "feedface", Ref: "v2", Role: "Payment SDK"}}
	plan, err := SelectRepositories(&c, &config, root, selected, fetcher)
	if err != nil {
		t.Fatal(err)
	}
	backend := newFixture()
	runner := Investigator{Client: backend, Config: config, RepositoryPlan: plan}
	dir := filepath.Join(root, c.ID)
	result, err := runner.Run(t.Context(), c, dir)
	if err != nil {
		t.Fatal(err)
	}
	if fetcher.calls != 1 || result.SandboxTemplate != "triagelab-code-search" || len(result.Case.Repositories) != 1 || result.Case.Repositories[0].Commit != strings.Repeat("a", 40) {
		t.Fatalf("repository provenance: %+v", result.Case.Repositories)
	}
	uploaded := map[string]string{}
	for _, call := range backend.calls {
		switch call.name {
		case "write_sandbox_file":
			text, err := base64.StdEncoding.DecodeString(str(call.args["data_base64"]))
			if err != nil {
				t.Fatal(err)
			}
			uploaded[str(call.args["path"])] = string(text)
		case "invoke_agent":
			message := str(call.args["message"])
			if !strings.Contains(message, `"repository_search":true`) || !strings.Contains(message, "Payment SDK") || strings.Contains(message, "fixture-private-source") {
				t.Fatal("incorrect repository prompt")
			}
		}
	}
	if uploaded["/data/workspace/repos/acme/payments/client.go"] != "fixture-private-source" {
		t.Fatal("missing staged source")
	}
	var inventory struct {
		Repositories []struct {
			Repository, Commit string
			Files              []struct{ Path, SHA256 string }
		}
	}
	if err := json.Unmarshal([]byte(uploaded["/data/workspace/.triagelab/repositories.json"]), &inventory); err != nil {
		t.Fatal(err)
	}
	files := inventory.Repositories
	if len(files) != 1 || files[0].Commit != result.Case.Repositories[0].Commit || len(files[0].Files) != 1 || files[0].Files[0].Path != "client.go" || files[0].Files[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-private-source"))) {
		t.Fatal("incorrect search manifest")
	}
	for _, name := range []string{"report.json", "report.md", "lifecycle.json"} {
		blob, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(blob), "fixture-private-source") || strings.Contains(string(blob), entries[0].Token) {
			t.Fatalf("private material in %s", name)
		}
	}
	state, err := LoadState(dir)
	if err != nil || !state.RepositorySearch {
		t.Fatal("lost retained repository selection", err)
	}
}

func TestRepositoryPlanHonorsRevocationAndProtectsStagingPaths(t *testing.T) {
	root := t.TempDir()
	registry := filepath.Join(root, ".repos")
	if err := coderepo.Save(registry, []coderepo.Entry{{Repository: coderepo.Repository{ID: "feedface", Repository: "acme/service"}}}); err != nil {
		t.Fatal(err)
	}
	config := fixtureConfig()
	config.RepositoryTemplate = "search"
	selection := []coderepo.Selection{{ID: "feedface"}}
	for _, name := range []string{"repos", "repos/acme/service/main.go", ".triagelab/repositories.json"} {
		c := casefile.Case{Attachments: []casefile.Attachment{{Path: name}}}
		if _, err := SelectRepositories(&c, &config, root, selection, nil); err == nil {
			t.Fatalf("allowed reserved input %q", name)
		}
	}
	c := casefile.Case{ID: "case"}
	fetcher := &snapshotFixture{}
	plan, err := SelectRepositories(&c, &config, root, selection, fetcher)
	if err != nil {
		t.Fatal(err)
	}
	if err := coderepo.Save(registry, nil); err != nil {
		t.Fatal(err)
	}
	backend := newFixture()
	runner := Investigator{Client: backend, Config: config, RepositoryPlan: plan}
	result, err := runner.Run(t.Context(), c, filepath.Join(root, c.ID))
	if err == nil || result == nil || result.Status != StatusError || fetcher.calls != 0 || backend.callCount("create_sandbox") != 0 {
		t.Fatalf("revoked queued selection: %v, %+v", err, result)
	}
}

func TestRepositoryReadSummaryKeepsPathAndResponseDigest(t *testing.T) {
	reply := map[string]any{"output": "untrusted source bytes"}
	body, _ := json.Marshal(reply)
	calls := []kagent.ToolCall{
		{Name: "read_sandbox_file", Args: map[string]any{"path": "/data/workspace/alias.go"}, Response: reply},
		{Name: "start_sandbox_process", Response: map[string]any{"output": "evidence"}},
		{Name: "read_sandbox_file", Pending: true},
	}
	summarizeFileReads(calls)
	if calls[0].Response["response_sha256"] != fmt.Sprintf("%x", sha256.Sum256(body)) || calls[0].Response["response_bytes"] != len(body) || calls[0].Response["output"] != nil || calls[0].Args["path"] != "/data/workspace/alias.go" || calls[1].Response["output"] != "evidence" || calls[2].Response != nil {
		t.Fatalf("wrong projected calls: %+v", calls)
	}
}
