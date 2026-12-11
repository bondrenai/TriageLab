package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/investigation"
)

func TestGitHubSelectionDryRunUsesWorkspaceRegistry(t *testing.T) {
	dir := t.TempDir()
	config := investigation.DefaultConfig()
	config.RepositoryTemplate = "search"
	body, _ := json.Marshal(config)
	conf := filepath.Join(dir, "config.json")
	if err := os.WriteFile(conf, body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := coderepo.Save(filepath.Join(dir, ".repos"), []coderepo.Entry{{Repository: coderepo.Repository{ID: "feedface", Repository: "acme/Checkout", TokenEnv: "UNCONFIGURED_GITHUB_FIXTURE_TOKEN"}}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args    []string
		success bool
	}{
		{nil, true},
		{[]string{"--github-repo", "Acme/checkout@release/2", "--github-role", "acme/checkout=Payments"}, true},
		{[]string{"--github-repo", "unregistered/repo"}, false},
		{[]string{"--github-repo", "acme/checkout", "--github-role", "acme/other=Unselected"}, false},
		{[]string{"--github-repo", "acme/checkout", "--github-repo", "acme/checkout@v1"}, false},
	} {
		var out, errout bytes.Buffer
		args := append([]string{"investigate", "--config", conf, "--output", dir, "--description", "Double charge", "--dry-run"}, tc.args...)
		code := run(t.Context(), args, &out, &errout)
		if (code == 0) != tc.success {
			t.Errorf("%v -> %d %s", tc.args, code, errout.String())
		}
		if tc.success && len(tc.args) > 0 && !strings.Contains(out.String(), "release/2") {
			t.Errorf("dry-run inventory: %s", out.String())
		}
	}
}

func TestManifestEmitsIndependentSearchTemplate(t *testing.T) {
	var out, errout bytes.Buffer
	image := "registry.example/tools@sha256:" + strings.Repeat("a", 64)
	if code := run(t.Context(), []string{"manifest", "--repository-image", image}, &out, &errout); code != 0 {
		t.Fatal(errout.String())
	}
	var manifest struct {
		Items []struct {
			Kind     string
			Metadata struct{ Name string }
			Spec     struct{ Workload struct{ Image string } }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	templates := map[string]string{}
	for _, item := range manifest.Items {
		if item.Kind == "SandboxTemplate" {
			templates[item.Metadata.Name] = item.Spec.Workload.Image
		}
	}
	if len(templates) != 2 || templates["triagelab-code-search"] != image || templates["triagelab-python"] == image || templates["triagelab-python"] == "" {
		t.Fatal(templates)
	}
}
