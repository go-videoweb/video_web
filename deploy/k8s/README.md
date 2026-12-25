# VideoWeb 的 k3s 部署配置

学习环境请使用新增的 [single-node/README.md](single-node/README.md)：各服务单节点、磁盘型 emptyDir，不依赖 Longhorn。下文及本目录根级清单保留原 Redis 三主三从和 Longhorn 方案，未被新方案覆盖或删除。

两套方案使用相同命名空间和服务名，不能同时应用；切换前先备份并按单节点文档处理旧 StatefulSet 和初始化 Job，不要递归应用整个目录。

本目录按服务拆分 Kubernetes 清单，面向 `../k3s-cluster-info.md` 描述的三节点 k3s 集群。基础设施主要放在 `infrastructure`，业务服务及 RabbitMQ 放在 `videoweb`。它是资源受限的开发部署基线，不是生产高可用方案；未执行集群部署、镜像构建、数据迁移或业务联调。

以下命令均从 `video_web_backend/` 执行。先逐节完成准备，再选择应用文件，不要直接整目录递归 apply。

## 命名空间与文件

| 文件 | 命名空间 | 内容 |
| --- | --- | --- |
| `00-namespace.yaml` | 集群级 | 两个命名空间 |
| `01-storage-class.yaml` | 集群级 | 专用 Longhorn StorageClass，两个数据副本、Retain |
| `02-shared-resources.yaml` | `videoweb` | 三个业务服务共用的 30 GiB RWX 媒体卷 |
| `03-network-policy.yaml` | 两者 | 仅选择本项目 Pod 的入站规则 |
| `mysql.yaml` | `infrastructure` | 单实例 MySQL、项目库和账号初始化 |
| `redis.yaml`、`redis-init.yaml` | `infrastructure` | 六个 Redis Pod，三个主分片、三个副本，首次建集群 Job |
| `mongodb.yaml`、`mongodb-init.yaml` | `infrastructure` | 带认证的单成员 rs0、副本集初始化 Job |
| `nacos.yaml` | `infrastructure` | 单实例 Nacos Naming，启用客户端认证 |
| `dtm.yaml` | `infrastructure` | 单实例 DTM、持久化 BoltDB |
| `jaeger.yaml` | `infrastructure` | 内存追踪存储，重启丢失追踪数据 |
| `rabbitmq.yaml` | `videoweb` | 单实例 RabbitMQ 4.4.1、配置、管理界面和持久卷 |
| `elasticsearch.yaml` | `infrastructure` | 单节点 ES 8.17.0、认证和 TLS |
| `kibana.yaml` | `infrastructure` | Kibana 8.17.0 |
| `vw-user.yaml` | `videoweb` | 用户服务、gRPC 9001 |
| `vw-video.yaml` | `videoweb` | 视频和评论服务、gRPC 9002 |
| `vw-gateway.yaml` | `videoweb` | 网关、HTTP 8001 和 gRPC 9000 |
| `config/*.example.yaml` | 不直接应用 | 三个应用配置 Secret 的源模板 |
| `secrets.example.yaml` | 不直接应用 | 基础设施凭据模板 |
| 各服务目录的 `Dockerfile` | 不直接应用 | 四个独立镜像的多阶段构建入口 |
| `kustomization.yaml` | 两者 | 完整清单聚合，不包含真实 Secret |
| `Test-Manifests.py` | 本地 | YAML、Kustomize、引用和配置契约的离线检查 |

`local/`、`.tools/` 和 `.rendered*` 已在本目录忽略。真实密码、私钥和展开的 Secret 只放 `local/`，不要提交。Namespace 不是强安全边界，Kubernetes Secret 也不是天然加密的保险箱；实际共享集群还需 RBAC、Secret 静态加密、备份访问控制等管理措施。

基础设施放在公共命名空间，并不意味着可以直接覆盖已有服务。本套默认创建项目使用的实例，不自动接管集群现有 MySQL、Milvus、MinIO 等。若已有同名 Service、StatefulSet、Secret 或 PVC，先决定复用或改名，停止应用对应文件。复用时同时调整应用配置中的地址、账号、数据库和网络策略，不执行本套首次初始化 Job；不同命名空间无法直接引用对方的 Secret 或 PVC。

