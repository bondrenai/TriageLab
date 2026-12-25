import { useState } from "react";
import { Button, Panel, Stamp, type StampHue } from "./ui";
import type { useDeploymentStatus } from "../hooks/use-agents";
import type { Deployment, ManifestDefinitions } from "../lib/types/agent";

const stateLabels: Record<Deployment["state"], [string, StampHue]> = {
  ready: ["Ready", "green"],
  pending: ["Reconciling", "blue"],
  attention: ["Needs attention", "amber"],
  deleting: ["Deleting", "gray"],
};

function reasonLabel(reason: string) {
  if (reason === "ActorTemplatePending") return "Preparing the agent runtime";
  if (reason === "ActorTemplateRetrying") return "Retrying agent runtime preparation";
  if (reason === "DiscoveryDisabled") return "Automatic tool discovery is disabled for this server";
  if (reason === "PodsNotReady") return "MCP server pods are not ready";
  if (reason === "ImageNotFound") return "MCP server container image could not be pulled";
  return reason.replace(/([a-z0-9])([A-Z])/g, "$1 $2");
}

export function DeploymentPanel({ status, resource, previewed, onEdit, editing }: {
  status: ReturnType<typeof useDeploymentStatus>;
  resource: keyof ManifestDefinitions;
  previewed: string[];
  onEdit?: (name: string) => void;
  editing?: boolean;
}) {
  const [filter, setFilter] = useState("");
  const deployed = status.data?.resources ?? [];
  const missing = previewed.filter(name => !deployed.some(item => item.name === name));
  const query = filter.trim().toLowerCase();
  const visible = query ? deployed.filter(item => item.name.toLowerCase().includes(query)) : deployed;

  return <Panel title="Deployment status" aside={status.data?.enabled || status.isError ?
    <Button type="button" variant="ghost" disabled={status.isFetching} onClick={() => void status.refetch()}>Refresh</Button> : undefined}>
    <div className="panel-body agent-fields" aria-busy={status.isPending}>
      {status.isPending ? <p className="field-help">Checking kagent…</p>
        : status.isError ? <p className="field-help" role="status">{status.error.message}</p>
        : !status.data?.enabled ? <p className="field-help">Live status is off. Configure read-only cluster access to see deployments{resource === "mcp-servers" ? " and discovered tools" : ""}.</p>
        : deployed.length === 0 && missing.length === 0 ? <p className="field-help">No deployments in this namespace.</p>
        : <>
          {deployed.length > 1 && <input type="search" className="field field-compact" value={filter}
            onChange={event => setFilter(event.target.value)} placeholder="Filter deployments…"
            aria-label={`Filter ${resource.replace("-", " ")} deployments`} />}
          {visible.length === 0 && missing.length === 0 ? <p className="field-help">No deployments match this filter.</p>
            : <ul className="agent-deployments">
              {visible.map(item => {
            const [label, hue] = stateLabels[item.state];
            const accepted = item.state === "ready" && (resource === "models" || resource === "mcp-servers") && item.tools === null;
            return <li key={item.name}>
              <div className="agent-deployment-title">
                <code>{item.name}</code>
                {item.deployed && <Stamp hue="gray">MCPServer</Stamp>}
                <Stamp hue={hue}>{accepted ? "Accepted" : label}</Stamp>
              </div>
              {item.managed && item.state !== "deleting" && onEdit && <Button type="button" variant="ghost" disabled={editing}
                aria-label={`Edit ${item.name}`} onClick={() => onEdit(item.name)}>Edit</Button>}
              {item.reason && <p className="field-help">{reasonLabel(item.reason)}</p>}
              {resource === "agents" && item.managed && Boolean(item.manual_tools?.length) &&
                <p className="field-help">{item.manual_tools?.length} attached MCP {item.manual_tools?.length === 1 ? "tool" : "tools"} beyond the sandbox set</p>}
              {item.tools && (item.tools.length ? <details className="agent-discovered-tools">
                <summary>{item.tools.length} discovered {item.tools.length === 1 ? "tool" : "tools"}</summary>
                <ul>{item.tools.map(tool => <li key={tool.name}><code>{tool.name}</code>
                  {tool.description && <p className="field-help">{tool.description}</p>}
                </li>)}</ul>
              </details> : <p className="field-help">No tools discovered.</p>)}
            </li>;
          })}
              {missing.map(name => <li key={name} className="agent-deployment-title"><code>{name}</code><Stamp>Not deployed</Stamp></li>)}
            </ul>}
        </>}
    </div>
  </Panel>;
}
