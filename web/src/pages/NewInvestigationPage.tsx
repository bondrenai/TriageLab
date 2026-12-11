import { useEffect, useRef, useState, type DragEvent, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { File, FlaskConical, FolderOpen, Paperclip, X } from "lucide-react";
import { Button, ButtonLink, ErrorPlate, Loading, PageTitle, Panel, Textarea } from "../components/ui";
import { useDeploymentStatus } from "../hooks/use-agents";
import { useCreateRun, useRuns, useSettings } from "../hooks/use-investigations";
import { useSession } from "../hooks/use-auth";
import { useRepositories } from "../hooks/use-repositories";
import { RepositoryPicker } from "../components/repository-picker";
import type { RepositorySelection } from "../lib/types/repository";
import { roleAtLeast } from "../lib/auth";
import { prepareFolderSelection, type UploadEntry } from "../lib/intake";
import { fileSize } from "../lib/investigations";

export function NewInvestigationPage() {
  const session = useSession();
  if (!roleAtLeast(session.data?.role, "user")) {
    return <>
      <PageTitle title="New investigation" description="Starting investigations requires the user role." />
      <Panel title="Read-only access"><div className="panel-body"><p>Your account can review reports and cases but not launch investigations. Ask an administrator for the user role.</p></div></Panel>
    </>;
  }
  return <NewInvestigationForm isAdmin={roleAtLeast(session.data?.role, "admin")} />;
}

function NewInvestigationForm({ isAdmin }: { isAdmin: boolean }) {
  const settings = useSettings();
  const repositoryTemplate = settings.data?.repository_template;
  const registry = useRepositories(Boolean(repositoryTemplate));
  const [repositorySelection, setRepositorySelection] = useState<RepositorySelection[] | null>(null);
  const [skipRepositories, setSkipRepositories] = useState(false);
  // Apply the first registry defaults once. An explicit opt-out survives refetches.
  useEffect(() => {
    if (registry.data && repositoryTemplate) {
      const defaults = (registry.data.repositories ?? []).filter(repo => repo.default_enabled);
      setRepositorySelection(current => current ?? defaults.map(repo => ({ id: repo.id, ref: "", role: repo.default_role ?? "" })));
    }
  }, [registry.data, repositoryTemplate]);
  const repositories = repositoryTemplate && !skipRepositories ? repositorySelection ?? [] : [];
  const useRepositorySandbox = repositories.length > 0;
  const repositorySelectionInvalid = Boolean(repositoryTemplate && !skipRepositories && repositorySelection === null && !registry.isError)
    || repositories.length > 8 || repositories.some(item => !registry.data?.repositories.some(repo => repo.id === item.id));
  const savedAgentsEnabled = settings.data?.resource_writes === true;
  const deployments = useDeploymentStatus("agents", savedAgentsEnabled);
  const sandboxDeployments = useDeploymentStatus("sandboxes", savedAgentsEnabled);
  const runs = useRuns();
  const create = useCreateRun();
  const navigate = useNavigate();
  const input = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const [agent, setAgent] = useState("");
  const [sandbox, setSandbox] = useState("");
  const [namespace, setNamespace] = useState("");
  const [description, setDescription] = useState("");
  const [files, setFiles] = useState<UploadEntry[]>([]);
  const [fileError, setFileError] = useState("");
  const [skippedNote, setSkippedNote] = useState("");
  const [dragging, setDragging] = useState(false);
  const [descriptionError, setDescriptionError] = useState("");
  const busy = runs.data?.runs.find(run => run.active);
  const queuedCount = runs.data?.runs.filter(run => run.queued).length ?? 0;
  const maxQueuedRuns = settings.data?.max_queued_runs ?? 0;
  const canQueue = Boolean(busy) && maxQueuedRuns > 0 && queuedCount < maxQueuedRuns;
  const blockedByBusy = Boolean(busy) && !canQueue;
  const configuredAgents = settings.data?.manual_agents ?? [];
  const agentOptions = new Map(configuredAgents.map(name => [name, "ready"]));
  if (savedAgentsEnabled) {
    for (const item of deployments.data?.resources ?? []) {
      if (item.managed && item.name !== settings.data?.agent && !agentOptions.has(item.name)) {
        agentOptions.set(item.name, item.state);
      }
    }
  }
  const selectedUnavailable = agent !== "" && agentOptions.get(agent) !== "ready";
  const defaultSandbox = settings.data?.sandbox_template ?? "triagelab-python";
  const sandboxOptions = new Map<string, string>();
  if (savedAgentsEnabled) {
    for (const item of sandboxDeployments.data?.resources ?? []) {
      if (item.state === "deleting" || item.name === defaultSandbox) continue;
      sandboxOptions.set(item.name, item.state);
    }
  }
  const selectedSandboxUnavailable = !useRepositorySandbox && sandbox !== "" && sandbox !== defaultSandbox && sandboxOptions.get(sandbox) !== "ready";
  const runNamespaces = settings.data?.run_namespaces ?? [];
  const selectedNamespaceUnavailable = namespace !== "" && !runNamespaces.includes(namespace);
  const selectedAgent = agent === "" ? undefined : deployments.data?.resources.find(item => item.name === agent);
  const attachedTools = agent === "" ? [] : selectedAgent?.manual_tools ?? [];

  function addFiles(selected: FileList | File[] | null, fromFolder = false) {
    if (!selected || !settings.data) return;
    const rawList = Array.isArray(selected) ? selected : Array.from(selected);
    const { accepted, skippedIgnored } = prepareFolderSelection(rawList, fromFolder);
    const nextByPath = new Map(files.map(entry => [entry.path, entry]));
    for (const entry of accepted) {
      nextByPath.set(entry.path, { file: entry.item, path: entry.path });
    }
    const next = [...nextByPath.values()];
    const limits = settings.data;
    const oversized = next.find(entry => entry.file.size > limits.max_file_bytes);
    if (oversized) setFileError(`${oversized.path} is larger than ${fileSize(limits.max_file_bytes)}.`);
    else if (next.length > limits.max_files) setFileError(`Choose no more than ${limits.max_files} files.`);
    else if (next.reduce((total, entry) => total + entry.file.size, 0) > limits.max_total_bytes) setFileError(`Keep the combined files under ${fileSize(limits.max_total_bytes)}.`);
    else {
      setFiles(next);
      setFileError("");
      setSkippedNote(skippedIgnored > 0 ? `Skipped ${skippedIgnored} file${skippedIgnored === 1 ? "" : "s"} in ignored directories (.git, node_modules, build, etc.).` : "");
    }
    if (input.current) input.current.value = "";
    if (folderInput.current) folderInput.current.value = "";
  }

  function handleDrop(event: DragEvent<HTMLDivElement>) {
    event.preventDefault();
    setDragging(false);
    if (create.isPending) return;
    if (Array.from(event.dataTransfer.items).some(item => item.webkitGetAsEntry?.()?.isDirectory)) {
      setFileError("Use Choose folder to add a folder.");
      return;
    }
    if (event.dataTransfer.files.length > 0) {
      addFiles(event.dataTransfer.files, false);
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (selectedUnavailable || selectedSandboxUnavailable || selectedNamespaceUnavailable || repositorySelectionInvalid || blockedByBusy) return;
    if (!description.trim()) { setDescriptionError("Describe the issue before starting an investigation."); document.getElementById("description")?.focus(); return; }
    if (settings.data && new TextEncoder().encode(description.trim()).length > settings.data.max_description_bytes) {
      setDescriptionError(`Keep the description under ${fileSize(settings.data.max_description_bytes)}.`);
      document.getElementById("description")?.focus();
      return;
    }
    setDescriptionError("");
    try {
      const run = await create.mutateAsync({ description: description.trim(), files, agent, repositories,
        sandbox: sandbox || undefined, namespace: namespace || undefined });
      navigate(`/runs/${run.id}`);
    } catch { /* The mutation error is rendered beside the form. */ }
  }

  const submitLabel = create.isPending ? (canQueue ? "Queueing…" : "Starting…") : (canQueue ? "Queue investigation" : "Start investigation");

  return <>
    <PageTitle title="New investigation" back="Investigations" description="Give the investigator a clear starting point." action={<Button form="new-investigation" type="submit" variant="primary" disabled={!settings.data || create.isPending || blockedByBusy || selectedUnavailable || selectedSandboxUnavailable || selectedNamespaceUnavailable || repositorySelectionInvalid} title={blockedByBusy ? (maxQueuedRuns > 0 ? "The investigation queue is full" : "An investigation is already running") : undefined}><FlaskConical size={16} aria-hidden="true" />{submitLabel}</Button>} />
    {settings.isPending ? <Loading label="Loading investigation limits…" /> : settings.isError ? <ErrorPlate title="The workspace is unavailable" error={settings.error} action={<Button onClick={() => void settings.refetch()}>Try again</Button>} /> : <div className="intake-layout">
      <form id="new-investigation" onSubmit={submit} className="section-stack">
        {busy && <div className="notice">
          <strong>{canQueue ? "An investigation is currently running." : maxQueuedRuns > 0 ? "The investigation queue is full." : "An investigation is already running."}</strong>
          <p>{canQueue ? `New submissions will be queued (${queuedCount} of ${maxQueuedRuns} slots used) and run in order.` : maxQueuedRuns > 0 ? `Wait for a slot to open (${queuedCount} of ${maxQueuedRuns} queued) before submitting another case.` : "This workspace runs one investigation at a time."}</p>
          <ButtonLink to={`/runs/${busy.id}`}>View running investigation</ButtonLink>
        </div>}
        {create.isError && <ErrorPlate title="Investigation could not start" error={create.error} />}
        <Panel title="Investigator"><div className="panel-body">
          {agentOptions.size > 0 || agent ? <>
            <label className="field-label" htmlFor="run-agent">Agent</label>
            <select id="run-agent" className="field" value={agent} onChange={event => setAgent(event.target.value)} disabled={create.isPending}>
              <option value="">{settings.data.agent} (workspace default)</option>
              {agent && !agentOptions.has(agent) && <option value={agent} disabled>{agent} (unavailable)</option>}
              {[...agentOptions].map(([name, state]) => <option key={name} value={name} disabled={state !== "ready"}>
                {name}{state === "ready" ? "" : state === "pending" ? " (preparing)" : " (unavailable)"}
              </option>)}
            </select>
            <p className="field-help below-field">The selected agent receives the case and files through the investigation workflow.</p>
          </> : <p>Using <code>{settings.data.agent}</code>. <Link className="ticket-source" to="/agents">Define an agent</Link></p>}
          {savedAgentsEnabled && deployments.isPending && <p className="field-help below-field" role="status">Looking for saved agents…</p>}
          {savedAgentsEnabled && deployments.isError && <p className="field-help below-field" role="status">Could not refresh saved agents.</p>}
          {useRepositorySandbox ? <p className="field-help below-field">Repository search uses the <code>{repositoryTemplate}</code> sandbox.</p> : savedAgentsEnabled ? <>
            <label className="field-label" htmlFor="run-sandbox">Sandbox</label>
            <select id="run-sandbox" className="field mono" value={sandbox} onChange={event => setSandbox(event.target.value)} disabled={create.isPending}>
              <option value="">{defaultSandbox} (workspace default)</option>
              {sandbox && !sandboxOptions.has(sandbox) && <option value={sandbox} disabled>{sandbox} (unavailable)</option>}
              {[...sandboxOptions].map(([name, state]) => <option key={name} value={name} disabled={state !== "ready"}>
                {name}{state === "ready" ? "" : state === "pending" ? " (preparing)" : " (unavailable)"}
              </option>)}
            </select>
            <p className="field-help below-field">Every sandbox isolates the run. Templates without an egress grant keep the network fully closed, including DNS.</p>
            {sandboxDeployments.isPending && <p className="field-help below-field" role="status">Looking for saved sandbox templates…</p>}
            {sandboxDeployments.isError && <p className="field-help below-field" role="status">Could not refresh sandbox templates.</p>}
          </> : <p className="field-help below-field">Sandbox <code>{defaultSandbox}</code>. <Link className="ticket-source" to="/agents/sandboxes">Define a sandbox template</Link></p>}
          <details className="agent-discovered-tools">
            <summary>What the investigator can run</summary>
            <p className="field-help">Six sandbox tools: start, check, and stop processes, read their output, and read or write files — only inside the sandbox.</p>
            {attachedTools.length > 0
              ? <p className="field-help">Attached MCP tools: <span className="mono">{attachedTools.join(", ")}</span></p>
              : <p className="field-help">No tools beyond the sandbox set. Extra MCP tools are attached per agent on the Agents tab.</p>}
            <p className="field-help">The run stops if the investigator uses any tool outside its set.</p>
          </details>
          {runNamespaces.length > 0 && <>
            <label className="field-label" htmlFor="run-namespace">Namespace</label>
            <select id="run-namespace" className="field mono" value={namespace} onChange={event => setNamespace(event.target.value)} disabled={create.isPending}>
              <option value="">{settings.data.namespace} (workspace default)</option>
              {namespace && selectedNamespaceUnavailable && <option value={namespace} disabled>{namespace} (unavailable)</option>}
              {runNamespaces.map(name => <option key={name} value={name}>{name}</option>)}
            </select>
            <p className="field-help below-field">The agent and sandbox template must already exist in the chosen namespace.</p>
          </>}
        </div></Panel>
        <Panel title="Describe the issue"><div className="panel-body"><label className="field-label" htmlFor="description">What happened?</label><p className="field-help" id="description-help">Include what you expected, what actually happened, and how to trigger the problem.</p><Textarea id="description" value={description} onChange={event => { setDescription(event.target.value); setDescriptionError(""); }} aria-describedby={`description-help${descriptionError ? " description-error" : ""}`} aria-invalid={Boolean(descriptionError)} placeholder="Our client times out after a configuration change. We expected a five-second timeout, but every request fails…" rows={9} maxLength={65536} disabled={create.isPending} />{descriptionError && <p className="field-error" id="description-error">{descriptionError}</p>}<p className="field-help below-field">Include commands as context. They will only be executed inside the investigation sandbox.</p></div></Panel>
        <RepositoryPicker template={repositoryTemplate} repositories={registry.data?.repositories ?? []}
          selection={repositories} loading={registry.isPending} error={registry.error} retry={() => void registry.refetch()}
          skipped={skipRepositories} onSkip={setSkipRepositories} isAdmin={isAdmin} disabled={create.isPending} onChange={setRepositorySelection} />
        <Panel title="Supporting files" aside={<span className="quiet text-meta">Optional</span>}><div
          className={dragging ? "panel-body file-dropzone dragging" : "panel-body file-dropzone"}
          onDragOver={event => { if (event.dataTransfer.types.includes("Files")) { event.preventDefault(); if (!create.isPending) setDragging(true); } }}
          onDragLeave={() => setDragging(false)}
          onDrop={handleDrop}
        ><p className="field-help" id="files-help">Add source files, a reproduction folder, configuration, or logs. Remove credentials and customer data first.</p><input className="sr-only" ref={input} id="files" aria-label="Supporting files" type="file" multiple onChange={event => addFiles(event.target.files, false)} tabIndex={-1} disabled={create.isPending} /><input className="sr-only" ref={folderInput} id="folder" aria-label="Supporting folder" type="file" multiple {...({ webkitdirectory: "", directory: "" } as Record<string, string>)} onChange={event => addFiles(event.target.files, true)} tabIndex={-1} disabled={create.isPending} /><div className="button-row"><Button type="button" onClick={() => input.current?.click()} disabled={create.isPending} aria-describedby="files-help file-limits"><Paperclip size={16} aria-hidden="true" />Choose files</Button><Button type="button" onClick={() => folderInput.current?.click()} disabled={create.isPending} aria-describedby="files-help file-limits"><FolderOpen size={16} aria-hidden="true" />Choose folder</Button><span className="file-limits" id="file-limits">{fileSize(settings.data.max_file_bytes)} per file / {fileSize(settings.data.max_total_bytes)} total</span></div>{skippedNote && <p className="field-help below-field" role="status">{skippedNote}</p>}{fileError && <p className="field-error" role="alert">{fileError}</p>}{files.length > 0 && <ul className="file-list">{files.map(entry => <li key={entry.path}><File size={16} aria-hidden="true" /><span className="mono">{entry.path}</span><span className="annotation quiet">{fileSize(entry.file.size)}</span><Button variant="ghost" type="button" aria-label={`Remove ${entry.path}`} disabled={create.isPending} onClick={() => setFiles(files.filter(item => item.path !== entry.path))}><X size={15} aria-hidden="true" /></Button></li>)}</ul>}</div></Panel>
      </form>
      <aside className="intake-aside"><h2>From issue to evidence</h2><ol className="process-list"><li><span>1</span><div><h3>Prepare a sandbox</h3><p>Your files go into a temporary, isolated environment.</p></div></li><li><span>2</span><div><h3>Run the investigation</h3><p>The agent tests hypotheses and records process output.</p></div></li><li><span>3</span><div><h3>Review the result</h3><p>Inspect the experiments, conclusions, and anything still unknown.</p></div></li></ol><div className="intake-limits"><h3>Run limits</h3><dl><div><dt>Investigation</dt><dd>{Math.round(settings.data.timeout_seconds / 60)} min</dd></div><div><dt>Experiments</dt><dd>{settings.data.max_experiments} max</dd></div></dl><p>Cleanup is attempted after every run. The report shows its result.</p><p>Runs use your configured model and sandbox. Provider charges may apply.</p></div></aside>
    </div>}
  </>;
}
