# Pillars plugin

Lets an AI assistant connect a computer to a Pillars network, so people on that
network can use a service running on it, such as a web page under development.

```sh
claude plugin marketplace add pillars-infra/among-clusters
claude plugin install pillars@pillars-cloud
```

- `/pillars:connect-computer` is for the person whose computer joins. Say "connect
  my computer with this invitation code" or "share my local port 3000".
- `/pillars:manage-computers` is for the network operator: invite, approve,
  give named people a link to a shared page, withdraw and remove.

The assistant needs a shell on the computer itself, as in Claude Code. A shell in
a cloud container or virtual machine would connect that machine instead.

How it works and what it does not protect against:
[edge node guide](https://github.com/pillars-infra/among-clusters/blob/main/docs/edge-node.md).
