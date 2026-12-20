# 单节点学习环境

这是一套独立的 Kubernetes/k3s 清单，各服务一个 Pod、数据使用磁盘型 `emptyDir`，不使用 Longhorn、StorageClass、PVC 或 hostPath。父目录的原 Redis 三主三从及 Longhorn 清单完整保留，镜像由各服务目录的独立 Dockerfile 构建。

**父目录多节点方案保留 `infrastructure` 与 `videoweb` 分层；本单节点方案将项目基础设施和业务工作负载统一放在 `videoweb`。两套方案资源名称相同，是替代方案，不能同时应用。** 不要递归 apply 父目录；预览和部署时明确选择本目录。

以下命令均从 `video_web_backend/` 执行。本目录的清单只管理 `videoweb` 命名空间中的项目资源，不会删除其他命名空间或迁移其数据。

## 文件命名

本目录的资源清单与 `config/` 配置示例统一使用两位数字前缀：`00` 为命名空间，`01` 为凭据示例，`02` 为网络策略，`10` 至 `18` 为基础设施，`20` 至 `23` 为业务服务，`90` 至 `91` 为可选 MongoDB。业务配置示例使用与服务相同的编号，例如 `20-vw-user.yaml` 对应 `config/20-vw_user.example.yaml`。

`kustomization.yaml` 保留 Kustomize 识别的约定名称。编号用于文件列表排序，不建立 Kubernetes 就绪依赖；首次启动仍按下文分阶段操作，不能按数字顺序一次性应用全部 YAML。`01-secrets.example.yaml` 和 `config/` 示例不在聚合清单中；真实的 `local/` 文件名、Secret 名称、资源名称及命名空间不因重命名而改变。父目录原多节点方案不参与本轮文件重命名。

## 服务与协议

| 文件 | 节点数 | 命名空间与用途 |
| --- | --- | --- |
| `10-mysql.yaml` | 1 | videoweb，项目独立 MySQL，包含业务库和 DTM 屏障库 |
| `11-redis.yaml`、`12-redis-init.yaml` | 1，无副本 | videoweb，单个节点承载全部槽 |
| `90-mongodb.yaml`、`91-mongodb-init.yaml` | 可选 1 | videoweb，单成员 rs0，不在默认聚合清单中 |
| `13-consul.yaml` | 1 | videoweb，服务发现，未配置 ACL/TLS |
| `14-dtm.yaml` | 1 | videoweb，BoltDB 事务协调 |
| `15-jaeger.yaml` | 1 | videoweb，内存追踪数据 |
| `16-rabbitmq.yaml` | 1 | videoweb，RabbitMQ 4.4.1、配置及管理界面 |
| `17-elasticsearch.yaml` | 1 | videoweb，ES 认证及 TLS |
| `18-kibana.yaml` | 1 | videoweb，ES 管理界面 |
| `20-vw-user.yaml`、`21-vw-video.yaml`、`22-vw-gateway.yaml` | 各 1 | videoweb，业务服务 |
| `23-async-service.yaml` | 1 | videoweb，注销重试消费者，无 HTTP/gRPC 监听端口 |
| `00-namespace.yaml`、`02-network-policy.yaml` | 不适用 | 命名空间和项目 Pod 入站策略 |

## 命名空间迁移边界

Kubernetes 不能原地修改 namespaced resource 的命名空间。应用更新后的单节点清单，会在 `videoweb` 创建新的对象；原 `infrastructure` 中已有的 Pod、Service、Secret 和数据不会被移动或删除。两边的单节点清单均使用 Pod 级 `emptyDir`，新 Pod 不会继承旧数据；Redis 槽、Consul 注册/KV、ES 索引及 MongoDB 数据（若启用）都需按计划备份、恢复或重新初始化。不要把新清单直接当作数据迁移步骤，也不要自动删除旧资源。

