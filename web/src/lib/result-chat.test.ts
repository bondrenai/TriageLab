import assert from "node:assert/strict";
import test from "node:test";
import { QueryClient } from "@tanstack/react-query";
import { showAskedQuestion } from "./result-chat.ts";
import type { ResultChat } from "./types/result-chat.ts";

test("a poll already in flight cannot overwrite the accepted question", async () => {
  const client = new QueryClient();
  const queryKey = ["runs", "r1", "chat"];
  const idle: ResultChat = { messages: [], status: "idle", can_ask: true, max_message_bytes: 4096 };
  const answering: ResultChat = { ...idle, status: "answering" };
  client.setQueryData(queryKey, idle);

  let answerPoll = (_: ResultChat) => {};
  const poll = client.fetchQuery({ queryKey, queryFn: () => new Promise<ResultChat>(resolve => { answerPoll = resolve; }) })
    .catch(() => undefined);
  await showAskedQuestion(client, queryKey, answering);
  answerPoll(idle);
  await poll;
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.deepEqual(client.getQueryData(queryKey), answering);
  client.clear();
});
