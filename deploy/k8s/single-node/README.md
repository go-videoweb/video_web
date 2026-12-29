# 单实例部署环境（local-path）

这是一套独立的 Kubernetes/k3s 清单，每项服务保持单实例。数据与媒体使用集群已有 `local-path` StorageClass 的独立 PVC。前端和入口 Nginx 使用 `emptyDir` 存放运行时临时文件。父目录保留原 Redis 三主三从及 Longhorn 方案，业务镜像由各服务目录的独立 Dockerfile 构建。

**父目录多节点方案保留 `infrastructure` 与 `videoweb` 分层；本单节点方案将项目基础设施和业务工作负载统一放在 `videoweb`。两套方案资源名称相同，是替代方案，不能同时应用。** 不要递归 apply 父目录；预览和部署时明确选择本目录。

以下命令均从 `video_web_backend/` 执行。本目录的清单只管理 `videoweb` 命名空间中的项目资源，不会删除其他命名空间或迁移其数据。

## 文件命名

本目录的资源清单与 `config/` 配置示例统一使用两位数字前缀。`00` 是命名空间，`01` 是凭据示例，`02` 是内部网络策略，`03` 是镜像仓库凭据示例，`10` 至 `19` 是基础设施，`20` 至 `24` 是业务与前端，`25` 和 `26` 是 Nginx 入口及其网络策略，`90` 至 `91` 是可选 MongoDB。业务配置示例使用与服务相同的编号，例如 `20-vw-user.yaml` 对应 `config/20-vw_user.example.yaml`。

