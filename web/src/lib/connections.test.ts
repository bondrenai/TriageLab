import assert from "node:assert/strict";
import test from "node:test";
import { configFrom, formFrom } from "./connections.ts";
import type { ConnectionConfig, ConnectionStatus } from "./types/connection.ts";

const status = (config: ConnectionConfig): ConnectionStatus => ({
  id: "c1", label: "Support", source: config.source!, account: "https://app.example", running: true, connected: true,
  credential: { mode: "stored" }, config,
});
const sent = (config: ConnectionConfig) => JSON.parse(JSON.stringify(config));

test("editing a connection keeps the saved policy and limits the form does not show", () => {
  const saved = status({
    source: "bondren", origin: "https://app.example", poll_seconds: 60, internal_notes: false, investigation_comments: false,
    max_auto_runs_per_day: 2,
    policy: {
      tag: "triage", priorities: ["high"], auto_questions: true, max_questions: 2, auto_runs: true,
      match_condition: "ticket.status == \"open\"",
    },
  });
  const edited = configFrom({ ...formFrom("bondren", saved), pollSeconds: "120", writes: true }, saved.config);
  assert.deepEqual(sent(edited), { ...saved.config, token_env: "", poll_seconds: 120, internal_notes: true });
  assert.equal(saved.config.poll_seconds, 60);
});

test("clearing the GitLab instance returns the connection to the default origin", () => {
  const saved = status({
    source: "gitlab", repository: "group/project", origin: "https://gitlab.example.com", poll_seconds: 0,
    internal_notes: false, investigation_comments: false, policy: { tag: "reproduce", auto_questions: false, max_questions: 0 },
  });
  const edited = configFrom({ ...formFrom("gitlab", saved), origin: "" }, saved.config);
  assert.equal("origin" in sent(edited), false);
});

test("a new connection starts from the review-only policy", () => {
  const config = configFrom({ ...formFrom("github"), repository: " owner/repo " });
  assert.deepEqual(config.policy, { tag: "reproduce", auto_questions: false, max_questions: 0 });
  assert.equal(config.repository, "owner/repo");
});
