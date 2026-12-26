# Among Clusters Wiki

Among Clusters is a Sovereign Cluster Peering control plane for BYOC services.
Each Kubernetes cluster stays an independent trust domain: it keeps its API
server, CA, RBAC, scheduler and lifecycle authority. A hosted Hub distributes
signed identities, trust bundles, gateway endpoints and explicit service
advertisements. It never receives Kubernetes credentials and is not in the
default application data path.

## Documentation

- [Trust model](Trust-model)
- [Installation and charts](Installation-and-charts)
- [Service export and managed access](Service-export-and-managed-access)
- [Operations and upgrades](Operations-and-upgrades)
- [Outside computers](Outside-computers)
- [外部电脑接入](Outside-computers.zh-CN)

The product site [amocls.org](https://amocls.org) publishes these pages at
[amocls.org/wiki](https://amocls.org/wiki/) and lists community discussions and
releases at [amocls.org/community](https://amocls.org/community/).

## Product boundary

Among Clusters owns cluster identity, invitations, peer confirmation,
authenticated links, policy-checked service advertisements and imports. It does
not synchronize PodCIDRs, EndpointSlices, Pod addresses or remote API secrets,
and it does not run cluster networking or DNS.

For the full reference, read the [repository README](https://github.com/pillars-infra/among-clusters#readme)
and the [docs directory](https://github.com/pillars-infra/among-clusters/tree/main/docs).
