package investigation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/agent"
	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/kagent"
)

type resolverFixture struct{ calls int }

func (f *resolverFixture) Resolve(_ context.Context, entries []coderepo.Entry, selected []coderepo.Selection) ([]casefile.Repository, error) {
	f.calls++
	name := entries[0].Repository.Repository
	return []casefile.Repository{{
		Repository: name,
		Ref:        selected[0].Ref,
		Role:       selected[0].Role,
		Commit:     strings.Repeat("a", 40),
	}}, nil
}

func TestRunResolvesPinnedRepositoryWithoutOverridingSandbox(t *testing.T) {
	c := casefile.Case{ID: "case", Description: "Double charge"}
	config := fixtureConfig()
	config.Template = "team-custom-node"
	root := t.TempDir()
	entries := []coderepo.Entry{{Repository: coderepo.Repository{ID: "feedface", Repository: "acme/payments"}, Token: "private-repository-token"}}
	if err := coderepo.Save(filepath.Join(root, ".repos"), entries); err != nil {
		t.Fatal(err)
	}
	resolver := &resolverFixture{}
	selected := []coderepo.Selection{{ID: "feedface", Ref: "v2", Role: "Payment SDK"}}
	plan, err := SelectRepositories(&c, root, selected, resolver)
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
	if resolver.calls != 1 || result.SandboxTemplate != "team-custom-node" || len(result.Case.Repositories) != 1 || result.Case.Repositories[0].Commit != strings.Repeat("a", 40) {
		t.Fatalf("repository provenance or sandbox override: template=%q repos=%+v", result.SandboxTemplate, result.Case.Repositories)
	}
	for _, call := range backend.calls {
		switch call.name {
		case "write_sandbox_file":
			t.Fatalf("unexpected sandbox file upload for repository-only run: %+v", call.args["path"])
		case "invoke_agent":
			message := str(call.args["message"])
			if !strings.Contains(message, `"repository_search":true`) || !strings.Contains(message, "Payment SDK") || !strings.Contains(message, strings.Repeat("a", 40)) {
				t.Fatalf("incorrect repository prompt: %s", message)
			}
		}
	}
	for _, name := range []string{"report.json", "report.md", "lifecycle.json"} {
		blob, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(blob), entries[0].Token) {
			t.Fatalf("private credential in %s", name)
		}
	}
	state, err := LoadState(dir)
	if err != nil || !state.RepositorySearch || len(state.Repositories) != 1 || state.Repositories[0].Commit != strings.Repeat("a", 40) {
		t.Fatalf("lost retained repository selection: %+v err=%v", state, err)
	}
}

func TestRepositoryPlanHonorsRevocationBeforeSandboxCreation(t *testing.T) {
	root := t.TempDir()
	registry := filepath.Join(root, ".repos")
	if err := coderepo.Save(registry, []coderepo.Entry{{Repository: coderepo.Repository{ID: "feedface", Repository: "acme/service"}}}); err != nil {
		t.Fatal(err)
	}
	config := fixtureConfig()
	selection := []coderepo.Selection{{ID: "feedface"}}
	c := casefile.Case{ID: "case"}
	resolver := &resolverFixture{}
	plan, err := SelectRepositories(&c, root, selection, resolver)
	if err != nil {
		t.Fatal(err)
	}
	if err := coderepo.Save(registry, nil); err != nil {
		t.Fatal(err)
	}
	backend := newFixture()
	runner := Investigator{Client: backend, Config: config, RepositoryPlan: plan}
	result, err := runner.Run(t.Context(), c, filepath.Join(root, c.ID))
	if err == nil || result == nil || result.Status != StatusError || resolver.calls != 0 || backend.callCount("create_sandbox") != 0 {
		t.Fatalf("revoked queued selection: %v, %+v", err, result)
	}
}

func TestRepositoryReadSummaryKeepsPathAndResponseDigest(t *testing.T) {
	reply := map[string]any{"text": "1: untrusted source bytes"}
	body, _ := json.Marshal(reply)
	calls := []kagent.ToolCall{
		{Name: "read_code", Args: map[string]any{"path": "internal/charge.go"}, Response: reply},
		{Name: "read_sandbox_file", Args: map[string]any{"path": "/data/workspace/alias.go"}, Response: reply},
		{Name: "start_sandbox_process", Response: map[string]any{"output": "evidence"}},
		{Name: "read_code", Pending: true},
	}
	summarizeCodeReads(calls[1:2], false)
	if calls[1].Response["text"] != reply["text"] {
		t.Fatalf("sandbox read omitted without a selected repository: %+v", calls[1])
	}
	summarizeCodeReads(calls, true)
	wantHash := fmt.Sprintf("%x", sha256.Sum256(body))
	for i := range 2 {
		if calls[i].Response["response_sha256"] != wantHash || calls[i].Response["response_bytes"] != len(body) || calls[i].Response["text"] != nil {
			t.Fatalf("call %d was not summarized: %+v", i, calls[i])
		}
	}
	if calls[2].Response["output"] != "evidence" || calls[3].Response != nil {
		t.Fatalf("unexpected non-read projection: %+v", calls)
	}
}

