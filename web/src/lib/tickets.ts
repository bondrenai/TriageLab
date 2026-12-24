import { request } from "./api-client.ts";
import type { ProcedureVersion, TicketAction, TicketCase, TicketProcedure, TicketSource, TicketWorkspace } from "./types/ticket";

export function orderedProcedures(version: ProcedureVersion): TicketProcedure[] {
  return [...(version.additional_procedures ?? []), version.procedure];
}

const issuePaths: Partial<Record<TicketSource, RegExp>> = {
  bondren: /^\/work\/support\/([0-9a-f-]{36})(?:\/|$)/i,
  gitlab: /^\/-\/issues\/([1-9][0-9]{0,18})(?:\/|$)/,
  jira: /^\/browse\/([^/]+)\/?$/,
};

// A Bondren issue can be referenced by its ID, its issue URL, or its number;
// a pasted URL reduces to the issue ID segment. A GitLab issue can be
// referenced by its URL or number; a pasted URL reduces to the issue number.
// A Jira issue can be referenced by its key, its URL, or its numeric id; a
// pasted URL reduces to the key segment. Other sources use numbers. A URL that
// is not an issue of the connection's account returns undefined: its number
// would open an unrelated ticket here.
export function ticketReference(source: TicketSource, account: string, value: string): string | undefined {
  const trimmed = value.trim();
  const issuePath = issuePaths[source];
  if (!issuePath || !trimmed.includes("/")) return trimmed;
  try {
    const url = new URL(trimmed.includes("://") ? trimmed : `https://${trimmed}`);
    const base = new URL(account);
    const project = base.pathname.replace(/\/$/, "");
    if (url.origin !== base.origin || !url.pathname.toLowerCase().startsWith(`${project.toLowerCase()}/`)) return undefined;
    return issuePath.exec(url.pathname.slice(project.length))?.[1];
  } catch {
    return undefined;
  }
}

export const foreignReferenceMessage = (account: string) =>
  `This URL is not an issue in ${account.replace("https://", "")}. Choose the matching connection, or paste an issue URL from this one.`;

export const readTicketWorkspace = () => request<TicketWorkspace>("/api/tickets");

const connectionPath = (connection: string, suffix = "") =>
  `/api/tickets/c/${encodeURIComponent(connection)}${suffix}`;

export const takeTicketAction = ({ connection, id, action, revision, plan, agent }: TicketAction) =>
  request<TicketCase>(`${connectionPath(connection)}/${encodeURIComponent(id)}/${action}`, {
    method: "POST",
    body: JSON.stringify(action === "route" ? { revision, agent } : { revision, plan }),
  });

export const beginZendeskOAuth = (connection: string) =>
  request<{ url: string }>(connectionPath(connection, "/oauth/start"), { method: "POST" });

export const saveProcedure = (connection: string, version: ProcedureVersion) =>
  request<ProcedureVersion>(connectionPath(connection, "/procedure"), { method: "POST", body: JSON.stringify(version) });

export const previewProcedure = (connection: string, id: string, procedure: TicketProcedure) =>
  request<TicketCase>(`${connectionPath(connection)}/${encodeURIComponent(id)}/procedure-preview`, { method: "POST", body: JSON.stringify(procedure) });

export interface ConditionDiagnostic {
  message: string;
  line?: number;
  column?: number;
}

export const validateTicketCondition = (connection: string, expression: string, signal: AbortSignal) =>
  request<ConditionDiagnostic[]>(connectionPath(connection, "/procedure/validate-condition"), {
    method: "POST", body: JSON.stringify({ expression }), signal,
  });
