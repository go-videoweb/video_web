# MySQL 首次建表脚本使用说明

本文说明如何将本机的 `02-videoweb.sh`、`03-dtm-barrier.sh` 和两份无数据 SQL 接入 MySQL 官方镜像的首次初始化流程。适用于上级 `single-node/` 的 [10-mysql.yaml](../10-mysql.yaml)、`mysql-data` local-path PVC 和 `videoweb` 命名空间，部署入口见 [README](../README.md)。

**当前 `10-mysql.yaml` 只挂载了 `01-databases.sh`；下面的初始化资源和挂载需要在首次启动前配置。本文不代表这些挂载已经加入清单或已执行导入。**

## 文件与执行顺序

以下路径均相对后端仓库根目录 `video_web_backend/`。准备四个文件：

```text
deploy/k8s/single-node/local/
├── 02-videoweb.sh
├── 03-dtm-barrier.sh
├── videoweb_init.sql
└── dtm_barrier_init.sql
```

两个 sh 已在本机生成，带注释，使用 UTF-8 无 BOM、LF 换行。SQL 使用用户新导出的无数据版本；不要误用先前带业务数据的 `videoweb.sql`。`local/` 被 Git 忽略，不随克隆分发；在另一台机器操作时自行准备这些文件，不强制提交真实 SQL、Secret 或备份。

| 顺序 | 容器内初始化文件 | 作用 |
| --- | --- | --- |
| 01 | `/docker-entrypoint-initdb.d/01-databases.sh` | 现有 ConfigMap 创建 `videoweb`、`dtm_barrier` 和应用账号并授权 |
| 02 | `/docker-entrypoint-initdb.d/02-videoweb.sh` | 读取 `/bootstrap/videoweb_init.sql`，导入 `videoweb` |
| 03 | `/docker-entrypoint-initdb.d/03-dtm-barrier.sh` | 读取 `/bootstrap/dtm_barrier_init.sql`，导入 `dtm_barrier` |

两份 SQL 已静态确认：业务库 15 张表、屏障库 1 张 `barrier` 表，不含 INSERT/REPLACE，也没有 CREATE DATABASE 或 USE。两个脚本显式指定数据库，使用镜像内的本地 socket 和 `MYSQL_ROOT_PASSWORD`，不把密码写进脚本、命令行参数或日志。

导出文件仍包含 DROP TABLE。脚本先检查目标库没有任何表，再导入；已有表时直接失败，不跳过、不清表、不使用 `--force`。此检查不把导入变为事务：MySQL DDL 失败可能留下部分表。

## 1. 准备文件与访问环境

在可以访问目标 k3s API 的机器上执行 kubectl。可以使用 Windows 本机 kubeconfig，无须把文件复制到每个工作节点；若选择 SSH 到主节点执行，则将部署清单和所需 local 文件复制到主节点。`--from-file` 读取的是运行 kubectl 的机器上的文件，不是 Pod 调度节点的磁盘文件。

从 `video_web_backend/` 执行，先核对 context，并确认目标是准备初始化的新数据库：

```powershell
kubectl config current-context
kubectl apply -f deploy/k8s/single-node/00-namespace.yaml
```

如果 SQL 仍在当前 Windows 桌面，首次准备时可复制到本地目录。若目标文件已经存在，先核对内容，避免覆盖：

```powershell
Copy-Item -LiteralPath 'C:/Users/张恩阳/Desktop/videoweb_init.sql' -Destination deploy/k8s/single-node/local/videoweb_init.sql
Copy-Item -LiteralPath 'C:/Users/张恩阳/Desktop/dtm_barrier_init.sql' -Destination deploy/k8s/single-node/local/dtm_barrier_init.sql
```

确认 `videoweb/mysql-auth` 已按部署 README 创建，含 `root-password`、`app-password`，且所有占位符已替换。本文不另外创建或重置数据库密码。确认现有 `local-path` StorageClass 可用；已有数据库数据时不要直接进入首次启动步骤。

## 2. 创建脚本 ConfigMap 与 SQL Secret

以下命令从本地文件生成资源，并上传到 `videoweb`。先核对同名对象归属；不要覆盖其他项目的资源。

```powershell
kubectl -n videoweb create configmap mysql-schema-init --from-file=02-videoweb.sh=deploy/k8s/single-node/local/02-videoweb.sh --from-file=03-dtm-barrier.sh=deploy/k8s/single-node/local/03-dtm-barrier.sh --dry-run=client -o yaml | kubectl apply -f -

kubectl -n videoweb create secret generic mysql-schema-sql --from-file=videoweb_init.sql=deploy/k8s/single-node/local/videoweb_init.sql --from-file=dtm_barrier_init.sql=deploy/k8s/single-node/local/dtm_barrier_init.sql --dry-run=client -o yaml | kubectl apply -f -
```