本目录聚合清单暂不创建 `async_service` Deployment；已实现的注销重试消费者部署在 [single-node/](single-node/README.md)，共用本目录的镜像构建文件。评论在 `vw_video` 中，不创建独立评论服务。部署 RabbitMQ 和 ES 不代表索引同步或搜索接口已实现。

## 节点、存储与容量

所有工作负载使用 `nodeSelector: workload=heavy`，对应快照中的 `home-worker` 和 `k3s-worker-02`；不在资源较紧张的 `zey-tencentcloud01` 控制节点上运行业务，也不修改节点标签或污点。Redis 使用软反亲和分散 Pod，但两个物理节点不能提供三个独立故障域，不保证任一工作节点离线后集群仍可写。

常驻容器合计 requests 为 CPU 2200m、内存 4928 MiB，memory limits 合计 11392 MiB；不包含初始化 Job、Longhorn、系统组件和集群已有业务的额外消耗。视频转码可突发占用 CPU 和内存，512 MiB ES 堆、Redis 每节点 128 MiB maxmemory 等配置只适用于小规模开发。应以实时 Allocatable、实际用量和磁盘余量判断能否部署，而不是仅看节点总内存。

持久卷逻辑容量共 71 GiB，两个 Longhorn 副本约需 142 GiB 原始空间，另加快照、备份、文件系统和余量。RWX 媒体卷依赖 Longhorn share-manager/NFS；核对两个工作节点的 NFS 客户端、iSCSI、存储磁盘和集群已有 multipath 设置。不要通过本清单自动调整主机服务。

StorageClass 的副本数不等于 MySQL/MongoDB/ES/RabbitMQ 服务副本数；这些仍是单实例，节点故障会导致服务中断并等待重调度。Pod 的 nodeSelector 也不会约束 Longhorn 存储副本所在节点；需在 Longhorn 中确认至少两个独立、可调度且容量足够的存储节点及磁盘。清单不改变 Longhorn 全局默认设置。

部署前由操作者检查目标 context、资源名称和存储能力：

```sh
kubectl config current-context
kubectl get nodes -L workload,nodepool -o wide
kubectl get nodes -o custom-columns=NAME:.metadata.name,ARCH:.status.nodeInfo.architecture
kubectl top nodes
kubectl get storageclass
kubectl -n longhorn-system get pods
kubectl -n infrastructure get statefulset,deployment,service,secret,pvc
kubectl -n videoweb get statefulset,deployment,service,secret,pvc
```

命名空间尚不存在时最后两条报 NotFound 是正常的。还需核对 Longhorn 版本对本 StorageClass 参数的支持、卷可用空间及快照策略；节点快照不能证明当前仍满足要求。

## 构建与分发应用镜像

四个服务分别使用各自目录中的 Dockerfile，从后端仓库根目录复制兄弟模块以满足本地 `replace`，构建镜像统一为 `golang:1.25-bookworm`。三个业务服务保留编译时 `/workspace` 路径，不加 `-trimpath`，媒体卷挂载到 `/workspace/resources`，主程序为 `/app/service`，初始化头像为 `/seed/avatar.jpg`；视频镜像包含 ffmpeg/ffprobe。各 Dockerfile 的专用忽略文件排除本机配置和部署凭据。异步服务通过 `async_service/Dockerfile` 独立构建，部署见 [single-node/README.md](single-node/README.md)，父目录聚合清单暂不部署异步服务。

先核对节点架构。以下从后端仓库根目录执行，以所有工作节点均为 amd64 为例；`<tag>` 替换为实际版本，并同步修改清单中的镜像标签：

