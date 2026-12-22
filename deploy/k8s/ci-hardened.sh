#!/usr/bin/env bash
# The hardened ClickHouse manifest under Pod Security "restricted" (CI job helm-install, or any kind cluster): a
# namespace that enforces and warns on restricted admits deploy/k8s/hardened/clickhouse.yaml without a single warning
# (warn also covers the backup CronJob's pod template), the StatefulSet becomes ready and the user adnek can query.
# Usage: ci-hardened.sh [namespace]
set -euo pipefail
ns=${1:-adnek-hardened}
kubectl create namespace "$ns"
kubectl label namespace "$ns" pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/warn=restricted
kubectl -n "$ns" create secret generic clickhouse-credentials --from-literal=password=ci --from-literal=reader-password=ci-reader \
  --from-literal=s3-access-key-id=ci --from-literal=s3-secret-access-key=ci
out=$(kubectl -n "$ns" apply -f deploy/k8s/hardened/clickhouse.yaml 2>&1)
echo "$out"
if grep -qi warning <<<"$out"; then
  echo "the hardened manifest is not restricted-ready"
  exit 1
fi
kubectl -n "$ns" rollout status statefulset/clickhouse --timeout=300s
kubectl -n "$ns" exec clickhouse-0 -- clickhouse-client --user adnek --password ci --query 'SELECT currentUser()' | grep -qx adnek
echo "hardened ok: ClickHouse admitted and ready under Pod Security restricted"
