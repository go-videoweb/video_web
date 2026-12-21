# local-path 存储与 VolSync/restic 备份

本文对应上级 `single-node/` 的部署清单，部署入口见 [README](../README.md)。

## 当前约定

本目录使用现有 `local-path` StorageClass，不修改集群 provisioner、绑定模式或回收策略。所有 PVC 为 `videoweb` 命名空间的 `ReadWriteOnce` 文件系统卷；保留单副本、heavy 节点限制和标签软偏好。没有硬编码节点名，没有为本项目新建 hostPath、PV、StorageClass 或 Longhorn 卷。

用户提供的 PROGRESS.md 已确认 VolSync/restic 的备份、增量、独立卷恢复及权限保留验证通过，后续 DNS 修复也已完成。沿用这一流程，不把历史暂停/未验收记录当作当前阻塞。本次没有更改其控制器、仓库密码、Windows 地址或触发计划；也没有复制测试命名空间 Secret 或创建 VideoWeb 的 ReplicationSource。

## PVC 清单

每个 PVC 跟随对应服务 YAML 创建，默认 13 个，可选 MongoDB 另有 2 个。容量沿用原卷大小；keyfile 副本额外请求 16 MiB。声明的请求容量不是强制目录配额，需结合 provisioner、磁盘与监控确认。

| 服务文件 | PVC | 容量 | 挂载目录 | 备份用途 |
| --- | --- | --- | --- | --- |
| `10-mysql.yaml` | `mysql-data` | 10Gi | `/var/lib/mysql` | 业务数据，需应用一致性策略 |
| `11-redis.yaml` | `redis-data` | 1Gi | `/data` | 业务数据，需应用一致性策略 |
| `13-consul.yaml` | `consul-data` | 1Gi | `/consul/data` | 业务数据，需应用一致性策略 |
| `14-dtm.yaml` | `dtm-data` | 1Gi | `/var/lib/dtm` | 业务数据，需应用一致性策略 |
| `16-rabbitmq.yaml` | `rabbitmq-data` | 2Gi | `/var/lib/rabbitmq` | 业务数据，需应用一致性策略 |
| `17-elasticsearch.yaml` | `elasticsearch-data` | 10Gi | `/usr/share/elasticsearch/data` | 业务数据，需应用一致性策略 |
| `20-vw-user.yaml` | `vw-user-resources` | 2Gi | `/workspace/resources` | 业务媒体，需与数据库协调 |
| `20-vw-user.yaml` | `vw-user-tmp` | 1Gi | `/tmp` | 临时目录，通常不备份 |
| `21-vw-video.yaml` | `vw-video-resources` | 20Gi | `/workspace/resources` | 业务媒体，需与数据库协调 |
| `21-vw-video.yaml` | `vw-video-tmp` | 1Gi | `/tmp` | 临时目录，通常不备份 |
| `22-vw-gateway.yaml` | `vw-gateway-resources` | 5Gi | `/workspace/resources` | 临时目录，通常不备份 |
| `22-vw-gateway.yaml` | `vw-gateway-tmp` | 1Gi | `/tmp` | 临时目录，通常不备份 |
| `23-async-service.yaml` | `async-service-tmp` | 256Mi | `/tmp` | 临时目录，通常不备份 |
| `90-mongodb.yaml` | `mongodb-data` | 10Gi | `/data/db` | 业务数据，需应用一致性策略 |
| `90-mongodb.yaml` | `mongodb-keyfile` | 16Mi | `/run/mongo-keyfile` | Secret 的权限副本，不备份 |

`videoweb.io/backup-scope` 标签只标示数据用途，不能代替 ReplicationSource。Jaeger 使用内存存储，不能靠 PVC 备份 trace；Kibana 的持久对象主要在 ES，本轮不为缓存额外引入 PVC。

## 调度、权限与生命周期

- 首次使用前核对 `kubectl get storageclass local-path -o yaml`。常见的 `WaitForFirstConsumer` 会等待业务/恢复 Pod 触发绑定，不应在创建消费 Pod 前无限等待 PVC Bound。
- 绑定后 PV 有节点亲和，Pod 重建复用该节点的数据。已有 PVC 不会因偏好标签改变迁往新节点，节点离线可能导致 Pending；VolSync 是备份恢复链路，不是跨节点实时复制。
- 不手动设置 Pod `nodeName` 绕过调度器。恢复/迁移/helper/mover 应遵守卷拓扑，不能把同一节点本地卷直接挂到另一节点；新节点恢复应使用新的 local-path PVC 和对应消费 Pod。
- 默认 local-path 常采用 Delete 回收策略。删除 PVC、整套 `kubectl delete -k` 或删除带 PVC 的服务 YAML，可能使本地目录被 provisioner 清理。保留 PVC、避免把删卷当重启；若需要 Retain，先评估特定 PV/专用存储类，不能为此覆盖全局 local-path。
- 用户、视频、网关和异步 Pod 保留 UID/GID/fsGroup 1000。MySQL/Redis 等沿用官方 entrypoint，ES 保留 1000:1000。实际卷目录权限取决于 local-path setup 与恢复工具，部署时核对写权限，恢复保留 UID/GID 和 mode，不统一执行递归 chmod/chown。
- 可选 MongoDB keyfile 仍从 Secret 在 initContainer 复制到独立 PVC，并设置 999:999、0400；每次新 Pod 重新复制，Secret 是配置来源。凭据副本不纳入 restic 业务备份，不将 PVC 内容提交 Git。
- 各服务的 `/tmp` 也按要求改为 PVC。临时文件可能跨 Pod 保留，应监控和按应用规则清理；网关 resources 主要是下载临时文件，用户/视频 resources 才是需长期保护的媒体。不要在运行中批量清理媒体目录。