```sh
docker build --platform linux/amd64 -f vw_user/Dockerfile -t "videoweb/vw_user:<tag>" .
docker build --platform linux/amd64 -f vw_video/Dockerfile -t "videoweb/vw_video:<tag>" .
docker build --platform linux/amd64 -f vw_gateway/Dockerfile -t "videoweb/vw_gateway:<tag>" .
docker save -o videoweb-images.tar "videoweb/vw_user:<tag>" "videoweb/vw_video:<tag>" "videoweb/vw_gateway:<tag>"
```

当前清单的业务镜像统一为 `registry.home.arpa:5000/videoweb/<服务名>:v0.1.0`，主容器和 initContainer 使用相同版本。用户已验证工作节点可从该仓库拉取；以上本地构建/导出示例若用于当前清单，应使用相同的完整仓库名称和版本。也可将归档传到两个工作节点，分别执行 `sudo k3s ctr images import videoweb-images.tar`；本机 Docker 镜像不会自动出现在 k3s containerd 中。升级时同步修改主容器和 initContainer 镜像，或通过 Kustomize images 统一替换；使用新的唯一标签或 digest，避免 IfNotPresent 继续使用旧镜像。

### pull 成功但 build 认证超时

`--context desktop-linux` 选择 Docker 引擎，构建器仍需通过 `docker buildx ls` 核对。若使用独立 `docker-container` builder，其代理、DNS、镜像源和缓存可能与引擎不同。找到关联 `desktop-linux`、驱动为 `docker` 的 builder，使用 `--builder <builder-name>` 显式指定；不要根据名称直接假定驱动。

从后端根目录构建用户服务的示例（替换 builder、仓库与标签）：

```sh
docker --context desktop-linux buildx ls
docker --context desktop-linux build --builder <builder-name> --platform linux/amd64 --progress=plain -f vw_user/Dockerfile -t "registry.home.arpa:5000/videoweb/vw_user:<tag>" .
```

末尾 `.` 是必需的构建上下文，四份独立 Dockerfile 不需要 `SERVICE` 参数。输出镜像的私有仓库标签不会改变 `FROM golang:1.25-bookworm` 和 `FROM debian:bookworm-slim` 的下载来源，它们仍来自 Docker Hub。认证超时发生在执行 `RUN` 前，传入 `HTTP_PROXY` 构建参数不能替代构建器的代理配置。若已明确使用同一引擎的 `docker` builder 仍失败，应保留完整日志，检查 Docker Desktop 的代理、绕过规则及 DNS；不根据单个 IP 直接确定根因，不为排查自动清空镜像、卷或缓存。

业务媒体卷首次启动仅补齐缺失的默认头像和 tmp 目录，不迁移原资源。历史媒体需停写、备份并保持目录结构另行导入；确认 uid/gid 1000 可读写。当前没有验证镜像构建、目标架构执行或实际媒体权限。

## 准备凭据和配置

在被忽略的 `deploy/k8s/local/` 中准备以下文件，所有 `CHANGE_ME_*` 必须替换：

- 从 `secrets.example.yaml` 准备 `local/secrets.yaml`。
- 从三个 `config/*.example.yaml` 准备 `local/vw_user.yaml`、`local/vw_video.yaml`、`local/vw_gateway.yaml`。
- 准备 ES 证书 `local/tls.key`、`local/tls.crt`、`local/ca.crt`。

Nacos 固定使用 `nacos/nacos-server:v2.5.2` 的 standalone 模式，数据写入 `/home/nacos/data`。为 `nacos-auth` 准备独立随机的 `identity-key` 和 `identity-value`，用 `openssl rand -base64 32` 生成 `token`。应用的客户端账号和密码填写在各自 YAML 的 `registry.nacos` 中。

MySQL app-password 仅允许字母、数字、下划线和连字符；应用数据库名固定为 `vw_user`、`vw_video`，barrier 库为 `dtm_barrier`。推荐各密码使用独立随机十六进制字符串。MongoDB app-password 尤其需要 URI 安全字符：当前用户服务只拼接 host/port，模板将 `videoweb:密码@主机` 放在 mongo.host，不能只修改未被代码使用的 password 字段。视频服务则读取 username/password，两份配置必须与 mongodb-auth 中的账号密码一致。MongoDB app 用户位于 admin，授权 video_web 和 dtm_barrier。