`kustomization.yaml` 保留 Kustomize 识别的约定名称。准备好凭据和证书后可以[一次应用整套清单](#首次启动)。业务 Pod 通过初始化容器等待 Nacos 配置发布完成。`01-secrets.example.yaml` 和 `config/` 示例不在聚合清单中；真实的 `local/` 文件名、Secret 名称、资源名称及命名空间不因重命名而改变。父目录原多节点方案不参与本轮文件重命名。

## 服务与协议

| 文件 | 节点数 | 命名空间与用途 |
| --- | --- | --- |
| `10-mysql.yaml` | 1 | videoweb，项目独立 MySQL，挂载 `mysql-bootstrap` 和 `mysql-schema-sql` 完成首次初始化 |
| `11-redis.yaml`、`12-redis-init.yaml` | 1，无副本 | videoweb，单个节点承载全部槽 |
| `90-mongodb.yaml`、`91-mongodb-init.yaml` | 可选 1 | videoweb，单成员 rs0，不在默认聚合清单中 |
| `13-nacos.yaml`、`13-nacos-init.yaml` | 1 + 初始化 Job | videoweb，Nacos Naming 和四份业务配置的首次发布 |
| `14-dtm.yaml` | 1 | videoweb，事务协调状态保存在 MySQL 的 `dtm` 库 |
| `15-jaeger.yaml` | 1 | videoweb，内存追踪数据 |
| `16-rabbitmq.yaml` | 1 | videoweb，RabbitMQ 4.4.1、配置及管理界面 |
| `17-elasticsearch.yaml` | 1 | videoweb，ES 认证及 TLS |
| `18-kibana.yaml`、`19-kibana-auth-init.yaml` | 1 | videoweb，ES 管理界面及后台账号初始化 Job |
| `20-vw-user.yaml`、`21-vw-video.yaml`、`22-vw-gateway.yaml` | 各 1 | videoweb，业务服务 |
| `23-async-service.yaml` | 1 | videoweb，注销重试消费者，无 HTTP/gRPC 监听端口 |
| `24-vw-frontend.yaml` | 1 | videoweb，前端和同域 API 转发 |
| `25-nginx.yaml`、`26-nginx-network-policy.yaml` | 1 | videoweb，统一 HTTP/HTTPS 入口及端口放行规则 |
| `00-namespace.yaml`、`02-network-policy.yaml` | 不适用 | 命名空间和项目 Pod 入站策略 |

## 部署范围

本套清单在 `videoweb` 创建项目资源。首次部署可使用 Kustomize 整体创建资源。凭据和 Elasticsearch TLS 证书应使用本方案的命名空间和 DNS。

## 网络策略与 Gateway API

`02-network-policy.yaml` 的 `NetworkPolicy` 控制 Pod 的三/四层访问范围；`policyTypes: [Ingress]` 中的 `Ingress` 是入站方向，不是 `kind: Ingress`。Kubernetes Ingress API 已冻结新功能并推荐新入口使用 Gateway API，这不影响 NetworkPolicy 的用途。

当前策略的目标和来源如下：

| 目标 Pod | 允许来源 |
| --- | --- |
| `videoweb` 中带 `app.kubernetes.io/part-of=videoweb` 的项目 Pod | 同一命名空间中带同标签的项目 Pod |

来源仅使用 `podSelector`，因此局限于策略所在的 `videoweb` 命名空间。规则未写 `ports`，会允许匹配来源访问全部端口；只控制入站，没有在此限制 DNS、SMTP 等出站流量。多个 NetworkPolicy 的允许规则取并集，需要支持 NetworkPolicy 的 CNI 才会实际执行，不能只凭 YAML 已创建认定隔离生效。

公网入口可以另加 Gateway API：`GatewayClass` 选择已安装的控制器，`Gateway` 配置监听和 TLS，`HTTPRoute` 将域名及路径转发给 Service。这些对象与 NetworkPolicy 配合使用；本目录目前未创建 Ingress、Gateway 或 HTTPRoute，也没有安装 Gateway 控制器。

公网入口可采用“浏览器 -> Gateway -> 前端 Service -> 前端 Nginx `/api/` -> `vw-gateway`”的同域路径。`24-vw-frontend.yaml` 的前端 Pod 带有 `app.kubernetes.io/part-of: videoweb`，可按现有 NetworkPolicy 访问网关的 HTTP 8001。接入公网入口时，按控制器数据平面 Pod 所在命名空间及标签放行前端 HTTP 端口，跨命名空间引用后端时按需配置 `ReferenceGrant`。

根 `kustomization.yaml` 管理 `25-nginx.yaml` 和 `26-nginx-network-policy.yaml`，并从 `nginx/nginx.conf` 生成入口配置。只有 `videoweb-nginx` 提供 NodePort，默认通过 HTTP `30081` 访问前端及同域 API。证书就绪后可切换到 HTTPS 覆盖清单，按域名访问前端和 Kibana。Nacos 控制台通过 `kubectl port-forward` 访问。部署及切换步骤见 [Nginx 入口说明](docs/NGINX-ACCESS.md)。

Redis **不是 standalone 协议**：现有 Go 应用使用 `redis.ClusterClient`，因此保留 `--cluster-enabled yes`，仅启动 redis-0，并由 `redis-single-init` 将 0 到 16383 全部槽分配给它。没有其他 Redis 成员、没有主从复制、没有自动故障转移；不是将原六节点集群直接缩容到一节点，也不自动迁移旧槽和数据。初始化只接受单成员的全空槽或完整槽状态，发现旧多成员/部分槽状态即报错，不执行 reset。

当前用户和视频服务已移除 MongoDB 访问，默认聚合清单和业务启动流程均不部署或等待 MongoDB。原 MongoDB 清单保留为可选实验资源，仍采用单成员 rs0 和 keyfile 认证。其他基础设施在原 k8s 方案中也已是单实例，本方案继续保持一个 Pod。`async_service` 已接通注销重试消费，本目录包含其 Deployment，不新增独立评论服务。

## 本地持久卷与备份

每个数据/媒体卷、`/tmp` 卷均声明为独立的 `local-path`、`ReadWriteOnce`、Filesystem PVC，PVC 和使用它的工作负载位于同一个 YAML 文件，单独 apply 对应服务即可创建其卷。StatefulSet 使用显式 `persistentVolumeClaim.claimName`，不新增 `volumeClaimTemplates`，以保持清晰稳定的 VolSync sourcePVC 名称。默认部署 13 个 PVC，可选 MongoDB 另有 2 个；完整容量、挂载路径与备份范围见 [存储和备份说明](docs/STORAGE.md)。

同一 PVC 的 Pod/容器重启、Deployment 更新、StatefulSet 重建不会主动清空卷。local-path 使用节点本地磁盘，不提供复制或跨节点故障转移；首次制备通常按现有 StorageClass 的 `WaitForFirstConsumer` 选择节点，绑定后 PV 节点亲和限制 Pod 继续使用原节点。节点离线时可能 Pending，需按现有 VolSync/restic 流程恢复到新节点 PVC。容量是请求值，不等于可强制执行的目录配额。

用户已确认 VolSync + restic 流程打通；所提供 PROGRESS.md 记录增量、独立 PVC 恢复、权限保留和网络修复，作为环境基线。此次将业务卷变为可接入该流程的 PVC，不重复安装组件、不复用测试仓库或重写真实凭据，也不宣称新 VideoWeb PVC 已产生备份。按稳定 PVC 名称接入现有 ReplicationSource，数据库和媒体须采用停写/导出或其他应用一致性方案，Direct 模式不等于在线数据库快照。

Jaeger 仍使用内存存储，重启丢失 trace；Kibana 对象主要保存在 ES，当前未增加其本地缓存卷。临时文件和 MongoDB keyfile 副本虽然也使用 PVC，但不默认列入业务备份。Secret/ConfigMap 单独保护，不保存在可公开提交的备份配置中。

MySQL/ES 各请求 10 GiB，Redis 请求 1 GiB，Nacos/RabbitMQ 各 2 GiB；网关 resources 5 GiB、用户 resources 2 GiB、视频 resources 20 GiB，三个业务 tmp 各 1 GiB，异步 tmp 256 MiB。可选 MongoDB 数据 10 GiB、keyfile 16 MiB。请求不预留独立磁盘，仍需监控节点空间与实际用量。

默认常驻容器资源预算保持 CPU requests 1750m、内存 requests 3776 MiB、limits 8960 MiB；所有工作负载仍要求 `workload=heavy`，软偏好 `videoweb.io/preferred-worker=true`，不硬编码主机名。

## 工作节点调度

目标环境为已有的一主两从 k3s 集群，两个工作节点都已设置 `workload=heavy`。默认清单和可选 MongoDB 清单中的 Deployment、StatefulSet、初始化 Job 均保留这一硬条件，并增加 `preferredDuringSchedulingIgnoredDuringExecution` 节点亲和，匹配 `videoweb.io/preferred-worker=true`。配置不包含具体节点名；由操作者在集群中为希望优先使用的工作节点添加该标签。

该规则是权重 100 的软偏好，仍受节点可用性、资源、污点及其他调度评分影响，不能保证全部 Pod 都落在目标节点。目标节点不满足条件时，调度器仍可使用另一个符合要求的工作节点；没有节点带偏好标签时，所有符合条件的 heavy 节点按其他调度规则评分；多个节点带标签时，它们获得相同的偏好加分。未增加 `nodeName` 或主机名硬限制。

部署前将下面的 `worker-name` 替换为实际目标工作节点名，再执行标签设置和核对；这是操作者命令，本次没有自动执行：

```sh
PREFERRED_NODE=worker-name
kubectl label node "$PREFERRED_NODE" videoweb.io/preferred-worker=true --overwrite
kubectl get nodes -L workload,videoweb.io/preferred-worker
```

以后切换优先节点时，给新目标设置该标签，并移除旧目标的同名标签即可，无需修改清单中的节点名。标签改变及亲和规则都不会主动搬迁已运行的 Pod。修改现有工作负载的 Pod 模板可能触发重建；只有已经迁入 PVC 的数据才能复用，原 emptyDir 数据须在旧 Pod 删除前另行迁移。已完成 Job 的模板不能直接原地更新。已有实例应另行核对更新范围，本次没有连接集群或触发重建。

RabbitMQ 现使用 `rabbitmq:4.4.1-management`，使用 `videoweb` 命名空间，保留 `rabbitmq-auth` Secret 名称、`videoweb` 账号与 `video_web` vhost。其配置、连接参数和检查命令见[父目录 RabbitMQ 说明](../README.md#rabbitmq-单节点配置)。本目录改用 2 GiB `rabbitmq-data` PVC，仍为单实例；Pod 重建复用已有数据，节点故障和一致性恢复仍依赖备份。新增的 `rabbitmq-config` 与工作负载位于同一清单，已被现有 Kustomize 引用。

MySQL 和 RabbitMQ 直接以各自镜像内的 UID/GID `999:999` 启动，避开部分节点上镜像入口卡在 `gosu` 的问题。恢复旧卷或升级镜像时，先核对镜像用户和数据目录权限。当前 MySQL 写入 `/var/lib/mysql/data`，RabbitMQ 写入 `/var/lib/rabbitmq`。

## 切换旧环境

父目录多节点方案与本目录不能混用，原 Longhorn/PVC/PV 保留。此次只修改本地清单，不连接集群、重建 Pod 或自动复制已有数据。此前全新数据库部署选择保持不变；若已运行并写入数据，则按以下迁移边界处理。

- 先核对现有 StorageClass：`kubectl get storageclass local-path -o yaml`，确认 provisioner、绑定模式、reclaimPolicy、节点磁盘与权限。不得覆盖集群共用 StorageClass。默认 Delete 策略下，删除 PVC 可能删除磁盘目录；VolSync 备份不等于本地卷保留策略。
- 已有 emptyDir 数据必须在旧 Pod 消失前导出或复制到持久暂存卷。先停止业务写入与异步消费、保留旧 Pod；数据库使用适用的导出/停库方式，不能将运行中的数据库目录裸拷贝当作一致性备份。
- 清单文件同时包含 PVC 与工作负载，直接 apply 现有工作负载会更新 Pod 模板并可能删除旧 emptyDir。已有数据时先单独创建待迁入 PVC（在本地准备只含 PVC 的清单）、按所需节点亲和创建迁移/恢复 Pod并校验数据，再更新工作负载。WFFC 卷不要只创建 PVC 后等待 Bound，应让受调度的消费 Pod 触发绑定。
- StatefulSet 的卷引用位于 Pod 模板，本次不添加/移除声明模板。若实际集群仍是旧 Longhorn `volumeClaimTemplates`，另行规划受控切换，不能强制 replace。Redis 旧六节点仍不能直接缩容成单节点。
- 从 VolSync 恢复时使用新目标 PVC，保证目标工作负载先停止，再验证文件内容、UID/GID、数据库可用性和业务一致性后切换；不要让 mover 与业务同时改写恢复目标。新空数据库仍需初始化 schema/barrier/种子，可恢复数据库不应重跑完整初始化或清槽。

仅 apply YAML 不会复制旧 emptyDir、创建 restic 快照、恢复数据库或重跑已完成 Job。

## 准备镜像和凭据

先检查目标 context、工作节点架构/磁盘和已有同名资源。镜像分别使用 `vw_user/Dockerfile`、`vw_video/Dockerfile`、`vw_gateway/Dockerfile` 和 `async_service/Dockerfile`，构建上下文均为后端根目录。四个后端镜像从 `registry.home.arpa:5000/videoweb/` 拉取，统一使用包含 Nacos 服务发现和配置读取的 `v0.2.0`。用户、视频和网关的主容器与 `prepare-resources` 容器使用同一镜像。拉取策略为 `IfNotPresent`，构建不加 `-trimpath`。

在本目录被忽略的 `local/` 中准备：

- 从 `01-secrets.example.yaml` 选取 Nacos、MySQL、Redis、RabbitMQ 和 Elasticsearch 凭据的五份文档，填入实际值后保存为 `local/secrets.yaml`。下文从文件单独创建 ES TLS 和四个应用配置 Secret。
- 将 `config/20-vw_user.example.yaml`、`config/21-vw_video.example.yaml`、`config/22-vw_gateway.example.yaml`、`config/23-async_service.example.yaml` 分别复制为 `local/vw_user.yaml`、`local/vw_video.yaml`、`local/vw_gateway.yaml`、`local/async_service.yaml`，替换全部 CHANGE_ME，填写最终 JWT、SMTP 与数据库密码。
- 手动在 `vw-gateway-config` 的 `config.yaml` 中填写 SMTP 时，沿用示例的 `email:` 和缩进字段。
- 准备 `local/tls.key`、`local/tls.crt`、`local/ca.crt`，不要提交私钥。

项目专用 MySQL 地址为 `mysql.videoweb.svc.cluster.local:3306`，其 StatefulSet、两个 Service、初始化 ConfigMap 和 `mysql-auth` Secret 均位于 `videoweb`，不复用父目录多节点方案中的 MySQL。用户和视频服务连接该独立实例中的统一 `videoweb` 库，SQL 屏障表位于同一实例的 `dtm_barrier` 库；项目账号拥有两个库的授权。DTM 协调器使用同一实例的独立 `dtm` 库及专用账号 `dtm`，密码来自 `mysql-auth/dtm-password`。MySQL 应用和 DTM 密码仅用字母、数字、下划线或连字符。

Redis、Nacos、DTM、Jaeger、Elasticsearch、Kibana 和可选 MongoDB 也都位于 `videoweb`，应用地址使用 `*.videoweb.svc.cluster.local`；RabbitMQ 原本就在 `videoweb`。Kratos 不会对 YAML 做环境变量替换。真实 `local/` 配置及集群中已有 Secret 不会因示例更新自动改变，部署前须核对地址与 Secret 所属命名空间；Kubernetes Secret 不能跨命名空间引用。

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

### 私有镜像仓库认证

将 [`03-registry-auth.example.yaml`](03-registry-auth.example.yaml) 复制到 `local/registry-auth.yaml`，把 `<registry address>` 替换为 `registry.home.arpa:5000`，并填入拉取账号及密码或令牌。创建 `videoweb` 命名空间后，执行 `kubectl create -f deploy/k8s/single-node/local/registry-auth.yaml`。

`vw-user`、`vw-video`、`vw-gateway`、`async-service` 和 `vw-frontend` 的 Deployment 均通过以下配置引用该 Secret。同一 Pod 内的主容器和初始化容器共用这份认证。

```yaml
imagePullSecrets:
  - name: videoweb-registry-auth
```

### 完整 Secret 填写模板

[`01-secrets.example.yaml`](01-secrets.example.yaml) 列出了 10 个默认 Secret 和可选的 `mongodb-auth`。仓库中的示例只保存结构和占位符，四份 `config.yaml` 的内容维护在 `config/*.example.yaml`。

也可以复制整份示例到被 Git 忽略的 `local/secrets.yaml`，默认省略 `mongodb-auth`，替换所有凭据占位符，再用 YAML 多行块填入 PEM 和配置文件的完整内容。共享凭据在各配置中填相同的值。创建命名空间后直接应用填写完成的文件，省去分文件方式的五条 `create secret generic` 命令。

实际凭据和 TLS 私钥保存在 `local/`。创建 Secret 后，按首次启动流程初始化 Nacos 用户、MySQL 表结构及 Kibana 后台账号。

Nacos 固定使用 `nacos/nacos-server:v2.5.2` 的 standalone 模式，数据写入 `/home/nacos/data`。为 `nacos-auth` 准备独立随机的 `identity-key` 和 `identity-value`，用 `openssl rand -base64 32` 生成 `token`。新环境按内网约定将 `username` 和 `password` 都设为 `nacos`，四份应用配置的 `registry.nacos` 需与之匹配。空库首次启用鉴权时由 Job 设置管理员密码。已有管理员时使用原凭据，修改 Secret 无法重置已保存的密码。

### 在 Linux 上生成 Secret

从仓库根目录运行 `bash deploy/k8s/single-node/generate-secrets.sh --help` 查看支持的字段。脚本使用 Bash、GNU coreutils 和 OpenSSL。默认生成上述十份 Secret，将共享的 MySQL 应用、Redis、RabbitMQ 及 Nacos 凭据填入对应应用配置，另为 DTM 生成专用 MySQL 密码，并生成 ES CA 和节点证书。Nacos 用户名和密码均默认为 `nacos`，需要复用现有账号时可分别使用 `--set nacos-auth/username=...` 和 `--set nacos-auth/password=...` 覆盖。生成网关配置时，默认需要填写实际 SMTP 主机、账号和密码，端口沿用模板的 465。

```bash
read -r -p 'SMTP 主机: ' smtp_host
read -r -p 'SMTP 账号: ' smtp_user
read -rs -p 'SMTP 密码: ' smtp_password
printf '\n'
smtp_args=(
    --set "vw-gateway-config/email.smtp_host=$smtp_host"
    --set "vw-gateway-config/email.smtp_username=$smtp_user"
    --set "vw-gateway-config/email.smtp_password=$smtp_password"
)
bash deploy/k8s/single-node/generate-secrets.sh --dry-run "${smtp_args[@]}"
bash deploy/k8s/single-node/generate-secrets.sh "${smtp_args[@]}"
unset smtp_args smtp_host smtp_user smtp_password
```

还没有 SMTP 凭据时，可以使用 `--skip-smtp` 继续生成 `vw-gateway-config`。此时保留 Redis 和 JWT，`email:` 段保留模板端口（默认 465），其余 SMTP 字段写为空字符串，拿到凭据后可直接填写。旧成品中的 `email: {}` 是有效的空映射，手动补字段时先把它改为 `email:`，再按示例添加缩进字段。依赖邮件验证码的流程要等 SMTP 配置完成后才能使用。`--skip-smtp` 与通过 `--set` 指定 SMTP 字段互斥。

```bash
bash deploy/k8s/single-node/generate-secrets.sh --skip-smtp --dry-run
```

`--input-file FILE` 选择生成模板，默认为脚本目录中的 `01-secrets.example.yaml`。自定义模板可复制该示例后删减或重排整份 Secret 文档，保留所选文档的结构和 `CHANGE_ME_*` 占位值。用户指定的凭据继续通过 `--set` 传入。MongoDB 按可选流程单独配置。

`--config-dir DIR` 选择业务配置模板目录，默认为脚本同级的 `config/`。另行存放模板时保留现有文件名 `20-vw_user.example.yaml`、`21-vw_video.example.yaml`、`22-vw_gateway.example.yaml` 和 `23-async_service.example.yaml`。脚本只读取本批需要生成的服务模板，缺失时会报告完整文件路径。命令行传入的相对路径以当前工作目录为准。

```bash
bash deploy/k8s/single-node/generate-secrets.sh \
  --input-file ./my-secrets.example.yaml \
  --config-dir ./my-service-templates \
  --output-dir ./local/generated-secrets \
  --skip-smtp --dry-run
```

`--dry-run` 显示实际使用的 Secret 模板、服务模板目录和输出目录的绝对路径，以及待填字段和取值来源。默认成品位于脚本目录下的 `local/generated-secrets/secrets.yaml`，证书在同一输出目录的 `es-tls/` 下。输出目录已经存在时，可用 `--output-dir` 指定新目录。随机密码和密钥只在交互终端的本次成功运行中显示一次。生成文件包含明文，`es-tls/ca.key` 是签发私钥，请妥善保存。通过 `--set` 提供的值可能出现在进程参数中。

可重复使用 `--skip SECRET` 省略指定 Secret。如果中间件未列入模板或已通过 `--skip` 排除，仍需要它的业务配置可通过 `--set` 使用现有连接密码。

选择此方式时，在目标集群创建 `videoweb` 命名空间后，可以直接应用生成的 YAML。然后按[首次启动](#首次启动)完成 Nacos 账号、MySQL 表结构、Redis 槽和 ES 账号初始化。

## 异步注销重试服务

四个服务通过各自目录的 Dockerfile 分别构建镜像，并通过独立 Deployment 部署和更新。构建统一使用 `golang:1.25-bookworm`，每份 Dockerfile 固定编译本服务入口；复制兄弟模块仅为满足本地 `replace`，不需要 `SERVICE` 参数。

从后端仓库根目录构建当前版本，再按父目录说明分发镜像。

四个后端 Dockerfile 默认使用 `https://goproxy.cn,https://proxy.golang.org,direct` 下载 Go 模块。可用 `--build-arg GO_PROXY=https://proxy.golang.org,direct` 或内网模块代理覆盖，只影响构建阶段。Go 的逗号分隔仅在代理返回 HTTP 404 或 410 时尝试下一个地址。

需要查看编译详情时，在构建命令中添加 `--build-arg GO_BUILD_VERBOSE=true --progress=plain`。Go 会通过 `-v` 打印正在编译的包，通过 `-x` 打印执行的命令。若编译层命中 Docker 缓存，可加 `--no-cache-filter builder` 重新执行构建阶段。

```sh
docker build --platform linux/amd64 -f vw_user/Dockerfile -t "registry.home.arpa:5000/videoweb/vw_user:v0.2.0" .
docker build --platform linux/amd64 -f vw_video/Dockerfile -t "registry.home.arpa:5000/videoweb/vw_video:v0.2.0" .
docker build --platform linux/amd64 -f vw_gateway/Dockerfile -t "registry.home.arpa:5000/videoweb/vw_gateway:v0.2.0" .
docker build --platform linux/amd64 -f async_service/Dockerfile -t "registry.home.arpa:5000/videoweb/async_service:v0.2.0" .
```

对应部署文件分别为 `20-vw-user.yaml`、`21-vw-video.yaml`、`22-vw-gateway.yaml` 和 `23-async-service.yaml`。部署前将镜像推送到私有仓库，或导入目标工作节点。升级时同步修改清单中的 `image`，包括用户、视频和网关的 `prepare-resources` 镜像。独立部署仍须满足基础设施与下游服务依赖，首次启动顺序见下文。

`config/23-async_service.example.yaml` 使用集群内 Nacos、RabbitMQ 和 Jaeger 地址，不连接 MySQL、Redis、MongoDB 或 ES。其 `rabbit` 与用户配置的 `data.rabbit` 及 `rabbitmq-auth` 必须使用相同账号、密码、vhost。已有用户配置 Secret 需补上 `data.rabbit` 并重启用户服务，才能发送注销重试消息。用户配置原有 RPC 超时为 120 秒，与消费者 `retry.rpc_timeout` 保持一致。

`23-async-service.yaml` 通过镜像的 `ENTRYPOINT` 启动 `/app/async_service`，并传入 `-conf /etc/videoweb/config.yaml`。

默认最多同时等待或执行 500 条任务；从消息接收时刻开始按 64、128、256、512、1024 秒退避，自动重试最多 5 次。Direct 交换机 `retry_exchange`、队列 `retry_queue1` 和绑定键 `retry_queue` 由应用声明，无需手工预建。

异步 Deployment 使用单副本 Recreate、非 root 用户、独立配置 Secret 和独立 local-path tmp PVC，不挂载媒体卷。既有网络策略通过 `part-of: videoweb` 标签允许访问 RabbitMQ、Nacos 和用户 RPC，无需额外开放入站端口。没有 Service 或 TCP 探针；Pod Running/Ready 只代表容器状态，订阅和真实注销仍需另行验证。启动或消费出错会退出，Kubernetes 会重启容器。

停止进程会取消等待和 RPC，未确认消息交还 RabbitMQ；RabbitMQ 使用持久 PVC；节点磁盘丢失或消息未持久化仍需按消息服务语义和备份恢复，不能仅凭挂载 PVC 保证任务不丢失。当前没有自动补投或后台扫描恢复机制。

```sh
kubectl -n videoweb logs deployment/async-service --tail=100
kubectl -n videoweb exec rabbitmq-0 -- rabbitmqctl list_queues -p video_web name consumers messages_ready messages_unacknowledged
```

用户和视频配置已统一使用 `videoweb`，并移除旧 MongoDB 字段；Redis 保留当前代码需要的 Cluster 协议。分享用的 `service.public_site_origin` 按用户要求暂未补充，分享功能仍需后续配置实际前端地址。

## 使用自定义二进制测试后端服务

只改 Go 代码时，可在 `20-vw-user.yaml`、`21-vw-video.yaml`、`22-vw-gateway.yaml` 或 `23-async-service.yaml` 中启用 `volumeMounts` 下的测试挂载。三个 VW 服务的执行路径为 `/app/service`，异步服务为 `/app/async_service`。保留注释时，容器执行镜像自带的二进制。

先把与节点架构匹配的 Linux 二进制上传到对应服务的 `tmp` PVC。`vw-video` 通过 Deployment 中的 `VIDEOWEB_RESOURCE_PATH=/workspace/resources` 定位媒体卷，可以从本机交叉编译。`vw-user` 和 `vw-gateway` 的测试二进制仍需沿用各自 Dockerfile 的 `/workspace` 源码路径。以下以 `vw-user` 为例，从仓库根目录用 Bash 执行。Git Bash 下先设置 `export MSYS2_ARG_CONV_EXCL='*'`。

```bash
kubectl -n videoweb exec -i deployment/vw-user -c vw-user -- sh -ec '
  dir=/tmp/.videoweb-dev
  mkdir -p "$dir"
  staged=$(mktemp "$dir/main.XXXXXX")
  cat > "$staged"
  chmod 0700 "$staged"
  mv -fT "$staged" "$dir/main"
' < ./main
```

测试 `async-service` 时，上传命令中的 Deployment 和容器名都使用 `async-service`，二进制从 `async_service/cmd/async_service` 构建。

上传成功后，取消对应清单中挂载执行路径的四行注释，再应用该清单。以 `vw-user` 为例，运行 `kubectl apply -f deploy/k8s/single-node/20-vw-user.yaml`。恢复镜像内的版本时，把这四行重新注释并再次应用清单。已启用挂载时，后续每次上传只需执行 `kubectl -n videoweb rollout restart deployment/vw-user`，让新 Pod 重新挂载文件。测试其他服务时替换 Deployment 名称。

## 首次启动

创建命名空间、所需 Secret 和 TLS 证书，准备好镜像后，从后端仓库根目录执行一次以下命令。Kustomize 同时生成 MySQL 和 Nginx 所需的 ConfigMap。

~~~sh
kubectl apply -k deploy/k8s/single-node
~~~

Nacos 启动后，`nacos-config-init` 等待 HTTP 就绪并初始化四份配置。用户、视频、网关和异步服务的 Deployment 清单均直接声明了 `wait-for-nacos-config` 初始化容器。四个 Deployment 可以同时创建，初始化 Job 存在时，等待其 `Complete=True` 才启动后端主容器；Job 已自动清理时，使用 `nacos-auth` 凭据确认 `public` 空间 `VIDEOWEB_CONFIG` 分组的四份配置均可读取且非空后启动。其余依赖仍由各自的启动检查和重试处理。业务程序通过引导环境变量读取 Nacos 中的完整 YAML，并在 Nacos 明确缺失或暂时不可用时回退挂载的本地文件。

等待容器通过 [只读权限](13-nacos-wait.yaml) 查询指定 Job，使用单独挂载的短期令牌。Job 成功或最终失败后保留一小时，随后自动清理。初始化失败时在保留期内检查下方日志，修复后删除失败的 Job 并重新应用 Kustomization。升级旧环境时，先更新四个后端 Deployment 的等待容器，再为现有 Job 添加 TTL，确保清理后重建的 Pod 能验证 Nacos 中的配置。

~~~sh
kubectl -n videoweb get job nacos-config-init
kubectl -n videoweb logs job/nacos-config-init
kubectl -n videoweb logs deployment/vw-user -c wait-for-nacos-config
kubectl -n videoweb rollout status deployment/vw-gateway --timeout=900s
~~~

## 分阶段排查与手动部署

已执行上述整套部署时，可按需查看以下分步命令。单独应用后端清单时也会等待 Job，须先创建 `13-nacos-wait.yaml` 中的账号及只读权限。MySQL 的两个 ConfigMap 由 [mysql-init/](mysql-init/) 生成，分步部署时需先创建。详见 [MySQL 初始化说明](docs/MYSQL-INIT.md)。

先准备基础设施：

```sh
kubectl apply -f deploy/k8s/single-node/02-network-policy.yaml
kubectl apply -f deploy/k8s/single-node/13-nacos.yaml
kubectl apply -f deploy/k8s/single-node/15-jaeger.yaml
kubectl -n videoweb create configmap mysql-bootstrap --from-file=deploy/k8s/single-node/mysql-init/01-databases.sh --from-file=deploy/k8s/single-node/mysql-init/02-videoweb.sh --from-file=deploy/k8s/single-node/mysql-init/03-dtm.sh --dry-run=client -o yaml | kubectl apply -f -
kubectl -n videoweb create configmap mysql-schema-sql --from-file=deploy/k8s/single-node/mysql-init/videoweb_init.sql --from-file=deploy/k8s/single-node/mysql-init/dtm_barrier_init.sql --from-file=deploy/k8s/single-node/mysql-init/dtm_init.sql --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/k8s/single-node/10-mysql.yaml
kubectl apply -f deploy/k8s/single-node/11-redis.yaml
kubectl apply -f deploy/k8s/single-node/16-rabbitmq.yaml
kubectl apply -f deploy/k8s/single-node/12-redis-init.yaml
kubectl -n videoweb wait --for=condition=complete job/redis-single-init --timeout=900s
kubectl -n videoweb rollout status statefulset/mysql --timeout=600s
kubectl apply -f deploy/k8s/single-node/14-dtm.yaml
kubectl -n videoweb rollout status statefulset/nacos --timeout=600s
kubectl -n videoweb rollout status statefulset/dtm --timeout=600s
```

手动部署时，先等 Nacos 就绪，再执行配置初始化，确认成功后继续部署后端。

~~~sh
kubectl apply -f deploy/k8s/single-node/13-nacos-wait.yaml
kubectl apply -f deploy/k8s/single-node/13-nacos-init.yaml
kubectl -n videoweb wait --for=condition=complete job/nacos-config-init --timeout=660s
~~~

`nacos-config-init` 使用 `python:3.12-alpine` 自带的标准库。使用默认管理员 `nacos` 时，Job 在登录前查询初始化状态。只有服务端明确要求初始化时才设置管理员密码，因为 Nacos 2.5.2 在空库登录时可能返回 HTTP 500。已有集群若使用单独客户端，先确认该账号可在 `public` 的 `VIDEOWEB_CONFIG` 分组读写配置，并保留原 `VIDEOWEB` 分组的服务注册发现权限。

Job 将 `vw-user-config`、`vw-video-config`、`vw-gateway-config`、`async-service-config` 的 `config.yaml` 分别发布为 `vw_user.yaml`、`vw_video.yaml`、`vw_gateway.yaml` 和 `async_service.yaml`。远程 YAML 的 `schema_version` 与 `revision` 初始为 1，`config` 包含完整应用配置及敏感值。只输出 Data ID 和结果。业务进程启动时优先读取对应 Data ID，挂载的本地 YAML 仅在 Nacos 明确缺失或暂时不可用时回退。

首次发布期间暂停其他发布者，查询和写入是两个请求。Job 只在 Nacos 明确返回配置缺失时创建并回读核对。已有内容保留，内容有差异时日志会标记。Job 不持续同步 Secret。部分失败后可在确认旧 Job 已停止后删除该 Job 并重新应用初始化清单，已有 Data ID 会跳过。普通 Nacos 重启复用 PVC，已完成的 Job 不会自动重跑。

Redis PING 只检查进程能否响应。首次部署须等待 `redis-single-init` 完成并确认槽就绪。该 Job 仅初始化新单成员节点，遇到旧多成员或部分槽状态会失败并等待人工处理。Job 已清理时，直接检查 Redis 的 `cluster info`，确认 `cluster_state:ok`、`cluster_slots_assigned:16384` 和 `cluster_size:1`。

DTM 启动前会用专用账号确认 `dtm` 的三个协调表可读。MySQL 镜像只对空数据目录执行首次初始化。如果 MySQL 已初始化且尚未创建 `dtm` 库或账号，按 [MySQL 初始化说明](docs/MYSQL-INIT.md) 补齐，再启动 DTM。业务服务启动前核对建表结果并准备所需种子数据。

应用 `10-mysql.yaml` 会在 `videoweb` 新建独立实例，不会移动、复用或删除 `infrastructure` 中的实例和数据。导入 schema、检查账号或后续排障时均以 `videoweb/mysql-0` 为目标。本方案使用 `mysql-data` local-path PVC，同节点 Pod 重建复用数据库；节点故障、PVC 删除和一致性恢复按存储与备份说明处理。

然后启动 ES。分阶段部署时，先等 ES 就绪，再创建同步 `elasticsearch-auth/kibana-password` 的 Job 和 Kibana。

```sh
kubectl apply -f deploy/k8s/single-node/17-elasticsearch.yaml
kubectl -n videoweb rollout status statefulset/elasticsearch --timeout=900s
kubectl apply -f deploy/k8s/single-node/19-kibana-auth-init.yaml
kubectl apply -f deploy/k8s/single-node/18-kibana.yaml
kubectl -n videoweb rollout status deployment/kibana --timeout=600s
```

Job 使用 `elasticsearch-tls/ca.crt` 校验 ES 的 HTTPS 证书。只有 `kibana_system` 的认证返回 `401` 时，Job 才会用 `elastic` 账号修改密码并复验。

通过 Kustomize 同批提交 Job 和 Kibana 时，`wait-for-kibana-auth` 初始化容器会用 Secret 中的 `kibana_system` 凭据请求 ES 的认证接口，收到 HTTP 200 后启动主容器。Kibana Pod 重建时执行同样的检查。升级旧环境时，先应用 `18-kibana.yaml` 并确认 Kibana 就绪，再更新初始化 Job 的 TTL，避免旧等待容器仍需要已清理的 Job。

`redis-single-init`、`nacos-config-init` 和 `kibana-auth-init` 在进入 `Complete` 或 `Failed` 状态 1 小时后，由 Kubernetes 自动清理 Job 和所属 Pod。单次 Pod 报错后若 Job 仍在重试，TTL 尚未开始。请在保留期内用 `kubectl -n videoweb logs job/<Job 名称>` 查看日志。Kibana 认证检查日志可用 `kubectl -n videoweb logs deployment/kibana -c wait-for-kibana-auth` 查看。清理后再次应用包含这些 Job 的清单会重新创建它们。

轮换密码时，更新 Secret 的 `kibana-password`。如果上一轮已结束但仍在保留期内，先删除该 Job，再应用 `19-kibana-auth-init.yaml`。用 `kubectl -n videoweb wait --for=condition=complete job/kibana-auth-init --timeout=330s` 确认本轮同步完成，然后执行 `kubectl -n videoweb rollout restart deployment/kibana`，让新 Pod 从 Secret 加载密码。

ES 关闭 mmap 以避免自动改主机 sysctl；允许 yellow 不代表存在可用副本。正式对外提供服务前另行评估固定镜像版本的安全支持、容量和升级兼容性。

分阶段部署时，确认基础设施、schema 和初始化 Job 就绪后，可单独应用各业务清单。

~~~sh
kubectl apply -f deploy/k8s/single-node/20-vw-user.yaml
kubectl -n videoweb rollout status deployment/vw-user --timeout=600s
kubectl apply -f deploy/k8s/single-node/21-vw-video.yaml
kubectl -n videoweb rollout status deployment/vw-video --timeout=600s
kubectl apply -f deploy/k8s/single-node/22-vw-gateway.yaml
kubectl -n videoweb rollout status deployment/vw-gateway --timeout=600s
kubectl apply -f deploy/k8s/single-node/23-async-service.yaml
kubectl -n videoweb rollout status deployment/async-service --timeout=600s
~~~

检查 Job 日志，或转发端口到本机，登录 `http://127.0.0.1:8848/nacos/` 查看 `public` 空间 `VIDEOWEB_CONFIG` 分组的四份配置。网关联调时单独执行最后一条端口转发命令。

~~~sh
kubectl -n videoweb logs job/nacos-config-init
kubectl -n videoweb port-forward svc/nacos 8848:8848
~~~

~~~sh
kubectl -n videoweb port-forward service/vw-gateway 8001:8001
~~~

业务 Deployment 使用单副本 Recreate。业务 RPC 通过 Nacos Naming 发现实例。网关向 `dtm.videoweb.svc.cluster.local:36790` 提交 Saga，DTM 通过 `vw-user` 和 `vw-video` 的 Kubernetes Service DNS 执行分支与补偿。应用启动时优先加载 Nacos 中的对应 Data ID，挂载的 Secret 配置用于明确缺失或暂时不可用时的本地回退。部署后检查 Nacos 中的健康实例，并联调注册登录、上传、播放和 Saga。

## 前端部署

创建 `videoweb-registry-auth` 并确认 `vw-gateway` 就绪后，应用 `24-vw-frontend.yaml`。默认 Kustomize 也包含该清单。前端镜像为 `registry.home.arpa:5000/videoweb/frontend:v0.1.0`，Nginx 将 `/api/` 转发到 `vw-gateway.videoweb.svc.cluster.local:8001`。

```sh
kubectl apply -f deploy/k8s/single-node/24-vw-frontend.yaml
kubectl -n videoweb rollout status deployment/vw-frontend --timeout=180s
kubectl -n videoweb port-forward service/vw-frontend 8080:80
```

通过 `http://localhost:8080` 访问前端。`/healthz` 检查 Nginx，业务 API 需通过前端页面单独验证。

分阶段部署完应用后，可通过根 Kustomization 的标签选择器只应用 Nginx 入口资源，具体命令与前置配置见 [Nginx 入口说明](docs/NGINX-ACCESS.md)。

## 可选 MongoDB

仅需要独立 MongoDB 实验环境时，准备 `mongodb-auth` Secret 的管理员密码、应用密码及 keyfile（`openssl rand -base64 756` 的完整输出），再单独应用 `90-mongodb.yaml` 和 `91-mongodb-init.yaml`。必须先运行初始化 Job，再等待 MongoDB 成为 primary/Ready。用户、视频和异步服务均不依赖这一流程；离线脚本不再校验业务 MongoDB 配置契约。

## Pod 重建与恢复

同一 local-path PVC 绑定保留时，镜像升级或 rollout restart 后继续使用原节点卷，不重新创建业务表、不清空 Redis 槽、不自动重置账号密码。初始化脚本仍只对空数据目录生效；不要因为 Pod 重建就无条件重跑初始化 Job。

- MySQL（含 DTM 协调库）、Redis、Nacos、RabbitMQ、ES 和媒体数据优先复用各自的 PVC。Nacos 客户端账号和实例注册仍要核查，Redis 仍需确认 cluster_state；挂载成功不等于业务就绪。
- 节点磁盘丢失、误删 PVC 或需要迁移节点时，使用现有 VolSync/restic 备份恢复到新 PVC，按 [STORAGE.md](docs/STORAGE.md) 核对应用一致性与权限。备份的恢复点决定可恢复范围，不提供零丢失或自动故障转移保证。
- 空 PVC 全新启动：导入业务、屏障和 DTM 协调表，初始化单节点 Redis 槽，可选 MongoDB 初始化 rs0，设置 Kibana 账号；已有恢复数据按各服务恢复步骤核验，不能 reset/reconfig/清库。
- Jaeger 内存 trace 不在 PVC 中；`/tmp` 和网关下载临时文件无需与业务媒体一同恢复。恢复媒体时保持数据库路径与文件目录一致。

PVC/PV 和备份仓库都不随一次部署自动清理。尤其避免对含 PVC 的清单执行整体 `kubectl delete -f` 或 `delete -k` 作为“重启”。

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

当前存储约定以 local-path PVC 为准；以下日期段为历史验证记录，不能将旧 emptyDir 结论用于当前清单。本次调整依据用户提供的 VolSync/restic 验证记录，未操作远端存储或备份仓库。

2026-12-18 将单节点方案的 Redis、Consul、DTM、Jaeger、Elasticsearch、Kibana 及可选 MongoDB 清单统一迁入 `videoweb`，同步更新服务 DNS、Secret 示例及命名空间、Redis/MongoDB 初始化 Job、NetworkPolicy、TLS SAN 要求、README 和离线校验。父目录多节点方案及集群现有 `infrastructure` 资源未修改或删除；本次未部署、备份或迁移其 `emptyDir` 数据。

2026-12-16 项目 MySQL 调整为 `videoweb` 中的独立实例，初始化 ConfigMap、两个 Service、凭据示例和用户/视频连接地址同步更新；其他中间件位置不变。Kustomize、引用及官方 v1.35 OpenAPI 离线检查通过（15 份清单、36 个资源、13 个工作负载、4 份配置），15 项离线测试通过，覆盖命名空间、凭据引用和同命名空间网络策略。未连接集群、导入 schema 或迁移既有数据。

2026-12-14 按目标集群增加权重 100 的软节点亲和，随后按用户要求改为 `videoweb.io/preferred-worker=true` 标签匹配，移除具体主机名，保留 `workload=heavy` 硬限制。默认 13 个工作负载的 Kustomize、官方 v1.35 OpenAPI 和调度约束检查通过，14 项离线回归通过。已确认使用全新数据库，完整 schema 尚待准备。本轮未连接集群、读取登录凭据、调整节点标签或部署服务。

2026-12-14 补充 Namespace/NetworkPolicy 字段与 Gateway API 用途说明，并为单节点 YAML 清单及应用示例添加数字前缀；Kustomize、脚本和本文路径同步更新，`kustomization.yaml`、运行配置及资源名称保持不变。Kustomize、官方 v1.35 OpenAPI 与 12 项离线回归通过；对比重命名前后的全部 46 个资源文档（含可选清单与凭据示例）和 4 份应用配置，解析后内容一致，网络放行规则未改变。没有连接集群、安装入口控制器或部署 Gateway API。

- [Kubernetes 持久卷](https://kubernetes.io/docs/concepts/storage/persistent-volumes/)
- [Local Path Provisioner](https://github.com/rancher/local-path-provisioner)
- [VolSync restic](https://volsync.readthedocs.io/en/stable/usage/restic/index.html)
- [Kubernetes StatefulSet](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/)
- [Redis CLUSTER ADDSLOTSRANGE](https://redis.io/docs/latest/commands/cluster-addslotsrange/)
- [Kubernetes NetworkPolicy](https://kubernetes.io/docs/concepts/services-networking/network-policies/)
- [Kubernetes Ingress](https://kubernetes.io/docs/concepts/services-networking/ingress/)
- [Kubernetes Gateway API](https://kubernetes.io/docs/concepts/services-networking/gateway/)
