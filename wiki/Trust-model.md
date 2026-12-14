# Trust model

- An owner-side Agent creates and keeps cluster identity material locally.
- Invitations are tenant-bound, short-lived and single-use. The Hub stores only
  their hashes.
- A Peer becomes eligible only after both owners confirm the other's bundle
  digest.
- Gateways use TLS 1.3 mutual authentication over QUIC and accept certificates
  only from explicitly installed peer bundles with SPIFFE-compatible identities.
- v1 advertises selected L4/L7 services only. It does not synchronize PodCIDRs,
  EndpointSlices, Pod addresses or remote API secrets.
- `ManagedAccessGrant` is an optional, separately gated contract. It is
  disabled by default and stores only an opaque Credential Broker reference.

## API

The API group is `peering.re8ch.com/v1alpha1`. Its namespace-scoped resources
are `ClusterIdentity`, `Peer`, `AuthenticatedLink`, `PeerPolicy`,
`ServiceAdvertisement`, `ImportedService` and `ManagedAccessGrant`.

The independent product API is described in
[product API v1](https://github.com/pillars-infra/among-clusters/blob/main/docs/product-api-v1.md). Customer-owned peering without a
hosted account is described in [customer-owned peering](https://github.com/pillars-infra/among-clusters/blob/main/docs/customer-owned-peering.md).
