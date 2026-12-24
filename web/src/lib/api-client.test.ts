import { test } from "node:test";
import assert from "node:assert/strict";
import { APIError, request, retainedData } from "./api-client.ts";

test("request dispatches triagelab:unauthorized on 401 except for /api/auth/login", async () => {
  const originalFetch = globalThis.fetch;
  const originalWindow = globalThis.window;
  const events: string[] = [];

  try {
    globalThis.window = {
      dispatchEvent(event: Event) {
        events.push(event.type);
        return true;
      },
    } as unknown as Window & typeof globalThis;

    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ error: "Sign in to use the workspace" }), {
        status: 401,
        headers: { "Content-Type": "application/json" },
      })) as typeof fetch;

    await assert.rejects(() => request("/api/auth/login", { method: "POST" }), APIError);
    assert.deepEqual(events, []);

    await assert.rejects(() => request("/api/auth/admin/users"), APIError);
    assert.deepEqual(events, ["triagelab:unauthorized"]);

    await assert.rejects(() => request("/api/runs"), APIError);
    assert.deepEqual(events, ["triagelab:unauthorized", "triagelab:unauthorized"]);
  } finally {
    globalThis.fetch = originalFetch;
    globalThis.window = originalWindow;
  }
});

test("a failed refresh keeps the last good data until access is refused", () => {
  const report = { run_id: "r1" };
  assert.equal(retainedData(report, null), report);
  assert.equal(retainedData(report, new TypeError("Failed to fetch")), report);
  assert.equal(retainedData(report, new APIError("Bad gateway", 502)), report);
  for (const status of [401, 403, 404]) assert.equal(retainedData(report, new APIError("Refused", status)), undefined);
  assert.equal(retainedData(undefined, new TypeError("Failed to fetch")), undefined);
});
