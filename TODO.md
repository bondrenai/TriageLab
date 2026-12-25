# Roadmap

Completed work, run logs, and alpha-API limits live in
[docs/verification.md](docs/verification.md), [docs/upstream.md](docs/upstream.md),
and git history.

## Near-term

- [ ] **Re-enable live verification.** [Live verification](.github/workflows/live.yml)
      is disabled (last run 2026-11-22; last recorded gVisor pass `44002446483`,
      2026-11-17). Verify PR #18's fixes, a model-backed run using code-search
      MCP tools (#16, private-repo Secrets, retrieval/reproduction budget), and
      `microvm` reliability on 1.0.0 pins (1/5 rc3 runs failed pre-`task_failure`;
      lifecycle, egress denial, pause/resume unverified on `microvm`). Also cover
      failure paths, declarative/BYO investigators with external MCP tools, and a
      UI folder upload of `examples/missing-orders` ([demo](docs/demo.md); arm64
      Docker Desktop via Linux container is undocumented/unsupported).
- [ ] **Replace `gpt-4.1` before 2027-01-14.** Move the private build-VM
      `results-chat` gateway off `gpt-4.1` ahead of shutdown
      ([upstream](docs/upstream.md), [build VM](docs/build-vm-chat-mcp.md));
      editor/bundle `api_format: responses` also awaits a live model call.
- [ ] **Run the 75-case corpus live.** 74/75 cases (3 prompt-injection baits,
      20 upstream pairs) have never met a model. Run authored cases first, then
      repeated upstream pairs across models to calibrate localization terms and
      matchers; later expand the upstream track ([corpus](docs/corpus.md),
      [verification](docs/verification.md#evaluation-corpus-december-19-2026)).
- [ ] **Harden code search.** Add endpoint auth and per-run repository scoping
      instead of relying on `NetworkPolicy` and transcript checks; verify
      `NetworkPolicy` enforcement on enforcing CNIs
      ([repository search](docs-site/src/content/docs/guides/repository-search.md)).
      List repos directory-by-directory past GitHub's recursive tree limit
      (`torvalds/linux`, `elastic/elasticsearch`, `elastic/kibana`).
- [ ] **Cut a tagged release.** Run [release.yml](.github/workflows/release.yml)
      and verify the published `ghcr.io` image (incl. `linux/arm64`), OCI chart,
      provenance attestation, and CLI binaries end to end with a model-backed run
      and ticket-state persistence (local image/chart only ran 2026-11-09).

## Pilots & hardening

- [ ] **Ticket and automation pilots.** Pilot Zendesk (internal notes), GitHub
      (private issues, uncertain delivery), Linear (fixture-only), Bondren, JSM
      internal-note visibility (Jira Cloud passed 2026-11-11), and GitLab.com
      (CE passed 2026-11-12). Exercise `auto_comments` (fixture-verified
      2026-11-13) and CEL / `auto_question_condition`
      ([CEL demo](docs/cel-demo.md), [policies](examples/cel-policies/)); tune
      sanitizers from held drafts and blocked notes before widening replies.
- [ ] **GitOps, identity, and public MCP.** Pilot alpha CRDs with Argo CD/Flux
      and token rotation ([GitOps](docs-site/src/content/docs/guides/gitops.md)),
      an OAuth API client ([API clients](docs-site/src/content/docs/guides/api-clients.md)),
      account workflows and Zitadel Login v2 in a browser ([UI](docs/ui.md)), and
      real HTTPS + OAuth before publishing MCP (build-VM gateway lacks per-user
      attribution; [chat/MCP](docs-site/src/content/docs/guides/chat-mcp.md)).
- [ ] **Telemetry and sandboxes.** Re-run telemetry on a *successful* model run
      and live ticket actions (2026-11-09 covered failure). Validate more
      sandbox templates (non-Python, networking/Kubernetes, editor-authored with
      one egress-granted run).
- [ ] **Export and boundaries.** Add exact binary artifact export over upstream
      gRPC file transfer (limits, checksums, resume). Harden capability
      boundaries: sandbox-scoped credentials, server-side process-count/time
      admission, and removing runtime file builtins once upstream allows it.
