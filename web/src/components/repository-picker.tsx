import { useId, useState } from "react";
import { Link } from "react-router-dom";
import { Button, ErrorPlate, Panel } from "./ui";
import { useRepositoryRefs } from "../hooks/use-repositories";
import type { Repository, RepositorySelection } from "../lib/types/repository";

function RepositoryFields({ name, selection, disabled, onChange }: {
  name: string; selection: RepositorySelection; disabled: boolean;
  onChange: (value: RepositorySelection) => void;
}) {
  const id = useId();
  const [browse, setBrowse] = useState(false);
  const refs = useRepositoryRefs(selection.id, browse);
  const tags = refs.data?.tags ?? [];
  return <div className="agent-fields repository-fields">
    <div>
      <label className="field-label" htmlFor={id + "-ref"}>Branch, tag, or commit</label>
      <input id={id + "-ref"} className="field mono" value={selection.ref} spellCheck={false} maxLength={255}
        aria-label={`Branch, tag, or commit for ${name}`} disabled={disabled} placeholder={refs.data?.default_branch || "Default branch"}
        onChange={event => onChange({ ...selection, ref: event.target.value })} />
      {!browse && <Button type="button" variant="ghost" disabled={disabled} onClick={() => setBrowse(true)}>Browse tags</Button>}
      {browse && refs.isPending && <p className="field-help" role="status">Loading tags…</p>}
      {browse && refs.isError && <ErrorPlate title="Tags could not load" error={refs.error}
        action={<Button type="button" onClick={() => void refs.refetch()} disabled={disabled}>Try again</Button>} />}
      {browse && refs.isSuccess && (tags.length > 0
        ? <label className="field-label">Recent tags
          <select className="field" aria-label={`Recent tags for ${name}`} disabled={disabled}
            value={selection.ref.startsWith("tags/") ? selection.ref : ""} onChange={event => onChange({ ...selection, ref: event.target.value })}>
            <option value="">Choose a tag</option>
            {tags.map(tag => <option key={tag} value={`tags/${tag}`}>{tag}</option>)}
          </select>
        </label>
        : <p className="field-help">GitHub returned no tags.</p>)}
    </div>
    <div>
      <label className="field-label" htmlFor={id + "-role"}>Role in this investigation (optional)</label>
      <input id={id + "-role"} className="field" value={selection.role} maxLength={1024}
        aria-label={`Role of ${name} in this investigation`} disabled={disabled} placeholder="Client SDK used by the failing service"
        onChange={event => onChange({ ...selection, role: event.target.value })} />
    </div>
  </div>;
}

export function RepositoryPicker({ template, repositories, selection, loading, error, retry, disabled, skipped, onSkip, isAdmin, onChange }: {
  template?: string; repositories: Repository[]; selection: RepositorySelection[]; loading: boolean;
  error: unknown; retry: () => void; disabled: boolean; skipped: boolean; onSkip: (skip: boolean) => void;
  isAdmin: boolean; onChange: (value: RepositorySelection[]) => void;
}) {
  const count = selection.length;
  const missing = selection.filter(item => !repositories.some(repo => repo.id === item.id));
  return <Panel title="Repository access" aside={<span className="quiet text-meta">{count ? `${count} selected` : "Optional"}</span>}>
    <div className="panel-body">
      {template && (skipped || loading || error != null || repositories.length > 0 || missing.length > 0) && <label className="agent-tool-option">
        <input type="checkbox" checked={skipped} disabled={disabled} onChange={event => onSkip(event.target.checked)} />
        Skip repository access for this run
      </label>}
      {!template ? <p className="field-help">An administrator must configure a repository search sandbox to enable this option.</p> : !skipped && <>
        {loading && <p className="field-help" role="status">Loading workspace repositories…</p>}
        {error != null && <ErrorPlate title="Repository choices could not load" error={error} action={<Button type="button" onClick={retry} disabled={disabled}>Try again</Button>} />}
        {repositories.length > 0 ? <>
          <p className="field-help">Choose up to eight repositories for this run. The investigator can search their code and read excerpts into the configured model.</p>
          <ul className="agent-deployments">
            {repositories.map(repo => {
              const selected = selection.find(item => item.id === repo.id);
              return <li key={repo.id}>
                <label className="agent-tool-option">
                  <input type="checkbox" checked={Boolean(selected)} disabled={disabled || (!selected && count >= 8)}
                    onChange={event => onChange(event.target.checked
                      ? [...selection, { id: repo.id, ref: "", role: repo.default_role ?? "" }]
                      : selection.filter(item => item.id !== repo.id))} />
                  <span className="mono">{repo.repository}</span>
                </label>
                {selected && <RepositoryFields name={repo.repository} selection={selected} disabled={disabled}
                  onChange={value => onChange(selection.map(item => item.id === repo.id ? value : item))} />}
              </li>;
            })}
          </ul>
        </> : !loading && !error && <p className="field-help">No repositories have been registered.</p>}
        {missing.map(item => <div key={item.id} className="notice">
          <p>The selected repository <code>{item.id}</code> is unavailable.</p>
          <Button type="button" disabled={disabled} onClick={() => onChange(selection.filter(other => other.id !== item.id))}>Remove selection</Button>
        </div>)}
        {count > 8 && <p className="field-error" role="alert">Choose up to eight repositories to continue.</p>}
      </>}
      {isAdmin && <Link to="/repositories" className="ticket-source">Manage repositories</Link>}
    </div>
  </Panel>;
}