MongoDB keyfile 使用 `openssl rand -base64 756` 生成，填为完整字符串或 YAML 多行块，不是管理员密码；RabbitMQ cookie 也应独立随机生成。网关还需真实 JWT secret 和 SMTP 参数。Kratos 不会替换 YAML 中的环境变量占位符，应用配置 Secret 中必须是最终值。

ES 使用同一 CA 签发、未加密私钥的开发证书，证书同时适用于服务端和节点间 TLS，SAN 至少包含 `localhost`、`elasticsearch`、`elasticsearch.infrastructure.svc`、`elasticsearch.infrastructure.svc.cluster.local` 和 `elasticsearch-0.elasticsearch-headless.infrastructure.svc.cluster.local`。不关闭证书校验；未来扩容需重新设计节点证书与发现配置，不能只增加 replicas。

下列创建操作由操作者在确认目标集群后执行，不应用示例 Secret：

```sh
kubectl apply -f deploy/k8s/00-namespace.yaml
kubectl apply -f deploy/k8s/local/secrets.yaml
kubectl -n infrastructure create secret generic elasticsearch-tls --from-file=tls.key=deploy/k8s/local/tls.key --from-file=tls.crt=deploy/k8s/local/tls.crt --from-file=ca.crt=deploy/k8s/local/ca.crt
kubectl -n videoweb create secret generic vw-user-config --from-file=config.yaml=deploy/k8s/local/vw_user.yaml
kubectl -n videoweb create secret generic vw-video-config --from-file=config.yaml=deploy/k8s/local/vw_video.yaml
kubectl -n videoweb create secret generic vw-gateway-config --from-file=config.yaml=deploy/k8s/local/vw_gateway.yaml
```

这些 create 命令用于首次创建，已有 Secret 时不要盲目删除重建；先核对现有数据和凭据轮换方案。Secret 更新不等于数据库账号更新，环境变量及 Kratos 配置也不会自动重新加载。

## 首次部署顺序

### 1. 公共资源与基础设施

StorageClass 需要集群级权限。确认没有同名资源冲突后执行：

```sh
kubectl apply -f deploy/k8s/01-storage-class.yaml
kubectl apply -f deploy/k8s/02-shared-resources.yaml
kubectl apply -f deploy/k8s/03-network-policy.yaml
kubectl apply -f deploy/k8s/nacos.yaml
kubectl apply -f deploy/k8s/jaeger.yaml
kubectl apply -f deploy/k8s/dtm.yaml
kubectl apply -f deploy/k8s/mysql.yaml
kubectl apply -f deploy/k8s/redis.yaml
kubectl apply -f deploy/k8s/mongodb.yaml
kubectl apply -f deploy/k8s/rabbitmq.yaml
kubectl apply -f deploy/k8s/redis-init.yaml
kubectl apply -f deploy/k8s/mongodb-init.yaml
kubectl -n infrastructure wait --for=condition=complete job/redis-cluster-init --timeout=900s
kubectl -n infrastructure wait --for=condition=complete job/mongodb-rs-init --timeout=900s
kubectl -n infrastructure rollout status statefulset/mysql --timeout=600s
kubectl -n infrastructure rollout status statefulset/mongodb --timeout=600s
kubectl -n infrastructure rollout status statefulset/nacos --timeout=600s
kubectl -n infrastructure rollout status statefulset/dtm --timeout=600s
```

Redis Job 只对全新空节点建集群；完整集群直接退出，部分建成的集群拒绝自动重置。MongoDB Job 只初始化新的 rs0 或验证已有单成员配置，不执行 reconfig。失败时查 Job 日志并人工排查，不能通过删 PVC 或重建 Job 代替修复。完成的 Job 保留用于审计，Job 模板具有不可变字段，更新清单前需明确是否需要另一个版本的 Job。