脚本放 ConfigMap，SQL 放 Secret，避免误把未来可能含数据的导出作为公开配置发布。Secret 不是自动加密的数据库备份，不打印其 data 或提交到仓库。完整 `local/secrets.yaml` 模板不包含上面新建的这两个资源，仍需单独准备。

## 3. 给 MySQL 容器追加挂载

编辑 `10-mysql.yaml` 中 StatefulSet 的 `spec.template.spec`。**保留现有 bootstrap、data 及全部 PVC 定义，不用下面片段替换整个文件或列表。**

在 `containers` 中名为 `mysql` 的容器的 `volumeMounts` 列表追加三项：

```yaml
# containers[name=mysql].volumeMounts：追加项。
- name: schema-init
  mountPath: /docker-entrypoint-initdb.d/02-videoweb.sh
  subPath: 02-videoweb.sh
  readOnly: true
- name: schema-init
  mountPath: /docker-entrypoint-initdb.d/03-dtm-barrier.sh
  subPath: 03-dtm-barrier.sh
  readOnly: true
- name: schema-sql
  mountPath: /bootstrap
  readOnly: true
```

在同一 Pod 的 `volumes` 列表追加两项：

```yaml
# spec.template.spec.volumes：追加项。
- name: schema-init
  configMap:
    name: mysql-schema-init
    # 非可执行脚本由官方 entrypoint source；两个脚本使用子 shell 隔离临时变量。
    defaultMode: 420  # 十进制 420 = 0644，无须额外 chmod +x。
- name: schema-sql
  secret:
    secretName: mysql-schema-sql
    defaultMode: 420
```

原 `bootstrap` 目录挂载提供 `01-databases.sh`；新增 subPath 挂载提供另外两个文件，不覆盖原目录。SQL 只挂载到 `/bootstrap`，不要同时把两份 SQL 挂到 entrypoint 目录，否则可能被官方流程再导入一次且缺少明确数据库选择。

subPath 文件不会在运行中随 ConfigMap 更新而刷新。即使重建 Pod 让文件刷新，已有 MySQL 数据目录也不会重新执行初始化；这是首次建表方案，不是升级迁移或热更新方案。

保存后可以在不创建业务资源的情况下检查 Kustomize 渲染：

```powershell
kubectl kustomize deploy/k8s/single-node
```

现有 `Test-Manifests.py` 只认识清单内及已有约定的 ConfigMap/Secret；按本文增加外置引用后，它会因未登记 `mysql-schema-init`、`mysql-schema-sql` 而报引用检查错误，需在正式纳入部署清单时一并更新校验约定。不要把它直接当作本文外置资源接线完成后的验收命令。Kustomize 渲染也不会确认这些外置对象存在或 SQL 已成功执行，应结合资源创建结果、日志和表结构验收。

## 4. 首次启动与验收

仅在 MySQL 数据目录尚未初始化时执行以下部署步骤。官方镜像启动临时 MySQL server 后按名称执行 01、02、03，因此无需额外 initContainer 等待 MySQL，也不要在宿主机执行这两个 sh。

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

预期业务表 15 张，屏障表存在，初次空库的 barrier_rows 为 0。核对具体字段、索引和当前服务代码，确认必要的种子数据另行准备：无数据导出不会自动创建初始用户、等级或其他业务记录。MySQL 现有探针只执行 SELECT 1，Pod Ready 不证明 02/03 全部成功；必须同时核对日志和表结构。其他基础服务准备完成后，再启动四个业务服务。

## 已有 PVC、失败与恢复

| 情况 | 行为与处理 |
| --- | --- |
| 新空 MySQL 数据目录 | 执行 01 → 02 → 03；缺文件、认证失败或 SQL 错误立即失败 |
| 已初始化的 mysql-data PVC | 重建 Pod 也会跳过初始化脚本；须使用经过审查的独立迁移/导入流程 |
| 导入中途失败 | MySQL 数据目录可能已初始化、DDL 可能已部分提交，自动重启不保证重跑脚本；保留日志并检查现状 |
| 手工运行脚本但目标库已有表 | 脚本拒绝继续，不能通过修改检查逻辑或 `--force` 盲目重跑 |
| 恢复 VolSync/restic 数据 | 按恢复数据检查库和表，不重放带 DROP TABLE 的首次初始化 SQL |

需要从失败的首次初始化重新开始时，先确认数据与恢复范围，选择受控的补齐/迁移或新 PVC 初始化。不要将删除 `mysql-data`、清空数据目录、整套 `delete -k` 或覆盖已有业务库作为默认重试操作。local-path 删除 PVC 可能删除底层数据。

本文只提供操作流程；没有创建集群 ConfigMap/Secret、更新 StatefulSet、执行 SQL 或验证真实数据库初始化。脚本与 SQL 均保留在被忽略的 local 目录，部署时由操作者按上述路径提供。
