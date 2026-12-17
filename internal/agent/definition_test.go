package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRuntimeImageAgentKeepsTheInvestigationContract(t *testing.T) {
	data, err := RenderDefinition("kagent", Definition{
		Name: "custom", SystemPrompt: "Prefer DNS checks.",
		Runtime: &RuntimeImage{
			Image:   "registry.example/custom@sha256:" + strings.Repeat("a", 64),
			Command: []string{"/app/agent"}, Args: []string{"--label", "one argument"},
		},
		MCPServers: []MCPServer{
			{Name: "existing-docs", Tools: []string{"lookup"}},
			{Name: "search", URL: "https://search.example/mcp", Protocol: "SSE", Tools: []string{"search_docs"}, SecretName: "mcp-auth", SecretKey: "header"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var bundle struct {
		Items []struct {
			Kind     string
			Metadata map[string]string
			Spec     map[string]any
		}
	}
	if err := json.Unmarshal(data, &bundle); err != nil {
		t.Fatal(err)
	}
	if len(bundle.Items) != 3 || bundle.Items[0].Kind != "RemoteMCPServer" || bundle.Items[1].Kind != "Harness" || bundle.Items[2].Kind != "Agent" {
		t.Fatalf("incorrect resource set: %s", data)
	}
	server := bundle.Items[0]
	auth := server.Spec["headersFrom"].([]any)[0].(map[string]any)
	ref := auth["valueFrom"].(map[string]any)
	if server.Metadata["name"] != "custom-mcp-search" || server.Spec["protocol"] != "SSE" ||
		server.Spec["tokenPassthrough"] != nil || auth["name"] != "Authorization" ||
		ref["type"] != "Secret" || ref["name"] != "mcp-auth" || ref["key"] != "header" {
		t.Fatalf("unexpected MCP server: %v", server)
	}
	harness := bundle.Items[1]
	workload := harness.Spec["workload"].(map[string]any)
	if harness.Spec["byo"] == nil || workload["command"].([]any)[0] != "/app/agent" || workload["args"].([]any)[1] != "one argument" {
		t.Fatalf("unexpected custom harness: %v", harness)
	}
	spec := bundle.Items[2].Spec
	template := spec["template"].(map[string]any)["inline"].(map[string]any)
	prompt := template["systemPrompt"].(string)
	if spec["harnessRef"].(map[string]any)["name"] != "custom-runtime" || template["modelConfig"] != nil || template["outputSchema"] != nil ||
		!strings.Contains(prompt, "Prefer DNS checks.") || !strings.Contains(prompt, "reproduced_process_ids") {
		t.Fatalf("custom agent lost its runtime or report contract: %v", spec)
	}
	tools := template["tools"].([]any)
	for index, name := range []string{"triagelab-sandbox-api", "existing-docs", "custom-mcp-search"} {
		binding := tools[index].(map[string]any)["mcp"].(map[string]any)
		if binding["server"].(map[string]any)["name"] != name || len(binding["tools"].([]any)) == 0 {
			t.Fatalf("incorrect tool binding: %v", binding)
		}
	}
}

func TestDefinitionRejectsInvalidAndOverbroadConfiguration(t *testing.T) {
	for name, change := range map[string]func(*Definition){
		"reserved name":   func(d *Definition) { d.Name = "triagelab-investigator" },
		"missing model":   func(d *Definition) { d.ModelRef = "" },
		"ambiguous model": func(d *Definition) { d.Model = &Model{Provider: "OpenAI", Name: "example"} },
		"unpaired secret": func(d *Definition) {
			d.ModelRef = ""
			d.Model = &Model{Provider: "OpenAI", Name: "example", SecretName: "auth"}
		},
		"tag only":             func(d *Definition) { d.Runtime = &RuntimeImage{Image: "runtime:latest", Command: []string{"/agent"}} },
		"missing command":      func(d *Definition) { d.Runtime = &RuntimeImage{Image: "runtime@sha256:" + strings.Repeat("a", 64)} },
		"credentials in URL":   func(d *Definition) { d.MCPServers[0].URL = "https://user:secret@tools.example/mcp" },
		"all server tools":     func(d *Definition) { d.MCPServers[0].Tools = nil },
		"duplicate tools":      func(d *Definition) { d.MCPServers[0].Tools = []string{"lookup", "lookup"} },
		"spoofed sandbox tool": func(d *Definition) { d.MCPServers[0].Tools = []string{"start_sandbox_process"} },
		"builtin tool":         func(d *Definition) { d.MCPServers[0].Tools = []string{"read_file"} },
		"ambiguous generated server name": func(d *Definition) {
			d.MCPServers[0].Name = "ops-mcp-tools"
			d.MCPServers[0].URL = "https://tools.example/mcp"
		},
		"overlapping server delimiter": func(d *Definition) {
			d.MCPServers[0].Name = "mcp-tools"
			d.MCPServers[0].URL = "https://tools.example/mcp"
		},
		"reserved server": func(d *Definition) { d.MCPServers[0].Name = "triagelab-sandbox-api" },
	} {
		t.Run(name, func(t *testing.T) {
			d := Definition{Name: "example", ModelRef: "triagelab-model", MCPServers: []MCPServer{{Name: "docs", Tools: []string{"lookup"}}}}
			change(&d)
			if _, err := RenderDefinition("kagent", d); err == nil {
				t.Fatal("invalid definition accepted")
			}
		})
	}
}

func TestOpenAIModelRendersRequestedAPIFormat(t *testing.T) {
	definition, err := DecodeDefinition[ModelDefinition](strings.NewReader(
		`{"name":"incident-model","model":{"provider":"OpenAI","name":"gpt-6.1-sol","endpoint":"https://models.example/v1","api_format":"responses"}}`))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := RenderModelDefinition("kagent", definition)
	if err != nil {
		t.Fatal(err)
	}
	var resource struct {
		Spec struct {
			OpenAI map[string]string `json:"openAI"`
		}
	}
	if err := json.Unmarshal(manifest, &resource); err != nil {
		t.Fatal(err)
	}
	if got := resource.Spec.OpenAI; len(got) != 2 || got["apiFormat"] != "responses" || got["baseUrl"] != "https://models.example/v1" {
		t.Fatalf("openAI = %v", got)
	}
}

func TestDeployedMCPServerRendersKMCPAndRemotePair(t *testing.T) {
	image := "ghcr.io/example/code-search@sha256:" + strings.Repeat("b", 64)
	data, err := RenderMCPServerDefinition("kagent", MCPServer{
		Name: "code-search",
		Deployment: &MCPDeployment{
			Image:         image,
			Transport:     "http",
			Port:          8084,
			Path:          "/mcp",
			Command:       "/usr/local/bin/triagelab",
			Args:          []string{"code-search-mcp", "--listen", ":8084"},
			Env:           map[string]string{"CACHE_DIR": "/tmp/cache"},
			SecretRefs:    []string{"github-token"},
			ConfigMapRefs: []string{"triagelab-code-search-repos"},
			Timeout:       "45s",
			Memory:        "2Gi",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var bundle struct {
		Kind  string
		Items []struct {
			APIVersion string
			Kind       string
			Metadata   map[string]string
			Spec       map[string]any
		}
	}
	if err := json.Unmarshal(data, &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle.Kind != "List" || len(bundle.Items) != 2 {
		t.Fatalf("unexpected bundle: %s", data)
	}
	mcp, remote := bundle.Items[0], bundle.Items[1]
	if mcp.APIVersion != "kagent.dev/v1alpha1" || mcp.Kind != "MCPServer" || mcp.Metadata["name"] != "code-search" || mcp.Spec["transportType"] != "http" {
		t.Fatalf("unexpected MCPServer: %+v", mcp)
	}
	dep := mcp.Spec["deployment"].(map[string]any)
	if dep["image"] != image || dep["port"] != float64(8084) || dep["cmd"] != "/usr/local/bin/triagelab" {
		t.Fatalf("unexpected deployment spec: %+v", dep)
	}
	if limits := dep["resources"].(map[string]any)["limits"].(map[string]any); limits["memory"] != "2Gi" {
		t.Fatalf("unexpected limits: %+v", limits)
	}
	httpTransport := mcp.Spec["httpTransport"].(map[string]any)
	if httpTransport["targetPort"] != float64(8084) || httpTransport["path"] != "/mcp" {
		t.Fatalf("unexpected httpTransport: %+v", httpTransport)
	}
	if remote.APIVersion != "api.kagent.dev/v1alpha3" || remote.Kind != "RemoteMCPServer" ||
		remote.Spec["url"] != "http://code-search.kagent.svc.cluster.local:8084/mcp" || remote.Spec["protocol"] != "STREAMABLE_HTTP" || remote.Spec["timeout"] != "45s" {
		t.Fatalf("unexpected RemoteMCPServer: %+v", remote)
	}

	// Stdio deployment emits stdioTransport and pairs with /mcp on the kmcp Service.
	stdioData, err := RenderMCPServerDefinition("kagent", MCPServer{
		Name: "custom-stdio",
		Deployment: &MCPDeployment{
			Image:     image,
			Transport: "stdio",
			Command:   "/app/mcp",
			Args:      []string{"--stdio"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stdioData), `"transportType": "stdio"`) ||
		!strings.Contains(string(stdioData), `"stdioTransport": {}`) ||
		!strings.Contains(string(stdioData), `"memory": "512Mi"`) ||
		!strings.Contains(string(stdioData), `"http://custom-stdio.kagent.svc.cluster.local:3000/mcp"`) {
		t.Fatalf("unexpected stdio MCPServer manifest: %s", stdioData)
	}
}

func TestDeployedMCPServerRejectsInvalidConfig(t *testing.T) {
	image := "ghcr.io/example/mcp@sha256:" + strings.Repeat("c", 64)
	for name, server := range map[string]MCPServer{
		"both url and deployment": {Name: "both", URL: "https://tools.example/mcp", Deployment: &MCPDeployment{Image: image}},
		"unpinned image":          {Name: "unpinned", Deployment: &MCPDeployment{Image: "ghcr.io/example/mcp:latest"}},
		"stdio without command":   {Name: "stdio-nocmd", Deployment: &MCPDeployment{Image: image, Transport: "stdio"}},
		"stdio with path":         {Name: "stdio-path", Deployment: &MCPDeployment{Image: image, Transport: "stdio", Command: "/bin/mcp", Path: "/mcp"}},
		"bad transport":           {Name: "bad-t", Deployment: &MCPDeployment{Image: image, Transport: "grpc"}},
		"bad port":                {Name: "bad-port", Deployment: &MCPDeployment{Image: image, Port: 70000}},
		"bad http path":           {Name: "bad-path", Deployment: &MCPDeployment{Image: image, Path: "mcp"}},
		"bad env name":            {Name: "bad-env", Deployment: &MCPDeployment{Image: image, Env: map[string]string{"1BAD": "x"}}},
		"duplicate secret ref":    {Name: "dup-sec", Deployment: &MCPDeployment{Image: image, SecretRefs: []string{"s", "s"}}},
		"dotted name":             {Name: "my.mcp", Deployment: &MCPDeployment{Image: image}},
		"memory below request":    {Name: "small-mem", Deployment: &MCPDeployment{Image: image, Memory: "100Mi"}},
		"memory without unit":     {Name: "bad-mem", Deployment: &MCPDeployment{Image: image, Memory: "2000"}},
		"bad timeout":             {Name: "bad-to", Deployment: &MCPDeployment{Image: image, Timeout: "20m"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := RenderMCPServerDefinition("kagent", server); err == nil {
				t.Fatalf("invalid deployed MCPServer %q accepted", name)
			}
		})
	}
}

func TestModelRejectsAPIFormatItCannotRender(t *testing.T) {
	for name, model := range map[string]string{
		"other provider": `{"provider":"Anthropic","name":"example","api_format":"responses"}`,
		"unknown format": `{"provider":"OpenAI","name":"example","api_format":"assistants"}`,
	} {
		t.Run(name, func(t *testing.T) {
			definition, err := DecodeDefinition[ModelDefinition](strings.NewReader(`{"name":"incident-model","model":` + model + `}`))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := RenderModelDefinition("kagent", definition); err == nil {
				t.Fatal("unsupported API format accepted")
			}
		})
	}
}