部署前应确定停机和切换顺序，准备新命名空间所需 Secret、更新 DNS 地址与 Elasticsearch 证书，并确认新 Redis、Consul、DTM、ES 等实例初始化完成后再启用业务服务。本次只修改本单节点方案的清单、示例、校验与说明；没有连接集群、迁移数据、创建新对象或删除旧对象。父目录多节点方案保持原样。

## 网络策略与 Gateway API

`02-network-policy.yaml` 的 `NetworkPolicy` 控制 Pod 的三/四层访问范围；`policyTypes: [Ingress]` 中的 `Ingress` 是入站方向，不是 `kind: Ingress`。Kubernetes Ingress API 已冻结新功能并推荐新入口使用 Gateway API，这不影响 NetworkPolicy 的用途。

当前策略的目标和来源如下：

| 目标 Pod | 允许来源 |
| --- | --- |
| `videoweb` 中带 `app.kubernetes.io/part-of=videoweb` 的项目 Pod | 同一命名空间中带同标签的项目 Pod |

来源仅使用 `podSelector`，因此局限于策略所在的 `videoweb` 命名空间。规则未写 `ports`，会允许匹配来源访问全部端口；只控制入站，没有在此限制 DNS、SMTP 等出站流量。多个 NetworkPolicy 的允许规则取并集，需要支持 NetworkPolicy 的 CNI 才会实际执行，不能只凭 YAML 已创建认定隔离生效。

公网入口可以另加 Gateway API：`GatewayClass` 选择已安装的控制器，`Gateway` 配置监听和 TLS，`HTTPRoute` 将域名及路径转发给 Service。这些对象与 NetworkPolicy 配合使用；本目录目前未创建 Ingress、Gateway 或 HTTPRoute，也没有安装 Gateway 控制器。

本项目后续可采用“浏览器 -> Gateway -> 前端 Service -> 前端 Nginx /api/ -> vw-gateway”的同域入口；也可将 `/api/` 单独路由到网关 Service。接入时需按所选控制器的数据平面 Pod 所在命名空间及标签精确放行目标端口，跨命名空间引用后端时按需配置 `ReferenceGrant`。现有前端 Pod 只有 `app=videoweb-frontend` 标签，不会自动匹配本策略的项目标签；入口接通时应单独配置前端到网关 HTTP 8001 的权限，不能假定 HTTPRoute 会绕过 NetworkPolicy。

控制器类型、入口地址、域名与证书确定后再添加入口资源。本轮仅补充网络字段说明和文件命名，未改变现有网络放行范围。

Redis **不是 standalone 协议**：现有 Go 应用使用 `redis.ClusterClient`，因此保留 `--cluster-enabled yes`，仅启动 redis-0，并由 `redis-single-init` 将 0 到 16383 全部槽分配给它。没有其他 Redis 成员、没有主从复制、没有自动故障转移；不是将原六节点集群直接缩容到一节点，也不自动迁移旧槽和数据。初始化只接受单成员的全空槽或完整槽状态，发现旧多成员/部分槽状态即报错，不执行 reset。

当前用户和视频服务已移除 MongoDB 访问，默认聚合清单和业务启动流程均不部署或等待 MongoDB。原 MongoDB 清单保留为可选实验资源，仍采用单成员 rs0 和 keyfile 认证。其他基础设施在原 k8s 方案中也已是单实例，本方案继续保持一个 Pod。`async_service` 已接通注销重试消费，本目录包含其 Deployment，不新增独立评论服务。

## 临时数据边界

`emptyDir` 在同一 Pod 内的容器重启后仍可保留，但 Pod 被删除、滚动更新、驱逐或重调度后数据丢失。StatefulSet 相同的名称不代表相同的卷。Secret/ConfigMap 不随数据 Pod 重建而自动消失。

各 Pod 的 `/workspace/resources` 不共享，即使它们在同一节点。用户服务存放头像，视频服务存放视频/封面/DASH，网关通过现有流式 RPC 将下载内容落到自己的临时目录；不新增静态文件服务。媒体 Pod 独立重建后，数据库可能仍引用已丢失的文件。默认头像由各业务 Pod 的 initContainer 从镜像补齐。

