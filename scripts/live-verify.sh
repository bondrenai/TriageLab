#!/usr/bin/env bash
# Run one opt-in live check against the disposable kind-triagelab deployment
# that scripts/install-dev.sh installed. It opens its own loopback port-forward
# (and mints a one-hour caller token for the kagent controller checks), then
# removes both. `investigation`, `pause`, `steer`, and `demo` call the model
# provider; `sandbox` and `code-search` do not. `code-search` proves only that
# the deployed kmcp `triagelab-code-search` MCPServer is reachable over loopback
# and answers Streamable HTTP `initialize` and `tools/list` with `search_code`,
# `find_files`, and `read_code`; it does not prove a model calling those tools
# through kagent, repository indexing/search, or private repository auth. A
# TRIAGELAB_CONFIG, if set, must keep the default loopback endpoint and
# TRIAGELAB_TOKEN variable.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ "$(uname -s)" != "Linux" ]]; then
  echo "Run the live checks on the disposable Linux development VM." >&2
  exit 2
fi
mode="${1:-}"
case "$mode" in
  sandbox) target=test-sandbox-integration ;;
  investigation) target=test-integration ;;
  pause) target=test-pause-integration ;;
  steer) target=test-steer-integration ;;
  demo) target=test-demo-integration ;;
  code-search) target="" ;;
  *)
    echo "Usage: $0 sandbox|investigation|pause|steer|demo|code-search" >&2
    exit 2
    ;;
esac
if [[ "$mode" == "code-search" ]]; then
  prereqs=(kind kubectl timeout curl python3)
else
  prereqs=(go kind kubectl make timeout)
fi
for tool in "${prereqs[@]}"; do
  command -v "$tool" >/dev/null || { echo "Missing prerequisite: $tool" >&2; exit 2; }
done
umask 077
scratch=$(mktemp -d)
forward=""
cleanup() {
  if [[ -n "$forward" ]]; then
    kill "$forward" 2>/dev/null || true
    wait "$forward" 2>/dev/null || true
  fi
  rm -rf "$scratch"
}
trap cleanup EXIT
kind get kubeconfig --name triagelab > "$scratch/kubeconfig"
kube=(kubectl --kubeconfig "$scratch/kubeconfig" --context kind-triagelab -n kagent)

if [[ "$mode" == "code-search" ]]; then
  if ! "${kube[@]}" get mcpserver.kagent.dev triagelab-code-search >/dev/null 2>&1; then
    echo "triagelab-code-search MCPServer is not deployed in namespace kagent. Install with TRIAGELAB_CODE_SEARCH_IMAGE=<image@sha256:...>." >&2
    exit 1
  fi
  if ! "${kube[@]}" get svc triagelab-code-search >/dev/null 2>&1; then
    echo "triagelab-code-search Service is not present in namespace kagent." >&2
    exit 1
  fi
  if ! "${kube[@]}" wait --for=condition=Ready mcpserver.kagent.dev/triagelab-code-search --timeout=30s; then
    echo "triagelab-code-search MCPServer is not Ready." >&2
    exit 1
  fi
  if (exec 3<>/dev/tcp/127.0.0.1/8084) 2>/dev/null; then
    echo "127.0.0.1:8084 is already in use. Stop that port-forward before running '$0 code-search'." >&2
    exit 2
  fi
  "${kube[@]}" port-forward --address 127.0.0.1 svc/triagelab-code-search 8084:8084 \
    > "$scratch/port-forward.log" 2>&1 &
  forward=$!
  if ! timeout 30 bash -c 'until (exec 3<>/dev/tcp/127.0.0.1/8084) 2>/dev/null; do sleep 1; done'; then
    echo "The code-search port-forward did not become reachable." >&2
    cat "$scratch/port-forward.log" >&2
    exit 1
  fi
  curl -fsS --max-time 15 http://127.0.0.1:8084/healthz >/dev/null
  curl -fsS --max-time 15 \
    -D "$scratch/init-headers" \
    -o "$scratch/init.json" \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"triagelab-live-verify","version":"1"}}}' \
    http://127.0.0.1:8084/mcp
  protocol_version="$(python3 - "$scratch/init.json" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as fh:
    data = json.load(fh)
