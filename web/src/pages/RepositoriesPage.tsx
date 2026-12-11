import { useState, type FormEvent } from "react";
import { Button, ErrorPlate, Loading, PageTitle, Panel } from "../components/ui";
import { useSession } from "../hooks/use-auth";
import { useRepositories, useRemoveRepository, useSaveRepository } from "../hooks/use-repositories";
import { roleAtLeast } from "../lib/auth";
import type { Repository, RepositoryInput } from "../lib/types/repository";

const patterns = (text: string) => text.split("\n").map(line => line.trim()).filter(Boolean);

function RepositoryForm({ entry, onDone }: { entry?: Repository; onDone: () => void }) {
  const save = useSaveRepository();
  const [name, setName] = useState(entry?.repository ?? "");
  const [role, setRole] = useState(entry?.default_role ?? "");
  const [byDefault, setByDefault] = useState(entry?.default_enabled ?? false);
  const [include, setInclude] = useState(entry?.include?.join("\n") ?? "");
  const [exclude, setExclude] = useState(entry?.exclude?.join("\n") ?? "");
  const [credential, setCredential] = useState(entry?.token_env ? "env" : entry?.has_token ? "stored" : "none");
  const [token, setToken] = useState("");
  const [tokenEnv, setTokenEnv] = useState(entry?.token_env ?? "");

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const input: RepositoryInput = {
      repository: name.trim(), default_role: role.trim(), default_enabled: byDefault,
      include: patterns(include), exclude: patterns(exclude),
    };
    if (credential === "env") input.token_env = tokenEnv.trim();
    if (credential === "stored" && token) input.token = token;
    if (credential === "none" && entry?.has_token) input.clear_token = true;
    save.mutate({ id: entry?.id, input }, { onSuccess: onDone });
  }
  return <Panel title={entry ? "Edit repository" : "Register a repository"}>
    <form onSubmit={submit} className="panel-body">
      <fieldset className="agent-fields repository-form" disabled={save.isPending}>
        <label>
          <span className="field-label">GitHub repository</span>
          <input className="field mono" required disabled={Boolean(entry)} value={name} placeholder="owner/repository"
            autoCapitalize="none" spellCheck={false} onChange={event => setName(event.target.value)} />
        </label>
        <label>
          <span className="field-label">GitHub credential</span>
          <select className="field" value={credential} onChange={event => { setToken(""); setCredential(event.target.value); }}>
            <option value="none">Anonymous access (public repository)</option>
            <option value="env">Token from a server environment variable</option>
            <option value="stored">Store a token on the server</option>
          </select>
        </label>
        {credential === "env" && <label>
          <span className="field-label">Server environment variable</span>
          <input className="field mono" required autoCapitalize="none" spellCheck={false}
            value={tokenEnv} onChange={event => setTokenEnv(event.target.value)} placeholder="GITHUB_CONTENTS_TOKEN" />
        </label>}
        {credential === "stored" && <label>
          <span className="field-label">{entry?.has_token ? "Replacement token (optional)" : "GitHub token"}</span>
          <input className="field" type="password" autoComplete="new-password" required={!entry?.has_token}
            value={token} onChange={event => setToken(event.target.value)} />
          <span className="field-help">Use a fine-grained token with read access to this repository’s contents.</span>
        </label>}
        <label>
          <span className="field-label">Default investigative role (optional)</span>
          <input className="field" maxLength={1024} value={role}
            placeholder="API service that handles checkout requests" onChange={event => setRole(event.target.value)} />
        </label>
        <div className="agent-field-grid">
          <label><span className="field-label">Include paths (optional)</span>
            <textarea className="field textarea mono" rows={2} spellCheck={false} placeholder="services/checkout/**"
              value={include} onChange={event => setInclude(event.target.value)} />
          </label>
          <label><span className="field-label">Exclude paths (optional)</span>
            <textarea className="field textarea mono" rows={2} spellCheck={false} placeholder="generated/**"
              value={exclude} onChange={event => setExclude(event.target.value)} />
          </label>
        </div>
        <p className="field-help">Enter one repository-relative glob per line.</p>
        <label className="agent-tool-option"><input type="checkbox" checked={byDefault}
          onChange={event => setByDefault(event.target.checked)} />Preselect on new investigations</label>
        {save.isError && <ErrorPlate title="Repository could not be saved" error={save.error} />}
        <div className="button-row">
          <Button type="submit" variant="primary">{save.isPending ? "Saving…" : "Save repository"}</Button>
          <Button type="button" onClick={onDone}>Cancel</Button>
        </div>
      </fieldset>
    </form>
  </Panel>;
}

function RepositoryRow({ entry, onEdit, editing }: { entry: Repository; onEdit: () => void; editing: boolean }) {
  const remove = useRemoveRepository();
  const [confirm, setConfirm] = useState(false);
  return <li>
    <div className="agent-deployment-title">
      <strong className="mono">{entry.repository}</strong>
      <span className="quiet text-meta">{entry.default_enabled ? "Preselected" : "Opt-in"}</span>
    </div>
    {entry.default_role && <p className="field-help">{entry.default_role}</p>}
    {confirm ? <div>
      <p>Remove this repository from future investigations?</p>
      <div className="button-row">
        <Button type="button" disabled={remove.isPending} onClick={() => remove.mutate(entry.id)}>{remove.isPending ? "Removing…" : "Remove repository"}</Button>
        <Button type="button" disabled={remove.isPending} onClick={() => setConfirm(false)}>Keep</Button>
      </div>
    </div> : <div className="button-row">
      <Button type="button" disabled={editing} onClick={onEdit}>Edit</Button>
      <Button type="button" disabled={editing} onClick={() => setConfirm(true)}>Remove…</Button>
    </div>}
    {remove.isError && <ErrorPlate title="Repository could not be removed" error={remove.error} />}
  </li>;
}

export function RepositoriesPage() {
  const session = useSession();
  const admin = roleAtLeast(session.data?.role, "admin");
  const registry = useRepositories(admin);
  const [editor, setEditor] = useState<Repository | "new" | null>(null);
  if (!admin) return <PageTitle title="Repositories" description="Managing repository access requires the admin role." />;
  const entries = registry.data?.repositories ?? [];
  return <>
    <PageTitle title="Repositories" description="Manage GitHub repositories available to investigators for code search."
      action={!editor && <Button type="button" variant="primary" onClick={() => setEditor("new")}>Register repository</Button>} />
    <div className="section-stack">
      {editor && <RepositoryForm key={editor === "new" ? "new" : editor.id} entry={editor === "new" ? undefined : editor} onDone={() => setEditor(null)} />}
      {registry.isError && <ErrorPlate title="Repositories could not load" error={registry.error}
        action={<Button type="button" onClick={() => void registry.refetch()}>Try again</Button>} />}
      {registry.isPending ? <Loading label="Loading repositories…" /> : registry.data && <Panel title="Registered repositories">
        <div className="panel-body">{entries.length === 0 ? <p className="quiet">No repositories registered.</p> : <ul className="agent-deployments">
          {entries.map(entry => <RepositoryRow key={entry.id} entry={entry} editing={Boolean(editor)} onEdit={() => setEditor(entry)} />)}
        </ul>}</div>
      </Panel>}
    </div>
  </>;
}