数据卷上限：MySQL/ES 各 10 GiB，Redis/Consul/DTM 各 1 GiB，RabbitMQ 2 GiB；网关 resources 5 GiB、用户 resources 2 GiB、视频 resources 20 GiB，三个 HTTP/gRPC 业务服务的 tmp 各 1 GiB，异步服务 tmp 256 MiB。可选 MongoDB 数据卷为 10 GiB。默认磁盘介质，不使用 `medium: Memory`。sizeLimit 不预留磁盘，也不是调度器的 ephemeral-storage requests；节点磁盘压力仍可能触发驱逐，需监控实际 kubelet 数据目录所在文件系统的余量。

默认常驻容器 requests 合计 CPU 1750m、内存 3776 MiB，memory limits 合计 8960 MiB，不含可选 MongoDB、初始化容器/Job、系统组件及其他项目。所有工作负载只选择 `workload=heavy` 节点，并以权重 100 优先选择带 `videoweb.io/preferred-worker=true` 标签的节点，无需把全部服务放到同一个物理节点。单节点减少了副本开销，但不提供高可用，也不保证消除网络或磁盘超时。

## 工作节点调度

目标环境为已有的一主两从 k3s 集群，两个工作节点都已设置 `workload=heavy`。默认清单和可选 MongoDB 清单中的 Deployment、StatefulSet、初始化 Job 均保留这一硬条件，并增加 `preferredDuringSchedulingIgnoredDuringExecution` 节点亲和，匹配 `videoweb.io/preferred-worker=true`。配置不包含具体节点名；由操作者在集群中为希望优先使用的工作节点添加该标签。

该规则是权重 100 的软偏好，仍受节点可用性、资源、污点及其他调度评分影响，不能保证全部 Pod 都落在目标节点。目标节点不满足条件时，调度器仍可使用另一个符合要求的工作节点；没有节点带偏好标签时，所有符合条件的 heavy 节点按其他调度规则评分；多个节点带标签时，它们获得相同的偏好加分。未增加 `nodeName` 或主机名硬限制。

部署前将下面的 `worker-name` 替换为实际目标工作节点名，再执行标签设置和核对；这是操作者命令，本次没有自动执行：

```sh
PREFERRED_NODE=worker-name
kubectl label node "$PREFERRED_NODE" videoweb.io/preferred-worker=true --overwrite
kubectl get nodes -L workload,videoweb.io/preferred-worker
```

以后切换优先节点时，给新目标设置该标签，并移除旧目标的同名标签即可，无需修改清单中的节点名。标签改变及亲和规则都不会主动搬迁已运行的 Pod。修改现有工作负载的 Pod 模板可能触发重建，当前 `emptyDir` 数据随之丢失；已完成 Job 的模板不能直接原地更新。已有实例应另行核对更新范围，本次没有连接集群或触发重建。

