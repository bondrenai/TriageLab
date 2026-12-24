import { request } from "./api-client.ts";
import type {
  ConnectionConfig, ConnectionCredential, ConnectionInput, ConnectionStatus, ConnectionTestResult,
} from "./types/connection";
import type { TicketSource } from "./types/ticket";

export const listConnections = () =>
  request<{ connections: ConnectionStatus[] }>("/api/tickets/connections");

export const createConnection = (input: ConnectionInput) =>
  request<{ id: string }>("/api/tickets/connections", { method: "POST", body: JSON.stringify(input) });

export const updateConnection = (id: string, input: ConnectionInput) =>
  request<{ id: string }>(`/api/tickets/connections/${id}`, { method: "PUT", body: JSON.stringify(input) });

export const deleteConnection = (id: string) =>
  request<void>(`/api/tickets/connections/${id}`, { method: "DELETE" });

// Test proposed settings before saving them. The token is optional when the
// caller wants to verify an environment-variable credential instead.
export const testConnection = (input: ConnectionInput) =>
  request<ConnectionTestResult>("/api/tickets/connections/test", { method: "POST", body: JSON.stringify(input) });

// Test a saved connection, keeping its stored credential when no replacement
// token is supplied.
export const testSavedConnection = (id: string, input: ConnectionInput) =>
  request<ConnectionTestResult>(`/api/tickets/connections/${id}/test`, { method: "POST", body: JSON.stringify(input) });

export const beginZendeskConnect = (id: string) =>
  request<{ url: string }>(`/api/tickets/c/${encodeURIComponent(id)}/oauth/start`, { method: "POST" });

export const writeCapability = (source: TicketSource) =>
  source === "github" || source === "gitlab" || source === "linear"
    ? { field: "investigation_comments" as const, label: "Post investigation comments on completed runs" }
    : { field: "internal_notes" as const, label: "Post internal notes on completed runs" };

const emptyConfig = (source: TicketSource): ConnectionConfig => ({
  source, poll_seconds: 0, internal_notes: false, investigation_comments: false,
  policy: { tag: source === "zendesk" ? "support" : "reproduce", auto_questions: false, max_questions: 0 },
});

export interface FormState {
  label: string;
  source: TicketSource;
  repository: string;
  workspace: string;
  team: string;
  origin: string;
  email: string;
  subdomain: string;
  clientID: string;
  redirectURI: string;
  credential: ConnectionCredential["mode"];
  token: string;
  tokenEnv: string;
  pollSeconds: string;
  writes: boolean;
}

export function formFrom(source: TicketSource, status?: ConnectionStatus): FormState {
  const config = status?.config;
  const capability = writeCapability(source).field;
  return {
    label: status?.label ?? "",
    source,
    repository: config?.repository ?? "",
    workspace: config?.workspace ?? "",
    team: config?.team ?? "",
    origin: config?.origin ?? "",
    email: config?.email ?? "",
    subdomain: config?.subdomain ?? "",
    clientID: config?.client_id ?? "",
    redirectURI: config?.redirect_uri ?? "",
    credential: status?.credential.mode ?? "stored",
    token: "",
    tokenEnv: config?.token_env ?? "",
    pollSeconds: String(config?.poll_seconds ?? 0),
    writes: config ? Boolean(config[capability]) : false,
  };
}

// The server replaces the whole config, so an edit starts from the saved one to
// keep the policy and limits this form does not show.
export function configFrom(form: FormState, saved?: ConnectionConfig): ConnectionConfig {
  const config = saved ? { ...saved } : emptyConfig(form.source);
  config.poll_seconds = Number(form.pollSeconds) || 0;
  config[writeCapability(form.source).field] = form.writes;
  const tokenEnv = form.credential === "env" ? form.tokenEnv.trim() : "";
  switch (form.source) {
    case "github":
      config.repository = form.repository.trim();
      config.token_env = tokenEnv;
      break;
    case "gitlab": {
      config.repository = form.repository.trim();
      const origin = form.origin.trim().replace(/\/+$/, "");
      config.origin = origin || undefined;
      config.token_env = tokenEnv;
      break;
    }
    case "linear":
      config.workspace = form.workspace.trim();
      config.team = form.team.trim().toUpperCase();
      config.token_env = tokenEnv;
      break;
    case "bondren":
      config.origin = form.origin.trim().replace(/\/+$/, "");
      config.token_env = tokenEnv;
      break;
    case "jira":
      config.origin = form.origin.trim().replace(/\/+$/, "");
      config.email = form.email.trim();
      config.token_env = tokenEnv;
      break;
    default:
      config.subdomain = form.subdomain.trim();
      config.client_id = form.clientID.trim();
      config.redirect_uri = form.redirectURI.trim();
  }
  return config;
}
