import { request } from "./api-client";
import type { Repository, RepositoryInput } from "./types/repository";

const path = (id: string) => `/api/repositories/${encodeURIComponent(id)}`;

export interface RepositoryMutationResponse {
  repositories: Repository[];
  sync_warning?: string;
}

export const listRepositories = () => request<{ repositories: Repository[] }>("/api/repositories");
export const getRepositoryRefs = (id: string, signal: AbortSignal) =>
  request<{ default_branch: string; tags: string[] }>(`${path(id)}/refs`, { signal });
export const getRepositoryConfigMap = () =>
  request<Record<string, unknown>>("/api/repositories/configmap");

export const saveRepository = ({ id, input }: { id?: string; input: RepositoryInput }) =>
  request<RepositoryMutationResponse>(id ? path(id) : "/api/repositories", {
    method: id ? "PUT" : "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
  });

export const removeRepository = (id: string) =>
  request<RepositoryMutationResponse>(path(id), { method: "DELETE" });
