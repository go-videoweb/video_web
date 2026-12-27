# 用户服务（vw_user）

VideoWeb 的用户域服务，基于 go-kratos，通过 gRPC 为网关、视频和异步服务提供能力。Nacos 注册名为 `videoweb.user.service`。正式入口为 `cmd/vw_user`。

## 主要职责

- 注册登录、身份校验、验证码和用户资料。
- 头像及用户文件、关注分组、关注与粉丝关系。
- 收藏夹管理；视频收藏关系和计数由视频服务维护。
- 账号注销：协调用户、视频与媒体清理，失败后通过 RabbitMQ 发布重试任务，由 `async_service` 调用内部续办 RPC。

用户文件由本服务管理，网关通过流式 RPC 传输，不要求共享媒体目录。内部续办 RPC 仅供可信服务调用。

## 代码结构

| 目录 | 用途 |
| --- | --- |
| `api/` | proto 定义及生成的协议代码 |
| `cmd/vw_user/` | 启动入口与 Wire 装配 |
| `internal/conf/`、`configs/` | 配置结构与配置示例 |
| `internal/server/` | 服务注册、服务器配置和中间件 |
| `internal/service/` | 请求响应转换及业务层调用 |
| `internal/biz/` | 用户用例、账号清理流程和仓储接口 |
| `internal/data/` | MySQL、Redis、RabbitMQ、下游 RPC 与文件操作 |

公共工具在兄弟模块 `../util` 中维护，其他服务协议通过本地 `replace` 引用。数据目录中的 DAL 同时包含生成代码与手写模型，不能整体视为生成产物。

## 运行依赖与配置

使用 Go 1.25 或更高版本。四个服务的 Docker 构建镜像统一为 `golang:1.25-bookworm`，各模块的 `go.mod` 已声明 `go 1.25.0`。保留后端仓库的兄弟模块布局，供本地 `replace` 解析公共工具和服务协议。

默认从本地文件读取配置。设置 `VIDEOWEB_CONFIG_MODE=nacos` 后，启动时按 `NACOS_CONFIG_*` 和 `NACOS_USERNAME`、`NACOS_PASSWORD` 读取 `vw_user.yaml` 的完整远程配置，只有明确缺失或暂时不可用时才回退本地文件。远程更新会校验完整配置和 `revision`，同版本允许更新字段，低版本保留当前有效快照。需要重启的字段会记录为待重启项，进程不会重建数据库或 RPC 依赖。Nacos 同时用于服务注册和发现。真实密码保存在被忽略的本机配置或 Kubernetes Secret 中，YAML 占位符不会自动展开。

主要依赖 MySQL、Redis Cluster、Nacos 和配置的 Jaeger 追踪端点。注销重试需要 RabbitMQ；视频清理需要可发现的视频服务。MongoDB 不再是启动依赖。

用户和视频服务共用 MySQL `videoweb` 业务库。启动前准备当前表结构及必要种子数据，启动程序不会完成 schema 初始化。Redis 使用 Cluster 协议，单节点实验环境也要分配完整槽位。

最新单节点配置见 [20-vw_user.example.yaml](../deploy/k8s/single-node/config/20-vw_user.example.yaml)，示例端口为 gRPC `9001`，实际监听由 `server` 配置决定。普通本机网络不支持 Kubernetes Service DNS，需填写实际可达地址。

## 本地启动与构建

以下命令从 `vw_user/` 执行。首次准备配置时复制示例，已有本机配置则直接核对，避免覆盖。替换地址、密码、追踪端点与其他运行参数后再启动：

```sh
cp ../deploy/k8s/single-node/config/20-vw_user.example.yaml configs/config.yaml
go run ./cmd/vw_user -conf ./configs/config.yaml
```

显式指定单个配置文件，避免同时加载多份示例。只构建正式入口时执行：

```sh
go build -mod=readonly -o ./bin/vw_user ./cmd/vw_user
```

不使用 `-trimpath`，现有资源定位依赖 `runtime.Caller` 的源码路径。资源目录需可写；网关和下游通过流式 RPC 传输文件，不要求共享媒体目录。构建不执行数据库迁移或启动服务。

## 容器与 k3s 部署

以下命令从后端仓库根目录 `video_web_backend/` 执行，使用本服务的独立 Dockerfile。镜像保留 `/workspace` 源码路径，以非 root 用户运行。

```sh
docker build --platform linux/amd64 -f vw_user/Dockerfile -t "videoweb/vw_user:<tag>" .
```

镜像默认读取 `/etc/videoweb/config.yaml`，媒体/临时资源挂载到 `/workspace/resources`，UID/GID 为 1000，配置和卷权限需匹配运行用户。专用 `Dockerfile.dockerignore` 排除本机配置和部署凭据。 主程序路径为 `/app/service`，默认头像为 `/seed/avatar.jpg`，兼容现有主容器和初始化容器。

`<tag>` 是版本占位符，执行前替换为实际标签；部署时让 Deployment 的 image 使用同一标签。

每个 Dockerfile 固定构建本服务入口，无需 `--build-arg SERVICE=...`。本机运行和 k3s 使用同一镜像及配置路径。

单节点资源统一位于 `videoweb` 命名空间。Secret、初始化、网络与启动顺序见 [单节点部署说明](../deploy/k8s/single-node/README.md)。数据、媒体和临时目录使用独立 local-path PVC；同节点 Pod 重建复用原卷，节点故障按现有 VolSync/restic 流程恢复，详见 [存储说明](../deploy/k8s/single-node/docs/STORAGE.md)；默认未创建公网 Gateway/HTTPRoute。

## 开发与验证

接口变更同步维护 proto、生成代码、service、biz、data 和网关/下游调用链。按范围使用 `make api`、`make config`、`make wire`；已有生成代码可直接构建，无须先运行 `make all`、全量 `go generate` 或 GORM 生成。

`internal/data` 导入时不会连接数据库。执行 `cmd/gorm_gen` 的生成器测试、基准或 `internal/data/dal/tests` 的集成测试仍需要真实 MySQL。注销联调使用可丢弃的专用账号，验证数据库、媒体和 RabbitMQ 完整链路。

