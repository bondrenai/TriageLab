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

2. Render the workspace manifest with your digest-pinned TriageLab image to include the `triagelab-code-search` `MCPServer`, its paired `RemoteMCPServer`, its ingress `NetworkPolicy`, and the tool bindings on `triagelab-investigator`:

```sh
triagelab manifest \
  --code-search-image 'ghcr.io/bondrenai/triagelab@sha256:<published-digest>' \
  > triagelab-resources.json
```

Add `--code-search-secret github-code-search` when any registered repository is private. See [Private repositories](#private-repositories).

You can also deploy custom MCP servers (HTTP or stdio) — or connect to external remote MCP servers — from **Agents → MCP servers** in the workspace UI or with `triagelab mcp-manifest --definition server.json`.

## Register repositories and sync the allowlist

Under **Repositories**, register an `owner/name` pair:

- Use anonymous access for public repositories. Private repositories need a token from an environment variable, as described below.
- Optional include and exclude globs scope large repositories to the relevant directories.
- Dependency and build-output directories (`node_modules`, `.venv`, `venv`, `__pycache__`, `.pytest_cache`, `.ruff_cache`, `dist`, `build`) are skipped by default. If a repository tracks source in one, add an include glob that names the directory, such as `src/go/build/**`. Include globs restrict the repository to what they match, so list the other directories you need too. `.git`, credential directories, and credential files are always skipped.
- **Preselect** controls defaults on the **New investigation** form; run users can remove any preselected repository.

When resource writes are enabled, saving a repository automatically syncs the non-secret allowlist ConfigMap (`triagelab-code-search-repos`, mounted at `/configmaps/triagelab-code-search-repos/repositories.json`). Without resource writes, export the ConfigMap from `GET /api/repositories/configmap` and apply it in your namespace. The code-search MCP server reloads the ConfigMap automatically and refuses any repository outside that allowlist.

### Private repositories

The workspace and the code-search server each read GitHub on their own, so both need the token:

1. Create a fine-grained token with read access to the contents of the registered repositories only.
2. Store it in a Kubernetes Secret. Each key becomes an environment variable of the code-search server:

```sh
kubectl --namespace kagent create secret generic github-code-search \
  --from-literal=GITHUB_CONTENTS_TOKEN="$GITHUB_CONTENTS_TOKEN"
```

3. Render the manifest with `--code-search-secret github-code-search` and apply it.
4. Start the workspace with the same variable set. In **Repositories**, choose **Token from a server environment variable** and enter `GITHUB_CONTENTS_TOKEN`.

A token saved with **Store a token on the server** stays in the workspace. The code-search server cannot read it, so its tools report HTTP 404 for a private repository.

The code-search endpoint has no authentication of its own. Any pod that can reach its Service can read the source of every registered repository, including private ones. The rendered manifest includes an ingress-only `networking.k8s.io/v1` `NetworkPolicy` named `triagelab-code-search` targeting pods labeled `app.kubernetes.io/name: triagelab-code-search`, `app.kubernetes.io/instance: triagelab-code-search`, and `app.kubernetes.io/managed-by: kmcp` (the defaults set by `kmcp` `v0.4.0`). It allows TCP port `8084` only from:

- the `kagent` controller pod in the `kagent` namespace (`app.kubernetes.io/component: controller`, `app.kubernetes.io/instance: kagent`, `app.kubernetes.io/name: kagent`) for `RemoteMCPServer` tool discovery, and
- Agent Substrate's `atenet-egress` pod in `ate-system` (`kubernetes.io/metadata.name: ate-system` and `app: atenet-egress`), through which Actor runtime tool calls arrive.

Egress is intentionally left unrestricted because the server resolves DNS and fetches GitHub API metadata and archives over HTTPS. If you install kagent, Substrate, or `kmcp` into different namespaces or release names, update the policy selectors to match.

Kubernetes enforces `NetworkPolicy` only when the cluster's CNI supports it; kind's default `kindnet` does not enforce `NetworkPolicy` unless configured with a policy-enforcing CNI (such as Calico or Cilium). Keep the Service inside the cluster, and note that endpoint authentication and per-run repository scoping remain open: any allowed caller—or any pod on a cluster without policy enforcement—can read every repository in the allowlist.

A full commit SHA is accepted when GitHub serves it under the repository's name, which includes commits that exist only in a fork, so check where a SHA from a ticket or issue comes from before you rely on it.

## Select repositories from the CLI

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

An agent you define yourself needs these three tools selected under **MCP servers** before it can search code. The run is stopped if an investigator reads code from a registered repository that you did not select for that run, including when you selected none.

Code read by the investigator can reach its configured model provider. Reports save `read_code` responses as a hash and byte size, and in repository-enabled runs `read_sandbox_file` responses too. A saved `search_code` response also keeps the matching paths and line ranges, without the source text.

## Large repositories

The server indexes every eligible text file of the pinned commit. The first search of a commit downloads and indexes it, which takes about 15 to 30 seconds for repositories such as `kubernetes/kubernetes` or `grafana/grafana`. Later searches of that commit reuse the index. If indexing takes longer than a tool call may last, the tool asks the investigator to call again, and the work continues in the meantime.

| Limit | What happens past it |
| --- | --- |
| 320 MiB of eligible text | The server indexes a ranked sample of 200 files. The tools report `coverage: "sample"`, so the investigator knows that a missing result proves nothing. The first tool call for a commit ranks the sample, and later calls and runs reuse it. |
| 512 MiB of index memory | The commit is refused. Data with many distinct words, such as lists of IDs or hashes, can reach this well below 320 MiB of text. |
| 512 MiB compressed or 2 GiB unpacked archive | The repository is refused. |
| 100,000 files and directories, or a listing that GitHub cuts short | The repository is refused. This includes `torvalds/linux` and `elastic/elasticsearch`. |

Include and exclude globs reduce the eligible text, so they can bring a repository back under the text and index memory limits. They do not change the archive and listing limits.

Source text stays on the container's disk and only the search index is held in memory. The rendered server has a 2 GiB memory limit and keeps up to eight indexes ready, within an estimated 1 GiB of index memory and 640 MiB of source text. Both caches are temporary, and a restarted server downloads and indexes again.
