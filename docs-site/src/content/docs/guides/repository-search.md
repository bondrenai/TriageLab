---
title: Search GitHub repositories
description: Deploy the code-search MCP server through kagent and select pinned GitHub commits without changing your sandbox image.
---

A workspace admin can register GitHub.com repositories for investigators. On **New investigation**, select the repositories that relate to the symptom, choose a branch, tag, or commit, and optionally describe each repository's role. **Browse tags** loads up to 50 tags. The picker qualifies a chosen tag as `tags/<name>` so a branch with the same name stays distinct. An empty ref uses the repository's default branch. The workspace resolves each ref to a pinned 40-character commit SHA when the run starts.

**Skip repository access for this run** overrides all preselected repositories. Repository selection never replaces your sandbox image: every run executes in the sandbox template you choose, while code search runs as read-only MCP tools (`search_code`, `find_files`, `read_code`).

## Deploy the code-search MCP server

TriageLab deploys container-backed MCP servers using `kmcp` (`kagent.dev/v1alpha1` `MCPServer`) paired with kagent's `RemoteMCPServer` (`api.kagent.dev/v1alpha3`). The code-search server ships inside the standard TriageLab container image (`triagelab code-search-mcp`), so no separate search image or custom sandbox build is required.

1. Install `kmcp` `v0.4.0` in your cluster:

```sh
helm install kmcp-crds oci://ghcr.io/kagent-dev/kmcp/helm/kmcp-crds --version 0.4.0 --namespace kagent
helm install kmcp oci://ghcr.io/kagent-dev/kmcp/helm/kmcp --version 0.4.0 --namespace kagent
```

2. Render the workspace manifest with your digest-pinned TriageLab image to include the `triagelab-code-search` `MCPServer`, its paired `RemoteMCPServer`, and the tool bindings on `triagelab-investigator`:

```sh
triagelab manifest \
  --code-search-image 'ghcr.io/bondrenai/triagelab@sha256:<published-digest>' \
  > triagelab-resources.json
```

You can also deploy custom MCP servers (HTTP or stdio) — or connect to external remote MCP servers — from **Agents → MCP servers** in the workspace UI or with `triagelab mcp-manifest --definition server.json`.

## Register repositories and sync the allowlist

Under **Repositories**, register an `owner/name` pair:

- Use anonymous access for public repositories, or configure an environment variable (`token_env`) backed by a Kubernetes Secret mounted via `secretRefs` on the `triagelab-code-search` `MCPServer` for private repositories.
- Optional include and exclude globs scope large repositories to the relevant directories.
- **Preselect** controls defaults on the **New investigation** form; run users can remove any preselected repository.

When resource writes are enabled, saving a repository automatically syncs the non-secret allowlist ConfigMap (`triagelab-code-search-repos`, mounted at `/configmaps/triagelab-code-search-repos/repositories.json`). Without resource writes, export the ConfigMap from `GET /api/repositories/configmap` and apply it in your namespace. The code-search MCP server reloads the ConfigMap automatically and refuses any repository outside that allowlist.

The CLI reads the same registry under `<output>/.repos`. Pass the same output directory as the workspace. CLI runs select repositories explicitly:

```sh
triagelab investigate --config workspace.json --output reports \
  --description "Some checkouts are charging customers twice" \
  --github-repo acme/checkout@v2.4.1 --github-repo acme/payment-sdk@v3 \
  --github-role 'acme/payment-sdk=Client library used by checkout'
```

Use `--dry-run` to check these selections locally. Ticket launches and inbound MCP launches use their existing intake and do not attach registered repositories.

## How code search works during an investigation

When repositories are selected, TriageLab pins each ref to its commit SHA, records the pinned commits in the report, and passes them in `run_context.repositories`. The investigator calls three read-only MCP tools without spending sandbox experiment budget:

- `search_code` (`mode="keyword"` for BM25 over 60-line windows, or `mode="exact"` for case-insensitive literal matches, batching up to four queries per call)
- `find_files` (glob or substring path search across the indexed commit)
- `read_code` (bounded line ranges with SHA-256 verification)

Whole repositories up to 24,000 eligible files and 320 MiB of text are streamed into a verified, cached commit bundle (GitHub archive limits: 512 MiB compressed, 2 GiB unpacked, 100,000 entries); larger repositories fall back to a ranked 200-file sample. Code read by the investigator can reach its configured model provider. Direct `read_code` and `read_sandbox_file` responses in repository-enabled reports are summarized by response hash and byte size.
