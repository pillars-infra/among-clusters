# Outside computers

**English** | [简体中文](Outside-computers.zh-CN)

An outside computer is somebody's Mac, Windows or Linux machine that joins your
network without being a cluster. It dials out to a relay, so it needs no public
address, router change or administrator rights. This page says what that allows,
which apps exist and where to start.

```mermaid
flowchart LR
  accTitle: How a shared page reaches a visitor
  accDescr: The computer dials out to the relay. The operator or account rules allow a share. Visitors open it through the relay.
  computer["Outside computer<br/>among-node or Pillars app"] -->|dials out, QUIC or WebSocket| relay["Relay<br/>node-relay"]
  visitor["Person with a link"] -->|opens one page, HTTPS| relay
  operator["Network operator"] -->|invites, approves, takes back| relay
  service["Service in the cluster"] -->|uses one approved port| relay
```

## What it is, and what it is not

| It does | It does not |
| --- | --- |
| Share one named service or web page | Give access to the whole computer or its network |
| Require the owner to offer it, and an operator or the account limits to allow it | Open anything just because the computer joined |
| End at a set time, and cut open connections when either side stops | Act as an internet exit for other people |
| Identify a computer by a key that never leaves it | Make the computer a Kubernetes worker |

> [!IMPORTANT]
> The relay carries the traffic and can read it unless the shared service uses TLS
> itself. A public page can be opened by anyone, so add a login to anything that
> changes data.

## Apps

| Platform | State on 2026-12-26 | Where |
| --- | --- | --- |
| Mac, menu bar app | Released, 0.1.0-alpha.6, signed and notarized | [pilrs.org/en/download](https://pilrs.org/en/download/) |
| Command line for macOS, Linux and Windows | Released, 0.1.0-alpha.7 | [Release](https://github.com/pillars-infra/among-clusters/releases/tag/node-v0.1.0-alpha.7) |
| Phone, in the browser | Live: see your computers and take access back | [Issue #202](https://github.com/pillars-infra/among-clusters/issues/202) |
| Windows, notification area app | Built and tested in CI, held back until it is signed | [Issue #197](https://github.com/pillars-infra/among-clusters/issues/197) |
| Mac App Store edition | In preparation, not available yet | [Issue #194](https://github.com/pillars-infra/among-clusters/issues/194) |
| iPhone app | In internal testing, not available to the public yet | [Issue #210](https://github.com/pillars-infra/among-clusters/issues/210) |

All of these are early versions. Linux desktop and Android apps are not planned
with a date.

## Start on your own computer

The installer is for Linux and macOS. Without `--network`, `login` uses the public
network of Pillars.

```bash
curl -fsSL https://raw.githubusercontent.com/pillars-infra/among-clusters/main/scripts/install-node.sh | sh
among-node login            # opens the browser; use --code without a screen
among-node share web 3000   # name a service on this computer
among-node link web         # a personal link for one person
among-node unlink web       # take every link back
```

| Limit with an account | Value |
| --- | :--: |
| Computers per account | 3 |
| People per page | 10 |
| Longest life of a link | 7 days |
| What can be shared | Web pages only |

## Run it in your own cluster

| Way | Use it when |
| --- | --- |
| Installer profile `outside-computers` | You install Pillars with the [network installer](https://github.com/pillars-infra/network-gitops/tree/main/installer); included since `installer-v0.1.0-candidate.13` |
| Helm chart `charts/edge-node` | You manage releases with Helm |
| Manifests in `deploy/edge-node` | You want to read every object first |

You need one machine with a public address, one open port, and for web pages a domain
that carries nothing else. Shared pages run other people's programs.

## What has not been proven

- [ ] A complete sign-in and share with a real account on Windows
- [ ] The background service on a real Mac
- [ ] Relay bandwidth under real load
- [ ] A fresh installation by somebody outside the project

## See also

- [Full guide: commands, sign-in providers, security model](https://github.com/pillars-infra/among-clusters/blob/main/docs/edge-node.md)
- [Trust model](Trust-model)
- [Installation and charts](Installation-and-charts)