RabbitMQ 现使用 `rabbitmq:4.4.1-management`，使用 `videoweb` 命名空间，保留 `rabbitmq-auth` Secret 名称、`videoweb` 账号与 `video_web` vhost。其配置、连接参数和检查命令见[父目录 RabbitMQ 说明](../README.md#rabbitmq-单节点配置)。本目录继续使用 2 GiB `emptyDir`，没有引入 PVC 或集群；账号数据、队列和消息会随 Pod 重建丢失。新增的 `rabbitmq-config` 与工作负载位于同一清单，已被现有 Kustomize 引用。

## 切换旧环境

若已有原方案运行，先停止业务写入并备份需要保留的数据库、媒体、消息及 DTM 状态，检查目标 context、同名资源及旧 StatefulSet 的 PVC 保留策略。父目录和本目录的资源不能混用。

从 `volumeClaimTemplates` 切到 emptyDir 通常不能原地更新 StatefulSet。由操作者有选择地停止并重建本项目需要切换的 MySQL、Redis、Consul、DTM、RabbitMQ、ES StatefulSet，再应用本目录文件；Redis 旧六节点数据不能靠改 replicas=1 自动转换。已有 MongoDB 不因移出默认聚合清单而自动删除，不必为了启动业务迁移它。不要使用整命名空间删除、`replace --force` 或 prune 来批量迁移。

原 PVC/PV、StorageClass 和 Longhorn 不会因为新清单不再引用而自动删除，本次也没有清理它们。确认备份和新环境后另行决定旧资源的清理范围，不影响其他项目。切换后需重新初始化、导入 schema/演示数据、设置 Kibana 账号及导入所需媒体。

## 准备镜像和凭据

先检查目标 context、工作节点架构/磁盘和已有同名资源。镜像分别使用 `vw_user/Dockerfile`、`vw_video/Dockerfile`、`vw_gateway/Dockerfile` 和 `async_service/Dockerfile`，构建上下文均为后端根目录；导入方式见 [父目录镜像说明](../README.md#构建与分发应用镜像)。清单默认镜像为 `videoweb/vw_user:k3s`、`videoweb/vw_video:k3s`、`videoweb/vw_gateway:k3s`、`videoweb/async_service:k3s`，须在两个工作节点的 containerd 中均可用，或替换为可拉取的仓库地址和标签。不加 `-trimpath`。

在本目录被忽略的 `local/` 中准备：

- 从 `01-secrets.example.yaml` 准备 `local/secrets.yaml`，省略可选的 `mongodb-auth` 文档，替换其余凭据占位符。
- 将 `config/20-vw_user.example.yaml`、`config/21-vw_video.example.yaml`、`config/22-vw_gateway.example.yaml`、`config/23-async_service.example.yaml` 分别复制为 `local/vw_user.yaml`、`local/vw_video.yaml`、`local/vw_gateway.yaml`、`local/async_service.yaml`，替换全部 CHANGE_ME，填写最终 JWT、SMTP 与数据库密码。
- 准备 `local/tls.key`、`local/tls.crt`、`local/ca.crt`，不要提交私钥。

项目专用 MySQL 地址为 `mysql.videoweb.svc.cluster.local:3306`，其 StatefulSet、两个 Service、初始化 ConfigMap 和 `mysql-auth` Secret 均位于 `videoweb`，不复用父目录多节点方案中的 MySQL。用户和视频服务连接该独立实例中的统一 `videoweb` 库，SQL 屏障表位于同一实例的 `dtm_barrier` 库；项目账号拥有两个库的授权。MySQL 应用密码仅用字母、数字、下划线或连字符。

Redis、Consul、DTM、Jaeger、Elasticsearch、Kibana 和可选 MongoDB 也都位于 `videoweb`，应用地址使用 `*.videoweb.svc.cluster.local`；RabbitMQ 原本就在 `videoweb`。Kratos 不会对 YAML 做环境变量替换。真实 `local/` 配置及集群中已有 Secret 不会因示例更新自动改变，部署前须核对地址与 Secret 所属命名空间；Kubernetes Secret 不能跨命名空间引用。

ES 证书由同一 CA 签发，使用未加密私钥，支持服务端及节点间 TLS；SAN 包含 localhost、elasticsearch、elasticsearch.videoweb.svc、elasticsearch.videoweb.svc.cluster.local 和 elasticsearch-0.elasticsearch-headless.videoweb.svc.cluster.local。不关闭证书校验；迁移命名空间后须签发包含新 SAN 的证书并更新 Secret，不可继续使用只覆盖旧命名空间 DNS 的证书。更详细的证书约束见父目录说明。

由操作者在确认目标集群后创建真实 Secret，不应用示例文件：

```sh
kubectl apply -f deploy/k8s/single-node/00-namespace.yaml
kubectl apply -f deploy/k8s/single-node/local/secrets.yaml
kubectl -n videoweb create secret generic elasticsearch-tls --from-file=tls.key=deploy/k8s/single-node/local/tls.key --from-file=tls.crt=deploy/k8s/single-node/local/tls.crt --from-file=ca.crt=deploy/k8s/single-node/local/ca.crt
kubectl -n videoweb create secret generic vw-user-config --from-file=config.yaml=deploy/k8s/single-node/local/vw_user.yaml
kubectl -n videoweb create secret generic vw-video-config --from-file=config.yaml=deploy/k8s/single-node/local/vw_video.yaml
kubectl -n videoweb create secret generic vw-gateway-config --from-file=config.yaml=deploy/k8s/single-node/local/vw_gateway.yaml
kubectl -n videoweb create secret generic async-service-config --from-file=config.yaml=deploy/k8s/single-node/local/async_service.yaml
```

create 仅适用于首次创建，已有资源先核对归属和凭据，不盲目删除重建。更新 Secret 不会自动轮换已有账号密码或重新加载应用配置。

## 异步注销重试服务

四个服务通过各自目录的 Dockerfile 分别构建镜像，并通过独立 Deployment 部署和更新。构建统一使用 `golang:1.25-bookworm`，每份 Dockerfile 固定编译本服务入口；复制兄弟模块仅为满足本地 `replace`，不需要 `SERVICE` 参数。

从后端仓库根目录分别执行以下命令，将 `<tag>` 替换为实际标签，并按父目录说明分发镜像：

```sh
docker build --platform linux/amd64 -f vw_user/Dockerfile -t "videoweb/vw_user:<tag>" .
docker build --platform linux/amd64 -f vw_video/Dockerfile -t "videoweb/vw_video:<tag>" .
docker build --platform linux/amd64 -f vw_gateway/Dockerfile -t "videoweb/vw_gateway:<tag>" .
docker build --platform linux/amd64 -f async_service/Dockerfile -t "videoweb/async_service:<tag>" .
```

对应部署文件分别为 `20-vw-user.yaml`、`21-vw-video.yaml`、`22-vw-gateway.yaml` 和 `23-async-service.yaml`。清单当前使用 `:k3s` 标签；采用其他标签时同步修改对应文件中的 image，包括用户、视频和网关初始化容器中的同名镜像。独立部署仍须满足基础设施与下游服务依赖，首次启动顺序见下文。

`config/23-async_service.example.yaml` 使用集群内 Consul、RabbitMQ 和 Jaeger 地址，不连接 MySQL、Redis、MongoDB 或 ES。其 `rabbit` 与用户配置的 `data.rabbit` 及 `rabbitmq-auth` 必须使用相同账号、密码、vhost。已有用户配置 Secret 需补上 `data.rabbit` 并重启用户服务，才能发送注销重试消息。用户配置原有 RPC 超时为 120 秒，与消费者 `retry.rpc_timeout` 保持一致。

默认最多同时等待或执行 500 条任务；从消息接收时刻开始按 64、128、256、512、1024 秒退避，自动重试最多 5 次。Direct 交换机 `retry_exchange`、队列 `retry_queue1` 和绑定键 `retry_queue` 由应用声明，无需手工预建。

异步 Deployment 使用单副本 Recreate、非 root 用户、独立配置 Secret 和磁盘型 tmp emptyDir，不挂载媒体卷。既有网络策略通过 `part-of: videoweb` 标签允许访问 RabbitMQ、Consul 和用户 RPC，无需额外开放入站端口。没有 Service 或 TCP 探针；Pod Running/Ready 只代表容器状态，订阅和真实注销仍需另行验证。启动或消费出错会退出，Kubernetes 会重启容器。

停止进程会取消等待和 RPC，未确认消息交还 RabbitMQ；RabbitMQ 本身 Pod 重建会丢失 emptyDir 中的消息。当前没有自动补投或后台扫描恢复机制。

```sh
kubectl -n videoweb logs deployment/async-service --tail=100
kubectl -n videoweb exec rabbitmq-0 -- rabbitmqctl list_queues -p video_web name consumers messages_ready messages_unacknowledged
```

用户和视频配置已统一使用 `videoweb`，并移除旧 MongoDB 字段；Redis 保留当前代码需要的 Cluster 协议。分享用的 `service.public_site_origin` 按用户要求暂未补充，分享功能仍需后续配置实际前端地址。

## 首次启动

先准备基础设施：

```sh
kubectl apply -f deploy/k8s/single-node/02-network-policy.yaml
kubectl apply -f deploy/k8s/single-node/13-consul.yaml
kubectl apply -f deploy/k8s/single-node/15-jaeger.yaml
kubectl apply -f deploy/k8s/single-node/14-dtm.yaml
kubectl apply -f deploy/k8s/single-node/10-mysql.yaml
kubectl apply -f deploy/k8s/single-node/11-redis.yaml
kubectl apply -f deploy/k8s/single-node/16-rabbitmq.yaml
kubectl apply -f deploy/k8s/single-node/12-redis-init.yaml
kubectl -n videoweb wait --for=condition=complete job/redis-single-init --timeout=900s
kubectl -n videoweb rollout status statefulset/mysql --timeout=600s
kubectl -n videoweb rollout status statefulset/consul --timeout=600s
kubectl -n videoweb rollout status statefulset/dtm --timeout=600s
```

Redis PING 不代表槽已就绪，必须等待 `redis-single-init` 完成。该 Job 仅初始化新单成员节点，遇到旧多成员或部分槽状态会失败并等待人工处理。

MySQL 仅创建 `videoweb`、`dtm_barrier` 数据库和应用账号，不再创建或授权旧 `vw_user`、`vw_video` 库，也不创建业务表。启动应用前，导入审查过的业务 schema、种子数据及当前 SDK 所需的 `dtm_barrier.barrier` 表；不自动运行 GORM Gen、AutoMigrate 或实验测试。初始化脚本仅对空数据目录生效，已有实例须单独核对库、账号授权和数据，不会因重新 apply 自动迁移或删除旧库。

本次部署采用全新数据库，不迁移本机旧数据或媒体。需要准备与当前代码匹配的完整建表脚本及必要种子数据；仓库中针对旧库的增量迁移不能直接作为空库初始化脚本批量执行。表结构和屏障表尚未因此自动创建。

应用 `10-mysql.yaml` 会在 `videoweb` 新建独立实例，不会移动、复用或删除 `infrastructure` 中的实例和数据。导入 schema、检查账号或后续排障时均以 `videoweb/mysql-0` 为目标。保留本方案的磁盘型 `emptyDir`，新实例的 Pod 重建后仍会丢失数据库数据；命名空间隔离不等于持久化或备份。

然后启动 ES，交互设置 kibana_system 密码，与 Secret 中 kibana-password 保持一致，再启动 Kibana：

```sh
kubectl apply -f deploy/k8s/single-node/17-elasticsearch.yaml
kubectl -n videoweb rollout status statefulset/elasticsearch --timeout=900s
kubectl -n videoweb exec -it elasticsearch-0 -- bin/elasticsearch-reset-password -u kibana_system -i
kubectl apply -f deploy/k8s/single-node/18-kibana.yaml
kubectl -n videoweb rollout status deployment/kibana --timeout=600s
```

ES 关闭 mmap 以避免自动改主机 sysctl；允许 yellow 不代表存在可用副本。正式对外提供服务前另行评估固定镜像版本的安全支持、容量和升级兼容性。

确认基础设施、schema 和镜像均已准备，再依次启动业务：

```sh
kubectl apply -f deploy/k8s/single-node/20-vw-user.yaml
kubectl -n videoweb rollout status deployment/vw-user --timeout=600s
kubectl apply -f deploy/k8s/single-node/21-vw-video.yaml
kubectl -n videoweb rollout status deployment/vw-video --timeout=600s
kubectl apply -f deploy/k8s/single-node/22-vw-gateway.yaml
kubectl -n videoweb rollout status deployment/vw-gateway --timeout=600s
kubectl apply -f deploy/k8s/single-node/23-async-service.yaml
kubectl -n videoweb rollout status deployment/async-service --timeout=600s
kubectl -n videoweb port-forward service/vw-gateway 8001:8001
```

应用固定 Consul ID，保持单副本 Recreate；DTM 通过 discovery:///dtm 发现，CONSUL_HTTP_ADDR 指向 `videoweb` 中的 Consul。项目基础设施与业务 Pod 由同一 NetworkPolicy 按项目标签控制入站；所有 Service 为 ClusterIP，默认不对外暴露管理界面。TCP Ready 不等于业务成功，需要另行联调注册登录、上传、播放和 Saga。

## 可选 MongoDB

仅需要独立 MongoDB 实验环境时，准备 `mongodb-auth` Secret 的管理员密码、应用密码及 keyfile（`openssl rand -base64 756` 的完整输出），再单独应用 `90-mongodb.yaml` 和 `91-mongodb-init.yaml`。必须先运行初始化 Job，再等待 MongoDB 成为 primary/Ready。用户、视频和异步服务均不依赖这一流程；离线脚本不再校验业务 MongoDB 配置契约。

## Pod 重建恢复

镜像升级或 rollout restart 会重建 Pod 并丢失对应数据。数据库记录、媒体和事务状态可能不再一致，不能承诺自动恢复。

- MySQL：重新导入业务 schema、barrier 表和演示数据。
- Redis：新空数据 Pod 需要重新分配槽，已完成的 Job 不会自动重跑。先保留日志并确认节点全新且无其他成员，再有选择地删除对应 Job 对象并重新应用 `12-redis-init.yaml`；不删除数据 Pod、命名空间或 PVC 代替修复。可选 MongoDB 如已部署，重建后的 rs0 初始化同样需人工处理。
- Consul：检查用户、视频及 DTM 注册，必要时依次重启业务服务，同时接受业务 Pod 媒体数据丢失。
- ES/Kibana：恢复所需索引和对象，重新设置 kibana_system 密码。RabbitMQ 消息/队列、DTM 未完成事务也会随各自 Pod 重建丢失。
- 用户/视频：按需重新导入对应媒体文件，或重建匹配的演示数据，不能把缺失媒体当作接口完整可用。

仅重复 apply -k 不会重跑完成的 Job，也不会恢复数据。部分旧数据/多成员状态需要人工检查，不执行 reset、reconfig 或自动清库。

## 离线校验

```sh
kubectl kustomize deploy/k8s/single-node
python deploy/k8s/single-node/Test-Manifests.py
python deploy/k8s/single-node/test_manifests.py
```

脚本需要 Python、kubectl 和 PyYAML；优先读取本目录 `.tools/`，也可复用父目录 `.tools/` 中已安装的 PyYAML/jsonschema。依赖安装方法见父目录。可选增加 `--schema deploy/k8s/.tools/kubernetes-1.35-openapi.json` 和 `--shell /path/to/bash`，只执行 OpenAPI 校验和 bash -n，不访问集群或运行脚本内容。

2026-10-19 离线验证覆盖 16 个清单、39 个资源、14 个工作负载、3 份配置、15 段 shell；包括 Kustomize、官方 v1.35 OpenAPI、shell 语法和 10 项存储/单节点约束测试。原方案仍单独通过 18 个清单、41 个资源的离线检查。没有验证真实 API 准入、单节点 Redis 实际运行、数据恢复、镜像构建、证书、节点磁盘和完整业务联调。

2026-12-06 RabbitMQ 整合后重新通过 Kustomize、引用及配置检查和官方 v1.35 OpenAPI 结构校验：16 个清单、40 个资源、14 个工作负载、3 份应用配置；10 项现有存储/单节点回归通过。RabbitMQ 及其 Secret 已统一为 `videoweb`，仍无持久卷或集群。内嵌 shell 未修改，本轮未重复完成 `bash -n`，没有连接集群或部署服务。

2026-12-12 新增异步注销重试部署后，通过 Kustomize、Secret 引用、生产者/消费者配置契约和官方 v1.35 OpenAPI 离线检查：17 份清单、41 个资源、15 个工作负载、4 份应用配置；现有 10 项回归通过。未构建镜像、连接集群或执行真实消息联调；本轮未执行 shell 语法检查。

2026-12-12 后续配置同步：构建镜像改为 Go 1.25，移除已纳入正式源码的两个 const.go 及 ES 模型的构建排除规则；默认部署移出可选 MongoDB，MySQL 初始化和两个业务配置统一为 `videoweb`，保留最新异步服务接线。Kustomize、引用与官方 v1.35 OpenAPI 检查通过，覆盖 15 份清单、36 个资源、13 个工作负载、4 份配置；12 项离线回归通过。12 段内嵌 shell 已收集但本轮未运行语法检查；未构建镜像、修改真实配置、连接集群或执行数据库初始化。父目录原多节点方案的数据库与 MongoDB 清单未作同步，应使用本目录的配置和启动说明。

## 参考

2026-12-18 将单节点方案的 Redis、Consul、DTM、Jaeger、Elasticsearch、Kibana 及可选 MongoDB 清单统一迁入 `videoweb`，同步更新服务 DNS、Secret 示例及命名空间、Redis/MongoDB 初始化 Job、NetworkPolicy、TLS SAN 要求、README 和离线校验。父目录多节点方案及集群现有 `infrastructure` 资源未修改或删除；本次未部署、备份或迁移其 `emptyDir` 数据。

2026-12-16 项目 MySQL 调整为 `videoweb` 中的独立实例，初始化 ConfigMap、两个 Service、凭据示例和用户/视频连接地址同步更新；其他中间件位置不变。Kustomize、引用及官方 v1.35 OpenAPI 离线检查通过（15 份清单、36 个资源、13 个工作负载、4 份配置），15 项离线测试通过，覆盖命名空间、凭据引用和同命名空间网络策略。未连接集群、导入 schema 或迁移既有数据。

2026-12-14 按目标集群增加权重 100 的软节点亲和，随后按用户要求改为 `videoweb.io/preferred-worker=true` 标签匹配，移除具体主机名，保留 `workload=heavy` 硬限制。默认 13 个工作负载的 Kustomize、官方 v1.35 OpenAPI 和调度约束检查通过，14 项离线回归通过。已确认使用全新数据库，完整 schema 尚待准备。本轮未连接集群、读取登录凭据、调整节点标签或部署服务。

2026-12-14 补充 Namespace/NetworkPolicy 字段与 Gateway API 用途说明，并为单节点 YAML 清单及应用示例添加数字前缀；Kustomize、脚本和本文路径同步更新，`kustomization.yaml`、运行配置及资源名称保持不变。Kustomize、官方 v1.35 OpenAPI 与 12 项离线回归通过；对比重命名前后的全部 46 个资源文档（含可选清单与凭据示例）和 4 份应用配置，解析后内容一致，网络放行规则未改变。没有连接集群、安装入口控制器或部署 Gateway API。

- [Kubernetes emptyDir](https://kubernetes.io/docs/concepts/storage/volumes/#emptydir)
- [Kubernetes StatefulSet](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/)
- [Redis CLUSTER ADDSLOTSRANGE](https://redis.io/docs/latest/commands/cluster-addslotsrange/)
- [Kubernetes NetworkPolicy](https://kubernetes.io/docs/concepts/services-networking/network-policies/)
- [Kubernetes Ingress](https://kubernetes.io/docs/concepts/services-networking/ingress/)
- [Kubernetes Gateway API](https://kubernetes.io/docs/concepts/services-networking/gateway/)
