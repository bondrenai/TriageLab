import { useState, type ReactNode } from "react";
import { Panel } from "../components/ui";
import { Field, ResourceEditor, SecretFields, field } from "../components/resource-editor";
import { parseToolNames } from "../lib/agents";
import type { DefinitionEditor } from "../hooks/use-agents";
import type { kagentManifest } from "../lib/types/agent";

const providers = [
  ["OpenAI", "OpenAI or compatible gateway"], ["Anthropic", "Anthropic"],
  ["Gemini", "Google Gemini"], ["Mistral", "Mistral"], ["Ollama", "Ollama"],
];

export function ModelEditor({ onPreview, deployment, editor }: {
  onPreview: (manifest: kagentManifest) => void; deployment: ReactNode; editor: DefinitionEditor<"models">;
}) {
  const model = editor.initial?.model;
  const [provider, setProvider] = useState(model?.provider ?? "OpenAI");

  return <ResourceEditor resource="models" title="Models" description="Define a reusable model and its provider." onPreview={onPreview} deployment={deployment} editor={editor} fromForm={data => ({
    name: field(data, "name").trim(),
    model: {
      provider, name: field(data, "model_id").trim(), endpoint: field(data, "endpoint").trim(),
      api_format: provider === "OpenAI" ? field(data, "api_format") : "",
      secret_name: field(data, "secret_name").trim(), secret_key: field(data, "secret_key").trim(),
    },
  })} guidance={<p>Save this model to use it in an agent. Preview manifest exports a definition you can deploy separately.</p>}>
    <Panel title="Model definition"><div className="panel-body agent-fields">
      <Field label="Model resource name"><input name="name" defaultValue={editor.initial?.name} readOnly={Boolean(editor.initial)} className="field mono" placeholder="incident-model" required maxLength={253} /></Field>
      <div className="agent-field-grid">
        <Field label="Provider"><select className="field" value={provider} onChange={e => setProvider(e.target.value)}>
          {providers.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select></Field>
        <Field label="Model ID"><input name="model_id" defaultValue={model?.name} className="field mono" required maxLength={256} /></Field>
      </div>
      <Field label="Provider endpoint (optional)"><input name="endpoint" defaultValue={model?.endpoint} className="field mono" type="url" placeholder="https://models.example/v1" maxLength={2048} /></Field>
      {provider === "OpenAI" && <>
        <Field label="OpenAI API"><select name="api_format" defaultValue={model?.api_format ?? ""} className="field">
          <option value="">Chat Completions (kagent default)</option>
          <option value="responses">Responses</option>
        </select></Field>
        <p className="field-help">Investigators call tools on every run. OpenAI’s GPT-6 models need the Responses API for that. Keep Chat Completions for older models and OpenAI-compatible gateways.</p>
      </>}
      <SecretFields name={model?.secret_name} secretKey={model?.secret_key} />
      <p className="field-help">{provider === "Ollama"
        ? "Enter the daemon endpoint, or leave it blank and reference a Secret for an Ollama Cloud model."
        : "For authenticated providers, enter the name and key of an existing Kubernetes Secret."}</p>
    </div></Panel>
  </ResourceEditor>;
}

function parseNameList(value: string) {
  return [...new Set(value.split(/[,\s]+/).map(s => s.trim()).filter(Boolean))];
}

function parseLines(value: string) {
  return value.split("\n").map(line => line.trim()).filter(Boolean);
}

function parseEnvLines(value: string): Record<string, string> | undefined {
  const entries: Record<string, string> = {};
  for (const raw of value.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const eq = line.indexOf("=");
    if (eq > 0) entries[line.slice(0, eq).trim()] = line.slice(eq + 1);
  }
  return Object.keys(entries).length > 0 ? entries : undefined;
}

function formatEnvLines(env?: Record<string, string>) {
  if (!env) return "";
  return Object.entries(env).sort(([a], [b]) => a.localeCompare(b)).map(([k, v]) => `${k}=${v}`).join("\n");
}

export function MCPServerEditor({ onPreview, deployment, editor }: {
  onPreview: (manifest: kagentManifest, tools: string[]) => void; deployment: ReactNode; editor: DefinitionEditor<"mcp-servers">;
}) {
  const saved = editor.initial;
  const dep = saved?.deployment;
  const [mode, setMode] = useState<"remote" | "deployed">(dep ? "deployed" : "remote");
  const [transport, setTransport] = useState<"http" | "stdio">(dep?.transport ?? "http");

  return <ResourceEditor resource="mcp-servers" title="MCP servers"
    description="Connect to a remote MCP server or deploy a containerized MCP server through kagent."
    deployment={deployment} editor={editor}
    onPreview={(manifest, data) => onPreview(manifest, [...new Set(parseToolNames(field(data, "tool_catalog")))])} fromForm={data => {
      const manualTools = [...new Set(parseToolNames(field(data, "tool_catalog")))];
      const name = field(data, "name").trim();
      if (mode === "deployed") {
        const portText = field(data, "port").trim();
        const port = portText ? Number.parseInt(portText, 10) : undefined;
        const args = parseLines(field(data, "args"));
        const secretRefs = parseNameList(field(data, "secret_refs"));
        const configMapRefs = parseNameList(field(data, "config_map_refs"));
        const env = parseEnvLines(field(data, "env"));
        const command = field(data, "command").trim();
        const path = transport === "http" ? field(data, "path").trim() : "";
        const timeout = field(data, "timeout").trim();
        const memory = field(data, "memory").trim();
        return {
          name,
          deployment: {
            image: field(data, "image").trim(),
            transport,
            ...(port ? { port } : {}),
            ...(path ? { path } : {}),
            ...(command ? { command } : {}),
            ...(args.length ? { args } : {}),
            ...(env ? { env } : {}),
            ...(secretRefs.length ? { secret_refs: secretRefs } : {}),
            ...(configMapRefs.length ? { config_map_refs: configMapRefs } : {}),
            ...(timeout ? { timeout } : {}),
            ...(memory ? { memory } : {}),
          },
          manual_tools: manualTools,
        };
      }
      return {
        name, url: field(data, "url").trim(), protocol: field(data, "protocol"),
        secret_name: field(data, "secret_name").trim(), secret_key: field(data, "secret_key").trim(),
        manual_tools: manualTools,
      };
    }} guidance={<p>{mode === "deployed"
      ? "Deployed servers emit a kagent.dev/v1alpha1 MCPServer (managed by kmcp) paired with a RemoteMCPServer so agents can select their tools."
      : "Save this server to make it available to agents. Each agent selects the tools it can use. Set kagent’s global runtime token propagation to off before deploying additional servers."}</p>}>
    <Panel title="Server definition"><div className="panel-body agent-fields">
      <div className="agent-field-grid">
        <Field label="MCP server name"><input name="name" defaultValue={saved?.name} readOnly={Boolean(saved)} className="field mono" placeholder="code-search" required maxLength={mode === "deployed" ? 63 : 253} /></Field>
        <Field label="Source"><select className="field" value={mode} onChange={e => setMode(e.target.value as "remote" | "deployed")}>
          <option value="remote">Connect to a remote MCP server</option>
          <option value="deployed">Deploy container via MCPServer CRD</option>
        </select></Field>
      </div>
      {mode === "remote" ? <>
        <div className="agent-field-grid">
          <Field label="Server URL"><input name="url" defaultValue={saved?.url} className="field mono" type="url" placeholder="https://tools.example/mcp" required maxLength={2048} /></Field>
          <Field label="Transport"><select name="protocol" defaultValue={saved?.protocol ?? "STREAMABLE_HTTP"} className="field"><option value="STREAMABLE_HTTP">Streamable HTTP</option><option value="SSE">SSE</option></select></Field>
        </div>
        <SecretFields name={saved?.secret_name} secretKey={saved?.secret_key} />
        <p className="field-help">For authenticated servers, the Secret entry supplies the full Authorization header value.</p>
      </> : <>
        <Field label="Container image (digest-pinned)"><input name="image" defaultValue={dep?.image} className="field mono" placeholder="ghcr.io/org/mcp-server@sha256:…" required maxLength={512} /></Field>
        <div className="agent-field-grid">
          <Field label="Transport"><select className="field" value={transport} onChange={e => setTransport(e.target.value as "http" | "stdio")}>
            <option value="http">Streamable HTTP</option>
            <option value="stdio">stdio (kmcp adapter)</option>
          </select></Field>
          <Field label="Service port"><input name="port" type="number" min={1} max={65535} defaultValue={dep?.port ?? 3000} className="field mono" /></Field>
        </div>
        {transport === "http" && <Field label="HTTP path"><input name="path" defaultValue={dep?.path ?? "/mcp"} className="field mono" placeholder="/mcp" maxLength={256} /></Field>}
        <div className="agent-field-grid">
          <Field label="Timeout (optional)"><input name="timeout" defaultValue={dep?.timeout} className="field mono" placeholder="30s" maxLength={32} /></Field>
          <Field label="Memory limit (optional)"><input name="memory" defaultValue={dep?.memory} className="field mono" placeholder="512Mi" pattern="[1-9][0-9]*(Mi|Gi)" title="A limit such as 512Mi or 2Gi" maxLength={7} /></Field>
        </div>
        <Field label={transport === "stdio" ? "Command" : "Command (optional)"}>
          <input name="command" defaultValue={dep?.command} className="field mono" placeholder={transport === "stdio" ? "/usr/local/bin/my-mcp" : "/usr/local/bin/triagelab"} required={transport === "stdio"} maxLength={4096} />
        </Field>
        <Field label="Arguments (optional, one per line)">
          <textarea name="args" defaultValue={dep?.args?.join("\n")} className="field textarea mono" rows={2} placeholder={"code-search-mcp\n--listen\n:8084"} />
        </Field>
        <Field label="Environment variables (optional, KEY=VALUE per line)">
          <textarea name="env" defaultValue={formatEnvLines(dep?.env)} className="field textarea mono" rows={2} placeholder="CACHE_DIR=/tmp/cache" />
        </Field>
        <div className="agent-field-grid">
          <Field label="Secret refs (optional)"><input name="secret_refs" defaultValue={dep?.secret_refs?.join(", ")} className="field mono" placeholder="github-token" maxLength={1024} /></Field>
          <Field label="ConfigMap refs (optional)"><input name="config_map_refs" defaultValue={dep?.config_map_refs?.join(", ")} className="field mono" placeholder="triagelab-code-search-repos" maxLength={1024} /></Field>
        </div>
        <p className="field-help">Secrets are injected as environment variables; ConfigMaps are mounted read-only under <code>/configmaps/&lt;name&gt;</code>.</p>
      </>}
      <Field label="Manual tool names (optional)">
        <input name="tool_catalog" defaultValue={saved?.manual_tools?.join(", ")} className="field mono" placeholder="search_code, find_files, read_code" maxLength={3300} />
      </Field>
      <p className="field-help">kagent discovers tools after deployment. Enter tool names here for agents to pick from when discovery is unavailable.</p>
    </div></Panel>
  </ResourceEditor>;
}
