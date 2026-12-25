// Package agent contains trusted configuration installed into kagent, not an agent framework.
package agent

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
)

//go:embed prompt.txt schema.json resources.json
var assets embed.FS

// PromptSHA256 and SchemaSHA256 are hex SHA-256 digests of the investigator
// prompt and output schema files embedded in this binary. They identify this
// build's definitions only; a deployed Agent may have been rendered by another build.
func PromptSHA256() string { return embeddedDigest("prompt.txt") }
func SchemaSHA256() string { return embeddedDigest("schema.json") }

func embeddedDigest(name string) string {
	data, err := assets.ReadFile(name)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func Prompt() string { data, _ := assets.ReadFile("prompt.txt"); return string(data) }
func Schema() map[string]any {
	data, _ := assets.ReadFile("schema.json")
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		panic(err)
	}
	return value
}

var digestImage = regexp.MustCompile(`^[^\s@]+@sha256:[a-f0-9]{64}$`)

// CodeSearchTools returns the MCP tool names exposed by the first-party
// triagelab-code-search MCPServer.
func CodeSearchTools() []string {
	return []string{"search_code", "find_files", "read_code"}
}

// Manifest renders reviewed v1alpha3 objects (and optional kmcp v1alpha1
// MCPServer for code search, reading private repositories with the tokens in
// codeSearchSecret). It has no cluster side effects.
func Manifest(image, codeSearchImage, codeSearchSecret string) ([]byte, error) {
	if codeSearchSecret != "" && codeSearchImage == "" {
		return nil, fmt.Errorf("a code-search Secret needs a code-search image")
	}
	if image != "" && !digestImage.MatchString(image) || codeSearchImage != "" && !digestImage.MatchString(codeSearchImage) {
		return nil, fmt.Errorf("workload image must be pinned by SHA-256 digest")
	}
	data, _ := assets.ReadFile("resources.json")
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	namespace := "kagent"
	for _, raw := range value["items"].([]any) {
		item := raw.(map[string]any)
		spec, _ := item["spec"].(map[string]any)
		switch item["kind"] {
		case "AgentTemplate":
			spec["systemPrompt"] = Prompt()
			spec["outputSchema"] = Schema()
			tools := []map[string]any{mcpBinding("triagelab-sandbox-api", sandboxTools)}
			if codeSearchImage != "" {
				tools = append(tools, mcpBinding("triagelab-code-search", CodeSearchTools()))
			}
			spec["tools"] = tools
		case "SandboxTemplate":
			if image != "" {
				spec["workload"].(map[string]any)["image"] = image
			}
		}
	}
	if codeSearchImage != "" {
		const (
			codeSearchName = "triagelab-code-search"
			codeSearchPort = 8084
		)
		var secrets []string
		if codeSearchSecret != "" {
			secrets = []string{codeSearchSecret}
		}
		mcpSpec, remoteSpec, err := (MCPDeployment{
			Image:     codeSearchImage,
			Transport: "http",
			Port:      codeSearchPort,
			Path:      "/mcp",
			Command:   "/usr/local/bin/triagelab",
			Args:      []string{"code-search-mcp", "--config", "/configmaps/triagelab-code-search-repos/repositories.json", "--listen", ":8084", "--cache", "/tmp/triagelab-code-search"},
			// A large repository's postings take a few hundred MiB and several
			// indexes stay ready. Go collects before the container limit.
			Memory:        "2Gi",
			Env:           map[string]string{"GOMEMLIMIT": "1800MiB"},
			SecretRefs:    secrets,
			ConfigMapRefs: []string{"triagelab-code-search-repos"},
			Timeout:       "60s",
		}).specs(namespace, codeSearchName)
		if err != nil {
			return nil, err
		}
		items := value["items"].([]any)
		items = append(items,
			kmcpResource(namespace, "MCPServer", codeSearchName, mcpSpec),
			resource(namespace, "RemoteMCPServer", codeSearchName, remoteSpec),
			codeSearchNetworkPolicy(namespace, codeSearchName, codeSearchPort),
		)
		value["items"] = items
	}
	return json.MarshalIndent(value, "", "  ")
}

// codeSearchNetworkPolicy restricts ingress on the unauthenticated code-search
// MCP endpoint to the two verified kagent 1.0.0 callers: the kagent controller
// (RemoteMCPServer tool discovery) in the same namespace and Substrate's
// atenet-egress gateway (Actor runtime tool calls) in ate-system. The
// podSelector matches kmcp v0.4.0's default MCPServer pod labels.
//
// Egress is intentionally unrestricted because the server fetches GitHub API
// metadata and archives over HTTPS and resolves DNS; an unverified egress rule
// could break non-default cluster resolvers or rotating GitHub endpoints.
// Enforcement requires a CNI that implements Kubernetes NetworkPolicy.
func codeSearchNetworkPolicy(namespace, name string, port int) map[string]any {
	return map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   map[string]string{"name": name, "namespace": namespace},
		"spec": map[string]any{
			"podSelector": map[string]any{
				"matchLabels": map[string]string{
					"app.kubernetes.io/name":       name,
					"app.kubernetes.io/instance":   name,
					"app.kubernetes.io/managed-by": "kmcp",
				},
			},
			"policyTypes": []string{"Ingress"},
			"ingress": []map[string]any{{
				"from": []map[string]any{
					{
						"podSelector": map[string]any{
							"matchLabels": map[string]string{
								"app.kubernetes.io/component": "controller",
								"app.kubernetes.io/instance":  "kagent",
								"app.kubernetes.io/name":      "kagent",
							},
						},
					},
					{
						"namespaceSelector": map[string]any{
							"matchLabels": map[string]string{
								"kubernetes.io/metadata.name": "ate-system",
							},
						},
						"podSelector": map[string]any{
							"matchLabels": map[string]string{
								"app": "atenet-egress",
							},
						},
					},
				},
				"ports": []map[string]any{{
					"protocol": "TCP",
					"port":     port,
				}},
			}},
		},
	}
}
