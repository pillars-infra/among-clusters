# Operations and upgrades

## Owner CLI

The customer-owned [`amongctl` CLI](https://github.com/pillars-infra/among-clusters/blob/main/docs/customer-cli.md) inspects Services
or Hub peer, link and export resources and adjusts Service advertisement or
lease TTL. It uses an explicit kubeconfig and context, previews every edit with
an API-server dry run and fences applies by cluster and Service identity.

## Upgrading the Agent with Helm 4

Use the packaged `upgrade-agent.sh` for the first upgrade from 0.3.37. Pass the
installed release name, its namespace, the downloaded Agent or umbrella archive
and your reviewed values file. Upgrade the Hub first, keep the previous chart
and values for rollback, and expect a brief Agent restart.

## Hub Kubernetes budgets

The Hub uses separate client budgets for signed control requests (40 QPS / 80
burst) and background reconciliation (10 QPS / 20 burst). Override them with
`HUB_KUBE_QPS`, `HUB_KUBE_BURST`, `HUB_RECONCILE_KUBE_QPS` and
`HUB_RECONCILE_KUBE_BURST`; invalid values stop startup.

## Diagnostics

See [HTTP diagnostics](https://github.com/pillars-infra/among-clusters/blob/main/docs/http-diagnostics.md) and
[publishing after transfer](https://github.com/pillars-infra/among-clusters/blob/main/docs/publishing-after-transfer.md).
