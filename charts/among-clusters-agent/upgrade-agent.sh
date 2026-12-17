#!/bin/sh
set -eu
[ "$#" -eq 4 ] || { echo "usage: sh upgrade-agent.sh RELEASE NAMESPACE CHART.tgz VALUES.yaml" >&2; exit 2; }
case "$3" in
  */among-clusters-0.3.40.tgz|among-clusters-0.3.40.tgz|*/among-clusters-agent-0.3.40.tgz|among-clusters-agent-0.3.40.tgz) ;;
  *) echo "expected the 0.3.40 Agent or umbrella archive" >&2; exit 2 ;;
esac
test -s "$3" && test -s "$4" || exit 2
helm status "$1" --namespace "$2" >/dev/null
manifest=$(helm template "$1" "$3" --namespace "$2" --values "$4" --is-upgrade)
images=$(printf '%s\n' "$manifest" | awk '$1=="image:" {gsub(/"/,"",$2);print $2}' | sort -u)
[ -n "$images" ] || exit 2
for image in $images; do
  case "$image" in ghcr.io/pillars-infra/among-clusters@sha256:*) ;; *) echo "unexpected image" >&2; exit 2 ;; esac
  docker pull "$image" >/dev/null
done
exec helm upgrade "$1" "$3" --namespace "$2" --values "$4" --server-side=false --rollback-on-failure --wait
