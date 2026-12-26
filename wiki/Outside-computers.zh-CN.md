# 外部电脑接入

[English](Outside-computers) | **简体中文**

外部电脑是指不属于任何集群、但接入你的网络的 Mac、Windows 或 Linux 电脑。它主动连向一台中转，
所以不需要公网地址，不用改路由器，也不要管理员权限。本页说明它能做什么、有哪些应用、从哪里开始。

```mermaid
flowchart LR
  accTitle: 分享的网页如何到达访客
  accDescr: 电脑主动连向中转。操作员或账户规则允许分享。访客经中转打开网页。
  computer["外部电脑<br/>among-node 或 Pillars 应用"] -->|主动连出，QUIC 或 WebSocket| relay["中转<br/>node-relay"]
  visitor["拿到链接的人"] -->|打开一个网页，HTTPS| relay
  operator["网络操作员"] -->|邀请、批准、收回| relay
  service["集群里的服务"] -->|使用一个已批准的端口| relay
```

## 它是什么，不是什么

| 它会 | 它不会 |
| --- | --- |
| 分享一个指定的服务或网页 | 开放整台电脑或它所在的网络 |
| 要求主人先提供，再由操作员或账户限额允许 | 因为电脑接入了就开放任何东西 |
| 到期自动结束，任何一方停止时切断现有连接 | 充当别人的上网出口 |
| 用一把不离开电脑的密钥识别这台电脑 | 把电脑变成 Kubernetes 工作节点 |

> [!IMPORTANT]
> 流量经过中转，除非被分享的服务自己使用 TLS，否则中转能读到内容。公开网页任何人都能打开，
> 凡是会修改数据的页面，请自己加上登录。

## 应用

| 平台 | 2026-12-26 的状态 | 位置 |
| --- | --- | --- |
| Mac 菜单栏应用 | 已发布 0.1.0-alpha.6，已签名并公证 | [pilrs.org/zh-CN/download](https://pilrs.org/zh-CN/download/) |
| 命令行，支持 macOS、Linux 和 Windows | 已发布 0.1.0-alpha.7 | [发布页](https://github.com/pillars-infra/among-clusters/releases/tag/node-v0.1.0-alpha.7) |
| 手机，用浏览器打开 | 已上线：查看自己的电脑，收回访问权 | [Issue #202](https://github.com/pillars-infra/among-clusters/issues/202) |
| Windows 通知区域应用 | 已做好并在 CI 中测试，签名办好前不公开 | [Issue #197](https://github.com/pillars-infra/among-clusters/issues/197) |
| Mac App Store 版 | 准备中，还不能下载 | [Issue #194](https://github.com/pillars-infra/among-clusters/issues/194) |
| iPhone 应用 | 内部测试中，还没有公开 | [Issue #210](https://github.com/pillars-infra/among-clusters/issues/210) |

以上都是早期版本。Linux 桌面和 Android 应用没有排期。

## 在自己的电脑上开始

安装脚本支持 Linux 和 macOS。不加 `--network` 时，`login` 使用 Pillars 的公共网络。

```bash
curl -fsSL https://raw.githubusercontent.com/pillars-infra/among-clusters/main/scripts/install-node.sh | sh
among-node login            # 打开浏览器；没有屏幕时加 --code
among-node share web 3000   # 给这台电脑上的一个服务起名
among-node link web         # 给一个人的专属链接
among-node unlink web       # 收回所有链接
```

| 使用账户时的限额 | 数值 |
| --- | :--: |
| 每个账户的电脑数 | 3 |
| 每个网页的人数 | 10 |
| 链接最长有效期 | 7 天 |
| 可以分享的内容 | 只限网页 |

## 在自己的集群里运行

| 方式 | 适合的情况 |
| --- | --- |
| 安装器配置 `outside-computers` | 用[网络安装器](https://github.com/pillars-infra/network-gitops/tree/main/installer)安装 Pillars；从 `installer-v0.1.0-candidate.13` 起包含 |
| Helm chart `charts/edge-node` | 用 Helm 管理发布 |
| `deploy/edge-node` 里的清单 | 想先读懂每个对象 |

需要一台有公网地址的机器和一个开放的端口。分享网页还需要一个不作他用的域名，因为网页背后运行的是别人的程序。

## 还没有验证的部分

- [ ] 在 Windows 上用真实账户完整登录并分享
- [ ] 在真实 Mac 上运行后台服务
- [ ] 真实负载下的中转带宽
- [ ] 由项目以外的人从零安装一次

## 相关页面

- [完整指南：命令、登录提供方、安全模型](https://github.com/pillars-infra/among-clusters/blob/main/docs/edge-node.md)
- [信任模型](Trust-model)
- [安装与 chart](Installation-and-charts)