MongoDB readiness 在成为 primary 后才成功，因此必须先提交初始化 Job，再等待 MongoDB Ready，避免循环等待。Redis 的 PING 探针仅证明进程可访问，不能替代 cluster_state 与槽分配检查。

Nacos 启动后，通过端口转发访问控制台。

```sh
kubectl -n infrastructure port-forward svc/nacos 8848:8848
```

打开 `http://127.0.0.1:8848/nacos/`，初始化管理员密码并登录。创建业务客户端用户，为其分配 `public` 命名空间 `VIDEOWEB` 分组下的服务读写权限。客户端账号和密码须与各业务 YAML 的 `registry.nacos` 一致。

### 2. 导入业务表

MySQL 首次启动仅创建三个数据库和应用账号，没有创建用户表、视频表或 barrier 表。仓库尚无可直接执行的完整 SQL 迁移基线；需要从可信环境导出并审查 schema/种子数据，导入 `vw_user`、`vw_video`，并按当前 DTM SDK 版本准备 `dtm_barrier.barrier`。未完成之前不要启动业务服务，不自动运行 GORM Gen、AutoMigrate 或实验测试代替迁移。

MongoDB/MySQL 官方初始化目录仅在空数据目录首次启动执行。更改 Secret 不会修改已有账号，导入旧数据必须先核对版本、账号、副本集配置和备份；本套配置不自动挂接现有数据库卷。

### 3. Elasticsearch 与 Kibana

```sh
kubectl apply -f deploy/k8s/elasticsearch.yaml
kubectl -n infrastructure rollout status statefulset/elasticsearch --timeout=900s
kubectl -n infrastructure exec -it elasticsearch-0 -- bin/elasticsearch-reset-password -u kibana_system -i
```

交互设置 kibana_system 密码，使其与 elasticsearch-auth 的 kibana-password 一致，再执行：

```sh
kubectl apply -f deploy/k8s/kibana.yaml
kubectl -n infrastructure rollout status deployment/kibana --timeout=600s
```

elastic-password 仅用于全新 ES 数据目录的引导；已有数据的账号密码不会因改 Secret 自动改变。ES 禁用 mmap 以避免修改主机 vm.max_map_count，适用于本开发基线，不代表生产性能建议。单节点索引若配置了副本可能长期 yellow；探针允许 yellow，但不代表副本可用。正式对外提供服务前需单独评估当前固定镜像版本的安全支持情况，并进行升级与兼容验证。

### 4. 业务服务

确认镜像已在两个工作节点可用、数据库 schema 已准备、基础设施健康后，先用户、后视频、最后网关：

```sh
kubectl apply -f deploy/k8s/vw-user.yaml
kubectl -n videoweb rollout status deployment/vw-user --timeout=600s
kubectl apply -f deploy/k8s/vw-video.yaml
kubectl -n videoweb rollout status deployment/vw-video --timeout=600s
kubectl apply -f deploy/k8s/vw-gateway.yaml
kubectl -n videoweb rollout status deployment/vw-gateway --timeout=600s
```

业务 Deployment 使用单副本 Recreate。用户和视频在 Nacos 注册为 `videoweb.user.service`、`videoweb.video.service`，业务 RPC 通过 Nacos 发现实例。网关向 `dtm.infrastructure.svc.cluster.local:36790` 提交 Saga，DTM 通过 YAML 中配置的用户和视频 Kubernetes Service DNS 执行分支与补偿。应用启动时加载本地 YAML。

后续协议升级仍先视频服务、后网关，尤其游客详情和 DASH 路由兼容。TCP readiness 仅检查监听，不证明业务表完整、事务补偿成功或播放器可用；部署后需要另行验证注册登录、上传、游客详情、DASH 播放和 Saga。

## RabbitMQ 单节点配置

两套方案均固定使用 `rabbitmq:4.4.1-management`，只运行 `rabbitmq-0`，不启用集群发现或额外副本。截至 2026-12-06，4.4.1 是官方列出的最新维护版本，4.4 系列社区支持到 2027-07-31；商业长期支持需要另行授权。

