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

func TestManifestEmitsCodeSearchMCPServerWithoutOverridingSandbox(t *testing.T) {
	var out, errout bytes.Buffer
	image := "ghcr.io/bondrenai/triagelab@sha256:" + strings.Repeat("a", 64)
	if code := run(t.Context(), []string{"manifest", "--code-search-image", image, "--code-search-secret", "github-code-search"}, &out, &errout); code != 0 {
		t.Fatal(errout.String())
	}
	var manifest struct {
		Items []struct {
			APIVersion string
			Kind       string
			Metadata   struct{ Name string }
			Spec       map[string]any
		}
	}
	if err := json.Unmarshal(out.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	sandboxCount := 0
	foundMCP, foundRemote, foundAgentBinding, foundNetPol := false, false, false, false
	for _, item := range manifest.Items {
		switch item.Kind {
		case "SandboxTemplate":
			sandboxCount++
		case "MCPServer":
			if item.APIVersion == "kagent.dev/v1alpha1" && item.Metadata.Name == "triagelab-code-search" {
				deployment, _ := item.Spec["deployment"].(map[string]any)
				spec, _ := json.Marshal(deployment)
				foundMCP = strings.Contains(string(spec), `"secretRefs":[{"name":"github-code-search"}]`) && strings.Contains(string(spec), `"memory":"2Gi"`)
			}
		case "RemoteMCPServer":
			if item.Metadata.Name == "triagelab-code-search" && item.Spec["url"] == "http://triagelab-code-search.kagent.svc.cluster.local:8084/mcp" {
				foundRemote = true
			}
		case "NetworkPolicy":
			if item.APIVersion == "networking.k8s.io/v1" && item.Metadata.Name == "triagelab-code-search" {
				spec, _ := json.Marshal(item.Spec)
				foundNetPol = strings.Contains(string(spec), `"policyTypes":["Ingress"]`) &&
					strings.Contains(string(spec), `"port":8084`) &&
					strings.Contains(string(spec), `"app.kubernetes.io/managed-by":"kmcp"`) &&
					strings.Contains(string(spec), `"app.kubernetes.io/name":"triagelab-code-search"`) &&
					strings.Contains(string(spec), `"app.kubernetes.io/component":"controller"`) &&
					strings.Contains(string(spec), `"kubernetes.io/metadata.name":"ate-system"`) &&
					strings.Contains(string(spec), `"app":"atenet-egress"`) &&
					!strings.Contains(string(spec), `"egress"`)
			}
		case "AgentTemplate":
			if strings.Contains(out.String(), `"search_code"`) && strings.Contains(out.String(), `"triagelab-code-search"`) {
				foundAgentBinding = true
			}
		}
	}
	if sandboxCount != 1 || !foundMCP || !foundRemote || !foundAgentBinding || !foundNetPol {
		t.Fatalf("unexpected manifest: sandboxes=%d mcp=%v remote=%v binding=%v netpol=%v", sandboxCount, foundMCP, foundRemote, foundAgentBinding, foundNetPol)
	}
}

func TestManifestOmitsCodeSearchNetworkPolicyWhenUnset(t *testing.T) {
	var out, errout bytes.Buffer
	if code := run(t.Context(), []string{"manifest"}, &out, &errout); code != 0 {
		t.Fatal(errout.String())
	}
	var manifest struct {
		Items []struct {
			Kind string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	for _, item := range manifest.Items {
		if item.Kind == "NetworkPolicy" || item.Kind == "MCPServer" {
			t.Fatalf("unexpected %s without --code-search-image", item.Kind)
		}
	}
}

func TestManifestRefusesACodeSearchSecretItCannotAttach(t *testing.T) {
	image := "ghcr.io/bondrenai/triagelab@sha256:" + strings.Repeat("a", 64)
	for _, args := range [][]string{
		{"manifest", "--code-search-secret", "github-code-search"},
		{"manifest", "--code-search-image", image, "--code-search-secret", "Not A Secret"},
	} {
		var out, errout bytes.Buffer
		if code := run(t.Context(), args, &out, &errout); code != 2 || out.Len() != 0 {
			t.Errorf("%v -> %d %s", args, code, errout.String())
		}
	}
}

func TestMCPManifestCommandRendersDeployedMCPServer(t *testing.T) {
	dir := t.TempDir()
	defFile := filepath.Join(dir, "mcp.json")
	image := "ghcr.io/example/my-tools@sha256:" + strings.Repeat("b", 64)
	if err := os.WriteFile(defFile, []byte(`{"name":"my-tools","deployment":{"image":"`+image+`","port":8080,"path":"/mcp"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errout bytes.Buffer
	if code := run(t.Context(), []string{"mcp-manifest", "--definition", defFile, "--namespace", "custom"}, &out, &errout); code != 0 {
		t.Fatalf("mcp-manifest failed: %d %s", code, errout.String())
	}
	if !strings.Contains(out.String(), `"kind": "MCPServer"`) ||
		!strings.Contains(out.String(), `"http://my-tools.custom.svc.cluster.local:8080/mcp"`) {
		t.Fatalf("unexpected mcp-manifest output: %s", out.String())
	}
}