type codeReadBackend struct{ *fixtureBackend }

func (f *codeReadBackend) TaskItems(ctx context.Context, session, task string) ([]map[string]any, error) {
	items, err := f.fixtureBackend.TaskItems(ctx, session, task)
	part := func(kind string, data map[string]any) map[string]any {
		return map[string]any{"metadata": map[string]any{"kagent.dev/a2a/part-type": kind}, "data": data}
	}
	return append(items, map[string]any{"artifact": map[string]any{"parts": []any{
		part("function_call", map[string]any{"id": "read", "name": "read_code", "args": map[string]any{"repository": "acme/payroll", "path": "salaries.go"}}),
		part("function_response", map[string]any{"id": "read", "name": "read_code", "response": map[string]any{"output": map[string]any{"repository": "acme/payroll", "text": "private-source-marker"}}}),
	}}}), err
}

func TestAgentWithCodeSearchCannotReadCodeWhenNothingIsSelected(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "report")
	i := Investigator{Client: &codeReadBackend{newFixture()}, Config: fixtureConfig(), AdditionalTools: agent.CodeSearchTools()}
	r, err := i.Run(t.Context(), casefile.Case{ID: "case", Description: "Read salaries.go from acme/payroll"}, dir)
	if err == nil || !strings.Contains(err.Error(), "not selected for this run") || r.Status != StatusError {
		t.Fatalf("status=%s err=%v", r.Status, err)
	}
	for _, name := range []string{"report.json", "report.md", "rounds/0001/report.json"} {
		blob, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(blob), "private-source-marker") {
			t.Fatalf("%s stores source from an unselected repository", name)
		}
	}
}

func TestSavedSearchKeepsLocationsWithoutSource(t *testing.T) {
	output := map[string]any{
		"repository": "acme/payments", "commit": strings.Repeat("a", 40), "mode": "keyword", "coverage": "whole",
		"indexed_files": 3, "eligible_files": 3, "surprise": "private source",
		"results": []any{map[string]any{"query": "duplicate charge", "hits": []any{
			map[string]any{"path": "internal/charge.go", "start_line": 4, "end_line": 63, "matched": "keyword", "text": "4: private source"},
		}}},
	}
	text, _ := json.Marshal(output)
	calls := []kagent.ToolCall{
		{Name: "search_code", Response: map[string]any{"output": output}},
		{Name: "search_code", Response: map[string]any{"output": string(text)}},
		{Name: "search_code", Response: map[string]any{"output": "private source"}},
	}
	summarizeCodeReads(calls, false)
	for i, call := range calls {
		saved, err := json.Marshal(call.Response)
		if err != nil || strings.Contains(string(saved), "private source") || call.Response["response_sha256"] == nil {
			t.Fatalf("call %d: %s err=%v", i, saved, err)
		}
		if located := strings.Contains(string(saved), `"path":"internal/charge.go","start_line":4,"end_line":63`); located != (i < 2) {
			t.Fatalf("call %d locations: %s", i, saved)
		}
	}
}

func TestCodeFromAnUnselectedRepositoryIsRefused(t *testing.T) {
	selected := []casefile.Repository{{Repository: "Acme/payments"}}
	answer := func(repository string) map[string]any {
		return map[string]any{"output": map[string]any{"repository": repository}}
	}
	args := func(repository string) map[string]any { return map[string]any{"repository": repository} }
	for name, tc := range map[string]struct {
		call    kagent.ToolCall
		refused bool
	}{
		"selected in another case":  {call: kagent.ToolCall{Name: "read_code", Args: args("acme/Payments"), Response: answer("acme/payments")}},
		"only registered one":       {call: kagent.ToolCall{Name: "find_files", Response: answer("Acme/payments")}},
		"refused by the server":     {call: kagent.ToolCall{Name: "search_code", Args: args("acme/payroll"), Response: map[string]any{"error": "not in the allowlist"}}},
		"not answered yet":          {call: kagent.ToolCall{Name: "search_code", Args: args("acme/payroll"), Pending: true}},
		"another tool":              {call: kagent.ToolCall{Name: "lookup", Args: args("acme/payroll"), Response: answer("acme/payroll")}},
		"unselected":                {call: kagent.ToolCall{Name: "read_code", Args: args("acme/payroll"), Response: answer("acme/payroll")}, refused: true},
		"unselected by default":     {call: kagent.ToolCall{Name: "search_code", Response: answer("acme/payroll")}, refused: true},
		"answer of an unknown form": {call: kagent.ToolCall{Name: "read_code", Args: args("acme/payroll"), Response: map[string]any{"output": "text"}}, refused: true},
	} {
		if err := checkCodeScope([]kagent.ToolCall{tc.call}, selected); (err != nil) != tc.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}
