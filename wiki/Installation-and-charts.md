# Installation and charts

Four OCI charts are released independently under `ghcr.io/among-clusters/charts`:

| Chart | Purpose |
| --- | --- |
| `among-clusters` | Umbrella chart with role switches |
| `among-clusters-hub` | Rendezvous API, controller, CRDs and audit control plane |
| `among-clusters-agent` | Owner-side identity Agent and QUIC Gateway |
| `among-clusters-headlamp` | Installer for the digest-checked read-only Headlamp plugin |

Images must be configured by immutable `sha256:` digest. The Agent receives a
projected Kubernetes token and namespace-local read access to explicitly
labelled Services. The Gateway is a separate pod with no service-account token;
its UDP listener stays off until a public endpoint and a confirmed peer-bundle
Secret are configured.

## Coordination-only clusters

For edge clusters that only coordinate, set `gateway.enabled=false`. This
installs only the signing Agent: it publishes explicitly annotated Service
contracts and heartbeats over outbound HTTPS, without the QUIC Gateway. This
mode never grants managed Kubernetes access and is the preferred bootstrap for
GitOps-controlled traffic-distribution clusters.

## Releases

Release tags publish multi-architecture images with SBOM and provenance, all
four OCI charts, signatures, Artifact Hub metadata and the versioned Headlamp
archive with its SHA-256 metadata. See
[GitHub Releases](https://github.com/pillars-infra/among-clusters/releases).
