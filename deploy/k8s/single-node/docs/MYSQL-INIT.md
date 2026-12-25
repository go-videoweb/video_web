# MySQL 首次建表脚本使用说明

本文说明仓库 [`mysql-init/`](../mysql-init/) 中的三个脚本和三份无数据 SQL 如何接入 MySQL 官方镜像的首次初始化流程。适用于上级 `single-node/` 的 [10-mysql.yaml](../10-mysql.yaml)、`mysql-data` local-path PVC 和 `videoweb` 命名空间，部署入口见 [README](../README.md)。

**默认 `10-mysql.yaml` 已挂载三个脚本和三份 SQL。分阶段部署时先创建两个 ConfigMap，空数据目录首次启动时会自动建表。**

## 文件与执行顺序

以下路径均相对后端仓库根目录。初始化文件如下：

```text
deploy/k8s/single-node/mysql-init/
├── 01-databases.sh
├── 02-videoweb.sh
├── 03-dtm.sh
├── videoweb_init.sql
├── dtm_barrier_init.sql
└── dtm_init.sql
```

这些文件均使用 UTF-8 无 BOM 和 LF 换行。SQL 只包含建表定义及所需的会话设置。数据库导出、实际凭据和备份继续保存在 Git 忽略的 `local/` 中。

| 顺序 | 容器内初始化文件 | 作用 |
| --- | --- | --- |
| 01 | `/docker-entrypoint-initdb.d/01-databases.sh` | `mysql-bootstrap` 提供脚本，创建 `videoweb`、`dtm_barrier` 和应用账号并授权 |
| 02 | `/docker-entrypoint-initdb.d/02-videoweb.sh` | 读取 `/bootstrap/videoweb_init.sql`，导入 `videoweb` |
| 03 | `/docker-entrypoint-initdb.d/03-dtm.sh` | 先导入 `dtm_barrier_init.sql`，再用 `dtm_init.sql` 初始化协调库，为专用账号 `dtm` 授予读写权限 |

业务库有 15 张表，屏障库有 1 张 `barrier` 表，协调库有 `trans_global`、`trans_branch_op`、`kv` 三张表。导入脚本显式指定目标库，通过镜像内的本地 socket 和 `MYSQL_ROOT_PASSWORD` 执行。

业务和屏障导入脚本仅接受空库。DTM 协调表使用 v1.19.0 的表定义，保留 `CREATE TABLE IF NOT EXISTS`，以便补齐缺失表。MySQL DDL 失败时可能留下部分表，可以检查失败原因后重新执行 DTM 初始化。

## 1. 准备文件与访问环境

在可以访问目标 k3s API 的机器上执行 kubectl。可以使用 Windows 本机 kubeconfig，无须把文件复制到每个工作节点；若选择 SSH 到主节点执行，则将部署清单和所需 local 文件复制到主节点。`--from-file` 读取的是运行 kubectl 的机器上的文件，不是 Pod 调度节点的磁盘文件。

从 `video_web_backend/` 执行，先核对 context，并确认目标是准备初始化的新数据库：

```powershell
kubectl config current-context
kubectl apply -f deploy/k8s/single-node/00-namespace.yaml
```

确认 `videoweb/mysql-auth` 已按部署 README 创建，含 `root-password`、`app-password`、`dtm-password`，且所有占位符已替换。本文不另外创建或重置数据库密码。确认现有 `local-path` StorageClass 可用；已有数据库数据时不要直接进入首次启动步骤。

## 2. 生成并挂载初始化 ConfigMap

Kustomize 会从 `mysql-init/` 生成 `mysql-bootstrap` 和 `mysql-schema-sql`。可以离线渲染检查：

```powershell
kubectl kustomize deploy/k8s/single-node
```

MySQL 已在 `10-mysql.yaml` 中配置只读挂载。三个脚本放在 `/docker-entrypoint-initdb.d`，三份 SQL 放在 `/bootstrap`。02 导入业务库，03 依次导入屏障库和协调库。

分阶段仅启动 MySQL 时，先创建这两个 ConfigMap，再应用 MySQL 清单：

```powershell
kubectl -n videoweb create configmap mysql-bootstrap --from-file=deploy/k8s/single-node/mysql-init/01-databases.sh --from-file=deploy/k8s/single-node/mysql-init/02-videoweb.sh --from-file=deploy/k8s/single-node/mysql-init/03-dtm.sh --dry-run=client -o yaml | kubectl apply -f -

kubectl -n videoweb create configmap mysql-schema-sql --from-file=deploy/k8s/single-node/mysql-init/videoweb_init.sql --from-file=deploy/k8s/single-node/mysql-init/dtm_barrier_init.sql --from-file=deploy/k8s/single-node/mysql-init/dtm_init.sql --dry-run=client -o yaml | kubectl apply -f -
```

