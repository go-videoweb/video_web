# API 网关（vw_gateway）

VideoWeb 面向前端的 HTTP API 入口，基于 go-kratos，通过 Nacos Naming 发现用户和视频服务。网关同时启动 HTTP 与 gRPC server，当前业务 API 注册在 HTTP 层。正式入口为 `cmd/vw_gateway`。

## 主要职责

- 提供注册登录、验证码、用户资料、头像、关注和收藏夹 API。
- 提供视频列表详情、上传下载、DASH 播放、互动与评论 API。
- 执行 JWT 与 Redis 会话校验，统一 HTTP 编解码和业务错误响应。
- 将文件请求转换为下游流式 RPC，并编排部分 DTM 互动事务。

网关不直接管理用户或视频业务表。视频收藏已下沉为视频服务本地事务，账号注销由用户服务协调，重试由 `async_service` 消费。

## 代码结构

| 目录 | 用途 |
| --- | --- |
| `api/` | proto 定义及生成的协议代码 |
| `cmd/vw_gateway/` | 启动入口与 Wire 装配 |
| `internal/conf/`、`configs/` | 配置结构与配置示例 |
| `internal/server/` | 服务注册、服务器配置和中间件 |
| `internal/service/` | 请求响应转换及业务层调用 |
| `internal/biz/` | 网关用例、身份处理与互动编排 |
| `internal/data/` | 下游 gRPC、Redis 和事务客户端 |

公共工具在兄弟模块 `../util` 中维护，用户和视频服务协议通过本地 `replace` 引用。网关按用户域与视频域组织调用适配，不直接维护下游业务表模型。

## 运行依赖与配置

使用 Go 1.25 或更高版本。四个服务的 Docker 构建镜像统一为 `golang:1.25-bookworm`，各模块的 `go.mod` 已声明 `go 1.25.0`。保留后端仓库的兄弟模块布局，供本地 `replace` 解析公共工具和服务协议。

默认从本地文件读取配置。设置 `VIDEOWEB_CONFIG_MODE=nacos` 后，启动时按 `NACOS_CONFIG_*` 和 `NACOS_USERNAME`、`NACOS_PASSWORD` 读取 `vw_gateway.yaml` 的完整远程配置，只有明确缺失或暂时不可用时才回退本地文件。远程更新会校验完整配置和 `revision`，同版本允许更新字段，低版本保留当前有效快照。需要重启的字段会记录为待重启项，进程不会重建数据库或 RPC 依赖。Nacos 同时用于服务注册和发现。真实密码保存在被忽略的本机配置或 Kubernetes Secret 中，YAML 占位符不会自动展开。

依赖 Redis Cluster、Nacos、用户与视频服务、DTM 及配置的 Jaeger 追踪端点。邮件验证码需正确的 SMTP 参数。JWT 签发与会话校验使用配置的密钥和 Redis 登录态。

配置 `registry.nacos`、下游 `service`、JWT 和 SMTP。Saga 配置位于 `dtm.dtm_config`。`target` 是网关可访问的 DTM gRPC 地址，`user_endpoint` 和 `video_endpoint` 是 DTM 可访问的业务 gRPC 地址，均填写 `host:port`。Kubernetes 示例使用对应的 Service DNS。

最新单节点配置见 [22-vw_gateway.example.yaml](../deploy/k8s/single-node/config/22-vw_gateway.example.yaml)，示例端口为 HTTP `8001`、gRPC `9000`，实际监听由 `server` 配置决定。普通本机网络不支持 Kubernetes Service DNS，需填写实际可达地址。

## 本地启动与构建

以下命令从 `vw_gateway/` 执行。首次准备配置时复制示例，已有本机配置则直接核对，避免覆盖。替换地址、密码、追踪端点与其他运行参数后再启动：

```sh
cp ../deploy/k8s/single-node/config/22-vw_gateway.example.yaml configs/config.yaml
go run ./cmd/vw_gateway -conf ./configs/config.yaml
```

显式指定单个配置文件，避免同时加载多份示例。只构建正式入口时执行：

