import { request } from "./api-client";
import type { Repository, RepositoryInput } from "./types/repository";

const path = (id: string) => `/api/repositories/${encodeURIComponent(id)}`;

export const listRepositories = () => request<{ repositories: Repository[] }>("/api/repositories");
export const getRepositoryRefs = (id: string, signal: AbortSignal) =>
  request<{ default_branch: string; tags: string[] }>(`${path(id)}/refs`, { signal });

export const saveRepository = ({ id, input }: { id?: string; input: RepositoryInput }) =>
  request<unknown>(id ? path(id) : "/api/repositories", {
    method: id ? "PUT" : "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
  });

export const removeRepository = (id: string) => request<void>(path(id), { method: "DELETE" });
