# Edge nodes: connect a computer that is not a cluster

An edge node is somebody's Mac, Windows or Linux computer. It dials out to a relay
in your network, so it works behind NAT without a public address, router changes or
administrator rights. People in your network can then use a service on it, such as
a web page under development.

Status: first version. The Hub, Agent and Gateway do not use it.

## What has to happen before traffic flows

1. The operator creates a one-time, time-limited invitation for a named computer.
2. The computer creates its own key and joins. It can now reach nothing in the
   network, and nothing on it can be reached.
3. The computer's owner names a service: `among-node share web 3000`.
4. The operator reviews that exact address and approves it for a limited time.

Either side can stop at any time, and open connections are cut. If the owner points
the share at another address, the approval no longer applies.

```sh
# Network side
node-relay serve --trust-domain network.example --public-endpoint relay.example:8444
node-relay invite --node alice-mac --for 24h
node-relay nodes
node-relay approve --node alice-mac --share web --target 127.0.0.1:3000 --for 24h
node-relay withdraw --node alice-mac --share web
node-relay revoke --node alice-mac

# On the computer
among-node join amn1....
among-node up            # keep running
among-node share web 3000
among-node status
```

The endpoint may be an IP address: the invitation carries the relay's own CA, so no
domain or public certificate is involved.

## Run a relay in Kubernetes

[deploy/edge-node/relay.yaml](../deploy/edge-node/relay.yaml) runs one relay on one
node with a public address and opens one UDP port on it. Fill in `RELAY_NODE` and
`RELAY_ENDPOINT`, and check that the port is reachable from outside your network.

```sh
kubectl -n edge-node exec deploy/relay -- /node-relay invite --node alice-mac --for 24h
kubectl label namespace my-team edge-node.pillars.io/access=true   # who may use approved ports
kubectl -n edge-node scale deploy/relay --replicas=0               # switch everything off
```

An approved service is then at `relay.edge-node.svc:<port>`, only from labelled
namespaces.

## Security model

- Both sides use TLS 1.3 over QUIC. A computer is identified by a key that never
  leaves it. The relay checks that key against its register on every connection, so
  removal does not wait for a certificate to expire.
- The computer checks every incoming connection against its owner's list. A relay
  that was taken over still cannot reach a service that is not on it.
- Targets must be the computer itself or, with an explicit flag, a private network
  address. Public addresses are refused, so an edge node is never an internet exit.
- Remote-control ports such as SSH and remote desktop need an extra confirmation.
  This is a reminder based on the port number, not a guarantee.

Limits to plan for:

- An approved port has no login. It listens on `127.0.0.1` unless `--publish-host`
  says otherwise; restrict who can reach that address, for example with a
  NetworkPolicy.
- The relay carries the traffic and can read it unless the service uses TLS itself.
- The address a computer reports is its own claim. Approving it means trusting that
  computer's owner to run the service they described.
- Computers need outgoing UDP. There is no TCP fallback yet.
- Only TCP services are carried.
- The state folder holds the relay's CA key and is written by one process. Keep it
  private and backed up, and run a single relay per folder. Losing it means every
  computer must be invited again.

## Why not an existing tunnel

| Option | Good at | Why it is not the default here |
| --- | --- | --- |
| [NetBird](https://github.com/netbirdio/netbird) | Joining whole networks, with mature clients | Self-hosting needs a public domain and TCP 80/443 plus UDP 3478, and brings its own identity and policy system. Prefer it if computers must reach entire networks |
| [frp](https://github.com/fatedier/frp) | Simple port forwarding | The client decides what to expose; an operator's approval of one exact service, with an end time, would still have to be built around it |
| Cloudflare Tunnel | Public web pages without a server | Traffic and policy move to a third party |
| Edge node | One named service, approved by both sides | Reuses the QUIC and mutual TLS approach of this project, but is new code that we maintain |

## Tests

`go test ./internal/edgenode` covers the approval and removal rules.
`scripts/test-node-nat.sh` runs the real programs across a simulated home NAT.
