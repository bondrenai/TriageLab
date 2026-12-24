# Roadmap

- [x] Add per-run GitHub repository selection and code search for manual investigations,
      served by an MCP server deployed through kagent and kmcp.
- [ ] Authenticate the code-search endpoint, and scope it to one run's repositories,
      instead of relying on a NetworkPolicy and the transcript check.
- [ ] List repositories past GitHub's recursive tree limit (`torvalds/linux`,
      `elastic/elasticsearch`) one directory at a time. They are refused today.
- [ ] Evaluate symptom-to-code retrieval and the remaining reproduction budget on resolved cases in the live sandbox.

- [x] Add opt-in GitOps reconciliation for namespaced ticket connections and
      procedures, with Secret references, UI ownership protection, and retained
      case state on deletion. See the [GitOps guide](docs-site/src/content/docs/guides/gitops.md).
- [x] Verify a model-backed investigation from GitOps-managed connections and
      procedures against a real self-managed GitLab instance. Approval gating,
      CR updates, input hashes, failed/corrected sandbox processes, restart
      persistence, and independent cleanup passed on the build VM.
- [ ] Pilot these alpha CRDs with Argo CD or Flux; verify synchronization and
      pod-projected API-token rotation. See [verification](docs/verification.md).

- [x] Support folder upload, history filtering, a bounded workspace run queue,
      and CLI repository filtering with an offline intake check.
- [ ] Verify a folder upload of `examples/missing-orders` from the New investigation
      form through a live run. The
      offline scorer regression check (`TestMissingOrdersScorerMatchesRecordedDemo`),
      `make test-demo-integration` (`TestLiveMissingOrders`), and
      `make test-steer-integration` (`TestLiveInvestigationSteer`) are wired
      into `scripts/live-verify.sh` and `.github/workflows/live.yml`; both
      passed live in gVisor run `44002446483` (2026-11-17). A run
      started from a labelled GitHub issue has been verified, including the
      posted comment. Since 2026-11-12 it is the main demonstration: the
      workspace's bundled example, `make demo`, and the quickstart example, after
      three live runs reproduced the loss, rejected the customer's theory, and
      verified a correction. See [verification](docs/verification.md) and the
      [demonstration notes](docs/demo.md). Those runs used a local arm64 Docker
      Desktop cluster reached through a Linux container, a path that is not
      documented or supported yet.

- [x] Verify CEL automatic launch against live Jira and kagent on the build VM.
      The same synthetic issue exercised a blocking and an allowing rule.
- [ ] Pilot CEL procedure routing and conditional evidence with more ticket types.
      CEL clarification eligibility (`policy.auto_question_condition`, fail-closed
      inside `assessProcedure()`, plus UI/CRD schema) is now implemented and
      unit-tested; the demonstration script and its test-guarded procedure set
      are in [docs/cel-demo.md](docs/cel-demo.md) and
      [examples/cel-policies](examples/cel-policies/) (and published on the docs
      site), while the live pilot run is still open.

- [x] Add saved, evidence-linked results chat and an authenticated HTTP MCP
      surface for reading, starting, and steering investigations. Agentgateway
      provides the optional remote OAuth edge; the workspace remains loopback.
      See [chat and MCP guide](docs-site/src/content/docs/guides/chat-mcp.md).
- [x] Verify results chat with the existing `gpt-4.1` credential and private
      HTTP MCP through agentgateway on the build VM. Real browser chat and all
      ten MCP tools passed, including start, pause, resume, close, saved evidence,
      and complete cleanup. See [build VM access](docs/build-vm-chat-mcp.md).
- [ ] Before publishing MCP, configure and verify the deployment's real HTTPS
      domain and OAuth provider. The private deployment uses API keys over SSH;
      its shared backend key does not establish per-user attribution.

- [x] Make investigation review and continuation easier: a compact brief,
      contextual evidence review, explicit execution/outcome/resource states,
      round history, and a queue showing the next useful action. New experiment
      assessments remain model analysis; older reports and retained sessions
      remain readable. See [workspace guide](docs/ui.md).