本轮直接整合到已有 `rabbitmq.yaml`，不再使用独立的 `deploy/rabbitmq/` 或 `videoweb-mq` 命名空间。既有 Kustomize 已引用此文件，无需增加另一套入口：

- RabbitMQ 资源及 `rabbitmq-auth` Secret 统一放在 `videoweb`，沿用 `app.kubernetes.io/part-of=videoweb` 标签。现有 `videoweb-internal` NetworkPolicy 已允许同命名空间带该标签的业务 Pod 访问，无需额外开放入站。
- 用户名仍为 `videoweb`，vhost 为 `video_web`，密码和 Erlang cookie 从 `videoweb/rabbitmq-auth` Secret 读取。按选定方案的凭据示例准备本地 Secret：本目录为 `secrets.example.yaml`，单节点为 `single-node/01-secrets.example.yaml`。原先仅存在于 `infrastructure` 的 Secret 不能直接引用。
- `rabbitmq-config` ConfigMap 与工作负载放在同一文件，设置内存告警 1 GiB、磁盘余量告警 512 MB、控制台日志以及 guest 仅限本机访问。
- RabbitMQ 请求 500m CPU、1 GiB 内存，上限 2 CPU、2 GiB 内存。原方案继续使用 2 GiB Longhorn PVC；`single-node` 学习方案仍使用 2 GiB 磁盘型 `emptyDir`，Pod 重建会丢失消息及账号数据。
- 稳定节点名、两个 Service、现有探针及账号初始化方式保持一致。不要直接增加 replicas 来组建集群；Secret 更新也不会自动修改已有账号密码。

若仅部署 RabbitMQ，先从选定方案创建命名空间并准备 `rabbitmq-auth`，再单独应用该方案的 `rabbitmq.yaml`。原方案还须先准备 Longhorn StorageClass；不要同时应用两套文件。

集群内连接地址为 `rabbitmq.videoweb.svc.cluster.local:5672`（默认集群 DNS 后缀），使用上述账号及 vhost。管理界面通过 `kubectl -n videoweb port-forward service/rabbitmq 15672:15672` 访问，本机打开 `http://127.0.0.1:15672`。

部署后可检查：

```sh
kubectl -n videoweb rollout status statefulset/rabbitmq --timeout=900s
kubectl -n videoweb exec rabbitmq-0 -- rabbitmq-diagnostics -q check_running
kubectl -n videoweb exec rabbitmq-0 -- rabbitmq-diagnostics -q check_local_alarms
kubectl -n videoweb exec rabbitmq-0 -- rabbitmqctl list_permissions -p video_web
```

本轮面向新实例的配置整理，不自动迁移旧消息；已有 `infrastructure` 实例及其 PVC、Secret 不会自动迁入 `videoweb`，原命名空间的 PVC 也不能直接跨命名空间挂载。已有 4.1 数据的实例须先备份并按官方支持的升级路径和 feature flags 要求处理，不能直接将修改镜像标签视为已完成升级。配置以 `subPath` 挂载，变更后需重新应用选定文件并重建 Pod 才生效；学习方案的 `emptyDir` 数据会随之丢失。

单节点不提供高可用，持久卷也不能代替备份；消息保留还依赖应用声明持久队列、持久化消息和发送确认。注销重试消费的接入配置见 [single-node/README.md](single-node/README.md)。

## 网络访问与日常维护

所有 Service 为 ClusterIP，不开放 NodePort、LoadBalancer 或公网 Ingress。策略只限制标签 `app.kubernetes.io/part-of=videoweb` 的 Pod，不接管基础设施命名空间内的其他应用；允许本项目基础设施内部通信、videoweb 访问基础设施，以及 DTM 回调业务服务。不限制 egress，以保留 DNS、SMTP、服务发现和现有回调链路。真正的租户隔离需要更细的账号、RBAC 和网络规划。

本地访问示例，port-forward 默认只监听回环地址，分别在终端运行：