if "error" in data and data["error"] is not None:
    sys.exit(f"MCP initialize returned error: {data['error']}")
result = data.get("result")
if not isinstance(result, dict):
    sys.exit("MCP initialize response missing result object")
server_name = (result.get("serverInfo") or {}).get("name")
if server_name != "triagelab-code-search":
    sys.exit(f"Unexpected MCP serverInfo.name: {server_name!r}")
version = result.get("protocolVersion")
if not isinstance(version, str) or not version:
    sys.exit(f"Invalid MCP protocolVersion: {version!r}")
print(version)
PY
)"
  session_id="$(awk 'tolower($1) == "mcp-session-id:" {sub(/\r$/, "", $2); print $2; exit}' "$scratch/init-headers")"
  list_headers=(
    -H 'Content-Type: application/json'
    -H 'Accept: application/json, text/event-stream'
    -H "MCP-Protocol-Version: $protocol_version"
  )
  if [[ -n "$session_id" ]]; then
    list_headers+=(-H "Mcp-Session-Id: $session_id")
  fi
  curl -fsS --max-time 15 \
    -o "$scratch/tools.json" \
    "${list_headers[@]}" \
    -d '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}' \
    http://127.0.0.1:8084/mcp
  python3 - "$scratch/tools.json" <<'PY'
import json
import sys

required = {"search_code", "find_files", "read_code"}
with open(sys.argv[1], encoding="utf-8") as fh:
    data = json.load(fh)
if "error" in data and data["error"] is not None:
    sys.exit(f"MCP tools/list returned error: {data['error']}")
result = data.get("result")
if not isinstance(result, dict):
    sys.exit("MCP tools/list response missing result object")
tools = result.get("tools")
if not isinstance(tools, list):
    sys.exit("MCP tools/list response missing tools array")
names = set()
non_readonly = []
for tool in tools:
    if not isinstance(tool, dict) or not isinstance(tool.get("name"), str):
        continue
    name = tool["name"]
    names.add(name)
    if name in required:
        annotations = tool.get("annotations") or {}
        if annotations.get("readOnlyHint") is not True:
            non_readonly.append(name)
missing = sorted(required - names)
if missing:
    sys.exit(f"Missing expected code-search MCP tools: {', '.join(missing)} (got: {', '.join(sorted(names))})")
if non_readonly:
    sys.exit(f"Expected readOnlyHint=true for code-search MCP tools: {', '.join(sorted(non_readonly))}")
print("Verified triagelab-code-search MCP tools (read-only): " + ", ".join(sorted(names)))
PY
  echo "Note: this check does not prove a model calling these tools through kagent, repository indexing/search, or private repository auth."
  exit 0
fi

if (exec 3<>/dev/tcp/127.0.0.1/8083) 2>/dev/null; then
  echo "127.0.0.1:8083 is already in use. Stop that port-forward, or run 'make $target' against it directly." >&2
  exit 2
fi
"${kube[@]}" port-forward --address 127.0.0.1 svc/kagent-controller 8083:8083 \
  > "$scratch/port-forward.log" 2>&1 &
forward=$!
if ! timeout 30 bash -c 'until (exec 3<>/dev/tcp/127.0.0.1/8083) 2>/dev/null; do sleep 1; done'; then
  echo "The controller port-forward did not become reachable." >&2
  cat "$scratch/port-forward.log" >&2
  exit 1
fi
TRIAGELAB_TOKEN="$("${kube[@]}" create token triagelab --audience=kagent-invocation --duration=1h)"
if [[ "${GITHUB_ACTIONS:-}" == "true" ]]; then
  echo "::add-mask::$TRIAGELAB_TOKEN"
fi
export TRIAGELAB_TOKEN
make "$target"
