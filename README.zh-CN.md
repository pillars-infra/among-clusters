# AmongClusters

[English](README.md) · **简体中文**

**连接你无法掌控的集群。**

**[官网](https://amocls.org/zh-CN/)** · [文档](https://amocls.org/wiki/) · [Wiki](https://github.com/pillars-infra/among-clusters/wiki) · [讨论](https://github.com/pillars-infra/among-clusters/discussions) · [版本发布](https://github.com/pillars-infra/among-clusters/releases)

AmongClusters 是面向 BYOC 服务的主权集群对等（Sovereign Cluster Peering）控制面。
每个 Kubernetes 集群都是独立的信任域，保留自己的 API Server、CA、RBAC、调度器和生命周期权限。
托管 Hub 负责分发签名身份、信任包、网关端点和显式的服务公告；它不接收 Kubernetes 凭据，
默认也不在应用数据路径上。

## 用 Helm 4 升级现有 Agent

从 0.3.37 第一次升级时，请使用随包提供的 `upgrade-agent.sh`。
按顺序传入已安装的 release 名称、其命名空间、下载好的 0.3.40 Agent 或 umbrella 包，
以及审阅过的 values 文件。保留之前的 chart 和 values 以便回滚。先升级 Hub。

旧 Deployment 带有默认的 rollingUpdate 字段。Helm 4 的服务端应用可能保留它，
随后 Kubernetes 会拒绝 Recreate。辅助脚本在这次过渡中使用客户端补丁，保持单一写入者策略。
Agent 会短暂重启。下载失败时必须在调用脚本之前停止升级。继续之前，确认目标运行时能拉取所选镜像。

## 信任模型

0.3.34 版本携带每个 Service 的公网入口端点和已接受的动态导出租约。先升级 Hub 再升级 Agent：
Agent 续约动态路由前需要 Hub 的发布回执。验收时，请分别验证新流的撤回和过期，以及已有流的排空。
托管 PE 公网入口还需要当前的 owner/Service UID/来源租约；投影过期只撤回公网入口，
不影响普通的 QUIC 服务导出。详见[来源租约契约](docs/managed-public-ingress-source.md)。

- 所有者一侧的 Agent 在本地创建并保存集群身份材料。
- 邀请绑定租户、有效期短且只能使用一次；Hub 只保存其哈希。
- 只有双方所有者都确认了对方信任包的摘要，Peer 才具备资格。
- 网关在 QUIC 上使用 TLS 1.3 双向认证，只接受来自显式安装的对端信任包、
  且带有 SPIFFE 兼容身份的证书。
- v1 只公告选定的 L4/L7 服务，不同步 PodCIDR、EndpointSlice、Pod 地址或远端 API 密钥。
- `ManagedAccessGrant` 是可选的、单独把关的契约。默认关闭，只保存一个不透明的 Credential Broker 引用。

API 组为 `peering.re8ch.com/v1alpha1`。命名空间级资源包括
`ClusterIdentity`、`Peer`、`AuthenticatedLink`、`PeerPolicy`、
`ServiceAdvertisement`、`ImportedService` 和 `ManagedAccessGrant`。

## Chart

四个 OCI chart 在 `ghcr.io/among-clusters/charts` 下各自独立发布：

- `among-clusters`：带角色开关的 umbrella chart。
- `among-clusters-hub`：会合 API、控制器、CRD 和审计控制面。
- `among-clusters-agent`：所有者一侧的身份 Agent 和 QUIC 网关。
- `among-clusters-headlamp`：经过摘要校验的只读插件安装器。

镜像必须用不可变的 `sha256:` 摘要配置。Agent 获得一个投影的 Kubernetes token，
以及对显式打了标签的 Service 的命名空间内只读权限。网关是独立的 Pod，没有 ServiceAccount token；
在配置公网端点和已确认的对端信任包 Secret 之前，它的 UDP 监听保持关闭。

地址都要你自己填写，chart 不预设任何一个。Agent 需要 `hubEndpoint`；由 chart 发布的 Hub 需要
`hostname`、`gateway.name` 和 `certificate.issuer`。参见[示例配置](charts/among-clusters-agent/examples)。

对于只做协调的边缘集群，设置 `gateway.enabled=false`。这样只安装签名 Agent：
它通过出站 HTTPS 发布显式注解的 Service 契约和心跳，不创建 QUIC 网关的 Deployment 和 Service。
这种模式从不授予托管 Kubernetes 访问权限，是由 GitOps 控制的流量分发集群的首选引导方式。

## 显式服务导出与托管访问流程

只有当 Service 带有 `peering.re8ch.com/advertise=true`，并同时带有
`protocol`、`service-class`、`policy-ref`、`target-peers` 和 `ttl-seconds` 注解时，才会被导出。
Agent 在签名的 `service.snapshot` 中发送完整契约；只有当引用的 `PeerPolicy`
允许该发布者、对端、服务类别、协议、端口和导出方向时，Hub 才接受。移除标签即撤回公告。
QUIC 网关按 SPIFFE 服务身份路由流，从不暴露 Pod 或 EndpointSlice 地址。
每个导出还携带目标 Peer 引用；`gateway.peerIdentities` 把这些引用绑定到允许的调用方 SPIFFE ID，
因此仅仅属于信任包并不能获得服务访问权。

提供方可以有意向所有已批准的对端公告：在其 `PeerPolicy` 上设置
`peerSelector.matchAllReady=true`，并在 Service 上设置 `target-peers="*"`。
Hub 只把通配符展开为未暂停、状态为 `Ready` 且包含该发布者的 `Peer` 对象。
在网关一侧，通配符只接纳证书能通过显式安装的对端信任包校验的客户端身份，不允许匿名客户端。

托管 Kubernetes 访问需要两个条件：Hub 上的授权设置了 `spec.approved=true`，
并且所有者在 BYOC 集群中创建了 `among-clusters-approval-<grant>` ConfigMap。
满足后，Agent 才会创建命名空间 Role（授权显式设置 `scope: Cluster` 时则创建按规则定义的 ClusterRole），
签发短期 TokenRequest，用 Broker 的 X25519 公钥加密后直接提交给 Broker。Hub 只保存
`credential://among-clusters/<tenant>/<grant>`。Headlamp 使用 Broker 的内部 Kubernetes 代理；
浏览器永远拿不到 Kubernetes token。本地批准记录了授权的 Kubernetes generation，
因此范围、规则、目标或过期时间的任何变化都需要所有者重新批准。

Broker 命名空间是由运维方拥有的前置条件。Hub chart 把命名空间级的 Broker 资源部署到
`managedAccess.broker.namespace`，但从不创建或拥有这个 Namespace。
这样可以防止 Helm 回滚或卸载时删除无关的凭据 Broker 及其状态。

## 从 0.1 的破坏性迁移

0.2.0 版本取代了实验性的 `Collaboration*` API。Helm 不会自动删除旧 CRD。
请先导出并审阅旧对象，再用 `migration.replaceCollaborationCRDs=true` 执行显式的破坏性升级。
迁移 Job 在删除四个旧 CRD 之前输出脱敏后的对象规格，不导出 Secret 和 status 内容。
在初始化新的对等对象之前，把这些日志保留为审阅材料。

## 接入一台不是集群的电脑

受邀的 Mac、Windows 或 Linux 电脑可以从 NAT 之后，把一个本地服务提供给你的网络。
需要电脑主人和网络管理员都同意。见[边缘节点指南](docs/edge-node.md)和
[AI 助手插件](plugins/pillars/README.md)（英文）。

## Headlamp

`ui/headlamp-plugin` 是独立的只读 Headlamp 包。它显示信任域、对端、已认证链路、公告、
导入的服务、证书和信任包状态，以及失败原因。它不做任何修改、不读取 Secret、不渲染凭据，
也不执行远端 Kubernetes 操作。原生的 Headlamp Artifact Hub 元数据位于 `artifacthub/headlamp`。

发布标签会发布带 SBOM 和来源证明的多架构镜像、全部四个 OCI chart、签名、
Artifact Hub 仓库元数据，以及带 SHA-256 元数据的版本化 Headlamp 归档。

## 可选的、经过审阅的公网 HTTPS 入口

被选中公告的 Service 还可以带上经过审阅的注解 `peering.re8ch.com/public-ingress`，
内容是一个 JSON 对象：

```json
{"endpoints":[{"id":"site-a","site":"site-a","region":"region-a","protocol":"https","address":"192.0.2.10","port":443,"hostname":"canary.example.com","path":"/health","revision":"reviewed-1"}]}
```

Agent 把这个类型化契约放进签名的服务快照。Hub 校验后把它保存为
`ServiceAdvertisement.spec.publicIngress`；现有的导入协调器把当前观测到的契约，
以及来源的 UID/generation/resourceVersion 投影到 `ImportedService.status`。
过期、被撤回、缺失或未指向本方的公告无法产生 Ready 的导入契约。
公网入口与本地 Service 端口以及 QUIC `gatewayEndpoints` 是分开的；任何 QUIC URL 都不会被当作 HTTPS 地址。

消费方必须绑定精确的公告/导入 UID、发布者、服务身份和协议，在本地按发布时间加 TTL 判断有效期，
并拒绝过时的导入版本。入口变化后必须先独立探测再使用；旧端点的健康状态不能沿用到新地址。
接纳这些事实并不能取代消费方自己的 AF 路径证据或 DNS/TLS 策略。
没有该注解的现有服务保持原来的传输契约。

每个公告只保留一个真实的 Service 身份和发布者所有者，`publicIngress.endpoints`
最多暴露 32 个经过审阅的站点端点。稳定且唯一的 ID 在列表重排后保持不变；消费方选择明确的端点 ID。
这并不允许发布者声明其他集群的中继所有权。

## 动态导出租约与来源撤回

只有当 Hub 接受了 Agent 的签名服务快照，并返回精确的控制 generation、发布时间戳，
以及每个 Service 已批准的对端引用后，Agent 才续约动态网关路由。通配符请求会变成 Hub
实际 Ready 的对端子集；空的、缺失的或不匹配的回执一律按失败关闭处理。Agent 只写入这些已批准的引用，
从不写入请求中的通配符。路由过期时间等于该时间戳加上审阅过的 Service TTL，而不是之后本地写文件的时间。
被拒绝或失败的快照不会安装或续约路由。没有发布回执的旧版 Hub 不被视为接受了这个租约协议。
先部署新 Hub 再部署新 Agent，并在验收前确认租约是新的。

每条新打开的 QUIC 服务流在连接上游之前，都会检查当前的动态路由租约和目标对端授权。
已过期或被撤回的动态身份不能回退到启动时同名的静态导出。Agent 在现有路由 ConfigMap 中
为已移除的动态身份持久化限定范围的墓碑记录；它们在进程重启后依然存在，
也不会禁用无关的、经过显式审阅的静态路由。只有通过新接受的来源快照，才能重新发布某个身份。

临时的路由文件故障只能保留仍然有效的已接受租约；它不能延长过期时间，
也不能把已知有租约的身份悄悄降级为无限制的旧式路由。不要通过删除墓碑历史来回滚。
现有未带租约的旧式动态文件只是兼容输入，不能证明租约已生效；
请确认新 Agent 已写入 leaseRequired/expiresAt/acceptedGeneration。

这些检查约束的是**新流**。已在传输数据的流保持现有的半关闭/排空行为；
不会强制终止已建立的业务流，也不会自动重放任何操作或流数据。
要强制撤回活跃流，需要另行审阅的生命周期策略。撤回某个服务导出时，无关的对端会话心跳继续运行。

## 日常所有者操作

由客户掌控的 [`amongctl` CLI](docs/customer-cli.md) 可以查看 Service 或 Hub 的
peer/link/export 资源，并调整 Service 公告或租约 TTL。它使用显式指定的客户 kubeconfig/context，
在 API Server 上预览修改，并按集群/Service 身份对应用操作加以围栏。
它既不需要 service-backend，也不需要 Hub 管理员 token。

## 独立的 API 与制品

[已发布的原生 API、CLI 和 Helm chart](https://github.com/pillars-infra/among-clusters/releases/tag/api-v0.1.0-candidate.1) · [OpenAPI JSON](https://github.com/pillars-infra/among-clusters/releases/download/api-v0.1.0-candidate.1/openapi.json)

![制品/模式/源码检查](https://github.com/pillars-infra/among-clusters/actions/workflows/component-health.yml/badge.svg)

这个 workflow 徽章覆盖限定范围的制品完整性、文档和源码行为检查，不代表已部署 API 的可用性。
确切的来源、日期和覆盖范围请看 [delivery/status/README.md](delivery/status/README.md) 和该次运行的 JSON。
客户的在线 API 配置是可选的，未配置时状态保持未知；Artifact Hub/OCI 可用性是另一项单独检查。
Scalar 文档嵌在运行中 API 的 /docs 路径下，并非托管的公开试用环境。
网络集成使用的是这些由所有者发布的不可变制品。

### Hub 控制面的 Kubernetes 配额

Hub 为签名控制请求和后台协调分别设置了有上限的客户端配额。默认值：控制流量 40 QPS / 80 burst，
协调 10 QPS / 20 burst。同一工作负载内的类型化客户端和动态客户端共享配额。
运维方可以设置 `HUB_KUBE_QPS`、`HUB_KUBE_BURST`、`HUB_RECONCILE_KUBE_QPS` 和
`HUB_RECONCILE_KUBE_BURST`；QPS 限制在 1–200，burst 限制在 1–400。设置无效时启动失败。
共享的策略、对端和公告读取只在单个请求内复用；后续请求会重新读取权威数据，
这样撤回不会被进程级缓存掩盖。