## 接入现有 VolSync 流程

沿用已打通的 Direct/restic 路径，不要求 CSI Snapshot/Clone。按上表 PVC 名称配置现有流程的 `sourcePVC`，对象必须与 PVC 位于同一命名空间。备份仓库 Secret 也必须位于该命名空间且可被对应流程读取；不能直接引用测试命名空间中的 Secret。每组数据使用经过规划的仓库路径与保留策略，不默认复用测试仓库或写出密码。

Direct 模式从活动 PVC 读取，并不提供应用一致性或跨卷原子快照。建议按业务恢复单元准备导出/停写暂存内容，再由既有流程备份：

- MySQL：业务 `videoweb` 与 `dtm_barrier` 一并设计一致的导出/恢复点；暂停相关写入与事务，采用逻辑导出或适用的数据库备份工具。不能把活动数据目录的 restic 文件副本当作已验收的数据库备份。
- 用户/视频媒体：协调上传、转码、注销清理和数据库写入，保持同一恢复窗口；记录数据库与媒体备份对应关系，不能独立恢复到相互不匹配的版本。
- Redis：按会话/缓存恢复策略使用持久化检查点或停写备份，核对 `nodes.conf`、AOF 及恢复节点地址。旧多节点或部分槽状态仍拒绝自动 reset。
- Consul：KV/注册状态使用适用的 Consul snapshot 或受控停服备份；恢复后核查注册与实际服务地址。配置中心仍属待实施方案，挂 PVC 不代表远程配置能力已实现。
- RabbitMQ、DTM：协调生产者、消费者和在途事务，采用服务支持的备份或受控停服备份。消息文件持久化不提供数据库/消息跨组件的一致恢复；避免重放副作用或丢失未完成流程。
- Elasticsearch：采用已验证的 ES snapshot/恢复流程，或停服后经过验证的备份；运行中复制 data 目录不提供受支持的在线备份。Kibana 对象随对应 ES 数据恢复。
- 可选 MongoDB：使用适用的 mongodump/恢复或停服一致性副本；保留原 Secret，不把 keyfile PVC 当数据备份。

默认 NetworkPolicy 只限制入站、不限制出站；mover 到备份端的出站无需因此扩大业务入站。若既有流程使用应用钩子访问数据库，须另行精确配置其 Pod 标签/端口权限。先前测试命名空间的 `volsync.backube/privileged-movers=true` 不自动适用于 videoweb；如读取文件确需 root，按现有官方流程评估命名空间注解和 moverSecurityContext，不能仅凭备份任务存在推断读取成功。

## 首次部署、迁移与恢复

1. 全新部署：按 README 分阶段应用。PVC 随服务 YAML 创建，先由实际消费 Pod 触发绑定，再观察 PVC/PV 节点与服务就绪。新 MySQL 导入 schema/barrier/种子，新 Redis 分配全部槽，可选 MongoDB 初始化 rs0。
2. 已有 emptyDir：在旧 Pod 删除前暂停写入并导出/暂存数据。先单独创建目标 PVC 和受调度的迁移/恢复 Pod，校验数据与权限后才更新工作负载。直接 apply 新 Pod 模板会终止旧 Pod，不会搬运旧内容。
3. 从备份恢复：停止目标业务；恢复到独立的新 PVC，核对仓库、快照版本、文件、属主权限和业务一致性。禁止业务和 mover 同时改写目标。恢复通过后修改 claimName/恢复流程并启动验证，保留旧 PVC 和备份供回退。
4. 普通 Pod 重建：复用原 PVC，不自动重置库、清 Redis 槽或重置 Kibana 账号；已完成初始化 Job 不会自动重跑。仅新空卷才需要相应初始化步骤。

验证顺序为：PVC/PV 和节点绑定 → 文件权限与内容 → 数据库/消息服务自检 → 注册登录、上传播放和异步注销联调 → 第一份业务备份 → 独立卷恢复演练。已打通的基础流程可复用，但新业务卷的备份成功及完整应用恢复仍需相应结果确认。本次没有连接集群、执行迁移、触发备份或生成新的恢复点。