- [x] Add OAuth API clients: admins register clients with
      `investigations:run`/`investigations:read` scopes; applications use the
      RFC 6749 client credentials grant at `/oauth/token` and Bearer tokens on
      the run API, steering only the runs they started. Landed 2026-11-10 with
      the pinned zitadel/oidc v3.52.0 owning protocol handling (see
      [upstream record](docs/upstream.md) and the
      [API clients guide](https://bondrenai.github.io/TriageLab/guides/api-clients/)).
      Open: pilot one real integration end to end, and add RFC 8414 metadata
      or token introspection only when an integrator needs them.
- [x] Pause and resume investigations using the same sandbox and conversation.
      Verified 2026-11-10 with a real model: two rounds across process restart,
      sandbox and conversation restoration, preserved files and evidence, fresh
      caller credentials, and complete cleanup. The fork's separate retention
      test passed beyond the original expiry. Both passed again on kagent 1.0.0
      with the rebased fork. See [verification](docs/verification.md) and
      [lifecycle design](docs/durable-investigations.md).
- [x] Expand the evaluation corpus and back every expectation with a
      reference command: 35 authored cases and 20 real upstream issues at two
      commits each (40 cases). `make check` runs the authored oracle, and
      `make test-corpus-oracle-image` runs all 75 cases in the pinned sandbox
      image. The live harness refuses an upstream case that is not checked
      out. See [docs/corpus.md](docs/corpus.md) and
      [verification](docs/verification.md#evaluation-corpus-december-19-2026).
- [ ] Run the expanded corpus live and calibrate it. 74 of the 75 cases,
      including all three prompt-injection baits and every upstream pair,
      have never met a model: the oracle shows the expectations are real, not
      that an investigator can meet them. Start with the authored track, then
      compare models on the buggy/fixed pairs, and tune the localization
      terms and correction matchers from the first scorecards.
- [ ] Grow the upstream track along the procedure in docs/corpus.md: more
      projects, older reports that need a release tag as the evaluation point,
      and a second fixed point per issue where later releases regressed.
- [ ] Review held drafts and blocked notes from the first pilots and tune the
      input and output sanitizers: deny-list matching thresholds, per-source
      internal terms, and provenance of applied redactions, before widening
      automated replies.
- [ ] After the first tagged release, verify the *published* ghcr.io image and
      OCI chart end to end on a disposable deployment, including a real
      model-backed investigation and ticket-state persistence. (A live kind
      cluster already verified the local image and chart mechanics on
      2026-11-09: install, readiness, doctor, port-forward UI, loopback
      isolation, token rotation, failed-run report on the PVC, and full
      sandbox/session cleanup; the model call was the only unexercised step.)
      The reworked release workflow has itself never run: the CI gate, the
      linux/arm64 image, the provenance attestation, and the CLI binaries
      attached to the GitHub Release are all unexercised.
- [ ] Repeat the Zendesk pilot with a controlled requester inbox and verify
      internal note delivery. Run a controlled GitHub issue pilot covering
      clarification follow-ups, investigation comments, and uncertain delivery.
      Add a Linear pilot for one workspace and team covering the same sends
      (the connector is fixture-verified only). Then add Bondren with shared
      ticket identity and one owner for automated replies. Add a Jira pilot
      for one Cloud site covering the same sends (the connector is
      fixture-verified only, including the observed signed-attachment
      redirect shape). Add a GitLab pilot for one project on GitLab.com or a
      self-managed instance covering the same sends (the connector is
      fixture-verified only, including note-body normalization and the
      project uploads download). Use pilot evidence
      to guide procedure authoring and CEL. (The Jira pilot ran 2026-11-11
      against a real Cloud site: lookups, live signed attachment download,
      clarification with bounded follow-up, a model-backed two-round run
      approved from a Jira case, and internal-note delivery all passed; it
      found and fixed the issue-id/comment-id numeric collision, and a Jira
      Service Management project remains to be exercised for internal-note
      visibility. The GitLab connector passed live checks against a
      disposable self-managed CE 19.5.5 instance on 2026-11-12 — connection
      verification, upload download through real evidence preparation,
      clarification with a bounded follow-up, and investigation-comment
      delivery — which also found and fixed an undersized response bound in
      the connection probe. A GitOps-managed model-backed run from a GitLab
      case also passed; GitLab.com remains to be exercised. See
      [verification](verification.md).)
- [ ] Verify policy-driven investigation comments live: a procedure with
      `auto_comments` posting when its run completes, the automatic skip when
      the credential or connection is missing, and an operator-edited comment
      delivered exactly as reviewed. Fixture-verified 2026-11-13, including
      held edits that must not bypass the output sanitizer.
- [x] Exercise the new sign-in surface against real identity providers
      (done 2026-11-09 on the build VM: Keycloak 26 confidential client and
      Zitadel v4.20 public PKCE client, full authorization-code flows with
      admin/user/viewer role mapping and API enforcement; provider setup
      notes in docs/ui.md). The browser login-UI round trip was driven for
      Keycloak by form automation; Zitadel's Login v2 web-component UI was
      completed headlessly through the documented Session API, and its
      full-browser path remains manually unexercised. Implemented and
      race-tested: live user-store reload across CLI and a running server with
      advisory write locking and active-session revocation, plus a rotated,
      redacted action audit log (`<output>/.auth/audit.jsonl` and
      `GET /api/auth/admin/audit`). Still open: pilot the account workflow end to
      end (bootstrap, role changes, lockout recovery).
- [ ] Repeat telemetry verification with a **successful** model-backed
      investigation and live ticket actions (the 2026-11-09 collector check in
      docs/verification.md covered the failure path, HTTP routes, RPC metrics,
      and log correlation end to end).
- [ ] Harden capability boundaries: per-investigation sandbox-scoped credentials,
      enforce process-count/time admission server-side, and remove remaining
      investigator runtime file builtins when upstream supports it.
- [ ] The expanded `Live verification` workflow (`sandbox`, `investigation`,
      `pause`, `steer`, and `demo`) passed in full on gVisor in run
      `44002446483` (2026-11-17; see docs/verification.md). Still open: a
      `microvm` run, then failure scenarios (connection loss, model errors, TTL
      expiry, cancellation), and exercise a declarative custom investigator
      and a BYO runtime with a reviewed external MCP tool on the pinned release.
- [ ] Add exact binary artifact export through upstream gRPC file transfer, with
      size limits, checksums, and interruption recovery. MCP read-file content and
      command outputs are currently captured in the report.
- [ ] Repeat the `microvm` class of the `Live verification` workflow enough
      times to measure reliability: one of the first five runs of the earlier
      `microvm` CI job (on rc3) failed with an unrecorded cause, before reports
      kept `task_failure`. The workflow now also runs the sandbox lifecycle and
      egress-denial checks and pause/resume on that backend; none of it has run
      there on the 1.0.0 pins.
- [ ] Validate additional templates for networking/Kubernetes reproductions.
      Cover templates authored through the Sandboxes and Egress editors,
      including one egress-granted reproduction against a disposable deployment.