```sh
go build -mod=readonly -o ./bin/vw_gateway ./cmd/vw_gateway
```

不使用 `-trimpath`，现有资源定位依赖 `runtime.Caller` 的源码路径。资源目录需可写；网关和下游通过流式 RPC 传输文件，不要求共享媒体目录。构建不执行数据库迁移或启动服务。

## 鉴权与接口约定

受保护请求同时携带 `Authorization: Bearer <access_token>` 和 `Refresh-Token: Bearer <refresh_token>`，并校验 Redis 会话。access token 刷新通过错误 metadata 返回新 token，不自动继续原业务请求。

视频详情允许匿名，无有效凭证时按游客处理，有效身份可读取个人状态；依赖故障正常报错。DASH 清单、分片和封面可匿名读取，视频列表、评论读取及原文件下载仍要求登录。具体路由和白名单以 `internal/server/http.go` 及 proto 注解为准。

DASH 清单路径为 `/api/v1/{user_id}/video/{video_id}/dash/mpd`，分片为同目录下的 `/{segment_name}`。路径中的 user_id 不作为调用者身份或文件定位依据；身份取自鉴权 context。

### 当前登录账号与用户资料查询的错误码

网关业务错误以 HTTP 200 返回，客户端读取响应体的 `code`。

| 业务码 | 含义 | 客户端处理 |
| --- | --- | --- |
| `3136 / SESSION_USER_NOT_FOUND` | 网关校验会话时确认当前账号已不存在 | 清理当前会话 |
| `4148 / USER_NOT_FOUND` | 用户资料查询的目标不存在或不可对外查看 | 展示用户不可用，保留浏览者会话 |
| `4149 / USER_ACCOUNT_UNAVAILABLE` | 当前账号正在注销或已不可用 | 清理当前会话并提示账号不可用 |

`3136` 也适用于允许匿名访问的视频详情，但仅在凭证通过校验后检查当前账号时返回。凭证本身无效时沿用游客访问规则，数据库或 RPC 故障沿用原错误处理。

## 容器与 k3s 部署

以下命令从后端仓库根目录 `video_web_backend/` 执行，使用本服务的独立 Dockerfile。镜像保留 `/workspace` 源码路径，以非 root 用户运行。

```sh
docker build --platform linux/amd64 -f vw_gateway/Dockerfile -t "videoweb/vw_gateway:<tag>" .
```

镜像默认读取 `/etc/videoweb/config.yaml`，媒体/临时资源挂载到 `/workspace/resources`，UID/GID 为 1000，配置和卷权限需匹配运行用户。专用 `Dockerfile.dockerignore` 排除本机配置和部署凭据。 主程序路径为 `/app/service`，默认头像为 `/seed/avatar.jpg`，兼容现有主容器和初始化容器。

`<tag>` 是版本占位符，执行前替换为实际标签；部署时让 Deployment 的 image 使用同一标签。

每个 Dockerfile 固定构建本服务入口，无需 `--build-arg SERVICE=...`。本机运行和 k3s 使用同一镜像及配置路径。

单节点资源统一位于 `videoweb` 命名空间。Secret、初始化、网络与启动顺序见 [单节点部署说明](../deploy/k8s/single-node/README.md)。数据、媒体和临时目录使用独立 local-path PVC；同节点 Pod 重建复用原卷，节点故障按现有 VolSync/restic 流程恢复，详见 [存储说明](../deploy/k8s/single-node/docs/STORAGE.md)；默认未创建公网 Gateway/HTTPRoute。

## 开发与验证

接口变更同步维护 proto、生成代码、service、biz、data 和网关/下游调用链。按范围使用 `make api`、`make config`、`make wire`；已有生成代码可直接构建，无须先运行 `make all`、全量 `go generate` 或 GORM 生成。

鉴权变更需覆盖强制登录、匿名详情、会话失效和 token 刷新；媒体接口需验证 HTTP 编解码与流式 RPC。真实注册登录、上传播放和 DTM 事务需在隔离环境联调。离线测试、编译成功或 Pod Ready 不能替代真实业务验证。

