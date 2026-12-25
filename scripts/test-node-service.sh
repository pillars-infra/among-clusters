#!/usr/bin/env bash
# Runs the background service with the real systemd, for the user who calls this.
# Use: test-node-service.sh NODE_PROGRAM RELAY_PROGRAM
set -euo pipefail
node=$(realpath "$1") relay=$(realpath "$2")
work=$(mktemp -d); mkdir "$work/state" "$work/a folder"
export AMONG_NODE_HOME="$work/a folder"
export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
cleanup() { "$node" service off >/dev/null || true; kill "$server" 2>/dev/null || true; rm -rf "$work"; }
"$relay" serve --state "$work/state" --trust-domain test.example --listen 127.0.0.1:18444 --public-endpoint 127.0.0.1:18444 >"$work/relay.log" 2>&1 & server=$!
trap cleanup EXIT
fail() { echo "FAILED: $1"; "$node" status; "$node" service status; journalctl --user -u among-node --no-pager | tail -20; exit 1; }
state() { "$node" status | python3 -c 'import json,sys; print(json.load(sys.stdin)["status"]["state"])'; }
on() { "$node" service status | python3 -c 'import json,sys; s=json.load(sys.stdin); print(s["on"], s["running"])'; }
wait_for() { for _ in $(seq 60); do [ "$(state)" = "$1" ] && return; sleep 0.5; done; fail "$2"; }
until "$relay" nodes --state "$work/state" >/dev/null 2>&1; do sleep 0.2; done
join() { "$relay" invite --state "$work/state" --node "$1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["code"])' | "$node" join - >/dev/null; }

"$node" service on 2>/dev/null && fail "a computer that has not joined must be refused"
join first
"$node" service on
wait_for connected "the service connects"
[ "$(on)" = "True True" ] || fail "status says that it runs"
"$node" up 2>/dev/null && fail "a second connection must be refused"
systemctl --user is-enabled --quiet among-node || fail "it starts with the system"

systemctl --user kill --signal=KILL among-node; sleep 1
wait_for connected "it returns after a crash"; sleep 11; [ "$(state)" = connected ] || fail "it returns after a crash"

"$node" stop; wait_for stopped "stop disconnects"; sleep 1
systemctl --user restart among-node; sleep 2 # what a restart of the computer does
[ "$(state)" = stopped ] || fail "an earlier stop must last"
"$node" service on; wait_for connected "on connects again"

"$node" leave; sleep 1
[ "$(on)" = "False False" ] || fail "leaving ends the service"
join second
"$node" service on; wait_for connected "it works for a new identity"
"$node" service off; [ "$(on)" = "False False" ] || fail "off ends the service"
wait_for stopped "off disconnects"
echo "The background service works."