```sh
kubectl -n videoweb port-forward service/vw-gateway 8001:8001
kubectl -n infrastructure port-forward service/kibana 5601:5601
kubectl -n infrastructure port-forward service/jaeger 16686:16686
kubectl -n videoweb port-forward service/rabbitmq 15672:15672
```

网关入口为 `http://127.0.0.1:8001`。公共 Ingress、TLS 和跨命名空间入口控制器放行规则需另外配置，不要直接加 `--address 0.0.0.0` 暴露管理界面。若集群额外配置了 egress/default-deny 策略，还需对应放行；本清单不会取消其他策略。

可通过 `kubectl kustomize deploy/k8s` 离线预览全部资源。首次应按上述顺序分批应用；仅在凭据、证书、镜像、schema 和初始化状态均确认后才考虑 `kubectl apply -k deploy/k8s`。聚合清单刻意不设置全局 namespace，防止 Kustomize 把基础设施重新映射到 videoweb。

StorageClass 使用 Retain，但不等于备份。删除 StatefulSet 通常保留 PVC，删除命名空间会删除其中 PVC；保留的 PV 也不自动完成恢复绑定。禁止用删除命名空间/PVC、Redis reset 或 MongoDB reconfig 作为常规重启操作。升级镜像、轮换凭据和调整存储前先备份并验证恢复流程。

## 离线验证

校验器不读取 `local/`，不执行 apply，不连接 Kubernetes API，也不启动容器。依赖 Python、kubectl 和 PyYAML；可将依赖装到被忽略的目录：

```sh
python -m pip install --target deploy/k8s/.tools PyYAML==6.0.2 jsonschema==4.23.0
python deploy/k8s/Test-Manifests.py
```

可选下载 Kubernetes v1.35.0 官方 OpenAPI v2 JSON 到 `.tools/kubernetes-1.35-openapi.json`，通过 `--schema deploy/k8s/.tools/kubernetes-1.35-openapi.json` 校验标准资源结构；通过 `--shell /path/to/bash` 执行内嵌 shell 的 `bash -n`。下载由操作者明确执行，脚本不自动联网。

原方案历史验证：18 个清单文件、41 个资源、14 个工作负载、3 份应用配置、15 段 shell 片段；Kustomize 渲染、官方 v1.35 OpenAPI 结构检查和 shell 语法检查通过。未执行真实 API admission、Longhorn 参数验证、证书验证、镜像构建、基础设施集成、浏览器播放或集群容量实测。v1.35.0 结构验证也不能替代目标 k3s v1.35.5 的实际服务端准入。

2026-12-06 RabbitMQ 整合后重新通过 Kustomize、引用及配置检查和官方 v1.35 OpenAPI 结构校验：18 个清单、42 个资源、14 个工作负载、3 份应用配置。另核对 RabbitMQ 和 Secret 均位于 `videoweb`，节点 DNS、现有入站策略、存储规格和资源预算一致。本轮未修改内嵌 shell；本机 Git Bash 启动受限，未重复完成 `bash -n`。没有连接集群、创建资源或迁移旧实例。

## 参考

- [RabbitMQ 版本与支持周期](https://www.rabbitmq.com/release-information)
- [RabbitMQ 升级要求](https://www.rabbitmq.com/docs/upgrade)
- [Kubernetes StatefulSet](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/)
- [Kustomize](https://kubernetes.io/docs/tasks/manage-kubernetes-objects/kustomization/)
- [Kubernetes v1.35.0 OpenAPI](https://raw.githubusercontent.com/kubernetes/kubernetes/v1.35.0/api/openapi-spec/swagger.json)
- [Longhorn StorageClass 参数](https://longhorn.io/docs/archives/1.10.0/references/storage-class-parameters/)
- [Longhorn RWX 卷](https://longhorn.io/docs/archives/1.10.0/nodes-and-volumes/volumes/rwx-volumes/)
- [Redis 7.4 配置](https://raw.githubusercontent.com/redis/redis/7.4/redis.conf)
- [Elasticsearch 虚拟内存配置](https://www.elastic.co/docs/deploy-manage/deploy/cloud-on-k8s/virtual-memory)
