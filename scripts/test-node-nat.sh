#!/usr/bin/env bash
# Runs the real binaries across a simulated home NAT, using Linux network
# namespaces. Needs root, iproute2, iptables, curl, jq and python3.
#   scripts/test-node-nat.sh PATH_TO_among-node PATH_TO_node-relay
set -euo pipefail
node=$(realpath "$1"); relay=$(realpath "$2")
work=$(mktemp -d); id=$$; home=h$id; router=r$id; net=n$id
export AMONG_NODE_HOME=$work/node
cleanup() {
  status=$?
  # Only processes this script started.
  kill $(jobs -p) 2>/dev/null || true
  wait 2>/dev/null || true
  for ns in "$home" "$router" "$net"; do ip netns del "$ns" 2>/dev/null || true; done
  if [ "$status" -ne 0 ]; then tail -n 30 "$work"/*.log >&2 || true; fi
  rm -rf "$work"
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "ok: $*"; }
until_ok() { local what=$1; shift; for _ in $(seq 100); do if "$@" >/dev/null 2>&1; then return; fi; sleep 0.1; done; fail "timed out: $what"; }
at() { local ns=$1; shift; ip netns exec "$ns" "$@"; }
operator() { at "$net" "$relay" "$1" --state "$work/relay" "${@:2}"; }

for ns in "$home" "$router" "$net"; do ip netns add "$ns"; at "$ns" ip link set lo up; done
ip link add "a$id" netns "$home" type veth peer name "b$id" netns "$router"
ip link add "c$id" netns "$router" type veth peer name "d$id" netns "$net"
at "$home" ip addr add 192.168.50.2/24 dev "a$id"; at "$home" ip link set "a$id" up
at "$router" ip addr add 192.168.50.1/24 dev "b$id"; at "$router" ip link set "b$id" up
at "$router" ip addr add 203.0.113.2/24 dev "c$id"; at "$router" ip link set "c$id" up
at "$net" ip addr add 203.0.113.1/24 dev "d$id"; at "$net" ip link set "d$id" up
at "$home" ip route add default via 192.168.50.1
at "$router" sysctl -qw net.ipv4.ip_forward=1
at "$router" iptables -t nat -A POSTROUTING -o "c$id" -j MASQUERADE
at "$router" iptables -P FORWARD DROP
at "$router" iptables -A FORWARD -i "b$id" -j ACCEPT
at "$router" iptables -A FORWARD -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT

mkdir "$work/site"; echo "hello from a home computer" >"$work/site/index.html"
head -c 20000000 /dev/urandom >"$work/site/large.bin"
at "$home" python3 -m http.server 3000 --bind 127.0.0.1 --directory "$work/site" >"$work/site.log" 2>&1 &
at "$net" "$relay" serve --state "$work/relay" --trust-domain nat.test --public-endpoint 203.0.113.1:8444 \
  --public-endpoint http://203.0.113.1:8448/ --fallback 203.0.113.1:8448 >"$work/relay.log" 2>&1 &
until_ok "relay" operator nodes

at "$net" ip route add 192.168.50.0/24 via 203.0.113.2
if at "$net" curl -s -m 2 http://192.168.50.2:3000/ >/dev/null; then fail "the network reached the home computer directly"; fi
pass "the network cannot reach the home computer directly"

code=$(operator invite --node alice-mac | jq -r .code)
printf '%s\n' "$code" | at "$home" "$node" join - >/dev/null
at "$home" "$node" up >"$work/node.log" 2>&1 &
online() { operator nodes | jq -e '.[0].online'; }
until_ok "computer online" online
pass "joined through NAT with a one-time code"

if at "$home" curl -s -m 2 http://203.0.113.1:20000/ >/dev/null; then fail "joining opened a port"; fi
at "$home" "$node" share web 3000 >/dev/null
state() { operator nodes | jq -e --arg want "$1" '.[0].shares[0].state == $want'; }
until_ok "share request" state pending
if at "$net" curl -s -m 2 http://127.0.0.1:20000/ >/dev/null; then fail "reachable before approval"; fi
pass "sharing alone opens nothing"

operator approve --node alice-mac --share web --target 127.0.0.1:3000 --for 1h >/dev/null
[ "$(at "$net" curl -s -m 5 http://127.0.0.1:20000/)" = "hello from a home computer" ] || fail "approved page not reachable"
at "$net" curl -s -m 30 -w 'ok: 20 MB through the tunnel in %{time_total}s\n' -o "$work/copy" http://127.0.0.1:20000/large.bin
cmp "$work/copy" "$work/site/large.bin" || fail "transfer was damaged"

at "$router" iptables -I FORWARD -j DROP; sleep 2; at "$router" iptables -D FORWARD 1
until_ok "recovery after an outage" at "$net" curl -sf -m 2 http://127.0.0.1:20000/
pass "survived a network outage"

at "$router" iptables -I FORWARD -p udp -j DROP
via_web() { at "$home" "$node" status | jq -e '.status.state == "connected" and (.status.endpoint | startswith("http"))'; }
for _ in $(seq 60); do if via_web >/dev/null 2>&1; then break; fi; sleep 1; done
until_ok "fallback" via_web
until_ok "page through the fallback" at "$net" curl -sf -m 2 http://127.0.0.1:20000/
at "$net" curl -s -m 60 -w 'ok: UDP blocked, 20 MB as web traffic in %{time_total}s\n' -o "$work/copy2" http://127.0.0.1:20000/large.bin
cmp "$work/copy2" "$work/site/large.bin" || fail "transfer was damaged on the fallback"

operator revoke --node alice-mac >/dev/null
if at "$net" curl -s -m 2 http://127.0.0.1:20000/ >/dev/null; then fail "reachable after removal"; fi
removed() { at "$home" "$node" status | jq -e '.status.state == "removed"'; }
until_ok "computer learns it was removed" removed
pass "removal cut access and the computer knows why"
