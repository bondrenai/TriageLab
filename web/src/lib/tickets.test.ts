import assert from "node:assert/strict";
import test from "node:test";
import { ticketReference } from "./tickets.ts";

const gitlab = "https://gitlab.example.com/group/project";
const jira = "https://acme.atlassian.net";
const bondren = "https://app.bondren.example";
const uuid = "0b8f7a52-6a1c-4c7e-9a51-0d6f3b1f2c11";

test("issue URLs from the selected connection reduce to their reference", () => {
  assert.equal(ticketReference("gitlab", gitlab, ` ${gitlab}/-/issues/42?tab=notes#note_7 `), "42");
  assert.equal(ticketReference("gitlab", gitlab, "https://GitLab.example.com/Group/Project/-/issues/42/"), "42");
  assert.equal(ticketReference("gitlab", gitlab, "gitlab.example.com/group/project/-/issues/42"), "42");
  assert.equal(ticketReference("jira", jira, `${jira}/browse/OPS-42?focusedId=1`), "OPS-42");
  assert.equal(ticketReference("bondren", bondren, `${bondren}/work/support/${uuid}/`), uuid);
});

test("issue URLs from another project or site are refused", () => {
  for (const url of [
    "https://gitlab.example.com/group/other/-/issues/42",
    "https://gitlab.example.com/group/project/sub/-/issues/42",
    "https://gitlab.example.com/group/project-two/-/issues/42",
    "https://gitlab.com/group/project/-/issues/42",
    `https://evil.example/?next=${gitlab}/-/issues/42`,
    `${gitlab}/-/merge_requests/42`,
    `${gitlab}/-/issues/12345678901234567890`,
  ]) assert.equal(ticketReference("gitlab", gitlab, url), undefined, url);
  assert.equal(ticketReference("jira", jira, "https://other.atlassian.net/browse/OPS-42"), undefined);
  assert.equal(ticketReference("jira", jira, `${jira}/browse/`), undefined);
  assert.equal(ticketReference("bondren", bondren, `https://other.bondren.example/work/support/${uuid}`), undefined);
});

test("plain references pass through trimmed", () => {
  assert.equal(ticketReference("gitlab", gitlab, " 42 "), "42");
  assert.equal(ticketReference("jira", jira, "OPS-42"), "OPS-42");
  assert.equal(ticketReference("bondren", bondren, uuid), uuid);
  assert.equal(ticketReference("github", "https://github.com/owner/repo", "42"), "42");
});
