import { request } from "./api-client.ts";
import type { QueryClient } from "@tanstack/react-query";
import type { ResultChat } from "./types/result-chat";

export const getResultChat = (id: string) => request<ResultChat>(`/api/runs/${encodeURIComponent(id)}/chat`);
export const askResultChat = (id: string, message: string) => request<ResultChat>(`/api/runs/${encodeURIComponent(id)}/chat`, {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ message }),
});

// A poll the server answered before it accepted the question may still be in
// flight; without the cancel its older transcript would replace this one.
export async function showAskedQuestion(client: QueryClient, queryKey: readonly string[], chat: ResultChat) {
  await client.cancelQueries({ queryKey, exact: true });
  client.setQueryData(queryKey, chat);
}
