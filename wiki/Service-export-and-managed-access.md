# Service export and managed access

## Explicit service export

A Service is exported only when it has `peering.re8ch.com/advertise=true` plus
the `protocol`, `service-class`, `policy-ref`, `target-peers` and
`ttl-seconds` annotations. The Agent sends the full contract in a signed
`service.snapshot`; the Hub accepts it only when the referenced `PeerPolicy`
permits the publisher, peer, class, protocol, port and export direction.
Removing the labels revokes the advertisement.

The QUIC Gateway routes streams by SPIFFE service identity and never exposes Pod
or EndpointSlice addresses. Each export carries its target Peer references, and
`gateway.peerIdentities` binds them to allowed caller SPIFFE IDs, so
trust-bundle membership alone never grants service access.

To advertise to every approved peer, set `peerSelector.matchAllReady=true` on
the `PeerPolicy` and `target-peers="*"` on the Service. The Hub expands the
wildcard only to non-suspended, Ready peers that include the publisher.

## Dynamic export leases

The Agent renews dynamic gateway routes only after the Hub accepts its signed
snapshot and returns the exact control generation, publication time and
approved peer references. Route expiry is that publication time plus the
reviewed Service TTL. Each new QUIC stream checks the current lease and target
peer before connecting upstream; streams already copying data keep draining.
Upgrade the Hub before Agents.

## Managed access

Managed Kubernetes access needs both `spec.approved=true` on the Hub grant and
an owner-created `among-clusters-approval-<grant>` ConfigMap in the BYOC
cluster. Only then does the Agent create namespace Roles, issue a short-lived
TokenRequest, encrypt it to the Broker key and submit it directly to the Broker.
The Hub stores only an opaque credential reference, and browsers never receive
the Kubernetes token. Any change to scope, rules, target or expiry requires a
fresh owner approval. See [scoped managed access](https://github.com/pillars-infra/among-clusters/blob/main/docs/scoped-managed-access.md).

## Public HTTPS ingress

A Service may also carry the reviewed `peering.re8ch.com/public-ingress`
annotation. The Hub preserves it as `ServiceAdvertisement.spec.publicIngress`,
and consumers such as Public Edge bind exact advertisement and import UIDs
before using it. See [managed public ingress source](https://github.com/pillars-infra/among-clusters/blob/main/docs/managed-public-ingress-source.md).
