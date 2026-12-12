#!/usr/bin/env bash
# Smoke test of an installed chart (CI job helm-install, local kind): bootstrap an admin, send one pageview to the
# collector, read it back through the query API, MCP initialize. Usage: ci-smoke.sh [namespace] [deployment]
set -euo pipefail
ns=${1:-default}
deploy=${2:-adnek-all}
k() { kubectl -n "$ns" "$@"; }

token=$(k exec "deploy/$deploy" -- /adnek bootstrap --admin-email ci@example.com --org CI --site CI \
  --domain example.com --with-token | grep -o 'adks_[A-Za-z0-9_]*')
k port-forward "svc/$deploy" 18090:80 >/dev/null &
trap 'kill $!' EXIT
for _ in $(seq 1 20); do curl -fs localhost:18090/healthz >/dev/null && break; sleep 1; done

curl -fsS -o /dev/null -A 'Mozilla/5.0 (X11; Linux x86_64) Chrome/131.0 Safari/537.36' \
  -d '{"site":1,"type":"pageview","url":"https://example.com/ci-smoke"}' localhost:18090/api/event
day=$(date -u +%F)
for _ in $(seq 1 30); do
  rows=$(curl -fsS -H "Authorization: Bearer $token" -H 'Content-Type: application/json' localhost:18090/api/v1/query \
    -d "{\"site_ids\":[1],\"from\":\"$day\",\"to\":\"$day\",\"metrics\":[\"pageviews\"]}")
  if [[ $rows == *'"rows":[[1]]'* ]]; then break; fi
  sleep 2
done
[[ $rows == *'"rows":[[1]]'* ]] || { echo "pageview not in report: $rows"; exit 1; }

curl -fsS -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' localhost:18090/mcp \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"ci","version":"0"}}}' |
  grep -q '"protocolVersion"' || { echo "MCP initialize failed"; exit 1; }
echo "smoke ok: pageview tracked and reported, MCP initialized"
