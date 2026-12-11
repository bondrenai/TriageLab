---
title: Search GitHub repositories
description: Enable offline hybrid code search for manually launched investigations.
---

A workspace admin can register GitHub.com repositories for investigators. On **New investigation**, select the repositories that relate to the symptom, choose a branch, tag, or commit, and optionally describe each repository's role. **Browse tags** loads up to 50 tags. The picker qualifies a chosen tag as `tags/<name>` so a branch with the same name stays distinct. An empty ref uses the repository's default branch. The workspace resolves each ref to a commit when the run starts.

**Skip repository access for this run** overrides all preselected repositories. A run with an empty selection uses its ordinary sandbox and makes zero GitHub snapshot requests. Retained sandboxes keep their original selection across rounds.

## Enable the search sandbox

Build the bundled image on the development VM and publish it to a registry your sandbox workers can pull. Replace the example registry with your own. Use the published digest from the build output when rendering the deployment manifest.

```sh
docker buildx build --platform linux/amd64 \
  --tag registry.example.com/triagelab/code-search:v1 \
  --push deploy/code-search

triagelab manifest \
  --repository-image 'registry.example.com/triagelab/code-search@sha256:<published-digest>' \
  > triagelab-resources.json
```

Install the rendered resources in your dedicated deployment using the usual manifest workflow. The manifest includes the investigator prompt and a separate `triagelab-code-search` SandboxTemplate. Use a build platform that matches the workers. Set the following field in the investigation configuration for `serve` and `investigate`, then restart the workspace. For Helm deployments, set `config.repository_template` in the workspace values. The template must exist in every namespace where repository-enabled runs are started.

```json
"repository_template": "triagelab-code-search"
```

Under **Repositories**, register an owner/name pair. Use anonymous access for public source, or configure a repository-limited GitHub credential with read access to contents. The server can store the token privately or read it from a named environment variable. Optional include and exclude globs scope large repositories to the relevant directories. **Preselect** controls the new investigation form. Each run user can remove any preselected repository.

The CLI reads the same registry under `<output>/.repos`. Pass the same output directory as the workspace. CLI runs select repositories explicitly.

```sh
triagelab investigate --config workspace.json --output reports \
  --description "Some checkouts are charging customers twice" \
  --github-repo acme/checkout@v2.4.1 --github-repo acme/payment-sdk@v3 \
  --github-role 'acme/payment-sdk=Client library used by checkout'
```

Use `--dry-run` to check these selections locally. Ticket launches and inbound MCP launches use their existing intake and do not attach registered repositories.

## Investigate a symptom

The investigator can query the selected snapshots with the customer's wording. Hybrid search ranks code chunks using BM25 keyword matches and an embedding model trained on code. It combines their ranks and returns the repository, commit, relative path, and line range. Once a symbol or error string is known, exact search finds literal occurrences across the staged files. The investigator opens a few relevant lines and can run a behavioral experiment in the same sandbox.

The search image bundles its model and tokenizer. The helper builds and reuses vectors inside the run's sandbox. It reports partial semantic coverage when its indexing budget runs out. Each helper invocation uses one process start from the experiment budget. Up to four queries can share one invocation.

A run can select up to eight repositories and stage up to 200 UTF-8 text files and 8 MiB across them, with 256 KiB per file. Narrow the include globs to improve coverage. Filtered, credential-like, binary, oversized and over-budget files are skipped. Separate compressed, expanded and archive-entry limits can reject an entire fetch. The report records each snapshot's commit, tree digest, file count and skipped count. A search miss only covers the files and chunks actually searched.

Code read by the investigator can reach its configured model provider. Direct file-read responses in repository-enabled reports are summarized by response hash and size. Process output, search queries and analysis can still contain private information. Review reports before sharing them.
