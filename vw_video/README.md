# 视频服务（vw_video）

VideoWeb 的视频域服务，基于 go-kratos 提供内部 gRPC 接口。Nacos 注册名为 `videoweb.video.service`；评论作为本服务内的模块维护，没有独立评论服务。正式入口为 `cmd/vw_video`。

## 主要职责

- 视频元信息、列表、详情、分类和观看记录。
- 视频与封面上传下载、DASH 清单和分片读取。
- 视频互动、收藏、评论、回复与弹幕相关业务；具体可用操作以当前接口实现为准。
- 注销时清理用户发布的视频、关联记录、在途上传状态及本地媒体。

视频收藏通过 MySQL 本地事务维护关系、状态和计数，其他部分互动仍涉及网关的 DTM 编排。上传流程在本服务内调用 ffmpeg/ffprobe，尚未迁入异步消费者；Elasticsearch 搜索索引同步尚未实现。

## 代码结构

| 目录 | 用途 |
| --- | --- |
| `api/` | proto 定义及生成的协议代码 |
| `cmd/vw_video/` | 启动入口与 Wire 装配 |
| `internal/conf/`、`configs/` | 配置结构与配置示例 |
| `internal/server/` | 服务注册、服务器配置和中间件 |
| `internal/service/` | 请求响应转换及业务层调用 |
| `internal/biz/` | 视频、收藏、评论、媒体与清理用例 |
| `internal/data/` | MySQL、Redis、用户 RPC 与本地媒体操作 |

公共工具在兄弟模块 `../util` 中维护，其他服务协议通过本地 `replace` 引用。数据目录中的 DAL 同时包含生成代码与手写模型，不能整体视为生成产物。

## 运行依赖与配置

使用 Go 1.25 或更高版本。四个服务的 Docker 构建镜像统一为 `golang:1.25-bookworm`，各模块的 `go.mod` 已声明 `go 1.25.0`。保留后端仓库的兄弟模块布局，供本地 `replace` 解析公共工具和服务协议。

默认从本地文件读取配置。设置 `VIDEOWEB_CONFIG_MODE=nacos` 后，启动时按 `NACOS_CONFIG_*` 和 `NACOS_USERNAME`、`NACOS_PASSWORD` 读取 `vw_video.yaml` 的完整远程配置，只有明确缺失或暂时不可用时才回退本地文件。远程更新会校验完整配置和 `revision`，同版本允许更新字段，低版本保留当前有效快照。需要重启的字段会记录为待重启项，进程不会重建数据库或 RPC 依赖。Nacos 同时用于服务注册和发现。真实密码保存在被忽略的本机配置或 Kubernetes Secret 中，YAML 占位符不会自动展开。

主要依赖 MySQL、Redis Cluster、Nacos、用户服务及配置的 Jaeger 追踪端点。媒体处理需要 PATH 中可执行的 `ffmpeg` 和 `ffprobe`。当前业务启动不依赖 MongoDB 或 Elasticsearch。

用户和视频服务连接同一实例的 `videoweb` 库，schema 与种子数据需预先准备。Redis 使用 Cluster 协议。用户 RPC 发现目标为 `discovery:///videoweb.user.service`，注册实例的地址必须对本服务可达。

最新单节点配置见 [21-vw_video.example.yaml](../deploy/k8s/single-node/config/21-vw_video.example.yaml)，示例端口为 gRPC `9002`，实际监听由 `server` 配置决定。普通本机网络不支持 Kubernetes Service DNS，需填写实际可达地址。

## 本地启动与构建

以下命令从后端仓库根目录 `video_web_backend/` 执行。首次准备配置时复制示例，已有本机配置则直接核对。替换地址、密码、追踪端点与其他运行参数后，构建正式入口并从仓库根目录启动。

```sh
cp deploy/k8s/single-node/config/21-vw_video.example.yaml vw_video/configs/config.yaml
(cd vw_video && go build -mod=readonly -o ./bin/vw_video ./cmd/vw_video)
./vw_video/bin/vw_video -conf ./vw_video/configs/config.yaml
```

媒体根目录默认是 `./resources`，从后端仓库根目录启动时指向 `video_web_backend/resources`。GoLand 的 Working directory 同样设为后端仓库根目录，配置参数加上 `-conf ./vw_video/configs/config.yaml`。若从 `vw_video/` 直接运行，可以指定同一个资源目录。

```sh
VIDEOWEB_RESOURCE_PATH=../resources go run ./cmd/vw_video -conf ./configs/config.yaml
```

服务启动时会将媒体根目录解析为绝对路径。资源目录需可写，网关和下游通过流式 RPC 传输文件，各自使用自己的资源目录。

## 容器与 k3s 部署

以下命令从后端仓库根目录 `video_web_backend/` 执行，使用本服务的独立 Dockerfile。镜像以非 root 用户运行，并包含 ffmpeg/ffprobe。

```sh
docker build --platform linux/amd64 -f vw_video/Dockerfile -t "videoweb/vw_video:<tag>" .
```

镜像默认读取 `/etc/videoweb/config.yaml`。镜像和单节点 Deployment 均设置 `VIDEOWEB_RESOURCE_PATH=/workspace/resources`，对应媒体 PVC 挂载点。UID/GID 为 1000，配置和卷权限需匹配运行用户。专用 `Dockerfile.dockerignore` 排除本机配置和部署凭据。主程序路径为 `/app/service`，默认头像为 `/seed/avatar.jpg`。

`<tag>` 是版本占位符，执行前替换为实际标签；部署时让 Deployment 的 image 使用同一标签。

每个 Dockerfile 固定构建本服务入口，无需 `--build-arg SERVICE=...`。本机运行和 k3s 使用同一镜像及配置路径。

单节点资源统一位于 `videoweb` 命名空间。Secret、初始化、网络与启动顺序见 [单节点部署说明](../deploy/k8s/single-node/README.md)。数据、媒体和临时目录使用独立 local-path PVC；同节点 Pod 重建复用原卷，节点故障按现有 VolSync/restic 流程恢复，详见 [存储说明](../deploy/k8s/single-node/docs/STORAGE.md)；默认未创建公网 Gateway/HTTPRoute。

## 开发与验证

接口变更同步维护 proto、生成代码、service、biz、data 和网关/下游调用链。按范围使用 `make api`、`make config`、`make wire`；已有生成代码可直接构建，无须先运行 `make all`、全量 `go generate` 或 GORM 生成。

收藏变更需验证本地事务、幂等与计数；其他 Saga 互动需核对 action、补偿和 DTM barrier。媒体、注销联调使用可丢弃的目录与专用账号，检查真实上传、ffmpeg、播放及清理结果。离线测试、编译成功或 Pod Ready 不能替代真实业务验证。