如果旧环境曾手工为 MySQL 挂载 `mysql-schema-init` 或 `mysql-schema-sql` Secret，应用新清单时确认只保留当前两处 ConfigMap 挂载。已有数据目录由 MySQL 镜像跳过首次初始化。

## 3. 首次启动与验收

仅在 MySQL 数据目录尚未初始化时执行以下部署步骤。官方镜像启动临时 MySQL server 后按名称执行 01、02、03。脚本通过容器内的本地 socket 连接 MySQL。

```powershell
kubectl apply -f deploy/k8s/single-node/02-network-policy.yaml
kubectl apply -f deploy/k8s/single-node/10-mysql.yaml
kubectl -n videoweb get pod mysql-0
kubectl -n videoweb logs -f mysql-0
```

Pod 尚未创建时稍后重试日志命令。日志中应依次出现 01、02、03 的执行记录，以及：

```text
Schema initialization completed: videoweb
Schema initialization completed: dtm_barrier
Schema initialization completed: dtm
```

日志跟随会持续运行；看到初始化完成和服务可用后，用 Ctrl+C 结束跟随，再检查：

```powershell
kubectl -n videoweb rollout status statefulset/mysql --timeout=600s
kubectl -n videoweb get pvc mysql-data
kubectl -n videoweb exec mysql-0 -- sh -ec 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot --database=videoweb -e "SHOW TABLES;"'
kubectl -n videoweb exec mysql-0 -- sh -ec 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot --database=dtm_barrier -e "SHOW CREATE TABLE barrier;"'
```

进一步用应用账号验证两个库的访问与读权限，不在终端输出密码：

```powershell
kubectl -n videoweb exec mysql-0 -- sh -ec 'MYSQL_PWD="$MYSQL_APP_PASSWORD" mysql -h 127.0.0.1 -uvideoweb --database=videoweb -e "SHOW TABLES;"'
kubectl -n videoweb exec mysql-0 -- sh -ec 'MYSQL_PWD="$MYSQL_APP_PASSWORD" mysql -h 127.0.0.1 -uvideoweb --database=dtm_barrier -e "SELECT COUNT(*) AS barrier_rows FROM barrier;"'
```

验证 DTM 专用账号能访问协调库的三张表。

```sh
kubectl -n videoweb exec mysql-0 -- sh -ec 'MYSQL_PWD="$MYSQL_DTM_PASSWORD" mysql -h 127.0.0.1 -udtm --database=dtm -e "SHOW TABLES;"'
```

预期业务表 15 张，屏障表存在，初次空库的 barrier_rows 为 0，DTM 协调表为 `kv`、`trans_branch_op` 和 `trans_global`。核对具体字段、索引和当前服务代码，确认必要的种子数据另行准备：无数据导出不会自动创建初始用户、等级或其他业务记录。MySQL 现有探针只执行 SELECT 1，Pod Ready 不证明 02/03 全部成功；必须同时核对日志和表结构。其他基础服务准备完成后，再启动四个业务服务。

## 已有 PVC、失败与恢复

| 情况 | 行为与处理 |
| --- | --- |
| 新空 MySQL 数据目录 | 执行 01 → 02 → 03；缺文件、认证失败或 SQL 错误立即失败 |
| 已初始化的 mysql-data PVC | MySQL 镜像跳过首次初始化。需要补建 DTM 协调库时，以 `coordinator-only` 模式运行 03 |
| 导入中途失败 | MySQL 数据目录可能已初始化、DDL 可能已部分提交，自动重启不保证重跑脚本；保留日志并检查现状 |
| 手工运行脚本但目标库已有表 | 脚本拒绝继续，不能通过修改检查逻辑或 `--force` 盲目重跑 |
| 恢复 VolSync/restic 数据 | 核对恢复后的库和表，按对应版本的迁移步骤处理 |

对于已初始化的 MySQL，先更新 `mysql-auth`、两个 ConfigMap 和 `10-mysql.yaml`，确认 MySQL Pod 加载 `MYSQL_DTM_PASSWORD` 后，再执行下列命令。`coordinator-only` 模式跳过屏障库及其 SQL，只初始化 `dtm`。若 `dtm` 账号已存在，须确保 Secret 对应其实际密码，脚本保留现有账号密码。

```sh
kubectl -n videoweb exec mysql-0 -- env DTM_INIT_MODE=coordinator-only sh /docker-entrypoint-initdb.d/03-dtm.sh
```

需要从失败的首次初始化重新开始时，先确认数据与恢复范围，选择受控的补齐/迁移或新 PVC 初始化。不要将删除 `mysql-data`、清空数据目录、整套 `delete -k` 或覆盖已有业务库作为默认重试操作。local-path 删除 PVC 可能删除底层数据。
